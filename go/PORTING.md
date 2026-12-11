# Go replacement backlog (#6938)

tmt-go replaces native tmt after merge (owner decision, 2026-11-28), so every
gap below must reach zero before that merge. This file is the single list: each
owner keeps only its own section current, and every `NOT PORTED` comment in the
code names an item here. Development stays isolated (private roots and tmux
sockets); the native-root switch is one lead-owned change in `internal/home`.

## Lead (home, archtest, CI, leaves)

- [ ] Trial switch: native root at the exact native schema only (refuse to
  migrate), `sqlite .backup` before the first write, the same busy timeout and
  IMMEDIATE writes as native, `@tmt.` option namespace, restore step on the
  Ben page; binary renamed `tmt` only at merge.
- Out of scope (Ben, 2026-12-05 via PM): Firestore and the Remote relay paths
  are not ported. Core and GUI remove them from native (#7263); any item that
  only serves them is dropped, not tracked here.
- [x] Unicode: Go width measurement and painting match Rust for the three Unicode 16
  emoji (U+1FAE9, U+1FAC6, U+1FA89). Name folding (stream-safe CGJ, final sigma)
  is GO1-01 and GO1-02.

## go-1 (core, storage)

- [x] Codex enrollment accepts an existing native `channels` parent in the
  native-compatible build. Native `drivers/codex/record.rs:239–254` can
  create it at 0755. Go requires an owned real parent without group or
  other write access and keeps the exact private Codex child. The
  isolated build still requires 0700 for the parent. Go creates a missing
  Codex parent at 0700 in every flavor. This applies to direct Codex readers
  and writers.
- [x] Channel inspect and pane evidence read under a native-created 0755
  parent (go-2, `adapters/channel`; found by go-1). Native's readers ask
  nothing of the `channels` directory's mode: inspect opens the record by
  path (`drivers/claude/channel/recovery.rs:23–30,95–112`,
  `channel.rs` read_record :1094–1116; Pi's is the same call on
  `channels/pi`, `pi/channel.rs:114–120`) and the pane scan lists the
  directory (`channel.rs` pane_enrolled :734–760). Go's Claude reader
  refused any parent that was not 0700 and was asked first, so on an
  installation native made: `channel inspect` named a Claude record that
  did not exist as invalid, with the advice to remove it, and never asked
  Codex or Pi (`InspectEnrollments`); and the pane evidence was
  unverifiable, which refuses every paste to that pane
  (`CheckPaneEvidence`); and the driver of a Codex-enrolled binding was
  never selected, which denied Digest delivery and its checklist
  (`EnrolledDriver`; native `enrolled`, `channel.rs:299–301`, is the same
  read by path). In the native-compatible build the three readers now
  take the parent as native makes it (`openChannelDirForRead`,
  `enrollmentPlace.read`, the scan's closing path check): readable and
  searchable by others, never writable, with the owner, real-directory and
  same-inode checks unchanged; `channels/pi` itself stays owner-only. The
  isolated build still requires 0700. Unit
  `TestChannelReadersAcceptTheNativeChannelsParent` (0755 and 0750 with and
  without a Claude record, red first on all four in nativecompat; 0775,
  0757 and a linked parent still refuse; the default build refuses 0755).
  Native's half is its lines; no pair. Kept strict: Claude's and Pi's
  enrollment (native requires a private `channels/` there,
  `claude/channel.rs:436`, `pi/channel.rs:71–73`), the Claude send and
  server. Not affected, read: Pi's send and receipt window
  read their record by path and check `channels/pi` alone. Green in the
  integration run 47999367593 (macOS included); on poc/go.
- [x] The parent check tells an unreadable child from another parent
  (go-2, `adapters/runtime`; handed over by core-opus from its endpoint
  sentence item). Native's built-in host says "the pane ancestry is
  unverified" when the pane's chain cannot be built, which includes a
  pane process that is gone, and "the supervisor is not the pane process
  owner" only for a chain that was built and names another parent
  (`host/pty.rs` verify_pair :382–396, `process/ancestry.rs`
  pinned_chain). `Observer.IsProcessParent` answered false with no error
  for both. It now answers `ErrProcessRowUnreadable` when the child's own
  row cannot be read (ps found no such process, or its answer does not
  parse or is another process's); its two callers, both in `adapters/pty`,
  map an error to the first reason and false to the second. Rows
  `TestIsProcessParentTellsAnUnreadableChildFromAnotherParent`, red
  first in its own commit, and at the adapter "the pane's row cannot be
  read" in `TestMemberSnapshotSaysNativesReasonPerCondition` and
  `TestDirectPaneEvidenceSaysNativesReasonPerCondition` (core-opus's
  file, added with its word; both say "not the pane process owner"
  without the port). That one-link check is gone since (lead, 12-08):
  both callers ask `runtime.Observer.PinnedCallerAncestry`, the existing
  port of native read_pinned_chain, through `adapters/pty` verifyPanePair:
  a chain that cannot be built (a zombie or gone link, an unreadable row,
  a parent that started after its child, a cycle, the depth, the deadline)
  is "the pane ancestry is unverified" whatever the pane's parent is, and
  a built chain whose second link is not the supervisor is "the supervisor
  is not the pane process owner". The chain ends at a link whose parent is
  0 or 1 and never reads PID 1 (#7368); each link is the native read where
  the runner has one and one ps row otherwise, so a verification costs one
  read per link (two for a pane under its supervisor) where the old check
  cost one. `IsProcessParent` and its unit are removed; two cli tests that
  used it as a safety check ask the same chain (`ownedBySupervisor`).
  Rows: four states in each of the two adapter tests above (the pane
  process is a zombie; the supervisor's row cannot be read; the supervisor
  started after its child; the ancestry is a cycle), red first in their
  own commit; no pair (it needs a zombie or a reused pid), so it rests on
  native's lines. Green in run 48258038054 (`go-2/pinned-chain`
  5ba109098d) and landed with integration 48262121936 (poc/go
  3cc3dd2ac8). The same head moved the #7400 readiness wait of
  `TestPTYCallerContextMatchesNative` before the fixture's own database
  reads (5ba109098d, after d0efc1f586): the faster chain read had put
  those reads inside the launcher's one no-wait close checkpoint.
  - [x] Ported (go-2): the start order of two links. `PinnedCallerAncestry`
    compared them to the SECOND (the ps-v1 text parsed). Native's
    StartOrder (`process/ancestry.rs` :590-611) is precise (seconds and
    micros) from the native read (`process_info.rs` :93) and whole seconds
    from ps (:804), and later_than compares micros only when both are
    precise. `observeCallerLink` now returns the link's start order and
    `callerLink.laterThan` is that one rule for both walks (the other
    walk's links are always precise, so it is unchanged). Row
    `TestPinnedCallerAncestryOrdersStartsAsNative`, red first in its own
    commit (same second, both native, the parent's micros later: refused);
    no pair (it needs two processes started within one second in the
    wrong order), so it rests on native's lines. Green in run 48245829615
    (`go-2/start-order` 65f2c85bba), landed in 3cc3dd2ac8.
- [x] A host driver's environment (go-2). Native starts a driver through
  `/usr/bin/env`, which "only adds the guard to core's environment"
  (`driver_protocol/process.rs` invoke :276–296): `TMT_HOME` is the
  caller's or absent. Go gave every driver the root it had resolved
  (`home.CompanionEnv`), which reads as the user's choice. Now
  `home.ChildEnv` plus the guard (`adapters/host/external_driver.go`
  driverChildEnv): the caller's environment in the native-compatible
  build, the pinned root unchanged in the isolated one. Rows
  `TestDriverChildEnvIsTheCallersWithTheGuardAsNative` (nativecompat, red
  first in its own commit) and `TestDriverChildEnvPinsTheIsolatedRoot`.
  Green in run 48004769134; on poc/go. No started driver holds it: that
  no fixture driver relied on a given `TMT_HOME` is shown by the green
  pairs and TypeScript legs only.
  - [x] `channel recover` reads that parent too (core-opus). Native's
    recover (`recovery.rs:32–56`) reads the record by path and takes its
    lock with no directory-mode test, so on a parent Codex made at 0755 a
    binding with no Claude record is absent and the next driver is asked;
    Go answered Claude's invalid-record error. `recoverAt` now opens
    through the readers' `enrollmentPlace.read`; the strict `open` had no
    other caller and is gone.
    `TestRecoverReadsTheNativeChannelsParent`, red first on four rows in
    nativecompat.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides), stricter than
    native: with a Claude record present, native's recover removes it
    whatever the directory's mode (`recovery.rs:55–90`: the lock, the
    re-read, the unlinks). Go's `recoverAt` requires the directory to be
    exactly 0700 and the one it opened before it unlinks
    (`checkPrivatePath`) and answers a failed recovery; the record
    stays. Native's own operation does not reach this: Claude never
    enrolls in a directory that is not private (`channel.rs:436`), so a
    record under a 0755 parent needs a mode changed by hand. The same
    test holds Go's refusal and says it is Go's.
    In that refused case Go leaves its lock file in the parent, as
    native's lock does; it is opened under the held directory, without
    following, owner-only.
- [x] Hook flusher startup logs record an error kind after claim or spawn
  failure, matching the field in native `storage/hook_queue/worker.rs:66–101`.
- [x] With both Codex channel locators set and an empty binding, decoded
  starts and prompts warn, and decoded Stop and Interrupt take the silent
  parent failure path (`channel_hooks.rs:98–134`, `drivers/codex.rs:101–130`).
  Landed in `a8ef1c9569` and `2b7611713f`;
  `TestCodexStartWarnsForEmptyScopedBinding` and
  `TestCodexPromptAndTurnEndRejectEmptyScopedBinding` pin the paths.
- [x] The Codex channel parent refuses malformed nonempty binding UUIDs
  before lookup, as native `record.rs:263–276` and
  `channel_hooks.rs:108–134` do. Parent hook tests pin start and prompt
  warnings, silent terminal failures, and valid uppercase, simple, braced
  and URN forms.
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): Codex lease lookup
  requires canonical binding locators in Go. Native reads the literal valid
  UUID spelling as the record filename (`codex/record.rs:263–276,300–304`).
  Normal native operation creates canonical binding IDs
  (`storage/bindings.rs:373`) and writes records under those IDs
  (`codex/supervisor.rs:78`, `codex/record.rs:543–550`), so both find no record
  when a differently spelled locator points at an otherwise normal install.
- [x] Codex settings, launch permissions and caller-session proof use
  `invoke.HomeDir` for the default home
  (`skill_installation/providers.rs:29–40`, `config/paths.rs:153–175`).
  Explicit `CODEX_HOME` and nonempty child HOME retain precedence; the
  private test guard prevents account-home lookup in guarded fixtures.
  Landed in the `0c58d9915c` head, with
  `TestCodexHomeFallsBackToInvocationHome` covering the default.
- [x] The remaining `invoke.UserHomeDir` callers, audited against native
  and moved (go-4; the lead's mandate for the home call sites). Native
  reads the home with `std::env::home_dir` at every site these 29 callers
  port: the root (`config/paths.rs` :160) for `cli.go` (the skill reminder
  and the main entry), `api_entry.go` adapterRoot, `consumption_sample.go`,
  `hook_flush_publish.go`, `upgrade_root_cutover_merged.go`; the shell
  startup file (`paths.rs` :102) for `completion.go`; the default prefix
  (`native_install/online.rs` :56) for `help.go`, `extension_install_entry.go`
  and `extension_upgrade_complete.go`; the provider environment
  (`skill_installation/providers.rs` :29-47) for `caller_session_worker.go`,
  install's `guidance.go`, `native_former_references.go`, `owned_skills.go`
  (two), `pi_extension.go`, `providers.go`, `setup_apply.go`,
  `setup_status.go`, `setup_upgrade_plan.go` and skills'
  `inventory_roots.go`; and the display sites that shorten a path to `~`
  (`config_command.rs` :401, `storage_command.rs` :229,
  `extension_command.rs` :118, `extension_command/missing.rs` :76,
  `extension_install_command/{repair.rs :50, skills.rs :77, :181,
  list_upgrade.rs :364, :404}`) for `config.go`, `help.go`, `storage.go`,
  `extension_list.go`, `extension_missing_offer.go` and two in
  `extension_install_entry.go`. Each package asks one variable,
  `processHome = invoke.HomeDir`. What moves is HOME unset or empty only:
  Go failed there (HOME_UNKNOWN from the root, or the caller's own
  failure) or showed full paths; it now uses the account's entry, as
  native. A HOME that is set and not empty changes nothing. Not moved,
  because native reads the HOME variable itself there: the binding list
  (`binding_command/presentation.rs` :761), Herdr's default path
  (`setup/herdr_keys.rs` :32), workspace restore, the API's terminal
  directory; and `test/clitest`, which wants the host account's home.
  Rows, per package: `TestNoFileAsksTheHomeVariableAlone` (a scan of the
  package's files; red on all 29), `TestProcessHomeIsTheOneOwner` (the
  variable is `invoke.HomeDir` by function identity), and with a stand-in
  for the account's entry, HOME unset and HOME empty:
  `TestTheDefaultRootStartsFromTheProcessHomeWithoutHOME` and
  `TestDisplayedPathsReadFromTheProcessHomeWithoutHOME` (cli),
  `TestSetupStatusStartsFromTheProcessHomeWithoutHOME` (install),
  `TestInventoryRootsStartFromTheProcessHomeWithoutHOME` (skills). The
  guard forbids reading the real account entry in a test, so the owner
  itself is held by `TestHomeDirTreatsAnEmptyHomeAsUnset` in invoke and the
  sites by identity and the scan; routes without a row of their own (the
  shell startup file, the default prefix, the consumption sample, the hook
  flush, the cutover) are held by the scan alone. Not changed: the text
  when neither HOME nor the account gives a home (Go passes its own
  error where native says "Cannot determine the home directory").
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): Go requires 0600
  on existing Codex records. Native can publish and read 0400 after a
  later invocation changes to umask 0200 under a previously private
  directory and lock (`private_file.rs:25–54` and
  `drivers/codex/record.rs:275–307`).
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): Go refuses linked
  main SQLite entries before open, while native's post-open chmod follows
  links. Native normal storage creates regular files. Go continues to
  accept regular files with older modes and applies 0600 before open.
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): Go checks the
  owner and exact 0600 on existing hook queue and Codex locks; native's
  shared lock opener checks no-follow and regular type. Native requests
  0600 on creation. A umask cannot add permissions, and removing owner
  read or write prevents ordinary users from reopening the lock.
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): Go requires an
  exact 0700 Codex child and generation and exact 0600 capability on read.
  Native accepts owner-private modes and requests 0700/0600 at creation.
  A stricter umask can remove owner bits from the fresh entries. Removing
  those bits prevents the required write, traverse, sync or capability-read
  step on a normal non-root launch with that same umask.
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): the native Codex
  resolver tests cwd for a bare name with explicitly empty PATH. Go's
  standard lookup uses no search entries for unset or empty PATH.
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): native ignores an
  invalid UTF-8 CODEX_SQLITE_HOME. Go can use its raw bytes as a path.

- [x] Phase 2 schemas 102 (#7128) and 103 (#7302), storage owned by go-1.
  - Go embeds the exact native DDL and migration names. The 101-to-103 fixture
    preserves legacy capture defaults and checks the new constraints, cursor
    changes, terminal indexes, and request cascades. The trial opener remains
    exact-schema and provision-free.
  - Schema 102 starts the capture with the exact typed prompt and uses the
    legacy message fallback for old rows. Settlement records the first
    full final under a savepoint, keeps a bounded captured copy, and
    projects the native reply-not-recorded state on refusal. The Agy Stop
    worker captures without handing off pending work. Named check and API
    verified idle Digest start a capture after the fresh launch proof for
    the exact paste, limited to one replyable request and five notes.
    `TestManagedAgyIdleDigestCaptureMatchesNative` pairs the typed text,
    captured final, and next held request. Talk, API dispatch wake and
    send-now share cli releasedRequestText (native delivery.rs
    deliver_released :221-243, talk_command.rs :405-412, dispatch/wake.rs
    :54-82): a recipient whose verified activity driver captures replies
    (RequestService.ReplyCapturingDriver, core CapturesReplies: agy) gets the
    captured frame, its capture starts on that exact text before input, and a
    false start types nothing; dispatch leaves an unknown answer claimed.
    Talk reads the capturing driver before storing the request
    (preparation.rs reply_capture): a storage error is native's
    REQUEST_STATE_ERROR through storage_access, and an agy without its
    turn-end hook refuses with REPLY_CAPTURE_UNAVAILABLE, nothing stored.
    A capture storage error after a claim keeps the claim on every route.
    `TestManagedAgyCapturedRequestRoutesMatchNative` pairs the three routes,
    an answered request's refused final and the unhooked talk.
    Terminal-send leftovers are tracked under CLI-56.
  - Schema 103 stores terminal sends with their request, applies the native
    rate and pending limits, and records the first final on Deny, expiry or
    typing result. Ordinary replies cannot settle terminal sends. go-2 owns
    terminal-send CLI/API and terminal I/O, including request-detail projection.

- [x] Trial-switch storage. Only the `nativecompat,trial` build selects
  strict native-root storage. Open uses the existing regular database in
  read/write mode with exact current native migration history and WAL.
  It skips provisioning and migration. Core still uses a 5000 ms busy timeout,
  deferred reads, and IMMEDIATE writes, as in native `Storage::open` and
  `TransactionBehavior::Immediate`. Provider and queue opens preserve their
  existing writer budgets.
  - The first write per database and UTC day uses SQLite's online backup on
    the pinned connection. `tmt.db.pre-go-YYYY-MM-DD.sqlite` and
    `hook-writes.db.pre-go-YYYY-MM-DD.sqlite` are private standalone snapshots
    beside their sources. Invalid backups refuse the writer. Trial handles
    suppress automatic close checkpointing, and explicit checkpoints require
    backup admission. The rest of the trial switch stays in the lead item.
  - `TestTrialOpenRequiresExactNativeSchemaWithoutProvisioning`,
    `TestTrialOnlineBackupIncludesWALAndPrecedesImmediateWriter`,
    `TestTrialFailedBackupRefusesEveryCoreWriter`,
    `TestTrialHookQueueGetsItsOwnPrewriteBackup`, and
    `TestTrialDailyBackupAcrossIndependentProcesses` pin the storage contract.
    Trial gate rehearsal, automated as `TestTrialRehearsalOnNativeRootMatchesNative`
    (native-pairs, private roots only):
    1. Build Go with `-tags nativecompat,trial`.
    2. In a private `TMT_HOME`, native creates identity Alpha.
    3. The trial binary lists exactly Alpha, then creates Beta.
    4. Native lists Alpha and Beta (native reads the trial's write).
    5. Exactly one `tmt.db.pre-go-YYYY-MM-DD.sqlite` exists, mode 0600; stock
       SQLite read-only opens it at the native schema (`_migrations` max =
       `SchemaVersion`) with only Alpha.
    6. Restore: SQLite's backup API copies that image into an independent
       private root's `tmt.db`, which is set to WAL; the trial binary lists
       exactly Alpha there.
    CI runs the trial build's own tests in the native-pairs `trial build
    tests` step (`-tags nativecompat,trial`). `TestTrialSchemaPinsMatchNativeSources`
    fails with 'trial needs a migration port' when native's migration list or
    hook-queue version moves past Go's (Ben's alpha.765 and main: 103 and 3).
    Trial-tag hook-flusher tests use fixture copies of both already-migrated
    databases, so the tests exercise trial admission without provisioning.
- [x] GO1-01: Match native NFKC on long combining runs and preserve literal joiners.
- [x] GO1-02: Match native final-sigma context across unbounded case-ignorable runs. Both name-folding fixes use Rust-derived fixtures and leave stored names and keys untouched.
- [x] Closed with its children (Ben 12-09, final gap review, #6938): GO1-03: Registered external host target grammars.
  `name X -s` promotion order (checked 2026-12-07 against native): native
  binding_command.rs:583-593 tries name_auto_identity (its own snapshot and
  target_pane, no creation) and then bind_with_origin, whose preflight
  (current_snapshot, target_pane, refuse_automatic_legacy,
  operations.rs:207-214) and reconcile_before_bind run before
  create_or_resolve promotes (:226-233). So a vanished pane or a changed
  target refuses with X still temporary on both. Go's early refusals in bind
  (binding_mutation.go: pane missing, probe mismatch, legacy marker) are
  that preflight, and the promotion (reconcileTemporaryNameBinding via
  reconcileNamedBeforeBind) follows, as in native. A refusal from
  observe_for_binding or reserve_binding (such as PANE_ALREADY_BOUND) comes
  after the promotion and keeps X saved on both. No gap to port.
  - CLI-42 registers the approved host grammars after shipped driver preflight. Name and target selection use that registration or an explicit approved snapshot for the guarded entry points.
  - Core has an invocation-local set of already-admitted target grammars.
    Native `tmt-core/tests/external_hosts.rs` maps to
    `TestExternalHostTargetsPreserveOrderConflictsAndLimit` and
    `TestExternalHostTargetsReserveOnlyNewNames` for declaration order,
    conflicts, the 16-host cap, case-sensitive targets and legacy name precedence.
    Binding listing (`ls`, `ls NAME`) observes every recorded server like native list_presence: an external host through host.ProbeExternalServer (native ExternalDriver::probe: unavailable driver Unknown, gone or replaced server Dead, failed snapshot Unknown, else the scoped snapshot Live with each pane's display row), then the shared reconcile; an active external member shows the same pane document as `ls <target>` (TestExternalHostPaneReadsMatchNative ls rows).
  - `TestCLIAdmittedGrammarMatchesNative` pins the registered grammar
    through the executable entry. A new target-shaped name and an existing
    identity with that syntax both get `INVALID_NAME` from `marked` (native
    `binding/operations.rs::bind_with_origin` and `identity.rs::create_or_resolve`).
    Explicit `identity show` still resolves the existing name without changing
    the identity or publishing a pane marker. Guarded add refuses a reserved
    name before probing either a tmux or external candidate, and talk still
    queues to the exact existing identity. `TestRunCommandSelectionMatchesNative`
    pins reserved-name refusal after host preflight and before launch.
  Wired so far: channel, talk, check and `binding list <target>` (approved targets for pane detection; a host-syntax target lists native Report::Pane through the shared resolver, with native pane_document key order). channel's name lookup also reads with the approved set. focus already selects with the verified approved set (`ExternalFocusSelection.Targets`); `focus_external.go` and guarded add test only for tmux or pty shapes on purpose. Plain `add <host-syntax target> <name>` resolves the target (native preflight resolve_target) and binds through `bindExternal`, the one external bind owner shared with guarded add (guarded rechecks its digest, plain add the observed fence); `TestAddExternalHostTargetMatchesNative` pairs bind, ls, PANE_ALREADY_BOUND, PANE_NOT_FOUND and a repeat add on a conditional-publish fixture driver. The agent is named afterwards like guarded add (native reports agentName). Native Bind renames an automatic identity (core name_auto_identity) only without a pane selector (binding_command.rs:584-590), Go's `name` on the caller's pane, through reuseAutomatic; an add naming a pane held by an automatic identity refuses PANE_ALREADY_BOUND on tmux and external hosts alike (TestAddExternalHostTargetMatchesNative 'add auto'; tmux 'bare-add' in TestRunCommandSelectionMatchesNative, CI-only). Native bind_with_origin commits the named identity's creation before observe_for_binding and abandon_creation (operations.rs:1025-1060) retires a temporary one on a deterministic refusal (PaneAlreadyBound, NameAlreadyActive, PaneNotFound, TargetChanged). Go's bind checks first, so settleCreation (binding_mutation.go) gives a failure past the pane preflight the same durable outcome: for a name with no identity, the creation is kept on an uncertain failure and created and retired in one transaction on a deterministic refusal; name_auto_identity and the automatic-legacy preflight create nothing. The pairs compare the full identity table with equality ('renamed' retired in bare-add; 'other' and 'renamed' in the external add pair), and e2e binding-reconciliation:409 and :143 are allowlisted. Ordinary external add reuses `reconcileTemporaryNameBinding` before destination ownership. `TestAddExternalHostTargetMatchesNative` pins promotion of the same temporary identity on an occupied `--save` refusal (native operations.rs:208–250 and identity.rs:150–161), with its binding still absent and the occupied binding and marker unchanged. Without `--save` or when the target cannot resolve, the identity stays temporary. After a Bound or Renamed report (add, name, mv) on an external host, Go runs native's Bound/Renamed cosmetics (host.rs update_binding_cosmetics -> driver.rs refresh_marker_name) through the one updatePaneBadge owner: host.RefreshExternalMarkerName republishes this binding's marker when it names the old name, and only a cleanup failure is an error. `mv` of an external member reports native's pane refresh ({id, updated}, omitted when no marker of this binding is found) and then names the agent like an external bind (name_bound_agent, agentName and warnings). The fixture driver follows wire.rs's compare-and-swap rule, and TestAddExternalHostTargetMatchesNative 'mv' shows the marker renamed in both arms. A plain external add reconciles the named identity first like native reconcile_before_bind through the one reconcileNamedBeforeBind owner shared with tmux (a MarkerMismatch detaches and the same identity binds again, a lost temporary is retired and a new one binds, Unknown evidence refuses; TestAddExternalHostTargetMatchesNative 'add unmarked', 'add lost', 'add unknown'). A plain external add claims an orphan marker (its binding gone) like native observe_for_binding through the orphanRecovery owner shared with tmux and host PublishBindingReplacingOrphan (publish_if expecting that binding); a marker whose binding still exists refuses (TestAddExternalHostTargetMatchesNative 'add owned marker', 'add orphan'). Native has no external legacy marker (host.rs legacy_marker is tmux-only). External hosts have marker names only, as native host.rs:1376–1410 specifies. The shared refresh uses one second across driver admission, snapshot and publication, reports absent on unknown evidence, and retains the stricter Go requirement to observe the pane process start before republishing.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides), stricter than native: native host.rs update_binding_cosmetics -> driver.rs refresh_marker_name republishes an external marker naming the old name from the scoped snapshot alone; Go's host.RefreshExternalMarkerName also requires the pane process start to be observed and skips the republish when it is not. Ordinary add refreshes before name-agent, and an admitted external foreground launch refreshes before spawn without naming the agent. TestAddExternalHostTargetMatchesNative and TestRunInHerdrPaneMatchesNative pin the wire order, exact marker and durable outcome. Delivery-triggered replacement recovery remains separate.
- [x] GO1-04: Remote routes, peer finals and withdrawal. Native
  `storage/requests/service_tests/remote_route.rs` maps to
  `TestRetainedRemoteRequestAndFinalUseTheRecordedOriginatorAndRoute`,
  `TestOrphanRemoteFinalIsAbsentAndDoesNotShadowAPrefix`,
  `TestRemoteRequestTakesOneFinalWithItsReceipt` and
  `TestExpiredRemoteFinalWhoseAttemptIsGoneReadsAsAbsent`. Native core
  `service/responses.rs::accept_response` and `service/withdrawal.rs::withdraw_request`
  have no Remote case, so peer finals and withdrawal take the generic paths
  (`TestRemoteRequestWithdrawsLikeAnyRequest`). Remote forwards a peer final with
  `tmt reply <id> --receipt <receipt> --stdin` (`contracts/remote-message-v1.md`);
  `TestReplyAcceptsARemotePeerFinalInBothFlavors` pairs it with native. Outgoing X
  keeps local recipient and receipt absent. CLI-15 writes Remote requests.
- [x] GO1-05: Native Digest, flow, capture and decision retention with incremental page reclaim.
  - Native `request/service.rs::cleanup_records` and `storage/requests.rs::delete_retained`
    map to the existing request writer: flow buckets expire at 30 days plus
    one bucket, and only settled Digest checklists without members expire at
    the settlement cutoff. `TestRequestRetentionBatchesFlowAndSettledDigest`
    pins exact boundaries, ordering, the shared 100-row flow cap and rollback.
    The writer drains up to 64 incremental-vacuum rows as best effort.
    `TestRoutineReclaimIsBoundedAndRequiresIncrementalMode` checks the page
    count and retained data against native `compaction.rs` invariants.
  - Request preparation runs advisory hook retention after commit, using
    native `hook_queue/capture.rs::prune_hook_receipts` and
    `hook_queue.rs::begin_retention`: zero-wait Core then queue, with Core
    committed first. `TestHookRetentionSkipsBusyCoreAndQueueAndProtectsReplay`
    pins both busy exits, rollback, the 30-day boundary, cursor wrap, and
    receipt and reservation protection until the queue acknowledgment.
  - Native `capture_batches.rs::prune` advances each identity’s capture floor,
    removes expired links at seven days, then removes empty expired batches.
    The batch-open, captured final and first named reply writers share it.
    `TestCaptureReplyPrunesExactIdentityAndKeepsReferencedBatch` pins the
    boundary, foreign rows, reply order and rollback. The decision writer
    prunes at most 500 by expiry and ID before inserting, covered by
    `TestOrchJournalAppendPrunesOneNativeBatchAtomically`.
  - Ben approved physical retention and reclaim on Nov 30, 2026 (lead relay
    about 21:2x JST). All verification uses private guarded fixtures.
    Admitted X list, show and acknowledgments run native request housekeeping
    within their writer. `TestExchangeHousekeepingRequiresAdmittedIdentity`
    matches the `exchange.test.ts` calibration on native and Go, including
    the implicit caller refusal and a missing show rolling back the scrub.
    Incoming list polling and request history stay observational.
    `TestExchangeReadHidesExpiredContentAndMetadataWithoutCleanup` pins those
    read-only prompt, final and metadata deadlines and unchanged stored bytes.
- [x] GO1-06: Atomic SQLite symlink refusal for the hook queue.
  - A named clone of the pinned Unix VFS refuses symlinks reported during
    full-path resolution and delegates the atomic leaf open and WAL locking.
    `TestNoFollowVFSRefusesLeafSwapAndSharesNativeWAL` pins both refusal points.
- [x] GO1-07: SQLite no-checkpoint-on-close connection option.
  - A URI-gated static extension sets `SQLITE_DBCONFIG_NO_CKPT_ON_CLOSE`
    on the exact opted-in SQLite handle. Core retains its zero-wait explicit
    checkpoint. `TestNoCheckpointOnClosePreservesWAL` pins last-close bytes and
    `TestExplicitCheckpointDoesNotWaitForStockReader` pins reader contention.

  GO1-06 and GO1-07 open sites are checked by `TestSQLiteOpenOptionsMatchPortingTable`.

  | Go open site | Go options | Corresponding native Rust open and flags |
  | --- | --- | --- |
  | `store.go:openSQLite` | `NoCheckpointOnClose` | `storage/mod.rs::Storage::open`: rusqlite default `READ_WRITE, CREATE, URI, NO_MUTEX`, then `NO_CKPT_ON_CLOSE`. |
  | `history.go:openHistorySQLite` | `NoFollow` | `extensions/tmt-digest/rust/tmt-digest/src/history/store.rs::Store::open`: private extension history with NOFOLLOW, read-only for reports and read-write for ticks. |
  | `hook_queue_bootstrap.go:openHookSQLite` | `NoFollow` | `storage/hook_queue.rs::HookQueue::connect`: `READ_WRITE, NO_MUTEX, NOFOLLOW`. |
  | `hook_queue.go:HookQueueHasPending` | `NoFollow` | `storage/hook_queue.rs::HookQueue::has_pending`: `READ_ONLY, NO_MUTEX, NOFOLLOW`, at zero busy timeout. |
  | `hook_capture_prepare.go:OpenExistingCapture` | `NoCheckpointOnClose` | `storage/mod.rs::Storage::open_hook_with_wait`: `READ_WRITE`, then `NO_CKPT_ON_CLOSE`. Go uses it for bounded provider callbacks and queued diagnostic writes. |
  | `codex_thread_index.go:ReadCodexThreadRollout` | `NoFollow` | `drivers/codex/caller_session.rs::indexed_path`: `READ_ONLY, NOFOLLOW, URI` with `mode=ro&readonly_shm=1`, at zero busy timeout, after refusing a linked database or WAL without shared memory. |
  | `hook_capture_prepare.go:openHookFlusher` | `NoFollow` | `storage/hook_queue/capture.rs::Storage::open_hook_flusher`: `READ_WRITE, NOFOLLOW`, with SQLite's default close policy. |
  | `hook_capture_prepare.go:readCaptureSnapshot` | `none` | `storage/hook_queue/capture.rs::CaptureEvent::prepare` and `CaptureEvent::follow_up_context`: `READ_ONLY`, with stock VFS and close policy. |
  | `compaction.go:compactionDSN` | `NoCheckpointOnClose` | `storage/compaction.rs::compact_with`: `READ_WRITE` with no create, zero busy timeout, then `NO_CKPT_ON_CLOSE`. |
  | `compaction.go:trialCompactionDSN` | `NoFollow, NoCheckpointOnClose` | Trial compaction additionally refuses a linked leaf and gates the first write on exact schema and an online backup. |
  | `trial_open.go:trialCoreDSN` | `NoFollow, NoCheckpointOnClose` | Trial accepts an existing regular native Core database only and delays any checkpoint until backup admission. |
  | `trial_open.go:configureTrialQueueDSN` | `NoFollow, NoCheckpointOnClose` | Trial queue and hook flusher retain NOFOLLOW and suppress automatic close checkpointing before backup admission. |
  | `trial_backup.go:onlineBackup` | `NoFollow` | Trial online backup and import-native write only an exclusively created private sibling. |
  | `trial_backup.go:validateTrialBackup` | `NoFollow` | Trial validates the standalone backup using read-only immutable SQLite. |
  | `import_native.go:stageImport` | `NoFollow` | Go-only import-native opens only its own staged copy of a native file, read-write so SQLite recovers the copied WAL there; it never opens a native file with SQLite. |
  | `import_native.go:validateImport` | `NoFollow` | Go-only import-native validates each private copy using read-only immutable SQLite. |
  | `import_native.go:fenceImportTargets` | `NoFollow` | Go-only import-native fences a replaced Go file as `storage/database_rename.rs` does, at zero busy timeout. |

  `TestProviderHookOpenAndPreparationFollowDatabaseLink` pins native link
  behavior for both provider paths. GO1-42 covers production `__flush` dispatch.
  The opt-in `TestMixedNativeSQLiteProcess` runs the pinned Go and bundled
  Rust SQLite libraries on one private database. See the mixed SQLite check
  instructions in `go/README.md`.
- [x] GO1-08: Digest holds and provider activity in the request delivery view.
- [x] GO1-09: Read footprint page counts and discovery ownership from an unindexed WAL.
  - Native `storage/compaction.rs::page_observation_is_read_only` maps to
    `TestInspectFootprintObservesCommittedWALPages` for a successful observation
    during a writer with unchanged source bytes. This test and
    `TestReadDiscoveryPreservesOwnershipAndFiltersHostSocket` add committed
    WAL-only visibility with no SHM creation. `TestInspectionRefusesUnindexedWALDrift`
    pins refusal on file drift.
- [x] GO1-10: Enumerate the full native Colab backup set in footprint.
  - Native `storage/footprint.rs::every_present_store_is_measured_without_changing_it`
    maps its exact backup names, sizes, order and untouched-data assertions
    to `TestInspectFootprintMeasuresStoresWithoutCreatingSidecars`. The native
    full-set walk also matches `TestInspectFootprintReadsAllNativeColabBackups`
    with more entries than the notes inspection budget.
- [x] GO1-11: Reply callbacks, provider capture and flow accounting.
  - Native `response_command.rs::response_failure` distinguishes typed
    service rejections from post-open repository errors. Reply and explicit
    result map a denied write to the existing storage failure with their
    exact retry wording. `TestReplyAndResultPostOpenStorageFailureMatchesNative`
    pins both callbacks and their unchanged generic and typed refusals.
  - `ports.RuntimeUsageStore` reads the exact admitted runtime and commits a
    normalized sample with its state, source, fine buckets and five-minute
    rollup atomically. Native `storage/consumption_history.rs::record_sample`
    and `commit_runtime_observation` map to
    `TestRuntimeUsageSamplesMatchNativeBucketBytes` and
    `TestRuntimeUsageRejectsDriftAndRollsBackAllSampleRows`. A private root
    populated by the main-derived Rust library supplies the exact row bytes.
    The sequence pins repeat, no-counter gap, coverage and epoch change.
  - For Claude startup, native `provider_hook_command.rs::commit_observation_on_storage`
    with `remember_source` and no sample maps to
    `TestRememberRuntimeUsageSourceDoesNotSample` and
    `TestRememberRuntimeUsageSourceRefusesDriftWithoutWriting`. The writer
    accepts the lexical locator with no provider file and preserves prior
    samples and state, including across a change of source coordinates.
    Native `observe_bound_lifecycle_event_with` seeds the source after the
    committed lifecycle observation and an exact reread. Go wires the same
    path for an already-running Claude startup under the hook work deadline
    with the 100 ms commit reserve. `TestClaudeStartupRemembersConsentedExactSource`
    pins consent, staged and drifted startup refusal, and lexical admission
    before the transcript exists. The existing SessionStart context fixture
    pins unchanged output.
  - All four bounded provider collectors are available to the hidden live worker. Native `consumption_sample_command.rs::sample` maps to strict 4 KiB input, the 1.8 s worker budget, exact binding and owner selection, verified endpoint and runtime proof, collection with storage closed and a fenced commit. `TestUsageSampleWorkerAdmitsExactPrivateCodexSource` compares native and Go on a fake Codex source and private tmux, including malformed input, missing consent, stale owner, and retained counters without transcript text. The admitted
    foreground wait starts one supervised worker every five seconds only
    after a successful launch-store close and exact runtime/owner admission.
    The first tick and original exit are pinned by
    `TestFreshPlainClaudeAdmitsOwnedInterpreterChild` with a fake provider.
    The worker owns its two-second process and 4 KiB output bounds. The
    cadence adds no provider source reads; the existing worker applies the
    admitted source and consent gates.
  - Native `storage/consumption_family.rs` maps Codex family reads and
    writes to the existing runtime usage transaction. Live targets read the
    family and other source sessions in one snapshot. Corrupt families
    return no partial rows. Native replacement, header upsert, member
    deletes and member upserts run in order after the sample writer.
    `TestRuntimeUsageFamilyCommitsNativeRowsAndRollsBackWithSample` pins
    the Rust counter bytes, ordered members, stale fences, replay cursors,
    source cascade and atomic rollback.
  - Codex family discovery maps native \`runtime/consumption/family.rs\` anchor,
    date listing and first-line classification to \`TestCodexFamilyDiscoveryOpenAllowlist\`
    and \`TestCodexFamilyDiscoveryNativeLimits\`. A private fake sessions tree
    pins exact list, metadata and header access, symlink refusal, date and
    entry bounds, classification order and partial progress. Only session
    and parent IDs leave the header decoder. Native \`family.rs::follow\`,
    \`discover\` and \`create\` map to \`TestCodexFamilyReadsOnlyAdmittedDescendants\`
    and \`TestCodexFamilyGrowthAndReadBudget\`. The worker gives family half its
    remaining time and shares 64 operations across member follow and new
    baselines. The paired \`TestUsageSampleWorkerAdmitsExactPrivateCodexSource\`
    verifies the next primary sample includes the admitted child and stores
    its compact member row. Queued Stop keeps the last carry without rescanning.
  - Claude and Codex prompt and final callbacks map to
    `TestIndependentClaudePromptContextMatchesNative`,
    `TestIndependentCodexPromptContextMatchesNative`,
    `TestDigestWakePromptExpandsVerifiedChecklistMatchesNative`,
    `TestIndependentClaudeStopMatchesNative`, and
    `TestIndependentCodexStopMatchesNative`. The Stop pairs cover a present
    or missing queue. The schema 102 row covers Agy captured replies.
    GO1-48/49 cover Pi prompt and final capture. CLI-49f tracks off-tmux
    Agy Digest proof.
  - [x] Wake-turn usage-row prune, authorized by Ben (2026-12-05) for the
    merged build only. Go follows native `storage/consumption_history/wake_turns.rs::close_started_before`:
    after closing an eligible wake turn, use the same transaction to delete
    the oldest 256 rows globally whose `ended_ms` is strictly below the
    closed turn's end minus 30 days, saturating at zero. Do not prune on a
    missing eligible turn, prompt opening or read. Keep the existing index
    and schema. Private fixture checks cover cutoff equality, open and newer
    rows, the cross-identity cap across successive eligible closes, and
    rollback of the close and enclosing write on a prune error in
    `TestCloseWakeTurnPrunesOldestClosedRows` and
    `TestCloseWakeTurnPruneErrorRollsBackTransaction`.
  - Queued `HookCaptureFollowUp` usage is covered by GO1-43.
  - Fine and rollup pruning follows native `consumption_history.rs::prune`
    in the existing sample transaction, on initial sampling or entry into
    a new five-minute slot. Each tier deletes all of the sampled identity's
    expired rows, then at most 256 oldest expired rows overall. Fine retains
    two hours and rollup retains 32 days, with each cutoff aligned to its
    own width. `TestRuntimeUsagePrunesAtRollupEntryAndRollsBackWithTheSample`
    pins both cutoffs, the cross-identity cap and full rollback.
  - Native `storage/capture_batches/tests.rs::rejected_turn_ends_distinguish_missing_starts_from_duplicates_interrupts_and_clock_rollback`
    and the continuation assertions in `binding/session/activity.rs` map to
    `TestPrepareHookCaptureFencesExactLaunchAndCommitsFinal` for duplicate,
    missing, interrupted and strictly later continuation outcomes.
    The same Go fixture pins prepare under a Core writer and exact receipt replay.
    `TestOpenExistingCaptureRequiresCurrentRegularDatabase` pins a silent missing
    database and unchanged incompatible files. `BenchmarkPrepareAndCommitHookCapture`
    uses a populated private fixture with 513 identities and 1,024 historical
    batches for comparison against native prepare and ingest. Claude and Codex
    Stop are wired. Pi activity and capture are tracked in GO1-48 and GO1-49.
  - Native `storage/requests/service_tests/flow.rs` exact UTF-8 sizes,
    first-final cardinality, explicit retrieval, newly covered ack revisions
    and rollback map to `TestRequestFlowCountsExactUTF8FirstReplyAndExplicitResults`,
    `TestRequestFlowAcknowledgesOnlyNewRetainedRevisions` and
    `TestRequestFlowFailureRollsBackPreparationAndFinal`. Flow now records
    body-free aggregates from prepare, final, result and acknowledgement.
    GO1-05 covers physical flow retention.
  - Native `request/flow.rs` rebucketing and stored order plus
    `exchange_flow_keeps_recorded_uuids_unknown_participants_and_an_observation_cursor`
    map to `TestRebucketExchangeFlowUsesNativeAnchorsAndOrder`,
    `TestRebucketExchangeFlowRefusesUnsafeTotalsAndInvalidWidths`, and
    `TestReadExchangeFlowKeepsNativeOrderingWindowAndUnknownIDs`. The read
    returns aggregate evidence only. CLI-21 owns projection and durations.
- [x] GO1-12: Partial usage totals for unmeasured wake turns.
  - Native `consumption_history/passthrough_tests.rs::wake_ended_boundary_fences_newer_turns_and_closes_unreadable_or_unconsented_stops_unmeasured`
    maps the older-boundary refusal and unmeasured Stop to
    `TestUnmeasuredWakeTurnKeepsPartialUsageAndFencesNewerTurns`. It verifies
    the existing buckets minus the start snapshot and the null fallback
    when the remaining coverage is inconsistent.
    `TestCurrentCaptureAdvancesOnlyMatchingTurnActivity` pins the same partial
    result through the committed Stop capture.
  - Native `consumption_history/wake_turns.rs` cache-write subtraction tests
    map to `TestWakeModelsSubtractNativeOptionalCacheWriteEvidence`. Wake
    retention remains tracked with usage sampling in GO1-11.
- [x] GO1-13: End Digest continuations on verified prompt, binding detach or run replacement.
  - Native `storage/consumption_history/passthrough_tests.rs::a_stop_blocked_continuation_stays_open_until_its_own_stop_or_a_prompt`
    maps to Go `TestCurrentCaptureAdvancesOnlyMatchingTurnActivity`: blocked Stop
    leaves delivered open, own Stop closes it, verified prompt closes an uncertain
    continuation, and definitely-unsent never opens. The verified prompt callback
    composition is tracked in GO2-04 and CLI-29.
  - Native `storage/bindings/session.rs::a_stop_continuation_ends_with_the_provider_run_that_started_it`
    maps to Go `TestDigestIdleBindingRequiresExactIdleAndNoOpenContinuation` for
    verified runtime exit and `TestDigestContinuationEndsWithBindingReplacementOrDetach`
    for active binding replacement and detach. The same native case maps provider
    SessionEnd and late disclosure to `TestCodexHookAdmittedLifecycleKeepsExactKeyAndOwner`,
    a changed known session to `TestCodexHookEmbeddedTransitionsFenceThreadChanges`,
    and process replacement to `TestDigestContinuationEndsOnlyWhenReplacementRuntimeIsAdmitted`.
  - Native `binding/session/activity.rs::synchronous_events_do_not_inherit_other_sessions_or_processes`
    maps to `TestClaudePromptAdmitsOrdinaryStopAndKeepsNewerActivity`: a second
    uncorrelated Claude prompt starts a fresh Working turn even when Stop was
    missed, an older prompt changes nothing, and ordinary Stop needs the
    recorded start.
  - Native `binding/session.rs::the_same_process_continues_a_binding_awaiting_its_next_session`
    pins same-incarnation adoption and refusal for an occupied session or
    replaced process. Go `TestLateClaudeStartupAdoptsOnlyExactAdmittedSession`
    checks those invariants for a sessionless admitted launch, plus the
    persisted lease, preference and saved-session fences.
- [x] GO1-14: Exact resume for Claude and Codex, including the read-only preset projection.
  - `TestResumeFenceSurvivesActivationAndAdmissionRequiresIt` and
    `TestResumeUsesExactSnapshotThroughPrivateBinding` cover the storage and
    CLI fences for the selected remembered session. The exact foreground and
    saved preset paths are exercised in `TestResumeForegroundUsesSavedCodexSession`.
  - CLI-10 storage projects typed recorded session, model, usage, consumption
    and activity evidence. The native `runtime.rs` remembered-state projections
    map to `TestReadRuntimeDisplayReturnsOnlyRecordedTypedEvidence`. Liveness
    matching stays with the CLI.
  - Native `runtime.rs::consumption_document` and
    `the_sampled_account_is_read_back_for_its_own_session_and_gaining_it_keeps_history_continuous`
    map the account projection to `TestRuntimeDisplayAttachesOnlyTheExactSampledAccount`.
    The account joins only on the sampled driver, session, provider and
    limit observation time inside the display read snapshot.
  - `TestReadSessionLearningUsesOnlyTheNewestUnexpiredLaunch` maps
    `storage/launch_observations.rs::latest`, including native tie breaks
    and suppression of older diagnostics by a newer diagnostic-free row.
- [x] GO1-15: Resume move, new and driver switching. (Closed at the 12-08 count, go-3 and go-2: every line of its "still reach Go's unported marker" list is ticked, and by Go's grammar and dispatch no command path reaches the marker; the 12-01 slice sentence "CLI selection, verified stop and handoff remain open" is answered by the later ticked steps. The count's table called it a real port in error.)
  - Landed (go-2, 12-01): the pure handoff pieces, in `cli/switch_driver.go`
    and `cli/notes.go`. `switchRerun`/`switchRetry`/`switchChannelRetry`/
    `switchChannelRefusal` are native switch_driver.rs rerun, retry,
    channel_retry and channel_refusal byte for byte, and
    `switchStaleSuggestion` is the resume.rs:297 remedy for a stale switch
    target; `TestSwitchRefusalsPreserveSelectedDriverOptionsLikeNative` and
    `TestStaleSelectedDriverSuggestsRetryLikeNative` port the two native tests
    (the "old agent was stopped" launch_failure wording waits for the launch
    effect wiring). `initialHandoffMessage` is lifecycle initial_message
    (Claude, Codex, Pi and Agy append `-- <text>`, other drivers refuse).
    `handoffPrefix` is notes::handoff_prefix (16 KiB, Rust lossy UTF-8, NUL
    replaced, truncation note, no-follow open through `api.OpenNotebook`,
    nothing created), ported from
    handoff_reads_only_a_bounded_regular_notebook_without_creating_state.
  - `handoffContext` is native switch_driver::context
    (`TestHandoffContextMatchesNative`): the notebook prefix, or `[No
    readable identity notebook.]` for an unsaved identity or an unreadable
    notebook, with `</identity-notes>` escaped, then 20 open requests' metadata
    and the "more" line, refusing with REQUEST_STATE_ERROR when requests cannot
    be read. Native open_requests is Go's existing `RequestService.Inbox`
    (storage request_inbox.go: limit + 1, oldest first, `More`, never
    acknowledging), so no new port was needed.
  - Same-pane `resume --driver D` (cli/resume_switch.go, native run.rs):
    HarnessId syntax, storage ReadResumeDriver (selection), the stale switch
    remedy, the no-preset warning (run.rs:318), the channel refusal
    (run.rs:413), check_process on the recorded runtime whichever session it
    holds (move_session.rs:131-140; `preflightResume` is native
    check_process exactly, called unconditionally here), the handoff context
    as D's initial message, the bind, then ActivateResumeDriver
    (run.rs:589); every refusal goes through native launch_failure (the
    NotLaunched or OldEnded sentence, its own remedy or "Inspect the old and
    caller panes before retrying"). `TestResumeDriverSwitchMatchesNative`
    pairs Claude, then Codex, then `resume --driver claude` (the Claude
    session with the handoff, preferred claude, codex retained, the same
    stderr) and the same switch over a live recorded runtime (RUNTIME_CONFLICT
    5 with the --move remedy, nothing changed).
  - The generated `resume --new` and unrecorded `resume --driver` relaunches
    keep the registered or replayed executable and accept the child
    environment from `providers.toml`. Native `run.rs:325-354` gates command
    and argument overrides on `resume.is_none()`. The provider-file rows in
    both resume pairs pin the child environment, handoff and unused override.
  - Handoff (go-2, parked 12-01 09:00 JST), open GO1-15 steps in order:
    (1) Landed (go-2, 12-01 night): `resume --driver D` when D has no
    remembered record relaunches bare D with the handoff (native
    select_command resume.rs:261-271, registry.relaunch; no preset warning;
    `prepareSwitchRelaunch`), paired by the fresh case of
    `TestResumeDriverSwitchMatchesNative`. A requested channel there is
    refused with channel_refusal after prepareRun's channel preflight. (2)
    Landed (go-2, 12-01 night): native run.rs:400-413 order on a switch. The
    resume plan's channel preflight runs before check_process; a flagless
    remembered Required failure suggests switch_driver::channel_retry
    (`resumeChannelFailure` on `--driver`), an explicit `--channel` failure
    stays unchanged, and channel_refusal follows only a successful preflight.
    Paired by the channel case of `TestResumeDriverSwitchMatchesNative`.
    (3) Landed (go-2, 12-02) with (3a): every resume without a replay preset
    prints native's run.rs:312-319 warning before its channel step
    (`warnUnassociatedResume` in prepareExactResume and preparePiResume).
    (3a) Go now records launch presets like native: LaunchPreset::capture
    after the spawn (the launcher as typed, `runPlan.launcher`; the
    registry-order flag parsers; only CLAUDE_AUTOCOMPACT_PCT_OVERRIDE and
    CLAUDE_MINI_PCT by value), remember or clear (run.rs:756-813, with
    switch_driver::rebound_preset via `runPlan.rebound`), retain at a handoff
    (run.rs:473-484), and associate inside the commit that remembers the
    session: AdmitLaunch and admitPlainPi (run.rs:900-912), Claude late
    adoption, Codex and Pi starting hooks (provider_hook_command.rs:1789-1806).
    Antigravity's same-process plain SessionStart associates the retained
    owner's preset through `associateStartedPreset` after the session and
    launch commit (native `provider_hook_command.rs:1832-1862`).
    `TestPrivateAgySameProcessPlainExecMatchesNative` pins the associated
    preset and the warning with the admitted session intact if the preset
    write fails.
    `TestResumeChannelPolicyMatchesNative` pins the bare-word launcher, the
    associated resume.launch rows on both runtimes and the warning only
    without a preset; `TestLaunchPresetStoresOnlyBoundedAllowlistedEnvLikeNative`
    pins the env allowlist, bounds, association fences and retention.
    (4) Landed (go-2, 12-02): native launch_failure by LaunchEffect
    (run_command.rs:219, move_session.rs:28-66) is `switchLaunchFailure` /
    `moveLaunchFailure`; a switch is BoundHere after its bind (run.rs:497)
    and Launched after the spawn (run.rs:800), and launchForeground routes
    every refusal through `runPlan.launchFailure` (nil outside a switch).
    Native's effect table and switch_driver.rs:293-316 are ported as
    `TestMoveLaunchFailureReportsEffectLikeNative` and
    `TestSwitchLaunchFailureKeepsRemedyLikeNative`;
    `TestLaunchForegroundRoutesSwitchRefusals` drives the real
    launchForeground. A post-spawn end-to-end refusal has no deterministic
    trigger: a failed admission leaves no observable state, so a fake cannot
    know to stay alive until it happens. The post-spawn Launched path is
    therefore pinned at the unit and routing level only (lead decision 12-02).
    (5a) Landed (go-2, 12-02): `resume --move` (cli/resume_move.go) is
    native run.rs with move_session::move_binding without a handoff: the
    destination checks, verified_stop prove and request (one TERM to the
    exact proven incarnation through adapters/verifiedstop, under the
    binding writer's recheck), the refreshed attachment check, then the
    moving bind (bindingSelection.moving, native move_identity) that
    replaces the old binding and clears its marker.
    `TestResumeMoveMatchesNative` pairs the move and the same-pane, marker,
    pane-process (nothing signalled), stale-session and foreign-marker (unverified, never cleared) refusals.
    (5b) Landed (go-2, 12-02): `resume --driver` from another pane moves
    like native run.rs:416-458: switch_driver::request through
    talk_command::request_handoff (`requestHandoff`; talk rechecks the
    expected attachment and the 30 s budget, preparation.rs:99-143), one
    retry of the move without a handoff after the identity reread, then the
    moving bind; check_process stays for the same pane only. Paired in
    `TestResumeMoveMatchesNative` (switch, handoff-changed) with the opt-in
    fakeclaude reply step; `TestTalkHandoffRechecksAttachmentAndDeadlineLikeNative`
    pins the recheck. (A, landed go-2 12-02) The talk send path no longer
    reads the screen: like native host::driver::send (host/driver.rs:293-325)
    `liveSubmitPlan` checks presence and the recorded runtime only, so a blank
    or approval-prompt Claude screen still receives the talk (paired
    `talk-blank`/`talk-approval` modes in `TestResumeMoveMatchesNative`,
    opt-in fakeclaude TMT_FAKE_CLAUDE_SCREEN). The screen-classifying
    `liveDriver` and its job-style advisory wake are removed (go-3, 12-07):
    no native counterpart. Native pastes into a visible Claude approval
    prompt on tmux; parity kept; candidate upstream safety fix.
    - [x] Flake fixed (go-3, 12-03): TestWorkspaceBuiltinRevivesPrivateSavedMember/go/tmux-saved
      failed twice in 12-02 full runs with WORKSPACE_RESTORE_UNAVAILABLE "database is
      locked (261)" (SQLITE_BUSY_RECOVERY). Cause: a fixture race on both runtimes. The
      repeat restore's identity read is read-only with busy_timeout 0, as in native
      storage/bindings.rs::workspace_projection. The revived launcher closes its store
      after admission, then rereads the binding for the running badge (native
      run.rs pane_badge::refresh, Go refreshRuntimePaneBadge). Because both set
      NO_CKPT_ON_CLOSE, an open with no other holder resets -shm and runs WAL recovery.
      A concurrent zero-wait reader then fails. The fixture now waits, bounded by its ctx,
      for the exact running badge on the revived pane, on both runtimes, before the repeat.
      On tmux nothing reads storage after that write until the usage sampler's 5 s tick
      (native naming is off for tmux). No bound changed. The same trace found a parity
      gap: like native workspace_restore_command.rs::identities, a failed read now
      reports "Could not read current workspace identities." with no restore report.
      Paired native/Go in TestWorkspaceRestoreReportsUnreadableIdentitiesLikeNative
      (newer schema).
    (5c) Landed (go-2, 12-02): `resume --new` on tmux (`resume_fresh.go`
    runResumeFresh) and inside a built-in member (runFreshPTYResume, same
    preparation) follow native run.rs fresh with resume.rs fresh_command:
    the remembered driver, else the preferred one; a launch preset that
    matches the remembered session replays its settings, executable and
    environment, then --model/--effort; the identity's handoff context is
    the first input (shared `launchHandoff` with the switch); --channel is
    refused with the `--new` retry; the remembered agent still attached
    refuses; the prior binding is reconciled before the fresh bind; the old
    preset is rebound only when replayed. `TestResumeFreshMatchesNative`
    pairs eight modes with native, including the exact handoff text; the
    foreign-marker row fails without the pre-bind reconcile. The
    lost-pane row matches native but also passes without the pre-bind
    reconcile (Go's bind already replaces a lost endpoint).

GO2-23 resume launch fingerprint and GO2-25 launch observation: landed
(go-2, 12-02). Every launch row, fresh or resume, stores native's single
preferences fingerprint (tmt-adapters storage/launch_observations.rs:251,
written by begin :100-131 and advance_preferences :133-146, matched by
preferences_match :283-306) through launch_activity.go
fingerprintPreferenceRows; Go's resume digests are gone and the admission
fence stays in process. The Claude continuation follows native
continue_awaiting_session (provider_hook_command.rs:2175-2246), and the
hooks read native's HookLaunch (runtime/hook_protocol.rs) from
flavor.EnvLaunchObservation (TMT_LAUNCH_OBSERVATION in nativecompat).
TestLaunchRowsConfirmAcrossRuntimes confirms fresh and resume rows in all
four launcher/hook pairs; TestCodexResumeHookForAnotherThreadMatchesNative
(learned) and TestClaudeResumeStartupForAnotherSessionMatchesNative
(refused when keyed) pair the foreign-session cases.

GO2-23 follow-up (later): the Codex hook mode is host evidence and is
learned, never compared with the launch plan (native drivers/codex.rs
:1059-1083); the storage test pins that, and an end-to-end pair needs a
shared Codex app-server fixture whose hook host evidence disagrees with the
launch plan.

GO2-24 (shared native behavior, not a Go gap): a Codex hook whose
captured binding is overtaken by the launcher's admission is refused in
both runtimes (native provider_hook_command.rs commit_session :2304 and
continue_awaiting_session :2232-2246 compare the captured binding inside
the transaction; Go codex_hook.go matchBinding). Parity kept; candidate
upstream fix for later. The paired GO2-23 test steps the hook after the
visible admission for that reason.

Codex hook state: storage codex_hook.go takes its admitted-binding decision
from core ProposeCodex (native drivers/codex.rs propose_with_resume) and
ProposeCodexChannel (codex/channel_hooks.rs transition), built on the core
session methods; TestProposeCodexMatchesNativeForTheSameRuntime mirrors the
native unit cases. The admitted path holds only the binding's own runtime,
so another process's admission (a gone previous runtime or an owned resume)
stays with the launch intent path. Following native, an event on an unknown
state that did not follow an end (not produced by Codex hooks today) is now
a transition instead of a refusal.

A job run wakes its owner through the API dispatch wake, as native job
execution calls dispatch::wake_direct (e925ef772f). MCP tmt_send does too
(go-3, 12-07, lead decision): native mcp_command.rs:66-72 runs it as
api::Request::Dispatch, whose wake is dispatch::wake_direct
(api/dispatch.rs:119), so mcp_direct uses the API dispatch wake and the
job-style advisory wake (orch_job_wake.go, liveDriver) is removed.
    (6) Found by `TestInboxLimitBoundsMatchNative` (which pins `inbox
    --limit 0` and `201`: both runtimes refuse with the same text, and Go's
    parser keeps unset and 0 apart): an option value that starts with `-`,
    such as `--limit -1`, is "unexpected argument '-1' found" with usage and
    the help hint in native (clap), while Go says "A value is required for
    '--limit'". This is a general parser difference, not inbox-specific;
    it is for the parser's owner. Ported as a whole parser gap (go-2,
    lead grant, two pushes):
    - [x] (1)+(2) a value option followed by a '-' token follows clap
      (unknown token: unexpected argument; known flag: value required),
      and clap's "a value is required for '--x <x>' but none was supplied"
      with the native value_name overrides (ls/discover --host HOST and
      --socket PATH, add --expect DIGEST and --socket PATH, resume --driver
      DRIVER); --for no longer accepts hyphen values (native option() allows
      them only for config, delay, timeout, lines and team).
      `TestOptionValueStartingWithDashMatchesNative` pins it on inbox, talk,
      identity status set, discover, ls, add, resume and run.
    - [x] (3)+(4) clap's usage line and help hint after an unexpected
      argument, and clap's raw render as the --json USAGE_ERROR message.
      `parse_clap.go` renders clap 4.6.6's UnknownArgument (did-you-mean
      long or subcommand flag, the "-- " tip, smart or help usage from the
      embedded native help pages, a recorded table for hidden commands) and
      EmptyValue; the hint follows in human output only. 73 paired rows.
    - [x] (5) clap's TooManyValues (a flag given "=value"), MissingSubcommand
      (the 16 parents whose native usage ends in <COMMAND>, subcommands in
      the help page's order with their aliases) and nested InvalidSubcommand
      (similar-subcommand tip) — repeated options already matched.
    - [x] (6) clap's ArgumentConflict, MissingRequiredArgument (requires,
      required_unless, a required group, missing positionals) and InvalidValue
      (possible values, similar-value tip) from parse.go's clapConstraints, a
      transcription of the native grammar's constraints; each constraint is a
      row of TestOptionValueStartingWithDashMatchesNative.
      `__native-install` adds its rules in its nativecompat entry.
      Native finding: `tmt workspace` with no subcommand panics (status
      101, parser.rs:997 unreachable; #7153). Go refuses with clap's
      MissingSubcommand form, pinned as a Go-only row.
  - Valid native command lines that still reach Go's unported marker (each
    open until ported; grep of NOT_PORTED and NOT PORTED, 2026-12-02):
    - [x] `tmt orch focus` and `tmt orch leads set` (CLI-33 slice 1: core
      ChangeOrchFocus/ChangeOrchLeads, adapters/orchestration config_write.go,
      cli orch_config_write.go; TestOrchConfigWriteMatchesNative,
      TestOrchFocusIsBoundedAndClearIsExplicitLikeNative,
      TestOrchLeadsAreCanonicalAndRefuseUnknownMembersLikeNative).
    - [x] `tmt orch plan add --file F`, `plan set P --file F` and `plan rm P`
      (CLI-33 slice 2: core AddOrchPlan/SetOrchPlan/RemoveOrchPlan,
      adapters/orchestration PlanAdd/PlanSet/PlanRemove with native
      normalization, cli orch_config_write.go;
      TestOrchConfigWriteMatchesNative plan rows,
      TestOrchPlanChangesAdvanceRevisionsOnlyForChangesLikeNative,
      TestOrchPlanConflictsNeverMutateTheSnapshotLikeNative).
    - [x] `tmt orch route allow` and `tmt orch talks resume` were already
      dispatched by cli.go (the 12-02 grep listing was wrong); their CLI rows
      are now paired in TestOrchConfigWriteMatchesNative (route allow JSON and
      human, talks resume incl. a pair of one member, which native's CLI
      previews and fails to apply at the pair window constraint).
    - [x] `tmt resume --move --driver D NAME` (the switch; --driver always
      moves) and `--move`/`--driver` inside a built-in member, the member
      as the destination (CLI-01; TestResumeMoveMatchesNative move-driver,
      TestResumeMoveIntoMemberMatchesNative).
    - [x] `tmt run NAME` without an agent command (the preferred harness;
      native reads no configured default), and a bare provider (automatic
      name), with the collision and leading-'-' refusals (CLI-26;
      TestRunCommandSelectionMatchesNative).
    - [x] `tmt run NAME PROGRAM...` for a plain program or a basic driver
      (opencode, muse, cursor-agent) on tmux (CLI-27: run.go preparePlainRun,
      run_foreground.go launchPlainForeground, storage AdmitPlainLaunch;
      TestRunPlainProgramMatchesNative, TestAdmitPlainLaunch*). The exited
      and stopped admissions race their one observation in native as in
      Go, so the paired rows compare only the settled state there; storage
      tests pin those two arms.
    - [x] `tmt run --host pty NAME PROGRAM...` for a plain program or basic
      driver (CLI-27 pty, TestRunPTYPlainProgramMatchesNative; rm --force
      closes the kept member, TestRemoveKeptBuiltinMemberMatchesNative).
    - [x] `tmt run NAME agy --effort E`: native settings_refused before the
      channel (TestRunAgyEffortRefusalMatchesNative).
    - [x] `tmt run` admits --model/--effort before the host and the PATH
      lookup like native new_launch_settings_admitted
      (TestRunLaunchSettingsAdmissionMatchesNative).
    - [x] `tmt run` and `tmt resume` outside a resolvable caller pane answer
      native's PANE_NOT_FOUND "The caller pane could not be verified; ..."
      (binding commands keep native's "Not running inside a resolvable tmux
      pane").
    - [x] `tmt run --host herdr NAME AGENT` inside a herdr pane binds the
      caller's pane through the approved driver's conditional publication and
      launches in the foreground (CLI-25 slice 2, run_external.go,
      TestRunInHerdrPaneMatchesNative). Outside herdr Go answers native's
      "The caller is not in the requested herdr host; ..." with its
      suggestion, after the settings (TestRunLaunchSettingsAdmissionMatchesNative).
    - [x] A plain program in a herdr pane (CLI-25 L1) runs like an agent
      run: the same external bind and probe, then native's plain admission
      (TestRunPlainProgramInHerdrPaneMatchesNative: long-lived and startup
      exit). Launch cosmetics follow native run.rs update_binding_cosmetics
      for every host (launchCosmetics): tmux badge, external marker-name
      refresh (host.rs -> driver.rs refresh_marker_name), none on pty.
      pane_badge::refresh after admission and after exit also refreshes an
      external marker name (refreshRuntimePaneBadge external=true from the
      launch; hooks keep tmux only, as native refresh_pane_badge).
      Open: native refresh_server's external workspace capture (CLI-34,
      go-3), and the built-in host's marker-name probe: native treats pty
      as External("pty") and probes its supervisor in
      update_binding_cosmetics; after a fresh bind it changes nothing.
    - [x] `tmt resume` in a herdr pane (CLI-25 R3): native run_observed
      elects the caller's herdr pane for --host herdr or no host, and
      refuses --host tmux there. A resume's destination is one
      resumeDestination (verified recheck + bind): the tmux claim, or the
      herdr caller re-elected and bound through bindExternalCaller. With no
      name the herdr pane's bound identity is resumed by name (native
      resume_command.rs prepare). --move and --driver take
      externalMoveTarget. TestResumeInHerdrPaneMatchesNative: a session
      recorded in a tmux pane resumed by name, with no name, and --new.
      TestResumeMoveIntoHerdrPaneMatchesNative moves a Claude member
      running in a tmux pane into the herdr pane. Open: no --driver pair
      into a herdr pane (needs a second fake provider in the fixture).
    - [x] Claude, Codex, Pi and Digest callbacks in an approved external
      pane follow native host.rs for_verified_caller (named_host):
      observeVerifiedHookCaller takes the built-in member, the external
      host's pane (observeExternalHookCaller, the provider-neutral body Agy
      used alone), or the nearer nested tmux pane; pty plus an external
      locator is ambiguous. Native refreshes no external marker after a
      hook (provider_hook_command.rs refresh_pane_badge). Pair:
      TestClaudeCallbacksInHerdrPaneMatchNative (startup context, then a
      nameless resume of the recorded session). Codex, Pi and Agy are paired through
      their herdr runs (go-3, 12-07: TestRunCodexInHerdrPaneMatchesNative,
      TestRunPiInHerdrPaneMatchesNative, TestRunAgyInHerdrPaneMatchesNative;
      start, prompt and stop callbacks compared, green in 47753615689).
    - [x] A run with no --host in a herdr pane follows native
      Host::for_caller: prepareAgentRun asks the herdr caller once and
      launches as the explicit herdr run (TestRunInHerdrPaneMatchesNative
      'elected' outcome, CI-only). Native run_command/agent_name.rs naming
      after admission is ported (run_agent_name.go: five attempts at 1, 3,
      7, 15 and 31 s on a host whose driver declares name-agent, retried
      only on no_agent/not_ready, ended by a stop, a named agent, a lost
      binding or a dead owner or child; finish within 3 s reports only a
      cleanup failure). The TestAgentNaming* rows port native
      agent_name/tests.rs. Open: the caller workspace event (CLI-34). The
      live naming pair is TestRunInHerdrPaneMatchesNative 'named' (go-3,
      12-07: no host, a fixture declaring name-agent with no agent name;
      the one name-agent request is compared as sent), green in
      47753615689.
    - [x] `tmt run --host tmux NAME AGENT` inside a herdr pane: native
      run_command run_observed refuses an explicit host other than the
      caller's elected host ("The caller is not in the requested tmux host;
      ..." HOST_NOT_AVAILABLE 3 with its suggestion), after settings
      admission; prepareAgentRun does the same through externalHostRefused
      (CLI-27; TestRunHostTmuxFromHerdrPaneMatchesNative, no tmux: the
      caller shell reports itself as the herdr pane's shell).
    - [x] `tmt __hook PROVIDER --worker` moved to go-3 (from CLI-01 by lead
      12-05); see the hook worker entry under CLI-34.
    - [x] `tmt __native-install --archive A --manifest M --prefix P --channel C`
      (native's direct offline installation; native_handoff_entry.go).
      Go-only pinned row.
  - Handoff. Driver selection, retry and exit fences are in. Compose tmux move, new and explicit driver launch through the exact selection and verified stop. CLI-01 owns those host effects.
  - Native `binding/session.rs::switching_drivers_retains_each_exact_session_and_its_channel`
    and `run_command/switch_driver.rs::activate` map to
    `TestResumeDriverRestoresNativeRowsAndKeepsSelectedSessionOnFailure`,
    `TestResumeDriverActivationAllowsOnlySameSessionProgress` and
    `TestResumeDriverActivationFencesChannelWithoutRememberedSession`.
    The retained Claude and selected Codex row bytes come from a main-native
    fake-provider switch. CLI selection, verified stop and handoff remain open.
  - Go `TestForgetResumeLaunchAndSessionKeepIndependentEvidence` maps the
    durable forget and forget-again assertions in
    `run-harness.e2e.test.ts::resumes only the exact remembered session, never starts fresh and marks only trustworthy failures stale`.
    It maps the current-driver preset clear from
    `runtime/launch_preset.rs::retained_presets_match_only_their_driver_and_clear_without_reappearing`
    and the session-preserving clear from the TypeScript recorded-wrapper fixture.
    CLI coverage is in `TestResumeNamedPresetAndForgetWithoutAHost` and
    `TestResumeForgetStorageDenialLeavesDatabaseBytes`.
  - Pending and stale settlement maps `run_command/resume.rs::failure_is_trustworthy`
    and `binding/session.rs::a_resume_goes_stale_only_when_no_start_confirmed_that_exact_session`
    to `TestResumeSettlementUsesNativeWaitStatus`. The native replaced-launch
    fence maps to `TestResumeSettlementRefusesUnprovedSupersededAndConfirmedExit`.
    `TestExactResumeExitUsesTheReapedProcessStatus` and
    `TestExactResumeExitCarriesOwnedEvidenceBeforeAdmission` map the harness
    exit status and foreground proof at the CLI boundary. The full unchanged
    harness case also exercises CLI-10 identity display and GO1-16 cleanup.
  - `TestResumeRetryWaivesOnlyCapturedStaleEvidence` maps
    `run_command/resume.rs::retry_and_an_undecided_probe_keep_todays_resume`
    and `a_present_session_resumes_and_a_stale_one_still_needs_retry` to the
    storage fence. `TestResumeRejectsPlanMismatchBeforeBinding` pins both
    retry mismatch directions. The provider presence probe remains open in CLI-01.
- [x] GO1-16: Match native Gemini resume refusal and unregistered-session cleanup.
  - Native `drivers/gemini.rs` registers no runtime.
    `runtime/session_presence/tests.rs::first_party_drivers_look_only_in_their_own_private_tree`
    expects unknown Gemini session presence. The storage refusal in
    `TestVerifyResumeRefusesSavedEvidenceBeforeMutation` covers the
    `RESUME_UNSUPPORTED` branch in `run_command/resume.rs`.
    `TestReconcileResumePurgesOnlyUnregisteredSessionEvidence` maps native
    `sessions_of_unregistered_drivers_are_purged_with_their_state` and the rebuilt
    13c4056c49 probe. `TestReconcileResumeRefusesDriftAndNeverRetargetsTextMiss`
    pins the storage boundary for explicit name misses and stale snapshots.
    `TestResumeReconcileMissesAndKeepsCommittedPurge` pins the CLI. The unchanged
    exact remembered-session run-harness case is in the parity manifest.
- [x] GO1-17: Resume with saved channel settings.
  - Handoff. Flagless Codex resume and fresh Claude admission are in. Agree the exact pending-resume preference successor fence before explicit channel overrides and saved Claude resume composition.
  - Go `TestResumePresetProjectionAndFence` maps the exact-session preset
    selection in native `runtime/launch_preset.rs` and the associated model
    refresh in `resume_command.rs` `--show`.
  - Saved wrapper, model and effort replay are covered by
    `TestResumePreparationReplaysSavedSettingsWithoutChangingParent` and
    `TestResumeForegroundUsesSavedCodexSession`, including the native managed
    Codex argument order.
  - Go `TestResumeStateModelReadsNativeVersions` maps the launch-model
    and unreadable-document assertions in `runtime/driver_state.rs`.
  - Flagless Codex transport follows native
    `channel/tests.rs::exact_resume_reuses_preference_unless_a_flag_overrides_it`.
    `TestResumeChannelPlanFencesLeaseAndLifecycleMode` and
    `TestVerifyResumeRequiredChannelMatchesSavedSelection` cover the storage
    boundaries from `codex-channel.e2e.test.ts` for exact default resume,
    strict refusal, thread mismatch and disabled experimental channels.
    The CLI plan, preflight and thread argv assertions are in
    `TestResumeUsesExactSnapshotThroughPrivateBinding`.
    Channel policy (go-2): `resolveResumePlan` is native run.rs selection
    for Claude, Codex and Pi: `require_enabled` refuses an explicit
    `--channel` without `experimental.channel`, then `resumeChannelMode`
    (channel.rs `resume_mode`) lets a flag win and otherwise requires the
    channel remembered for the preferred driver. Only an explicit flag records
    the choice (`remember_channel`, admission.rs:295); a flagless required
    preflight failure suggests `resume --no-channel` (run.rs
    `channel_preflight_failure`). Storage drops the Go-only `channel_enrolled`
    refusal and the Codex-only channel clause; `ResumePlan.Channel` remains the
    drift fence. `validLaunchChannel` admits an explicit choice equal to the
    prepared policy. Successor-fence contract: `SettleResumeLaunch` also
    accepts the fingerprint the admission's `selectLaunchChannel` recorded
    (current fence), alongside its runtime-fact checks, matching native
    `settle_resume`; `TestExplicitResumeChannelIsRecordedAndSettlesLikeNative`
    pins it with refusals for another runtime or owner, before admission and a
    changed session, mode or harness. Pairs: the Pi resume pair covers a saved
    channel flagless and `--no-channel`; `TestResumeChannelPolicyMatchesNative`
    pairs a saved Claude channel flagless (both refuse with
    `PathTooLong` and the `--no-channel` suggestion; Go's `PreflightClaude`
    now returns native's `ErrPathTooLong`, pinned for fresh `run --channel` by
    `TestClaudeChannelPathTooLongMatchesNative`) and a Codex `--no-channel`
    override (both record `channel=0`).
    Fresh Claude admission reuses the existing preference write.
    `TestFreshClaudeChannelChoicePreservesVerifiedStartup` maps native
    `run_command/admission.rs` choice persistence and startup ownership.
- [x] GO1-17b: resume whose process exits before admission. Native
  `admission.rs:173` records the exited resumed launch (`client_exit` ->
  `record_launched_exit`, session.rs:363: the child incarnation, its launch
  owner and the resumed session, Ended), settles staged learning as
  LaunchEnded, runs `remember_driver` and writes an explicit channel
  (line 295); `settle_resume` then matches that runtime. Go records the same
  inside `SettleResumeLaunch`'s before-admission path (`recordResumeExit`),
  after its unchanged fence, binding and stale checks, so the hook-confirmed
  evidence that decides staleness stays intact; `ResumeLaunchExit.Channel`
  carries the explicit flag and must equal the prepared plan. Every harness,
  Pi included, takes this path. Pairs: `TestResumeExitBeforeAdmissionRecordsLikeNative`
  (Claude, Codex and Pi; column-for-column equal to `AdmitLaunch`'s exited row
  except the resumed session native's `admitted_key` carries) and the
  "codex exited" case of `TestResumeChannelPolicyMatchesNative` (the fake
  exits when resumed, `TMT_GO_CODEX_EXIT_ON_RESUME`; Go and native both
  record `channel=0`). That pair now also waits for the first Codex run's
  admission before its start hook, as the Claude case does, and for the
  remembered session before resuming; without them a start before admission
  could leave no remembered session in either runtime.
- [x] GO1-18: Exact send-now release, guarded claim and settlement.
- [x] GO1-19: Reply and timeout notice production. Notice policy, atomic reply and
  timeout claims, exact waiter release, read context and first-claim Digest diversion
  live in `ports.RequestNoticeService`. Fixed worker windows, send ownership and
  pre-transport Digest diversion live in `ports.ReplyNoticeBatchStore`.
  CLI-19 covers the offline timeout settlement and unchanged observer cases.
  - `storage/requests/service_tests/notification.rs` maps to
    `TestNoticeReplyReplayDoesNotWrite`, `TestNoticeBadReceiptCannotReleaseWaiter`,
    `TestNoticeDeliveredWaitLeavesAttentionUnread`, `TestNoticeAnswerPreflightAndWaiterFence`,
    `TestNoticeLosingTimeoutClaimDoesNotWrite` and `TestNoticeFinalWinsTimeoutWithoutWrite`.
  - `storage/requests/service_tests/digest.rs` maps
    `digest_admission_atomically_publishes_detached_attention_and_notice_policy` to
    `TestNoticeEnqueuePublishesPolicyAndAttentionTogether` and the independent
    result/timeout references to `TestNoticeDigestHoldsReplyAndTimeoutIndependently`.
  - `request/service/wake.rs::settle_request_delivery` and the exact incoming
    lookup in `reply-batching.e2e.test.ts` map to
    `TestLiveInboxWakeKeepsIncomingReceiptAfterAcknowledgment`.
  - Native `storage/requests/reply_batch.rs` and
    `service_tests/notification.rs::proven_dead_sender_releases_the_pane_without_replaying_attempted_input`,
    `separate_deferred_notices_serialize_per_pane_and_release_after_settlement`
    map to `TestReplyNoticeGoneWorkerRetiresOnlyAttemptedFrames`,
    `TestReplyNoticePendingLimitAndOneSenderPerBinding` and
    `TestReplyNoticeDuplicateQueueIsImmutable`. The tests pin exact worker
    fencing, original deadlines, immutable frames and no uncertain replay.
    `TestReplyNoticeWindowHoldsAtMost128Frames` pins native batch membership.
  - `TestReplyNoticeHeldFallbackNeverAdmitsRemainingFrames` maps native
    `mark_reply_notice_fallback_attempted`: an unattempted held member moves
    atomically to Digest and blocks the joined input. Native `delivery::notify`
    rechecks Digest only, pinned by `TestReplyNoticeImmediateTimeoutChecksFinalOnlyAtClaim`.
  - #7001 migration 101 is a byte copy of native. Native
    `request/digest.rs:342–362` (`hold_originator_notice`) bypasses the
    person-replier and policy gates for quiet replies while requiring an
    active originator. Native `storage/requests/service_tests/digest.rs`
    `a_quiet_reply_with_no_digest_waits_for_the_senders_next_turn_boundary`
    and `a_quiet_reply_waits_in_the_senders_digest_and_never_opens_a_delivery`
    map to `TestQuietReplyWithNoDigestWaitsForTurnBoundary` and
    `TestQuietReplyJoinsOrdinaryHeldReplyWithoutChangingReplay`. The tests
    pin the first final's marker, the person replier, the ordinary held
    companion and no quiet-only idle wake. `DigestHeldWakes` mirrors
    native `storage/requests.rs::digest_held_wakes` for the flush preflight.
  - #7001 names anonymous automation requests in held Digest items and live
    request frames through the same canonical dispatch receipt. Native
    `storage/orchestration/jobs/tests.rs::a_scheduled_request_is_sent_by_its_job_never_by_unknown`
    maps to `TestScheduledRequestNamesJobInWakeAndDigest`. It also pins the
    missing-run `cron` fallback and absent sender identity.
- [x] GO1-20: Selected Digest checklist snapshot and summary-only counts after settlement.
  - `TestStopDigestLaunchClaimElectsSummaryBeforeFittedFull` maps
    `storage/digest_hook.rs::claim_digest_for_launch` for the GO2-18
    storage election. Verified fitted Stop claims try the incoming summary
    before the full prefix in one writer.
- [x] GO1-21: Observe future schema versions through an existing API session.
- [x] GO1-22: Decode authoritative Digest idle activity for Agy and Pi.
  - Native `digest.rs::idle_entry` reads the first-party driver's persisted
    activity matched to the exact provider session and process incarnation.
    Native `drivers/agy.rs` and `drivers/pi.rs` both use the shared
    `runtime/driver_state.rs::state_activity` decoder.
    `TestDigestIdleBindingReadsNativeAgyAndPiActivity` pins exact idle, session
    drift, process reuse, invalid or future state and Working activity.
- [x] GO1-23: Preserve the retained thread-root frame when a request is sent now.
  - Native `storage/room/tests.rs::a_roster_post_reaches_only_the_addressed_members`
    maps to Go `TestSendNowProjectsExactRetainedThreadRoot` for the stored root
    ID and retained prompt. The same test pins the root ID when the prompt or
    root retention expires, or the root row is absent.
  - Native `storage/digest_hook.rs` uses the same request frame for live and
    held deliveries. Go `TestDigestClaimSealsExactPrefixAndSettlesOnce` pins the
    same root projection in both the claimable preview and exact claimed read.
    It also checks ID-only fallback at expiry and content-free history.
  - Go `TestThreadReplyLineMatchesNativeAssertion` ports the bounded and
    ID-only previews from native `request_frame.rs` and checks that the child
    frame after the prefix is byte-for-byte unchanged.

- [x] GO1-24: Read existing discovery ownership without provisioning.
  - Native `storage/bindings/service_tests/discovery.rs::read_only_discovery_preserves_rows_and_distinguishes_known_stale_hook_only_and_duplicates`
    maps to Go `TestReadDiscoveryPreservesOwnershipAndFiltersHostSocket` for unchanged
    ownership, host isolation, and both records for a duplicate pane, and to
    `TestReadDiscoveryLeavesMissingHomeAbsent` for a missing database. Candidate
    classification is tracked in CLI-04.
  - External discovery uses the same bounded snapshot plus the exact optional
    recorded server ID. Go `TestReadExternalDiscoveryReadsOnlyExactRecordedServer`
    maps the recorded, restarted and missing-server cases from native
    `storage/host_servers.rs` and the no-binding case from
    `discovery.rs::a_spent_allowance_truncates_annotation_and_leaves_no_expectation`.
    CLI annotation and deadline handling remain in CLI-04.

- [x] GO1-25: Read plans and their revision without expanding members.
  - Main native `orchestration/read.rs` Plans read permits 257 active identities
    and returns `ORCH_LIMIT` at 129 plans. Go
    `TestOrchPolicySnapshotUsesNativeMemberCapAndFilterOrder` covers both
    boundaries, plan order, targets and member overrides.

- [x] GO1-26: Resolve Digest receiving through the shared orchestration evaluator.
  - Native `orchestration/calendar.rs::gap_clamps_and_fold_encloses_both_occurrences`
    maps to `TestGapClampsAndFoldEnclosesBothOccurrences` in Go's shared calendar.
    `TestDigestCalendarPinsDSTBoundaries` retains the storage boundary assertion,
    and `TestDigestReceivingUsesSharedPlanAndFencesCalendar` verifies projected
    receiving, exact source and slot, the master switch and stale-calendar refusal.

- [x] GO1-27: Read Jobs by exact display number and project last-run request evidence.
  - Native `storage/orchestration/jobs.rs::resolve_orchestration_job` and
    `jobs/tests/public_read.rs::public_jobs_page_is_complete_scoped_and_bounded_while_show_keeps_exact_text`
    map to `TestReadJobsFiltersPagesAndProjectsPolicyAndRuns` for exact text,
    valid and removed job numbers, bounded selectors, and unchanged paging.
  - Native `jobs/tests/public_read.rs::last_run_uses_canonical_final_state_without_read_mutations_or_response_bodies`
    and `request/service/history.rs` map to `TestReadJobRunProjectsExactRequestEvidence`
    for canonical final metadata, unchanged cursor, no final text, and exact
    parent, room and recipient acknowledgement evidence.

- [x] GO1-28: Create, read, replace and retire Room rosters in the caller's transaction.
  - Native `storage/room/tests.rs::explicit_rosters_round_trip_offline_members_and_enforce_cas`
    and `effective_membership_fences_retirement_even_when_definition_revision_did_not_change`
    map to `TestRoomOfflineRosterRoundTripsWithCASAndEffectiveMembership`.
  - Native `membership_edits_are_idempotent_and_independent_across_rooms` and
    `late_membership_failure_rolls_back_the_existing_roster_and_revision` map to
    `TestRoomMembershipEditsAreIdempotentAndRollBackOnLateFailure`.
    Native `simultaneous_joins_preserve_both_members_and_existing_roster` maps to
    `TestConcurrentRoomJoinsPreserveExistingRoster`.
  - Native `room_retirement_preserves_rosters_and_history_but_fences_new_work_and_recreation`
    roster assertions, `failed_retirement_does_not_change_revision_or_membership`
    and `final_room_revision_can_retire_once_and_replay_without_overflow` map to
    `TestRoomRetirementPreservesHistoricalRosterAndReplaysAtMaxRevision`.
    CLI selectors and durable dispatch composition are separate.

- [x] GO1-29: Durable Room dispatch with an immutable receipt.
  - Native `storage/dispatch/tests.rs` deduplicated replay, conflicting message
    and audience, concurrent replay, and receipt rollback assertions map to
    `TestRoomDispatchFreezesAudienceAndConflictsNeverWrite` and
    `TestRoomDispatchReceiptFailureRollsBackAndRetryPublishesOnce`. The replay
    test pins exact matches after room retirement with an unread clock.
  - Native `dispatch/tests.rs` exact text, sender provenance, and request/announcement
    digest assertions map to `TestRoomDispatchDigestMatchesCurrentNativeBytes`.
    Hash vectors come from the pinned main adapter's actual SQLite ledger.
    `TestRoomBroadcastHasNoReplyAndRosterRevisionFencesActiveAudience` covers
    the no-reply announcement and the effective-roster fence after retirement.
  - Native `storage/orchestration/sending.rs` dispatch admission maps to
    `TestRoomDispatchUsesNativeRouteGrantsAndTalkLimit` for allowed grants,
    route refusals, limited pairs, and their same-transaction journal evidence.
    Native flow reporting is tracked under GO1-11 and physical flow cleanup under GO1-05. The unchanged native Room CLI case
    also needs the Room CLI and room-scoped X listen.

- [x] GO1-30: Keep fresh-open migrations convergent under contention.
  - Native `storage/tests.rs::concurrent_openers_commit_each_migration_only_once`
    and `cold_open_race_initializes_wal_for_every_caller` map to
    `TestConcurrentFreshOpen`. Migration 41 builds its private reference before
    taking the live writer, then validates the actual schema under that writer.
    `migrations/writer_wait_tests.rs::a_writer_that_adds_no_version_still_ends_the_wait_in_busy_after_the_stall_bound`
    maps to `TestOpenStalledMigrationReturnsTypedBusy` at the production bound.

- [x] GO1-31: Observe incoming X within one room.
  - Native `storage/requests.rs::incoming_watermark_sql` and the scoped activity
    assertion in `typescript/test/native/room.test.ts` map to
    `TestIncomingRoomAttentionWatermarkUsesExactRetainedScope`. It checks the
    exact room for requests and replies, acknowledgement and expiry, retained
    history after retirement, and an unchanged cursor during observation.

- [x] GO1-32: Share a checkpointed schema image for private CLI fixtures.
  - `storagetest.Seed(t, dir)` copies one migrated image per test process into
    an absent fixture directory. Consumer tests set their own environment and
    populate their own state. Fresh-open, bootstrap and schema migration
    fixtures continue to exercise fresh storage.

- [x] GO1-33: Read native TalkFacts and share the sending rule with Room dispatch.
  - Native `storage/orchestration/sending.rs` pair-window, pair-count and held-row
    behavior maps to `TestReadTalkFactsKeepsPairWindowAndBoundsHeldEvidence`.
    The fixture checks the first 20 holds and a later live hold, count-only
    present routes, historical policy-only reads, and an unchanged cursor.
  - Main native `orchestration/talks.rs` member selection and evaluation limits
    map to `TestReadTalkFactsPreservesNativeMemberOverflowEvidence`: 257 members
    with no selected evaluation can succeed, while selected route or talk
    evaluation sees the overflow evidence.
  - Native `orchestration/sending.rs` and the routes tie rule in
    `orchestration/talks.rs` map to `TestResolveOrchSendingKeepsGrantAndPairLimitIndependent`.
    Room dispatch uses the same Core decision, including a live route grant
    that still permits a writer to hold at the pair limit.

- [x] GO1-34: Admit the verified Codex lease and selected channel preference.
  - Native `run_command/channel/tests.rs::the_admitted_key_takes_a_lease_session_only_where_it_cannot_overwrite_evidence`
    and `run_command/admission.rs` preference fencing map to
    `TestLaunchAdmissionCodexLeaseAndChannelAreAtomic` and
    `TestLaunchAdmissionCodexLeaseRefusesDifferentResumeSession`.
    A lease seeds only the observed key. The same writer advances its own
    preference fence and leaves any remembered session to driver learning.
    `TestLaunchAdmissionChannelKeepsOtherDriverResumeState` maps the native
    `SessionPreferences::launched` driver-switch behavior. GO2-10 tracks CLI
    enrollment and the existing enrolled resume refusal
    remains in force.

- [x] GO1-35: Fence and apply Jobs definition changes and squad cron numbers.
  - Native `storage/orchestration/jobs/tests.rs` exact text and non-reused
    number assertions and `orchestration/write/tests/jobs.rs` pause, no-op,
    revision and held-slot conflicts map to
    `TestJobWriteFencesExactDefinitionGlobalRevisionAndHeldSlot`.
  - Native `squad_jobs_preserve_imported_numbers_pause_and_atomic_counter_fences`
    and `owner_retirement_or_failed_configuration_commit_leaves_no_job`
    map to `TestSquadJobWriteFencesLegacyCounterAndRollsBack` and
    `TestJobWriteRefusesRetiredOwnerAndRollsBackConfigurationFailure`.
    `TestJobWriteRejectsInvalidSelectorsBeforeOpeningWriter` pins the
    mutually exclusive selectors and requires an existing fence for removal.
- [x] GO1-36: Port immutable Job import, including exact acceptance and replay.
  - Native `storage/orchestration/jobs/tests.rs::immutable_import_preserves_messages_ids_counters_and_recovers_exact_receipt`
    and `import_never_follows_a_retired_owners_reused_name` map to
    `TestJobImportKeepsNativeOrderAndExactReceipt`. The test also pins sorted
    counter writes and stored JSON, exact replay and both conflict paths.
  - Native `import_receipt_failure_rolls_back_all_jobs_mappings_counters_and_configuration`
    and `import_preflight_rejects_invalid_calendar_and_digest_before_any_write`
    map to `TestJobImportRollsBackReceiptFailureAndRefusesMalformedDefinition`
    for storage rollback and typed candidate preflight. Exact source-byte
    digest validation and adoption consent are handled by the caller.
- [x] GO1-37: Port Job run admission and canonical dispatch and slot settlement.
  - Native `orchestration/jobs.rs::imported_slot_keeps_the_shipped_operation_uuid`
    maps to `TestImportedJobSlotKeepsNativeOperationUUID`.
  - Native `storage/orchestration/jobs/tests.rs` manual pause, same-slot replay,
    exact scheduling and rollback assertions map to
    `TestManualJobRunRecoversReceiptAndNeverWakesOnReplay`,
    `TestScheduledJobRunHoldsWaitsAndRollsBackCanonicalAcceptance`, and
    `TestScheduledJobRunRequiresNativeSlotAndActiveRoomMember`.
    Room and Jobs share one canonical receipt writer. Advisory wake and the
    consumer lifecycle are tracked with GO1-38 and go-4.
- [x] GO1-38: Port advisory wake claim, exact live recheck and settlement.
  - Native `requests/service_tests/enqueue.rs::advisory_wake_does_not_consume_queued_request_attention`
    and `capture_batches.rs::delivered` map to
    `TestAdvisoryWakeLeavesAttemptUnreadAndUsesNativeWorkingCapture`.
    Read-only eligibility and typed stale generations leave the cursor intact.
  - Native request `service/wake.rs` claim, recheck and finality map to
    `TestAdvisoryWakeRefusesReplayAfterUnknownAndSkipsPassthrough` and
    `TestAdvisoryWakeRechecksHeldAndChangedRoom`. Advisory preserves attempt
    state and never creates a passthrough capture or acknowledges attention.
  - CLI-31 direct dispatch uses the same receipt writer as Room and Jobs.
    Native `storage/dispatch/tests.rs::only_first_dispatch_creation_can_schedule_a_wake_even_after_attempt_retention`
    and `dispatch_lookup_recovers_acceptance_without_replaying_or_requiring_live_requests`
    map to the creation, lookup and replay assertions in
    `TestDirectDispatchRecoversReceiptWithoutReplayWake`.
    Native `api/dispatch.rs::saved_dispatch_selection_never_falls_back_to_a_retired_uuid_display_name`
    maps to `TestDirectDispatchRequiresExactActiveSavedOriginator`.

- [x] GO1-39: Codex lifecycle and correlated turn persistence.
  - Native `drivers/codex.rs::provider_end_then_start_turns_over_the_same_embedded_process`
    maps to `TestCodexHookAdmittedLifecycleKeepsExactKeyAndOwner`.
  - Native `session_learning.rs` stages the exact early hook and preserves an
    early provider end through foreground admission. Go covers these paths in
    `TestCodexHookPendingLifecycleFencesForegroundAdmission` and
    `TestCodexHookEarlyEndAdmitsUnknownAndKeepsTheThread`.
  - Native `drivers/codex.rs::an_embedded_compact_names_a_running_launch_owned_unnamed_key`
    and `a_fork_names_only_an_unnamed_launch_and_never_replaces_a_named_key`
    map to the embedded transition assertions in
    `TestCodexHookEmbeddedTransitionsFenceThreadChanges`. Compaction keeps
    the turn and usage counters while dropping stale context usage.
  - Native `drivers/codex/channel_hooks/tests.rs::channel_server_resume_and_end_preserve_foreground_but_require_exact_live_proof`
    and `a_channel_start_sets_or_clears_the_observed_model` map to
    `TestCodexHookSharedLeaseKeepsForegroundAndThread` for the writer.
    The callback adapter owns the private lease's live server and generation proof.
  - Native `binding/session/activity.rs::observe` and the
    `StartedWithoutPrompt` and `Ended` boundaries in
    `storage/consumption_history.rs` map to
    `TestCodexCorrelatedTurnStartAndCaptureShareTheLaunchFence`.
    Each admitted turn starts one batch. Capture owns Stop, Interrupt and
    continuation settlement. Callback wiring is tracked in GO2-09, and
    prompt inputs and usage sampling remain under GO1-11.

- [x] GO1-40: Exact foreground admission selects the remembered driver and
  clears the previous driver's channel choice. The same transaction stores
  the native preference digest for the owned hook. The launch intent carries
  the exact exit fence in memory. Native
  `binding/session.rs::SessionPreferences::launched`,
  `run_command/admission.rs::admit_foreground` and
  `run_command/resume.rs::settle_resume` map to
  `TestExactResumeReselectsRememberedDriverAtOwnedAdmission`.

- [x] GO1-41: Compose fresh already-exited admission in the CLI.
  `TestRecordLaunchedExitPreservesFreshDriverWithoutLearningSession` maps
  native `record_launched_exit` and no-write refusals.
  `TestRecordLaunchedExitWithNoStartupCreatesPreferenceRow` maps the first
  preference seed in the unchanged `run-harness.e2e.test.ts` resume case.
  `TestFreshExitPassesOnlyTheReapedDirectIncarnation` pins CLI composition.
  The unchanged full case passed on both runtimes and is in the parity manifest.

- [x] GO1-42: Recover durable hook captures through the finite `__flush <log-id>` worker.
  - Native `tmt-cli/src/hook_flush_command.rs` owns the hidden dispatch,
    detached readiness, claimed drain, and acknowledgement after capture
    and follow-up. Go maps the finite drain in
    `TestHookFlusherResumesCommittedReceiptAndReleasesEmptyClaim` and the
    hidden dispatch and pre-SQLite readiness in
    `TestHookFlushDispatchReadiesBeforeStorageAndRejectsInvalidLogID`.
  - Native `storage/hook_queue.rs::HookQueue::start_flusher` and
    `hook_queue/worker.rs` start a bounded worker after durable publication
    or a recovery notification. `TestHookPublicationKeepsAcceptedEventAfterSpawnFailure`
    maps native's accepted event and private startup diagnostic. The
    publication helper preserves the storage classification without replay.
  - Native `capture.rs::ingest_pending_for_identity` maps to
    `TestHookDrainBeforeSnapshotCommitsOnlyNativePrefix` and
    `TestHookDrainForDigestMarksOnlyItsIdentityWithoutAcknowledging`.
    `TestCommitCaptureWithinRestoresWaitAfterBusy` pins the separate Digest
    worker allowance and restoration. Claude and Codex callbacks use the
    scoped drain and the exact publication/fallback classification (3bfd6b8c0c).
  - The worker uses the native flusher's existing-schema
    `READ_WRITE, NOFOLLOW` opener with the default SQLite close policy.
    `TestOpenHookFlusherRequiresExistingSchemaAndKeepsDefaultClose` maps
    native `storage/hook_queue/tests.rs` directory-alias, file-link and
    absent-store assertions and pins last-close sidecars.
  - `TestHookQueueLaunchPayloadMatchesNativeStartupInput` pins the exact
    queued learning event for false and true startup input. False is omitted
    as in native `runtime/hook_protocol.rs::HookLaunch`.

- Saved terminal list/get share native `storage/saved_terminal.rs::METADATA`
  in a read-only storage snapshot. `TestSavedTerminalReadsUseNativePlacementAndExactOutput`
  pins room/member fallbacks, the terminal ID tie-break, raw output bytes,
  exact-ID misses, and unchanged cursors. `TestSavedTerminalListReturnsNativeRetentionLimit`
  maps the 64-row read in `api/shell.rs::the_saved_terminal_limit_refuses_keep_without_writing_a_row`.
  GO2-20 owns the API composition. `SavedTerminalKeeper` adds exact
  metadata preflight and native `keep_saved_command` replay, rerun and
  placement behavior. `TestSavedCommandKeepAndRerunMatchNativeBytes`
  maps the standalone and stale-rerun cases in `api/shell.rs` and compares
  all saved columns across two private native command sessions.
  `TestSavedCommandKeepsNativePlacementAndRefusesTheSixtyFifth` covers
  the native 64 cap and room/member fallback. The writer preserves the
  shell reservation on rerun.

- [x] GO1-43: Port queued hook usage follow-up from native
  `provider_hook_command::flush_capture_follow_up` before trial.
  `HookUsageStore` rechecks the durable receipt and exact current turn and
  preferences before writing metadata counters or closing the captured wake.
  `TestMeasuredHookUsageMatchesNativeRowsAndLeavesNewerWakeOpen` compares the
  fine/rollup bucket, source and wake row bytes against
  `Storage::commit_runtime_observation` on a private native root.
  It and `TestHookUsageUnconsentedAndUnreadableStopsCloseWithoutMeasurement`
  map `wake_ended_boundary_fences_newer_turns_and_closes_unreadable_or_unconsented_stops_unmeasured`.
  `TestHookUsageRequiresReceiptAndRefusesStaleFenceWithoutWrites` pins the
  queued receipt and drift guards. The finite worker dispatches Claude,
  Codex, Pi and Antigravity with a single per-row follow-up budget. The Stop
  path stays in provider input. `TestHookFlusherDispatchesQueuedUsageAgainstExactPrivateSource`
  pins the private provider source, relative locator, durable sample and wake
  closure. In a private cross-runtime probe, native enqueued one learning and
  one usage row in the same database. Both the native reference and Go
  `__flush` drained both rows and retained matching receipts, diagnostic,
  relative locator and wake outcome. Unknown provider usage stays queued with
  a content-free diagnostic (`TestHookFlusherLeavesUnsupportedFollowUpsQueued/usage`).
- [x] GO1-44: Port queued hook learning follow-up from native
  `provider_hook_command::flush_capture_follow_up`. The worker reuses process
  incarnation observation for the live-owner proof in `session_learning.rs::owner_with`.
  `HookLearningStore` fences the durable receipt and current capture/diagnostic
  batch, then applies native `Learning::apply_queued` to the exact existing launch.
  `TestQueuedHookLearningMatchesNativeDiagnosticBytes` compares private native
  `__flush` rows for stage, clear, Digest precedence and settled precedence.
  `TestQueuedHookLearningRequiresExactReceiptDiagnosticBatchAndOwner` and
  `TestQueuedHookLearningKeepsNativeTokenAndReceiptPrecedence` pin the remaining
  fences. `TestHookFlusherProvesExactLearningOwnerBeforeAcknowledging` covers
  live and reused owners. Rows that still need unported usage stay queued,
  including mixed rows (`TestHookFlusherLeavesUnsupportedFollowUpsQueued/usage_with_learning`).

  To repeat the GO1-43/44 cross-runtime probe from `go/`, use the native
  parity target's Rust toolchain and matching dependency and SQLite library
  paths documented in README's Mixed SQLite check. Set
  `TMT_NATIVE_{CORE,ADAPTERS,SERDE_JSON}_RLIB` to the corresponding rlibs
  in that same build's `debug/deps` directory. Run in a private directory:

  ```sh
  set -eu
  scratch=$(mktemp -d)
  mkdir -m 700 "$scratch/native" "$scratch/mixed" "$scratch/home" "$scratch/tmux"
  rustc --edition 2024 \
    -L "dependency=$TMT_NATIVE_DEBUG/deps" \
    -L "native=$TMT_NATIVE_SQLITE_LIB_DIR" \
    --extern "rusqlite=$TMT_NATIVE_RUSQLITE_RLIB" \
    --extern "serde_json=$TMT_NATIVE_SERDE_JSON_RLIB" \
    --extern "tmt_core=$TMT_NATIVE_CORE_RLIB" \
    --extern "tmt_adapters=$TMT_NATIVE_ADAPTERS_RLIB" \
    internal/adapters/storage/testdata/native_queued_peer.rs -o "$scratch/peer"
  GOMAXPROCS=3 GOFLAGS=-p=3 go build -tags nativecompat -o "$scratch/tmt" ./cmd/tmt-go
  env -u TMUX -u TMUX_PANE HOME="$scratch/home" TMUX_TMPDIR="$scratch/tmux" \
    "$scratch/peer" "$TMT_NATIVE_DEBUG/tmt" "$scratch/native" > "$scratch/native.out"
  env -u TMUX -u TMUX_PANE HOME="$scratch/home" TMUX_TMPDIR="$scratch/tmux" \
    "$scratch/peer" "$scratch/tmt" "$scratch/mixed" > "$scratch/go.out"
  cmp "$scratch/native.out" "$scratch/go.out"
  ```

  Both runs must report
  `queue=0 receipts=2 diagnostic=refused:turn:Stop relative_locator=fixture/session.jsonl wake_closed=true`.
  The probe also refuses transcript text or an absolute locator in sampled rows.

- [x] GO1-45: Read the exact Pi hook target and write first-slice lifecycle events.
  Native `drivers/pi.rs::PiObservation::propose` and
  `provider_hook_command.rs::commit_session` map to
  `TestPiHookLifecycleMatchesNativeStoredRows`,
  `TestPiHookRefusalsLeaveStorageUnchanged`, and
  `TestPiHookShutdownRetainsOwnerWithoutWritingPreferences`. Independent
  startup-ready does not grant Idle. Exact shutdown keeps the process and
  owner and leaves preferences untouched. Rebuild
  `internal/adapters/storage/testdata/native_pi_hook_peer.rs` using the same
  native dependencies and SQLite library as the GO1-43/44 peer, without its
  separate serde_json extern. Run the peer against a new absolute database
  path in an empty private directory and compare stdout with
  `internal/adapters/storage/testdata/pi_hook_native_rows.jsonl`.
- [x] GO1-46: Managed Pi provisional startup and managed launch readiness.
  - Storage admits fresh plain Pi and stages exact startup evidence; the managed ancestry and version proof feed the launch composer (`fa3daaa9c1`, `e1e94d74af`). Initial Idle requires verified launch input and decoded startup readiness. Native `run_command/admission.rs::admit_foreground` and `session_learning.rs` on an explicit tmux launch map to the paired `TestManagedPiLaunchReadinessMatchesNative` (Go and native each refuse a forged launcher, learn the exact late startup, report `idle` only without an initial prompt, and end on exit; it fails when the launch's startup input is not forwarded). `TestManagedPiLaunchUsesPrivateBridgeAndNativeStartupEvidence`, `TestManagedPiVersionGatesNativeReadinessFloor` and `TestPrepareExplicitPiPreservesNativeLaunchOrder` pin the composer. Fresh local pass on both flavors, 2026-11-30.
  - Native `session_learning.rs::Learning::{defer,ended}` and
    `run_command/admission.rs::admit_foreground` map to
    `TestManagedPiPendingReplayEndAndConflictMatchNativeRows`,
    `TestManagedPiReadinessRequiresBothExactSignals`, and
    `TestManagedPiForegroundWithoutStageKeepsExactLateStartupIntent`.
    Reuse the native Pi peer above with an absolute scratch root containing
    empty `early-end` and `conflict` subdirectories. Pass the root and
    `managed` arguments to regenerate `testdata/pi_launch_native_rows.txt`.
- [x] GO1-47: Pi different-runtime incumbent replacement.
  - Storage admits proved Gone or Alive after Ended. The independent callback takes incumbent evidence from the frozen binding (`TestObservePiIncumbentRequiresExactLiveness`) and exact candidate proof (`TestPiHookRequiresExactBindingAndNamedLiveAncestor`). The managed-to-independent transition maps native `PiObservation::propose` and `BindingSessionState::admit` (a new incarnation drops the launch owner) to the paired `TestManagedPiReplacedByIndependentPiMatchesNative`: after a managed launch exits, a Pi started by hand in the same pane (fake Pi independent mode, no launch scope) runs the new process and session with no launch owner on Go and native; it fails when the owner is kept. Fresh local pass on both flavors, 2026-11-30.
  - Native `PiObservation::propose`, `BindingSessionState::admit` and
    `storage/bindings.rs::set_session_state` map to
    `TestPiHookReplacementMatchesNativeStoredRowsAndClosesCapture` and
    `TestPiHookReplacementRefusalsLeaveStorageUnchanged`. Regenerate
    `pi_replacement_native_rows.jsonl` with the native Pi peer, an absolute
    scratch root containing empty `gone` and `alive-ended` subdirectories,
    and the `replacement` argument.
- [x] GO1-48: Pi prompt, model and turn activity writes.
  - Storage writes exact UI activity and before-agent prompt and capture
    start; the hook wires the verified prompt with the read-only configured
    person lookup for keep. Final belongs to GO1-49. The paired CLI case
    `TestIndependentPiPromptAndActivityMatchNative` sends one event sequence
    through an independent fake Pi to Go and native (UI prompt before any
    turn, ordinary prompt with model, waiting/working/idle UI boundaries, a
    `/keep` prompt with a configured `user.name` person, a promptless turn and
    a stale session) and requires equal activity state, observed model,
    capture batches and kept owner after every step; it fails when the keep
    lookup is skipped. Fresh local pass on both flavors, 2026-11-30.
  - Native `commit_main_event_turn_with`, `TurnBoundary::StartedWithoutPrompt`,
    `a_turn_binds_by_prompt_text_and_its_final_answers_the_passthrough_once`,
    `confirm_by_prompt`, and `mark_terminal` map to the
    `TestPiPrompt*` and `TestHasKeepPromptPrefix` checks. Run the native Pi peer
    with an empty absolute scratch root and the `prompt` argument to regenerate
    `pi_prompt_native_rows.txt`. The batch UUID and wall time vary, and the
    comparison pins the complete coordinates and old-close/new-open equality.
    GO1-05 covers native capture retention.
  - Native `Activity::observe`, `driver_state::after_activity`, and the
    `observe_activity_event` waiting guard map to
    `TestPiUIActivityMatchesNativeState` and `TestPiUIActivityRefusalsAreReadOnly`.
    Run the native Pi peer with a scratch path and the `activity` argument
    to regenerate `pi_activity_native_rows.txt`.
- [x] GO1-49: Pi final capture.
  - Storage admits exact Pi settled events through the native queue; the hook
    wires the setup-owned final and activity-only/interrupt paths after exact
    runtime proof. Native Pi has no Digest continuation injection. The paired
    CLI case `TestIndependentPiFinalCaptureMatchesNative` settles kept turns
    through an independent fake Pi on Go and native (a plain final, a short
    text with a larger kept byte count, a 16384-byte truncated final, an
    aborted turn and a stale session) and requires equal activity, batches,
    capture entries and kept finals after every step (native
    `FinalText::from_kept` marks truncation only at the cap); it fails when an
    aborted turn is not treated as interrupted. Fresh local pass on both
    flavors, 2026-12-01.
  - Native `hook_queue/capture.rs::prepare` and `ingest_hook_capture` map to
    `TestPiCaptureSelectionRequiresExactAuthority`,
    `TestPiCaptureLatestActivityAndExactBatchMatchNativeRows`,
    `TestPiCaptureManagedInterruptPublishesNoText`, and
    `TestLegacyCaptureDriversIgnorePiSelection`. Run the native Pi peer
    with an empty absolute scratch root and the `capture` argument to
    regenerate `pi_capture_native_rows.txt`.

- CLI-13 storage projects the exact active caller endpoint, bounded role and
  content-free counts in one current-schema snapshot. Native
  `storage/context/tests.rs` endpoint precheck, bounded role, independent
  acknowledgments and strict retention assertions map to
  `TestReadCallerContextUsesExactEndpointAndNativeAttentionCounts`; absent
  storage maps to `TestReadCallerContextDoesNotProvisionAnAbsentStore`.
  CLI-13 tracks the remaining non-tmux and extension contributions.
- CLI-17 storage uses `ports.PassthroughWaker` for an exact wake claim, raw
  payload and settlement. Native `storage/requests/service_tests/passthrough.rs`
  person-only silent admission, pre-input capture, pending-only withdrawal and
  oldest reverse answer map to `TestPassthroughOnlyAnActivePersonMayPublishSilentInboxInput`,
  `TestPassthroughCapturePrecedesTransportAndRetainsOnlyAdmittedEvidence` and
  `TestPassthroughSentFoldsExactWorkingTurnAndAnswersOldestWithoutHint`.
  Native `delivery_state.rs` already-running turn and later-turn refusal map to
  the last test and `TestPassthroughDoesNotFoldIntoTurnThatStartedAfterPreparation`.
  - Handoff. CLI-17 tmux raw transport is in. Next, connect the verified provider prompt to the native new-turn capture association. This depends on the provider activity callback.
- Workspace preview and capture share the read-only discovery facade at zero
  busy timeout. Native `storage/bindings/tests.rs::workspace_projections_match_per_identity_preferences_and_resume_records`
  maps its current identity, binding and preference assertions to
  `TestWorkspaceReadsShareExactCurrentReadOnlyProjection`. The capture and
  preview readers do not hydrate unused retained history or driver documents.
  `TestWorkspaceReadsDoNotProvisionAndRejectOverLimit` pins absent homes and
  the native 1024-identity cap. Native `storage/bindings.rs::builtin_workspace_identities`
  maps to `TestWorkspaceBuiltinReadsOnlyActivePTYBindings` for the built-in
  host filter. Workspace command composition stays with go-4.

- GO2-20: The storage read behind native `api/changes.rs::cursor` and
  `api.rs::changes_cursor_advances_with_writes_and_never_with_reads` maps to
  `TestReadChangeCursorsReadsUsageFirstAndPreservesBothValues`. The storage
  read uses one connection and no write transaction.
  `TestReadChangeCursorsMissingDatabaseReturnsErrorWithoutCreatingIt` covers
  a missing database on a connection opened without creation.
- GO2-20: Native `api/references.rs::resolve` finds the exact historical UUID
  and reports retirement. `TestFindHistoricalIdentityUsesExactUUIDAndReturnsRetirement`
  pins active and retired records, a missing UUID reused as a name, and the
  unchanged cursor after the read.

- [x] GO2-20 request history detail storage. `ports.RequestHistoryReader` reuses
  the job request summary and ShowX response join within one deferred snapshot.
  Native `request_detail`, `history_preview_is_bounded_unicode_while_detail_preserves_exact_text`,
  `history_distinguishes_no_reply_missing_final_expired_prompt_and_unknown_pane_read_state`,
  and `PassthroughCapture::state_at` map to `TestRequestHistoryDetail*`.
  Build `testdata/native_request_history_peer.rs` against main's Rust libraries
  and pass an absolute database path in an empty private directory for native
  prompt, final, metadata and pending-window cases. Native detail performs
  housekeeping before projecting; Go computes expiry without mutating storage.
  Physical housekeeping is tracked separately in GO1-05.
- [x] GO2-20 recent response storage. `ports.RecentResponseReader` maps native
  `storage/responses.rs::recent_responses` and
  `contracts/recent-responses-v1.json` to
  `TestReadRecentResponsesMatchesNativeSharedVector` and
  `TestReadRecentResponsesUsesExactCaptureAssociationsAndCoverage`.
  The read fixes the page, retained request and batch associations, coverage
  and remembered driver in one snapshot. Tests pin the cursor, expiry
  equality, unknown and retired UUIDs, and unchanged Core bytes.
  Go-2 owns the `responses.recent` API projection and unchanged API case.

## go-2 (sys, process, tmux, host, drivers, channel)

- [x] GO1-19 adapter dependency: Native `tmux/input.rs` viewer and rounding tests map to `TestInputActivityMatchesNativeViewerEvidence`; `TestInputActivityReadsOnlyVerifiedBindingSocket` verifies read-only exact socket, binding rejection and typed cleanup failure. Native detached-worker entry and `only_stale_generated_log_files_are_pruned_and_each_pass_is_bounded` map to the process facade plus `TestNewDetachedSessionChangesOnlyTheChild` and `TestPruneDetachedLogsKeepsForeignAndFreshEntries`.
- [x] GO2-19: Port vt100 0.16.2 (MIT, with the vte parser states it needs) as `internal/vt100`, limited to the API tmt uses, and keep the crate's MIT notice. Pins: the PTY supervisor snapshot and capture, and tmt-tui `components/terminal.rs` (18 Rust tests). `TestNativeScreenState` records all nine screen tests from `terminal/tests.rs` as Rust-derived per-cell goldens, including their distinct intermediate states. The first slice matched 700/700 seeded private differential streams for its implemented screen operations. Eight further goldens and 1,100 seeded private differential streams cover editing, styled erasure, scroll ranges, reverse index and origin mode. `TestNativeFormattedScreen` and 1,822 private Rust/Go cases compare formatted state byte for byte. A further 900 seeded CSI/OSC/UTF-8/wide-cell/resize streams matched byte for byte for all 895 native successes. Five streams hit a native panic after clipping a wide cell; `TestExpectedDivergenceOverwritingClippedWideCell` pins the minimized native panic and the live Go replacement. `TestMemberSnapshotAndCaptureUseOrderedNativeScreen` maps snapshot ordering, alternate screen, styled state, bracketed paste and plain capture to the private service. Under mandate `b8b804d0f4`, `TestTerminalFrameNativeCases` and `TestTerminalInputNativeCases` map all 18 native tests by their exact subtest names. The unsupported CapsLock input is represented by the Go key model's unsupported discriminant. No third-party Go emulator.
- [x] GO2-17: Fixed Darwin `TestStdioReadinessAndTransferPreserveFlags` failing when the zero-timeout `poll(2)` returned `EINTR`. The fixture now honors the existing low-level retry contract and never waits for data on the empty-pipe check. Production framed stdio, response input, channel reads and handoff already retry against their original deadlines, matching native `framed_stdio.rs::wait` and `response_input.rs`.
- [x] GO2-01: Native selected-process start reads on Darwin and Linux before the bounded ps fallback. Rust `process/process_info.rs::stopped_and_exited_owned_children_keep_batch_parity` → `TestNativeProcessStartsForLiveStoppedAndGone` and `TestNativeStartTokenMatchesTheBoundedPSFallback`; Linux stat parsing → `TestNativeLinuxStatKeepsTheStartFieldAfterComplexCommand`. Under concurrent test suites, repeated batched ps reads exhausted the swap budget, including the fresh post-swap check. Native reads preserve the persisted token and remove those subprocesses. Each focus ancestry proof also checks both required links from one snapshot (`TestProcessTreeProvesBothSegmentsFromOneSnapshot`), with fresh rechecks and deadlines intact.
  - Replacement observation: native `runtime/evidence.rs::observe_replacement` (ps kept, #7371) per driver (`claude.rs`, `pi.rs`, `agy.rs`; `codex.rs` also requires `observe_host` Independent with the same pid, under a fresh 3 s bound) is `runtime.Observer.ObserveReplacement`. Native `delivery.rs::recover` (talk: gone check, then the preferred harness's replacement, `session.admit` Started over any key, none or a plain program) is `cli/talk_recovery.go` with `storage.RecoverRuntime`. Units: `TestObserveReplacementIsUniqueOnlyOnASnapshotWithNoBadRow`, `TestObserveCodexReplacementRequiresItsOwnIndependentHost`, `TestTalkRecoveryUsesThePreferredDriverOnlyAfterTheIncumbentIsGone`, `TestRecoverRuntime*`; private tmux: `TestObserveReplacementFindsTheOneLiveDriverProcessUnderAPrivatePane`; pairs: `TestTalkRecoversAHandStartedClaudeReplacementMatchesNative`, `TestTalkRecoversAnIndependentPiReplacementMatchesNative`. `complete_binding` (go-3) consumes the same observer.
  - With no proved replacement, named tmux talk records a conclusively gone
    runtime as ended through the exact identity and binding CAS, keeping
    the key and launch owner (native `delivery.rs::recover` and
    `BindingSessionState::record_runtime_lost`). That request queues
    offline with no live input. A later talk can recover a proved
    replacement without replaying the offline request. A failed replacement
    lookup after exact loss still records the loss. Inconclusive checks and
    CAS misses leave recovery as a no-op; a fresh sample decides whether to
    queue offline. The scoped Go checks pin these paths, and the
    unchanged `session-routing.e2e.test.ts` ended-shell case checks both
    requests and their wake states on the real runtimes.
  - Divergence for the final gap review (Ben decides): live talk input screen gate. Native `rust/crates/tmt-adapters/src/host/driver.rs:296` `send` verifies the recorded runtime and types, reading no screen state, for every harness. Go types into Claude, Codex and Gemini only after their screen classifier reports Idle (`go/internal/cli/talk_live.go:236` `driver.Classify(screen)`; `drivers/claude/driver.go:60`, `drivers/codex/driver.go:102`, `drivers/gemini/driver.go:44`), and refuses Busy or an approval prompt. Pi and Agy follow native (no gate). Unchanged until Ben decides.
  - Known parity limit (#7390): verified native walks (caller chain, `MainInPane`, `processText`) compare each link's two reads on the start that Linux rebuilds from `/proc/stat` `btime` on every read, exactly like native `ancestry.rs::verified_native_walk` and `process_info.rs::LinuxClock::read`. A wall-clock step between the two reads can fail such a walk closed (never open). Native moves the comparison to the kernel start ticks under #7390, and Go follows the same rule when it lands.
- [x] GO2-02: Launch a missing exact tmux session detached on the explicitly selected socket. Native `tmux/launch.rs` uses exact `has-session`, `new-window` when present and `new-session -d -P -F` when absent. `host-templates.test.ts` first-window, unrelated-session and empty-input assertions map to `TestLaunchCreatesMissingSessionDetachedWithOneWindow` and `TestLaunchDoesNotRetryAfterProbeOrCommandFailure`. The adapter keeps the existing argv, environment and optional owned-pane recording. CLI-44 covers the separately published launch template.
- [x] GO2-03: Gemini launch preserves discovery from the shared `~/.agents/skills` root. Native `drivers/gemini.rs::locate` and `skill_installation/providers.rs::target_paths_match_the_canonical_provider_locations` specify the root, with no runtime or launch hooks. `TestGeminiLaunchPreservesSharedSkillDiscovery` pins the inherited provider environment, ordinary launch argv, unchanged fixture skill and absence of launch-time publication. Approved setup owns publication.
- [x] GO2-04: Claude Digest continuation output and Stop completion. Verified prompt routing uses the existing writer. Native `runtime/prompt_tests.rs::prompt_hooks_decode_only_submissions_and_encode_their_own_event` (Claude decode cases) → `TestClaudePromptDecodesOnlySubmissions`; the prompt/blocked-Stop boundary in `a_stop_blocked_continuation_stays_open_until_its_own_stop_or_a_prompt` → `TestClaudeDigestPromptUsesExactAdmissionAndLeavesStopSeparate` plus the GO1-13 storage tests. Codec and handoff parity: native `drivers/claude/digest/tests.rs::only_unrecursive_documented_main_stop_claims_and_output_uses_block_reason` and `responses.rs::byte_cap_preserves_scalars_and_line_endings_without_a_marker` → `TestClaudeStopOnlyOffersDigestForDocumentedUnrecursiveMainStop` and `TestClaudeStopBoundsProviderFinalAtScalarBoundary`; `process/handoff.rs` exact/partial/expired output and flag restoration → `TestWriteHandoffPublishesExactBytes`, `TestWriteHandoffDistinguishesBlockedPartialAndExpired` and `TestNonblockingHandoffRestoresOriginalStatusFlags`.
  - Native `digest_hook_command.rs` worker reserve, pinned handoff and exact outcome mapping → `TestClaudeDigestWorkerUsesReservedBudgetAndExactScope`, `TestClaudeDigestWorkerDoesNotRunAfterReserve` and `TestClaudeDigestOnlyCompletePublicationIsDelivered`. Existing-schema capture and verified Stop → `TestClaudeContinuedStopCommitsOnlyThePreparedExactCapture` and GO1-13 storage checks. Native `drivers/claude/digest/tests.rs` settings composition, setup-owned observers, explicit settings and ignored user sources → `TestDigestLaunchAddsOneActivityObserverAndOneScopedStop`, `TestDigestLaunchPreservesSetupObserversAndExplicitSettings`, `TestDigestLaunchRefusesAmbiguousSettingsWithoutReadsOrWrites` and `TestSetupStopObserverRequiresExactSelectedFlavor`. The managed-launch regression `TestPrivateClaudeStopPublishesAndClosesExactContinuation` exercises the native scoped Stop hook from `typescript/test/e2e/run-harness.e2e.test.ts` and the retained-answer boundary from `external_host.rs::a_stop_that_ends_a_digest_continuation_is_admitted_and_keeps_its_response`. It holds SessionStart until foreground admission, delivers one checklist, confirms it on its own Stop and verifies runtime exit.
- [x] GO2-05: Claude leaves user-installed plugins in place. Native `drivers/claude/digest/tests.rs::launches_add_no_plugin_dir_and_keep_the_users_own` → `TestClaudeLaunchesAddNoPluginDirAndKeepTheUsersOwn` (fresh, explicit plugin, resumed with explicit plugin, Stop settings and unchanged fixture files).
- [x] GO2-06: Fresh Claude channel enrollment for a verified binding and launch owner. Remembered Claude channel activation remains under CLI-23.
  - Native `drivers/claude/channel/tests.rs::exact_resume_keeps_session_model_and_creates_a_new_launch_lease` and `a_command_line_that_already_names_a_channel_is_rejected_before_any_side_effect` map to `TestClaudeExactResumePreservesArgumentsAndEnrollsANewGeneration` and `TestClaudeExistingChannelArgumentRefusesBeforeEnrollment`. `TestClaudeLongPathDoesNotFenceAnUnenrolledLaunch` maps native `send_within` returning Unsupported before opening a socket if the enrollment is absent. Standalone CLI helpers are available. `TestClaudeChannelEnrollmentPassesInlineConfigFromSelectedRoot` verifies the native per-launch MCP argv, invocation-root server coordinates, and unchanged provider settings/MCP files. Fresh selection, admission, server dispatch and claimed delivery landed in `a92716d6de`. The unchanged TypeScript durable-reply and never-ready cases are in the parity manifest; both passed independently on main-derived Rust and nativecompat Go, including on the published source. They pin the uncertain wake, retained correlated reply, no paste by name or raw pane, and enrollment/socket/server cleanup.
- [x] GO2-07: Codex managed state-root grant follows explicit launch options and bounded settings/profile evidence from the child environment. Native `drivers/codex/launch_permissions.rs` explicit, ambiguous and prompt cases → `TestCodexManagedGrantTracksExplicitModesAndPromptBoundaries`; private config and replayed profile cases → `TestCodexManagedGrantReadsPrivateSettingsAndSelectedProfile`; managed fresh, exact resume, remote and wrapper cases → `TestCodexManagedFreshResumeAndUnmanagedInvocations`.
- [x] GO2-08: Codex launch preserves provider-owned skill discovery. Native `drivers/codex.rs::CodexLifecycle::prepare_launch` and `prepare_launch_hooks` add process options and observers while leaving the provider environment and skill roots alone. `TestCodexLaunchLeavesSkillDiscoveryToProvider` checks fresh and exact-resume arguments, unchanged fixture skill roots and config, and no launch-time skill publication. Native publication is a separate approved setup action (`skill_installation/setup_plan.rs::publish_missing_core`), tracked in CLI-37.
- [x] GO2-09: Enable Codex invocation hooks through the verified lifecycle and Digest callbacks. The driver decodes native lifecycle transitions, correlated activity and non-continuation Digest Stop eligibility. Native `drivers/codex.rs::a_fork_start_decodes_as_forked_and_unknown_sources_still_refuse`, `runtime/prompt_tests.rs` correlated turns and interrupt/continuation cases, and `drivers/codex/digest.rs::decode` map to `TestCodexLifecycleHookDecodesNativeTransitions`, `TestCodexActivityHookRequiresTurnCorrelation`, and `TestCodexDigestHookAcceptsOnlyUncontinuedStopWithTurn`. Embedded process proof checks the exact current binding, owner, main Codex process and foreground group. `TestEmbeddedCodexHookRequiresExactOwnerAndForeground` and `TestEmbeddedCodexHookRechecksIncarnationsAndPlacement` cover ancestry, changed observations and PID reuse. Native `drivers/codex/caller/tests.rs::shared_host_is_fenced_by_snapshot_ancestry_not_the_marker` and `independent_invocation_preserves_host_verification_even_with_invalid_marker` map to the app-server and independent argv cases in `TestEmbeddedCodexHookRechecksIncarnationsAndPlacement`. Embedded Cleared, Compacted, and Forked use the same typed exact writer. Shared attribution uses the admitted private lease and exact app-server ancestry. Verified TurnStarted and terminal capture use their separate exact writers in both modes.
  - Native `drivers/codex.rs::provider_end_then_start_turns_over_the_same_embedded_process` → `TestPrivateEmbeddedCodexSessionEndThenResume`, with the exact process retained after SessionEnd, a new resumed thread and a stale End that emits the fixed diagnostic without changing state. Early SessionEnd reaches the staged writer through `TestPrepareCodexHookPinsEndToExactThreadAndLaunch`; `TestCommitCodexHookPinsTypedObservationAndPropagatesStorageFailure` verifies the exact typed contract. The same private fixture extends native `an_embedded_compact_names_a_running_launch_owned_unnamed_key` and `a_fork_names_only_an_unnamed_launch_and_never_replaces_a_named_key` with Compact's exact live key, Clear's successor thread, Fork's refusal against another live thread and admission after End, plus final reaped-process settlement. GO1-39 pins the unnamed and provisional writer cases. Managed embedded and owned shared invocations register SessionStart, SessionEnd, UserPromptSubmit, Stop activity, and Interrupt. `TestEmbeddedObserversRegisterOnlyImplementedEvents` pins native override placement, existing definition reuse, and preservation of remote/subcommand launches. The private fakes verify the scoped invocation definitions and the Digest Stop next to setup-owned capture. Native `drivers/codex/digest/tests.rs::setup_is_the_only_observer_and_global_bytes_are_untouched` and `only_unrecursive_main_stop_with_turn_and_session_can_continue` map to the installed Stop checks in both private fixtures and `TestCodexDigestHookAcceptsOnlyUncontinuedStopWithTurn`.
  - Native `drivers/codex/channel_hooks.rs::verified_foreground` maps to `TestSharedCodexHookProvesExactGenerationThreadAndLiveAppServer` (generation, thread, app-server ancestry, PID reuse, and record replacement). `TestPrivateSharedCodexHookKeepsAdmittedForeground` invokes real callback children of the private fake app-server and verifies Clear, Fork refusal, retained key on End, refusal to reopen, and final exact process reap. Shared scopes reach only the owned generation, without reading capability files in callback proof. The owned app-server receives the same native observer definitions without modifying provider config.
  - Native `runtime/prompt_tests.rs` exact Codex turns, main-only interrupt, observed model, and continuation Stop map to the activity sequences in `TestPrivateEmbeddedCodexSessionEndThenResume` and `TestPrivateSharedCodexHookKeepsAdmittedForeground`. They verify Working and Idle, stale turn and subagent refusals, bounded ordinary and continuation finals, and no prompt input capture. `TestCodexStopBoundsFinalAtScalarBoundary` maps native final-text byte bounds and Interrupt's discarded final. The same fixtures exercise the supervised Codex Digest callback, capture before claim, exactly one Stop block, and confirmation by the continuation’s own Stop. Native `digest_hook_command.rs::only_complete_publication_is_delivered` maps to the shared `TestClaudeDigestOnlyCompletePublicationIsDelivered` gate. GO2-18 tracks summary election.
- [x] GO2-10: Compose qualified Codex channel startup and emit the native preflight advisory. Native `drivers/codex/channel/tests.rs::trust_note_is_local_read_only_and_uses_codex_cd_semantics` → `TestCodexPreflightTrustNoteUsesNativeCDAndOnlyReadsLocalSettings`. Native `drivers/codex/attachment/tests.rs::relative_and_absolute_cd_have_one_observable_directory_from_either_spawn_cwd` → `TestCodexSupervisorResolvesRelativeAndAbsoluteCDOnce` (crosses the private supervisor protocol and runs the foreground cwd probe from both directories). The opt-in supervisor API pins the qualified plan and root. Native `drivers/codex/supervisor/tests.rs` fresh-thread candidate, one-time Ready and retained enrollment assertions → `TestCodexFreshLeasePinsOriginalChildAndThreadAfterAdmission` and `TestCodexSupervisorEOFKeepsEnrollmentAndWithdrawalRetiresIt` through the same private supervisor entry point used by its caller. The CLI admission helper forwards the exact lease thread and channel choice in one writer call (`TestAdmitHookLaunchForwardsVerifiedThreadAndChannelInOneWrite`). Fresh CLI enrollment, routing and native advisory presentation landed in 18236e52da. Private fresh round trips with the permanent fake provider (d2929677a4) verified both Go flavors, one queued receipt, a retained reply, and exact lease withdrawal. CLI-28 tracks the foreground signal exit assertion from native `codex-channel.e2e.test.ts`; `TestForegroundExitPreservesCodeAndSignal` pins the process adapter conversion. Enrolled resume remains tracked separately.
  - For the renamed executable in unchanged `codex-channel.e2e.test.ts` (explicit opt-in and Ctrl-C), native `run_command/run.rs` uses the exact owned child through the plain path of `drivers/codex/launch_process.rs::observe`. Native `process/interactive.rs::fast_owned_exit_retains_start_evidence_without_authorizing_delivery` → `TestOwnedExecChildRetainsStartEvidenceWithoutAuthorizingDelivery` and `TestOwnedPSV1KeepsExitingAndStoppedEvidence`. Native `drivers/codex/delivery.rs::enrolled` → the presence assertions in `TestCodexFreshLeasePinsOriginalChildAndThreadAfterAdmission`. CLI composition and the unchanged case are tracked with go-3.
- [x] GO2-11: Codex WebSocket receives the native 256 KiB frame and 1 MiB message caps from `drivers/codex/transport.rs`. `TestCodexReplyFrameAndMessageLimits` exercises exact limits, oversized single and continuation frames, and valid fragmentation. `TestCodexOversizedFrameIsRefusedFromTheHeader` verifies refusal before payload reads.
- [x] GO2-12: Exact invoking tmux client focus and directional pane swap. Ambiguous client claims refuse rather than using activity as an identity proof. Key-job session parity: Rust `tmux/focus.rs::a_key_binding_job_without_a_pane_uses_the_session_in_tmux` → `TestKeyBindingJobUsesTheSessionInTmux`; the pane-less `focus --client` view in `typescript/test/e2e/focus.e2e.test.ts` → the private-client assertion in `TestPrivateFocusAndSwapExactInvokingClient` (CLI scenario owned by go-3). Swap result parity: Rust `swap_uses_exact_ids_and_detaches_without_selecting_or_killing` and `swap_already_beside_and_refusals_have_no_mutating_call`, plus the displaced-pane and already-beside cases in `focus.e2e.test.ts` → the private swap assertions in `TestPrivateFocusAndSwapExactInvokingClient`.
- [x] GO2-13: Bounded discovery and exact marked-pane snapshots.
  - CLI-08 adapter: native `tmux/io_tests.rs::complete_caller_evidence_uses_one_small_query_without_ancestry` → `TestCompleteCallerClaimNeverFallsBackToAncestry`. Native `tmux/caller.rs::resolve` absent-selector default selection without `-S`, partial claims, unique ancestry filter and linked row deduplication → `TestPrivateCallerDiscoveryUsesExactPaneWithoutMarkers` and `TestCallerDiscoveryUsesOnlySelectedDefaultAndOneInventory`. Native `process/ancestry.rs` complete, malformed, duplicate and cyclic-chain cases → `TestCallerAncestryUsesOneBoundedCompleteChain`. Default explicit-target lookup and no retry for a supplied socket map to `TestResolvePaneReturnsObservedSocketFromDefaultRead` and `TestPaneReadsNeverRetryAnExplicitSocketOnDefault`. CLI composition remains under CLI-08.
  - CLI-10 batch probe: native `tmux/mod.rs::probe` and `tmux/evidence.rs::scoped_ids` / `pane_filter` map to `TestProbeBindingsScopesPrivateInventoryAndProvesSelectedAbsence` and `TestProbeBindingsKeepsIncompleteInventoryUnknown`. One bounded read filters the requested exact IDs on the recorded socket, deduplicates compatible linked rows, and proves an empty selected scope with fresh server evidence. Batched native process starts enrich Go's live pane observations. Malformed, truncated, inaccessible or incomplete evidence never proves pane absence. Reconciliation and its storage CAS remain CLI-10. Native live target text uses the selected row’s pane index; `TestPanesKeepsAttachedLinkedRowLocationTogether` keeps the session, window and display index on that same row without another topology read.
- [x] GO2-14: Built-in terminal attach over an admitted PTY connection. Native `attach_command.rs::restoration_turns_off_every_input_mode_a_member_can_turn_on` → exact reset bytes in `TestAttachScreenRestoresNativeModesAfterPartialEnter` and the detach assertion in the private PTY fixture. Native clamp and peer resize assertions in `pty_host/attach.rs::local_resize_is_clamped_and_peer_resize_never_resizes_the_outer_terminal` → `TestAttachAuthenticatesAndDetachesOnTheSameConnection`. `TestAttachReportsChangedLocalClamps` verifies the initial and changed physical size notices for CLI rendering.
- CLI-01 direct Claude and Codex session presence maps `runtime/session_presence/tests.rs::first_party_drivers_look_only_in_their_own_private_tree` and `an_archived_codex_thread_is_doubt_not_gone` to `TestSessionPresenceUsesOnlyExactProviderNames`. The named symlink, linked project and entry/deadline bounds map to `TestSessionPresenceDistinguishesUntrustedEntriesAndBounds`. CLI applies retry and saved-wrapper policy.
- GO1-11 Pi and Antigravity collection use native setup consent and scoped append-only sources. Native `runtime/consumption/tests.rs::pi_reads_assistant_message_and_usage_entries_and_attributes_deltas`, `agy_response_models_override_hook_fallback_and_invalid_explicit_models_stay_unknown` and `the_current_agy_hook_does_not_attribute_historical_baseline_responses` map to `TestPiUsageAttributesAssistantAndUsageDeltas`, `TestAgyUsageExplicitModelOverridesHookFallback` and `TestAgyUsageBaselinesHistoryWithoutHookAttribution`. The source and consent tests use temporary homes and JSONL metadata.
- GO1-11 Claude collection uses native `drivers/claude.rs::sampling_turn` and the shared append-only counter from `runtime/consumption.rs::appended_until`. Native `recorded_claude_groups_count_once_and_hook_replays_do_not_advance` maps to `TestClaudeUsageAppendsGroupsOnceWithoutReplayingHistory`. `TestClaudeUsageCollectorRequiresOwnedSettingsAndScopedLocator` pins consent, the exact process/binding fence and no locator discovery. The collector returns metadata only.
- [x] GO1-11 Claude first source locator: an exact committed and consented post-admission startup seeds the lexical projects locator through `RememberRuntimeUsageSource`. The bounded live worker reads only that locator.
- [x] GO1-11 Claude allowance projection. Native `drivers/claude/allowance.rs::read`
  merges only the selected root's account cache and Core's pushed windows
  after a consented transcript reading. Unreadable config preserves held
  windows; missing config observes no windows. The opaque account is attached
  to the sample after remembered state encoding. Native allowance-only changes
  advance the sequence without adding tokens. `TestClaudeUsageProjectsOnlySelectedAllowanceAndPreservesCounter`
  pins both window winners, repeated and changed allowance, unavailable and
  missing account data, and the remembered-state boundary on a fake home.
- GO1-11 Codex collection maps native `runtime/sampling.rs::source_locator_is_private_relative_and_rejects_escapes` and `codex_discovery_requires_exact_session_and_refuses_ambiguity_and_symlinks` to `TestCodexUsageLocatorRejectsLinksEscapesAndAmbiguity`. Native `runtime/consumption/tests.rs` cumulative, partial, invalid-newest, replacement, optional account metadata and attribution assertions map to `TestCodexUsageCountersKeepExactCursorAndResetOnEvidenceLoss`. `TestCodexUsageCollectionRequiresConsentAndReadableExactSource` covers owned setup/opt-out, the exact endpoint fence, stale runtime, readable no-counter and unreachable source boundaries. The collector emits the existing observation; live family accounting and bounded scheduling compose with that observation, while queued Stop preserves the existing carry.
- Built-in workspace cwd uses native `tmt-sys::process_cwd`. `TestProcessCwdReadsOnlyAnAbsoluteExistingProcessPath` checks the live kernel result. Darwin's `a_directory_needs_the_exact_size_a_terminator_and_utf8` maps to `TestVnodeCwdRequiresExactResponseAndTerminatedPath`; Linux pins deleted-directory refusal in `TestProcessCwdOmitsDeletedDirectory`. The workspace caller owns exact parent and incarnation rechecks.
- CLI-02 exact host terminal delivery maps native `host/external/session.rs::prompt`, staged `input_at` and `host/pty.rs::input` to `TestExternalDeliveryFencesPromptAndPasteAndNeverReplays` and `TestDeliverMemberChecksChannelAndDoesNotSubmitAfterCancel`. Both transports verify the live binding and channel evidence before writes, preserve prompt-only fallback and approval distinctions, and do not submit or replay a canceled paste. CLI owns provider-channel preference and durable settlement.
- CLI-03 external focus maps native `external_host.rs::an_external_focus_reports_the_driver_previous_and_the_server_as_its_client` to `TestExternalFocusCallerReadIsVerifiableAndNeverMovesFocus` and `TestExternalFocusChecksCallerAndExactBoundOrUnboundTarget`. The adapter verifies a caller on the exact approved server, refuses changes before one focus operation, and uses only the driver's same-call previous pane. Interactive built-in focus can reuse the verified attach API.
- CLI-04 external discovery adapts approved path records through native `driver_protocol/process.rs` before the bounded `server` and `snapshot` calls. Native `host/external/tests/through_the_driver/discovery.rs::a_scan_fences_each_pane_with_cores_own_start_tokens` maps to `TestExternalDiscoveryUsesExactSocketAndNativeIncarnations`. `TestExternalDiscoveryRefusesForeignAnswersAndExecutableDrift` and `TestExternalDiscoveryDoesNotRunUnapprovedOrUntrustedDriver` pin whole-answer refusal, missing approval, exact digest and per-call mutation checks. CLI composition requires the native `TMT_DRIVER_CALL` dispatch gate.
- CLI-04 managed companion admission maps native `registry::admitted_read_only` and `native_install::active_companion` to one invocation-local approval snapshot over the active Go managed receipt. Path and receipt digest must match the saved approval. Per-call fingerprint, ownership and digest checks still authorize execution. The companion reader accepts the receipt provenance supported by the Go managed installer. Rust PR receipts remain outside Go's installer scope.
- CLI-25 built-in parent adapter ports `pty/launch.rs::start_member` and `process/detached.rs::start_line`. The private detached-fixture tests `TestStartMemberReturnsExactCommittedBinding`, `TestStartMemberReportsKnownExitAndClearsDiagnostics` and `TestStartMemberDistinguishesPreparationAndUnconfirmedAndKeepsLog` pin the re-entry argv, owned readiness, binding receipt, exit, diagnostic retention and exact cleanup. CLI owns selecting and rendering the launch.
- CLI-24 channel adapter maps native `drivers/codex/recovery/tests.rs` unconfirmed with gone app-server, unrecorded app-server, and preserved links and unknown entries to `TestCodexRecoveryCleansOnlyProvenGenerationFiles`. Live/stopped and unreadable refusal, same-generation evidence drift, and `channel_command.rs::recover` cross-driver precedence map to `TestEnrollmentRecoveryOrderingAndExactSnapshot`. CLI selectors and presentation are owned by go-3.
- [x] GO2-15: Go-owned built-in PTY supervisor and launch lifecycle. Unix PTY allocation, resizing, and controlling-session spawn map native `pty/supervisor.rs` PTY setup and `tmt-sys::spawn_on_terminal` to `TestPTYChildUsesControllingTerminalAndNewSize`. The private socket/lock and single child reaper map `pty_supervisor.rs::the_program_has_a_terminal_of_its_own_and_the_supervisor_keeps_it_until_closed` to `TestMemberSocketAndOwnedChildHaveSeparateLifetimes`. Spawn rollback and unexpected socket preservation are covered by `TestMemberFailedSpawnAndUnexpectedSocketPreserveOwnership`. Peer admission maps native pre-Hello snapshot, wrong-version and full refusals to `TestMemberPeerRefusesInvalidHandshake`; `TestMemberPeerHandshakePreservesPipelinedControl` checks that Welcome preserves the first buffered request. The ordered output drain maps native `the_exit_status_and_the_signal_are_reported` to `TestMemberOutputPrecedesExactExit`, including an exit code that equals the shell encoding of the tested signal. The private service serializes marker CAS, resize, input and ordered output across two clients, and preserves the kept endpoint after exit. Native `every_attached_client_sees_the_output_and_the_exit` maps to `TestMemberServiceSerializesBindingAndTerminalFrames`. Native launcher readiness and the pending wait that ends with the program map to `TestMemberLaunchWaitsForListenerAndExactReadyMarker` and `TestMemberPendingLauncherWaitEndsWithTheProgram`. Native `process/detached.rs::enter` maps to `TestNewDetachedSessionChangesOnlyTheChild`. The ready callback and exact close map socket/reap cleanup to `TestServeMemberRollsBackFailedReadiness` and `TestMemberCloseRepliesBeforeRemovingSocketAndLock`. Native `every_relaunch_kind_starts_a_program_on_the_kept_terminal`, `a_relaunch_is_refused_while_a_program_or_a_shell_runs`, and `a_relaunched_launcher_that_never_binds_leaves_the_member_as_it_was` map to `TestKeptMemberRelaunchRestoresBindingAfterFailedAdmission` and `TestKeptMemberShellDoesNotReplaceBinding`. `TestPTYSlaveReopensWithOriginalTerminalSettings` pins native termios restore. Native `resume_continues_a_paused_member_and_repeating_it_changes_nothing`, `a_stopped_foreground_group_of_its_own_is_paused_while_the_launcher_runs` and `a_relaunched_launcher_that_misses_its_admission_is_hung_up_and_the_member_restored` map to `TestMemberResumeContinuesPausedLauncherAndIsRepeatable`, `TestMemberResumeContinuesSeparateForegroundGroup` and `TestMemberAdmissionTimeoutRestoresKeptBinding`. The sole job owner samples native stop/continue status and signals only while the launcher remains unreaped. Native `Outbox::keep_only_started` and the slow-client eviction wire behavior map to `TestStalledPeerCompletesStartedFrameBeforeEviction`. Native `Connection::await_launch` maps to `TestAwaitMemberLaunchPinsSupervisorAndExactMarker`, `TestAwaitMemberLaunchReturnsKnownExitWithSafeTail` and `TestAwaitMemberLaunchCancellationKeepsMemberRunning`. Native `host/pty.rs::caller` and the marker publication/readiness boundary map to `TestObserveMemberCallerPinsExactOwnedProcess` on a real private terminal. CLI-25 and CLI-47 compose these adapter entry points.

- [x] GO2-16: Codex npm launcher evidence. Native `drivers/codex/launch_process.rs` exact package/script and direct executable cases → `TestNpmSelectedPackageAndRunningScriptMustAgree` and `TestNpmDirectLaunchRemainsDistinctFromUnprovedShim`. Native `runtime/evidence.rs` immediate-child and pinned-incarnation cases → `TestSelectedLauncherMustHaveOneExactImmediateForegroundProvider` and `TestNpmForegroundRechecksExactLauncherAndUniqueImmediateChild`. Separate bounded `comm=` and `args=` reads preserve Darwin's absolute Node path and still reject forged argv (long-path and different-executable cases of the same foreground test). CLI launch and exit composition is tracked in CLI-01.

- GO1-42 provider callbacks: Claude and Codex publish the exact prepared
  capture through the finite queue. Native `provider_hook_command.rs`
  queue classification and refused Interrupt map to
  `TestPreparedProviderCaptureReplaysOnlyUnavailableQueue`. Queued
  admission accepts committed or duplicate even if worker startup
  fails. An existing receipt decides Recorded, and Unknown never
  authorizes replay. Only a missing or incompatible pre-append queue
  takes the same event to direct capture. The native `observe`
  pre-snapshot drain and the identity-scoped Digest handoff map to
  `TestPreparedProviderCaptureQueuesOnceAndDrainsByIdentity`. The
  private Claude and embedded/shared Codex fixtures wait for durable
  queue completion before asserting the same finals, phases, refusals,
  continuation confirmation, and reaped runtime. Usage follow-up is
  tracked separately in GO1-43.
  - [x] Initial queue validation SELECT preparation follows
    `storage/hook_queue.rs:383-388`. A prepare error, including BUSY,
    marks the queue unavailable before enqueue. Stop uses the existing
    direct capture and Digest ingest treats the queue as unavailable.
    Thin: no native pair possible without injecting the lock during
    SQLite prepare. `TestHookQueuePrepareBusyAllowsOneDirectCapture`
    injects BUSY at that boundary and checks one main receipt and final,
    idempotent replay, and no queue row. Write-time validation retains
    the original error. `TestLateClaudeFinalLeavesNewerBoundPassthroughOpen`
    drains the older queued final into its original batch without idling
    or settling the newer prompt (`hook_queue/capture.rs:926-943,1033-1076`).
    `TestHookPublicationPreservesRecordedAndUnknownWithoutSpawning` checks
    that an attempted append with unobservable publication never reaches
    the direct writer (`provider_hook_command.rs:567-575,612-616`).
- GO1-43 queued Claude and Codex usage: native
  `provider_hook_command.rs::flush_capture_follow_up` uses the durable
  Stop fence and consent before bounded turn metadata. Native Claude
  `turn_observation` and Codex `turn_state_with_family` read only the
  supplied admitted project/session transcript. Their Go readers reuse
  the metadata and counter decoders, without endpoint/process probes or
  a fallback to live discovery. `TestClaudeQueuedUsageUsesOnlyConsentedStopMetadata`
  and `TestCodexQueuedUsageRequiresTheAdmittedStopSource` pin no consent,
  exact preserved fence, a consented gap, real counter values and fake
  message text excluded from the result. Native Pi and Antigravity
  `turn_observation` source selection maps to
  `TestPiQueuedUsageUsesNewestExactFallbackWithoutMessageText` and
  `TestAgyQueuedUsageUsesCanonicalSessionWithoutMessageText`. With no
  supplied path, Pi selects the newest exact session file and Antigravity
  uses the canonical session transcript. Neither fallback publishes a
  locator. The finite worker composition is tracked separately in GO1-43.
- [x] GO2-18: Native Digest Stop summary election. After a full item fits, the existing exact-launch writer tries the incoming count-only summary and then the full checklist in one transaction (`storage/digest_hook.rs::claim_digest_for_launch` → `TestStopDigestLaunchClaimElectsSummaryBeforeFittedFull`). The fitted gate remains `TestClaimMeasuresThreadRootAndRefusesOversizeFirstItemForStop`. Private Claude, embedded Codex and shared Codex Stop tests passed on the integrated writer.

- CLI-02 pane-input parity: `delivery.PaneInputText` shares native
  `driver.rs::pane_input_text` across host callers. `TestPaneInputText`
  maps the ASCII bang, nested bracketed-paste marker and untouched
  escape cases. Tmux uses the conversion internally. CLI-02 can
  apply the helper for PTY and external pane transports.

- [x] #7001 Digest follow-up. The API keeps the due/pending gate and then checks held count and `DigestHeldWakes` before readiness, matching native `digest.rs::flush`. `TestDigestAPIClaimsExactHeldRequestAndFlushRefusesOffline` pins quiet-only `not_idle` for both readiness modes, unchanged cursors and pending state, and a later turn-boundary claim that includes the final. `TestDigestClosingAndQueuedWakeBoundaryMatchesNative` pairs one shared closing after two replyable items, no closing for a result-only checklist, the full 2,048-byte UTF-8 wake and the scoped pointer at 2,049 bytes (hosted runs 47705564059 and 47706050888).
  - Reply notice parity: native `delivery/notices.rs::a_reply_preview_is_the_first_non_empty_line_cut_at_sixty_characters` and `batch_aligns_unicode_columns_and_only_a_row_without_a_body_names_its_result` map to `TestReplyNoticeUsesFirstNonEmptyLine` and `TestReplyNoticeBatchAlignsUnicodeColumns`. The complete Digest result keeps the request ID and shares the checklist data marker (`TestClaimIncludesFullReplyUnderOneDataMarker`). All five hosted regressions passed unchanged in the private paired harness (three `reply-batching.e2e.test.ts` and two `session-routing.e2e.test.ts`).

- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): Go's generic channel
  reads and writers require owner-only 0700 directories and 0600 records
  (`adapters/channel/record.go`), and its generic pane evidence requires a
  canonical process-start token before observing the recorded PID
  (`adapters/channel/evidence.go`). Native Claude passive notice evidence reads
  bounded regular records without those mode or token-form filters
  (`drivers/claude/channel.rs:734–825,1094–1113`). Go matches that passive
  evidence for reply notices only. A plain timestamp never proves a live match.

- [x] GO2-22: SessionStart context output for every provider. Native
  `provider_hook_command.rs::observe_bound_lifecycle_event` prints the
  runtime's `encode_context` (hookSpecificOutput SessionStart
  additionalContext for Claude, Codex and Pi via `runtime/hook_protocol.rs`,
  Agy via `drivers/agy.rs`) of the bound caller context, and `unbound_text`
  for an unmarked unbound caller. Owner go-2 (12-01).
  - Bound context: `hook_context.go` `encodeHookContext` (native
    `CONTEXT_LIMIT` 4096) and `verifiedContextText` (native
    `context_command::render_verified`, sharing `tmt context`'s document,
    with `add_compaction_reminder` after a Codex compaction), printed only
    after a committed starting callback whose binding verifies before and
    after rendering. Paired `TestClaudeSessionStartContextMatchesNative`,
    `TestCodexSessionStartContextMatchesNative` (start, resume, compact) and
    the Pi traces in `TestIndependentPi*` compare `__hook` stdout with native
    byte for byte (identity ID normalized); each fails when the encoder
    prints nothing.
  - Unbound hint: `unboundStartContext` is native `Caller::Unbound{marked:
    false}` for a starting callback outside any launch scope whose own
    provider is the pane's single main process (`MainInPane`, plus Claude's
    `CLAUDE_PID`) in an unmarked pane with no stored binding. Paired
    `TestUnboundProviderSessionStartHintMatchesNative` (fixture
    `fakehookcaller`, a provider started by hand after a fixture-owned
    `name` records the private server, as native `claude-hooks.e2e` does)
    prints the hint for Claude, Codex and Pi on both runtimes and fails
    without the branch; `TestUnboundSessionStartMatchesNative` (same
    recorded server, no provider process) prints no hint on both and fails
    when the provider check is skipped.
  - Hook caller snapshot: `callerSelector.observeHook` is native
    `observe_pane_snapshot_with` (10 ms step until the hook deadline,
    retrying only a missing pane or a tmux non-zero exit,
    `tmux.IsCommandExit`), used by the Claude, Codex, Pi and unbound
    callbacks; `TestHookCallerSnapshotRetriesLikeNative` pins success after
    missing snapshots, the deadline end and an immediate non-retryable end.
    Open defect (go-2, next; reclassified from flake 12-01): it has failed in
    three gates under full-suite load, once per provider (Go Codex empty, Go
    Claude empty, then Go Pi `{}` with the lifecycle error line in the
    default run of 98d4b13593). The test now exports TMT_HOOK_DEBUG=1 and
    probes the pane whenever the hint is missing, so the next red shows a
    spent budget or a failed probe. If the budget, check native under the same
    load; if both fail, give the test a load-independent setup, never a looser
    assertion. Findings and fixes (go-2, 12-01): unloaded callbacks take
    60-85 ms (Go) and 73-231 ms (native), so the 1.8 s budget has ~20x
    headroom; the reds fit a caller probe failing under load instead. Fixed
    to native: (1) `tmux.IsCommandFailure` is native `TmuxFailure::Command`
    (tmux/mod.rs run: any runner failure, including a spent per-command
    deadline, and a non-zero exit), so a tmux command timing out under load
    is retried until the hook deadline instead of failing at once; (2)
    `runtime` `queryPS` runs within the caller's deadline like native
    process/ps.rs `query_ps` (the 1 s bound now applies only to an unbounded
    caller); (3) an unscoped starting callback whose claimed pane cannot be
    proved prints native's failure output for every provider
    (provider_hook_command.rs Err), while one with no pane to observe stays
    silent (Caller::Unobserved), pinned by
    `TestUnboundCallerFailureOutputMatchesNative`; (4) Pi reuses its caller
    observation for the unbound check, one resolution as native. The fake
    caller records each callback's wall time. Root cause (12-01, found with a
    temporary branch trace, since removed): the test published `event-1`
    with a direct write, and the fake caller, polling for the name, could
    read it empty or partial under load, so the callback got no start event
    (Go Claude: "not an unscoped start" in 9.8 ms). Every runtime would miss
    it. Fixed in the fixture: `publishFixtureFile` writes a temporary file
    and renames it, here and in the independent Pi pair's `send` (likely
    also the GO1-48 native error line). Resolved; reopen only on a new red.
    Sweep of the other fixtures: polled content is already published
    atomically (fakehookcaller and fakepi outputs, Codex hook outputs, the
    channel queue); two direct writes stay on purpose: fakeprovider
    `shared-hook-error` (failure-only, read only for its message, so a
    partial read can truncate a message but never flip a result) and fakepi's
    session `.jsonl` (the provider's own incremental file, which tmt must
    read as a real Pi writes it). Earlier record: `TestUnboundProviderSessionStartHintMatchesNative` once
    printed `lifecycle context unavailable` for Go Codex in go-1's rebased
    full gate (12-01). Hypothesis: a transient caller probe failure under
    load, which Go did not retry before `observeHook`. It recurred once for
    Go Claude (empty stdout) in go-2's 12-01 gate after `observeHook`, so the
    snapshot retry is not the whole cause; on an empty hint the test now logs
    an independent probe of the same pane (tmux pane fields and processes).
    Rule: rerun once; a second failure is a real defect.
    Tracked flake: `TestManagedPiReplacedByIndependentPiMatchesNative`
    (GO1-47) once saw native refuse the independent replacement (binding
    still ended with the managed session) during go-2's 12-01 race gate under
    full-suite load; Go admitted it. Rerun 8/8 pass under race. Failures now
    log every fake Pi hook output (`*.done`) so the next red names native's
    refusal. Same one-rerun rule. Cause: Go lacked native's callback budget
    margins, now ported in `hook_budget.go`: the work deadline is
    `provider_hook_command.rs::execute` BUDGET (2000 ms, or the Codex channel's
    `MAXIMUM_HOOK_WORK_DURATION` 1500 ms) from the top of the callback (native `execute` line 57, after argument parsing) less the 200 ms
    parent reserve (line 84); a lifecycle commit is refused when less than
    100 ms remain (`commit_observation`, line 2964); context rendering gets the
    work deadline less 200 ms (1943, 2613); a result after the work deadline
    is discarded for native's failure output (empty hook output, `{}` for Pi,
    the lifecycle error line unless a decoded turn ended, and `hook budget
    spent.` first under `TMT_HOOK_DEBUG=1` only when the deadline passed).
    `TestHookWorkDeadlineMatchesNative`, `TestHookCommitReserveMatchesNative`,
    `TestHookBudgetSpentOutputMatchesNative`,
    `TestHookBudgetSpentTurnEndIsSilentLikeNative` and
    `TestHookCommitRefusalIsNotBudgetSpentLikeNative` use fixed clocks. Native
    accepts no budget override for the provider-facing callback (only its
    internal worker's), so there is no paired forced refusal; unit tests only.
    Native runs the work in a supervised worker subprocess; Go keeps it in
    process with the same deadlines.
    Tracked flake: `TestIndependentPiPromptAndActivityMatchNative` (GO1-48)
    once saw native print the lifecycle error at its last step during go-2's
    12-01 race gate under full-suite load while Go succeeded; native's worker
    subprocess and debug build run slower than Go's in-process callback, so
    under heavy load native can spend its budget first. Rerun 3/3 pass under
    race. Same one-rerun rule.
  - Agy startup and saved-session rebinding are covered under CLI-29.
    Callback stderr diagnostics still differ for unverified callers.
- [x] GO2-21: Native Pi `__hook` lifecycle, activity and capture.
  Handoff: independent lifecycle, exact replacement, UI activity, before-agent prompt admission and supplied final capture are wired. Managed tmux proof e1e94d74af, private bridge 09eab8f267 and CLI direct admission fa3daaa9c1 passed paired startup and exit. Built-in PTY callbacks reuse authenticated member evidence under CLI-25. Provider context output for Pi is ported under GO2-22. Legacy final fallback is tracked separately below.
  Resume: `preparePiResume` is native `PiRuntime::resume` plus
  `resume_settings` (`--session <uuid>`, `--model` only for a concrete
  model, preset env, inherited channel choice). Storage admits a remembered
  Pi in mode `default` (`drivers/pi.rs` resume), begins its pending intent
  (`run.rs` `mark_resume_pending`) and `admitPlainPi` keys the remembered
  session and records Resumed (`admission.rs` `admit_foreground`,
  `admitted_key`, `admit_launched`); the CLI treats a resumed Pi as its
  direct foreground. `ProbeSessionPresence` ports `pi.rs`
  `session_presence` (`agent_dir`, `find_session_file`, `probe_exact`).
  `TestPiResumeProjectsTheConcreteModelLikeNative` pairs concrete, placeholder
  and missing-transcript resumes with native; storage cases are
  `TestPiResumeIntentBeginsLikeAnyHarness`,
  `TestPiResumeAdmissionRecordsResumedLikeNative`,
  `TestPiResumeRefusesAnotherSessionLikeNative` and the `pi mode` refusal;
  `TestPiSessionPresenceMatchesNative` covers the agent-dir and tilde cases.
  Intentional difference: native `find_session_file` lists the sessions
  root and each project directory without a bound; Go stops at
  `sessionPresenceEntries` (16,384) entries per listing and reports Unknown
  above it, the same bound as the Claude and Codex presence probes.
  `drivers/pi.rs::hooks_decode_lifecycle_and_activity_and_transcript_usage`
  maps to `TestPiHookLifecycleAndActivity` and the existing usage tests.
  `prompt_text_and_settled_final_text_respect_bounds_abort_and_tool_turns`
  maps to `TestPiHookPromptAndSettledFinal`.
  `placeholder_models_are_rejected_and_omitted_on_resume` decoder cases map
  to `TestPiHookOmitsPlaceholderModels`. `TestPiHookPinsWireBounds` pins
  the native payload cap and opaque provider-session validation. Native
  `drivers/pi/caller.rs::command_tail` and `is_rpc_tail` map to
  `TestPiHookClassifiesIndependentAndRPCCommands`.
  `runtime/evidence.rs::observe_main_in_pane` and the binding proof map
  to `TestPiHookRequiresExactBindingAndNamedLiveAncestor`, including
  drift, RPC ancestry, and PID reuse refusals. The independent callback
  uses one frozen `ReadPiHookTarget` and the existing `ObservePiHook`
  CAS. `TestObservePiIncumbentRequiresExactLiveness` maps native
  `ProcessObservation::matches` and the `PiObservation::propose`
  liveness input. The paired private fake Pi fixture accepted exact start
  and End, refused live replacement before End, then admitted both an
  ended-but-live incumbent replacement and a gone incumbent replacement.
  The candidate is rechecked after reading the incumbent; replacement
  submits neither owner nor startup-input evidence.
  Admitted independent UI prompt events use `ObservePiActivity` with the
  same exact binding and runtime proof. The paired fixture matched waiting,
  working and idle, and preserved state across a stale session, unpaired
  end and standalone model selection. `TestPiUIActivityKeepsMainPromptAndCaptureSeparate`
  maps native prompt and settled-event routing so the UI events never supply
  a turn ID or write prompt/final capture.
  Independent `before_agent_start` reuses the frozen binding and exact
  running Pi proof for `ObservePiPrompt`. The paired native and nativecompat
  fake Pi fixture drove the original callback through a private tmux pane
  and compared Working state, batch replacement and keep ownership after
  absent, empty, ordinary and keep-prefixed prompts. Invalid configuration
  leaves the turn unkept, and a stale session leaves the same rows intact.
  This maps native `provider_hook_command.rs::commit_observation_on_storage`
  and `drivers/pi.rs::decode_prompt_text`; GO1-48 lists the durable row pins.
  Independent `agent_settled` uses the same exact running proof and frozen
  capture selection, then native queue publication with no provider turn ID
  or continuation. The paired private fake Pi fixture matched the retained
  final once, stale-session refusal, and no final after an interrupt or a
  textless settlement. `TestPiSettledCaptureKeepsNativeAuthorityAndActivityOnly`
  maps the native full, activity-only and interrupt capture flags. Consented
  usage goes to the queued collector.
  Managed callbacks reuse the same named Pi proof and recheck the precise
  launcher incarnation on the callback-to-pane chain before forwarding the
  launch scope's startup input separately from the decoded StartupReady.
  The private composed CLI fixture selected native Idle only for empty
  prompt launches, retained the startup suppression for an initial prompt,
  and refused a forged launcher start before admitting an exact late
  startup. `TestPiHookRequiresExactBindingAndNamedLiveAncestor` covers the
  managed principal and its stale and out-of-tree refusals.
  Pi launch preparation reuses the single shipped renderer with
  `PiLifecycle::startup_input` and `prepare_launch_with_runner` semantics.
  `TestManagedPiLaunchUsesPrivateBridgeAndNativeStartupEvidence` and
  `TestManagedPiVersionGatesNativeReadinessFloor` pin both bridge variants,
  private placement, the version floor and insertion before the delimiter.
  The CLI owner composes the adapter with the exact environment scope and
  pending intent before spawning Pi.

- [x] GO2-21 Pi legacy transcript-final fallback. Native `observe_turn`
  and `PiLifecycle::turn_observation` read a final only for an authorized
  Stop with explicit Pi usage consent and no supplied final. The Pi adapter
  uses the supplied session path or the native exact-session lookup and
  reuses the no-follow 1 MiB tail and scalar-safe 16 KiB final cap.
  `TestPiLegacyFinalReadsOnlyTheNewestAssistantInTheBoundedSource` maps
  native tool-only or empty records, transcript path refusal and tail
  boundaries. `TestPiSettledCaptureReadsLegacyFinalOnlyWithConsent` checks
  the existing capture input for supplied, unconsented, activity-only and
  interrupted Stops. Optional usage remains in the existing follow-up.

- [x] GO2-20: Milestone D, unchanged Rust Ops board on nativecompat Go.
  Both runtimes advertise the same 76 operation names. The final operation,
  `extensions.uses`, maps native `api/extensions.rs` and
  `native_install/{uses,receipt}.rs` to the read-only installation adapter.
  Run `go/internal/adapters/api/testdata/native_extension_uses_wire.py` with
  the main-derived Rust and nativecompat Go binaries. It compares strict
  input faults, undeclared uses, missing links, prerelease version ordering,
  available and damaged installations, and verifies unchanged private roots.
  `TestAPIExtensionUsesStatesMatchNative` is that comparison as a hosted
  pair: on a hand-laid managed release under the fixture home's `.local`
  (nothing is installed) it asks for a use whose extension is absent,
  current, older than the minimum, edited after its receipt, without its
  command link, linked with nothing behind it, without a current release
  and with a release that has no receipt, for an undeclared feature, for a
  caller without an installation and for a caller whose own payload was
  edited; each answer is an exact document with its hint, equal on both
  arms, and the prefix is unchanged after every answer.
  The default prefix has one owner, `install.DefaultInstallPrefix`, used by
  every extension command (`extension ls` and its non-default test
  included) and by `extensions.uses`, and its home is `invoke.HomeDir`: Rust's
  `std::env::home_dir` on Unix, which takes an EMPTY `HOME` as unset and
  reads the account's home (`library/std/src/sys/paths/unix.rs` at 1.97.0).
  Go took a present but empty `HOME` as the home, so an extension command
  without `--prefix` used `<working directory>/.local`, install included.
  `TestHomeDirTreatsAnEmptyHomeAsUnset` holds present, empty and absent.
  - [x] Ported with the audit of the remaining `invoke.UserHomeDir`
    callers (see that item): every other default below the home went
    through Go's `os.UserHomeDir`, which FAILS
    for an empty or unset `HOME` where native's `home_dir` reads the
    account's home. The readers of `HOME`
    itself (binding list, Herdr and Codex settings, workspace restore, the
    API's terminal directory) are native's direct readers too and refuse a
    path that is not absolute.
  - [x] macOS, a static build (core-opus; measured, not read): with
    `HOME` unset or empty `invoke.HomeDir` returns the account's home, as
    native's `home_dir` (getpwuid_r). A probe of the same call,
    `user.LookupId(uid)`, built with the repository's toolchain (go1.27.4
    darwin/arm64) and `CGO_ENABLED=0` and run under `env -i` and with
    `HOME=` found a non-empty absolute home both times: on darwin
    `os/user` asks libSystem without cgo. An earlier line here said a
    static build has no user database on macOS; that is true only of a
    build with the pure-Go user lookup tag, which reads `/etc/passwd`
    alone ("unknown userid" in the same probe). No build sets it, and
    `TestNoBuildSetsThePureGoUserLookup` (archtest) keeps it so. A darwin
    binary cross-built on Linux takes the same path by how Go links
    darwin; that half is not measured. Under the private test guard the
    account's home is never read.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): Linux static
    build, `HOME` unset or empty, an account that exists only through
    NSS (LDAP, sssd, systemd-homed). Go's `os/user` without cgo reads
    `/etc/passwd` alone and refuses with native's sentence; native's
    `home_dir` asks libc (getpwuid_r), which asks the name service, and
    resolves. A local account is found on both. Not measured on Linux:
    from `os/user`'s documented behaviour without cgo. A port without
    cgo would cost a bounded `getent passwd <uid>` child at the one
    place `accountHomeDir` reads the account; not ported.
  Rerun `native_forms_wire.py` with those binaries and the same main-derived
  `tmt-ops` binary for the scoped and unscoped board. Both rendered Digest
  and Orchestration and exited 0, and all 13 form outcomes matched.
  At `7cd27fdb69`, the same main-derived `tmt-ops` binary ran through public
  `tmt ops ui` dispatch against both Core binaries. Each run had a private
  HOME, TMT_HOME, XDG config/cache and exact private tmux socket. The fixture
  created a saved `worker`, a `squad-parity` room and its membership using
  public commands. Native rendered the worker, Digest and settled
  Orchestration, then quit with status 0. Go rendered the opening frame and
  `API_INPUT_INVALID`; navigating to Digest did not produce its view. In the
  paired `ui --squad parity` run, native rendered the worker and quit with
  status 0, while Go refused with status 1 before terminal admission.
  - **Startup and refresh.** `rooms.roster` is the first scoped-launch blocker.
    `extensions/tmt-ops/rust/tmt-ops/src/squad.rs::resolve_launch` sends the
    exact room and `metadataPrefix`. The same request returns the room and
    worker on Rust and `API_INPUT_INVALID` on the comparison build. The
    Go endpoint now uses one existing read snapshot with exact UUID/name
    selection, ordered effective members, literal metadata prefix and status.
    The native one-read and selection assertions from
    `storage/room_roster/tests.rs` map to
    `TestOpsRosterProjectsEffectiveMembersAndLiteralPrefix`.
    `TestOpsRosterRejectsInvalidInputBeforeOpeningStorage` pins the
    `api.rs` roster decoder. Five private main/nativecompat wire cases matched
    exit status and JSON after normalizing fixture UUIDs. Go composes the CLI
    settings loader for `user.identity` and `user.person`. Paired wire checks
    cover config-first failure, read-only null, first creation, repeat,
    configured-person readback and the real-UID fallback. The read-only
    `ReadConfiguredPerson` lookup is shared with Pi prompt attribution.
    `changes.cursor`
    reads usage first, then the general change cursor, on the same SQLite
    connection. `TestOpsChangeCursorExposesBothCountersWithoutWriting` and
    `TestOpsChangeCursorRejectsInvalidInputBeforeStorage` map the native
    stable-read and strict empty-input assertions. `config show`,
    `storage.root` and NDJSON session transport answered.
    With all four startup endpoints wired, the private paired scoped and
    unscoped board runs rendered the fixture roster, Digest and Orchestration,
    then quit with status 0 on both CLIs. The first stable checklist difference
    was `0 todo` on Rust versus `— todo` on Go. Go now exposes
    `references.resolve` using the existing read transaction and exact
    historical UUID lookups. `TestOpsReferencesProjectsExactActiveRetiredAndMissing`
    and `TestOpsReferencesRejectsInvalidInputBeforeStorage` map the native
    reference assertions for active, retired, missing, empty and invalid
    results, including the combined 256 limit. Paired wire checks also
    preserve duplicates, input order and the change cursor. The private
    paired scoped and unscoped boards settled on `0 todo`, rendered Digest
    and Orchestration, and exited 0 on both CLIs.
  - **People and workspace API.** `rooms.write` and `rooms.retire` share
    the CLI room repository, with native attribution, bounds, fault codes
    and conditional revisions. Run
    `go/internal/adapters/api/testdata/native_room_write_wire.py` with the
    main-derived Rust and nativecompat Go binaries to compare successful,
    stale, missing and replay responses and verify unchanged change cursors.
    The unchanged native room API case in the parity manifest checks the
    shared CLI read and rejection of an unattributed write.
    `identity.meta.apply` shares the bounded CLI decoder and metadata
    transaction. A conflict returns exit 5 with the current values of
    all mismatched keys. `identity.rename` shares the CLI name-owner check
    and writer, with UUID and expected-name selection in one transaction.
    The unchanged rename, metadata and ordered-session cases in the
    parity manifest pin the API outcomes and unchanged state on refusal.
    `identities.status` reads retained identities and stored status in one
    snapshot, then observes verified panes and exact runtime incarnations
    within one host budget. It shares the stored passthrough gate with
    `dispatch.create`. Run
    `go/internal/adapters/api/testdata/native_identity_status_wire.py`
    with the main-derived Rust and nativecompat Go binaries to compare
    live waiting, marker drift, stale status, retired and missing UUIDs
    and unchanged change cursors on a private socket.
    `identity.stop` and `identity.remove` select the exact active UUID
    and previewed name before any host operation. They share the CLI
    one-TERM path and exact retirement writer. Stop rechecks remembered
    coordinates and host evidence at the writer and preserves the native
    signalled flag on refusals. An intentional built-in stop advances an
    existing protected recovery baseline via the production path mirrored
    from native `workspace::forget_builtin_member`. Run
    `go/internal/adapters/api/testdata/native_identity_action_wire.py`
    with the main-derived Rust and nativecompat Go binaries. It checks
    refusal before effects, exactly one private TERM, kept-pane rendering,
    stale previews, shared-runtime refusal and removal replay.
    On a successful bound stop with close, or after exact retirement
    commits in API remove or CLI rm, the advisory auxiliary cleanup closes
    only the verified owner's terminals. It leaves the primary outcome
    intact and returns sorted `terminalsLeft` only when sockets remain.
    The same paired fixture checks plain and unbound stop, name conflict,
    forced CLI removal, an unrelated owner, and refusing peers.
    Native `identity.remove` ends with `close_kept_terminal` and clears an
      active marker through the binding's own host; Go `removeIdentityAPI`
      does both (`pty.CloseRemovedMember`, the shared writer's supervisor
      clear), paired by `TestAPIRemoveKeptBuiltinMemberMatchesNative`.
    `identityHooks.register`, `identityHooks.pending`,
    `identityHooks.attempt` and `identityHooks.ack` share the retirement
    writer and exact consumer, identity UUID and reference coordinates.
    The unchanged native consumer-scope case is in the parity manifest.
    Run `go/internal/adapters/api/testdata/native_identity_hooks_wire.py`
    with the main-derived Rust and nativecompat Go binaries to compare
    page order and total, retirement promotion, fault responses, and
    no-write reads and replays.
  - **Conversation and unread API.** Handoff: `responses.recent`, `requests.show`,
    kept replies, forms and dispatch creation are wired. Native
    `requests/history.rs` backs recipient and room history, originator results
    and the metadata-only answers page. Room history carries the scoped
    change position and bounded count. Results and answers order by their
    respective submission and settlement times with the native UUID tie-break.
    The unchanged `api.test.ts` originator-results case verifies filtered
    pagination, metadata-only answers, direction-control neutralization and
    state preservation. `TestRoomHistoryChangePositionCountsRetainedRows`
    pins the room cursor floor and `TestRequestAnswersMergesFinalsAndCapturedTurns`
    adds the captured-turn merge.
    The configured person's conversation uses native `conversation_sql`
    and `conversation_counts`: one indexed seek per direction, no room rows,
    scoped positions and keep state. Run
    `go/internal/adapters/api/testdata/native_conversation_wire.py` with the
    main-derived Rust and nativecompat Go binaries. It pairs active, retired
    and missing members, keep states, positions and no-write paging on a private
    native-created database. `requests.ack` uses the same exact revision
    writer as `x ack`. It settles items in input order and reports revision
    conflicts from the writer snapshot. The unchanged native answers-and-ack
    case and `TestOpsRequestAckSettlesMixedBatchInOrder` pin the results.
    `requests.sendNow` invokes the same CLI release, claim, guarded delivery
    and settlement pipeline with an exact request UUID. Run
    `go/internal/adapters/api/testdata/native_send_now_wire.py` against the
    main-derived Rust and nativecompat Go binaries for exact faults, a single
    private paste and replay. The Pi receipt window is tracked in CLI-02.
    `responses.timeline` uses the native capture-entry sequence and `ce_` cursor.
    It reads retained input and replies, final responses, failures, coverage
    and bounded acknowledgment keys from one deferred snapshot. The unchanged
    TypeScript timeline case pins commit order and read-only paging. Run
    `go/internal/adapters/api/testdata/native_response_timeline_wire.py` against
    the main-derived Rust and nativecompat Go binaries for all entry kinds,
    scalar-safe body truncation, capture availability and key limits.
    `notes.read` uses the exact active identity lookup and native saved-ID,
    no-follow and 1 MiB rules. Native `notes/tests.rs` read, identity and path
    assertions map to `TestOpsNotesReadRequiresSavedIdentityAndNeverInitializes`
    and `TestOpsNotesReadRejectsLinksInvalidTextAndOversize`. Nine paired
    wire cases matched on separate private roots, including exact content
    and inode preservation, invalid input, missing identity/notebook,
    invalid UTF-8, oversize, symlink and FIFO refusal.
    `responses.recent` maps native `api/responses.rs` and
    `contracts/recent-responses-v1.json` through
    `TestOpsRecentResponsesDecoderMatchesNativeBounds`,
    `TestOpsRecentResponsesProjectsNativeResource`, and
    `TestOpsRecentResponsesShowsExactCaptureAvailability`. Sixteen paired
    wire cases matched paging, expired coverage, optional capture, unknown
    identities and refusal frames. Each API read preserved the stored
    response rows and change cursor.
    `requests.show` uses `RequestHistoryReader`, the existing exact
    request summary and final join, with no writes. Ten paired private cases
    map native `request_history.rs::decode_history_request`,
    `item_document` and `encode_history_detail`: retained Unicode and NUL,
    independent prompt/final expiry, historical keep, elapsed and answered
    passthrough, missing request and strict input. The fixture used an
    already-scrubbed native database for expired rows and checked unchanged
    rows and change cursor around the API reads.
    `keptReplies.list/show/remove` use the existing configured-person
    lookup and the typed `KeptReplyStore` from `23d33191c5`.
    `TestOpsKeptReplyDecoderMatchesNativeBounds` and
    `TestOpsKeptChecksInputAndConfigBeforeOpeningStorage` map native
    `api/requests.rs::decode_kept` and config-first owner resolution.
    The paired fixture at `go/internal/adapters/api/testdata/native_kept_reply_wire.py`
    takes the main-derived Rust and nativecompat Go binaries. It seeds and
    clones a private native SQLite database with a direct final, two pins
    on a captured response, a terminal pin and another owner's request.
    Fourteen paired cases pin the ordered excerpt/cursor, request precedence,
    exact-owner admission, foreign no-write refusal and last-pin cleanup.
    The verified implementation landed at `5c883445c5`; the temporary
    backup branch was deleted after delivery.
    `forms.list` and `forms.answer` use the existing schema 091/095.
    `TestProviderFormsOrderScopeAndMarkSentOnce` maps native
    `storage/provider_forms.rs` bound reads, oldest-first tie ordering,
    one-shot sent mark, and no replay. `TestOpsFormAnswersMatchNativeCheckedShape`
    maps `api/forms.rs::answers_are_checked_into_the_shape_the_key_plans_take`.
    `TestProviderFormsUseNativeClaudeKeyPlan` ports the captured 2.1.325
    manual approval and question key vectors. The API reuses recorded
    Waiting-period evidence and the freshly proved tmux pane. The sent
    writer runs before the first key. Confirmation follows the provider's
    Waiting-period change, without a second writer or replay.
    Run `go/internal/adapters/api/testdata/native_forms_wire.py` with the
    main-derived Rust, nativecompat Go and unchanged native Ops binaries.
    The private fixture compares public form JSON and faults, exact
    sent-before-key evidence, native confirmation and timeout, no duplicate
    keys, and scoped/unscoped Ops board navigation and clean exit. Go
    Antigravity provider-hook form recording is on CLI-29, separate from these storage
    operations and API parity on native-recorded forms.
    `dispatch.create` maps native `api/dispatch.rs`, `storage/dispatch.rs` and
    `dispatch/wake.rs`. It shares the ledger with Room, Jobs and MCP and hands
    only newly queued direct or roster requests to the verified wake path.
    Run `go/internal/adapters/api/testdata/native_dispatch_wire.py` with the
    main-derived Rust and nativecompat Go binaries. The paired private test
    covers strict input, normalized audience, originator and mode digests,
    exact recovery and replay, keep and parent fences, and captured inline,
    pointer and passthrough input on a private socket.
  - **Usage and tool inventory.** Handoff: `drivers.models` is implemented.
    Coordinate remaining consumption changes/limits and skill inventory and
    mutations with the usage and installation owners.
    The model list maps native `api/drivers.rs`, `api.rs` empty-input
    admission and `drivers/codex/models.rs`. Run
    `go/internal/adapters/api/testdata/native_driver_models_wire.py` with the
    main-derived Rust and nativecompat Go binaries to compare the four
    driver records, ordered Codex cache choices and bounded fallback, plus
    invalid input. The fixture uses fake homes and asserts no storage writes.
    `TestLaunchModelsUsesOnlyListedSlugsInCacheOrder` pins native cache
    order, visibility, deduplication and malformed fallback.
    `skills.list` uses the active identity, exact binding and remembered
    harness from one snapshot, then reuses scoped tmux, PTY and external
    pane proofs for project directories. The native `runtime/skills.rs`
    stat recipe returns unchanged without reading any skill front matter.
    Unknown and unsupported drivers see only TMT's published sources.
    An identity with no current entry (unknown or retired) answers
    TMT-only roots with a null driver even when a driver is remembered
    for it, as native `api/agent_skills.rs` roots :64-71: go-1 confirms
    `ReadSkillTarget` returns a nil driver there (`storage/identities.go`
    :68-69 excludes retired rows, `storage/resume.go` :139-147 returns
    before the remembered harness is read).
    Run `go/internal/adapters/api/testdata/native_skills_inventory_wire.py`
    with the main-derived Rust and nativecompat Go binaries. It compares
    exact stamps and ordered roots, owner fallback, no-follow behavior,
    strict input and the live and changed-marker states on a private socket.
    `skills.install` and `skills.remove` follow native `api/skills.rs`
    and `skill_installation/owned.rs`. Consent gates the installer before
    identity storage or filesystem effects. The installer stages bounded
    content-addressed files, then commits owner intent before link publication.
    The inventory reads the same owner ledger. Force backs up unmanaged
    entries without following their links. Removal checks exact ownership and
    keeps changed targets. Neither operation edits provider settings.
    The three unchanged `test/native/api.test.ts` cases in the parity
    manifest cover consent, conflicts, force backups and selected removal.
    Run `go/internal/adapters/api/testdata/native_owned_skills_wire.py`
    with the main-derived Rust and nativecompat Go binaries to match four
    private publication roots, exact ledger bytes, content digests, replay
    and removal. The fixture checks that settings and identity storage stay
    untouched.
    `TestOwnedSkillForceBacksUpTheLinkAndRemovalKeepsChangedEntries`
    also pins a foreign link, a changed source and a linked ledger in a
    private provider home.
  - **Terminal and command API.** `pane.screen` now reads the exact verified
    live pane. Native `api/pane.rs` resource, UTF-8 cap and absent-binding
    assertions map to `TestOpsPaneScreenMatchesContract` and
    `TestOpsPaneScreenDistinguishesMissingIdentityAndNoPane`. Native
    `tmux/transport.rs::screen_on` maps to
    `TestVisibleScreenReadsAttributesWithoutHistoryAndRejectsPartial`;
    the paired private tmux wire run matches live ANSI bytes and missing,
    offline and changed-marker faults. Private PTY capture and scoped
    external snapshots are pinned by
    `TestReadMemberScreenRequiresExactPrivateBinding` and
    `TestExternalPaneScreenUsesExactSnapshotAndNoHistory`.
    `terminal.stream` reads the member state on the same exact verified PTY
    connection. `terminal.resume` checks capabilities before the resume
    control on that connection. Native `api/terminal.rs` canonical UUID,
    absent-binding and resource tests map to
    `TestOpsTerminalMemberRejectsInvalidAndUnavailableIdentity` and
    `TestOpsTerminalStreamNamesExactSocketAndPane`. Twelve paired wire
    decode and refusal cases match. `TestTerminalStateAndResumeUseExactPrivateMember`
    pins the real paused-to-running transition, no effect on a wrong binding,
    repeatability and retained exit status on a private PTY. For CLI-02
    channel delivery, `TerminalState.Probe` carries the same authenticated
    marker and observed starts. The test requires a live pane incarnation
    for the running program, no live pane incarnation for an ended member
    or kept shell, and no probe after refusal.
    The kept portion of `terminal.relaunch` now verifies the exact member
    and uses capabilities, one relaunch control and the admission wait on
    the same connection. `TestRelaunchTerminalRequiresExactKeptMemberAndKeepsKnownExit`
    and `TestRelaunchTerminalWaitsForSuccessorBinding` map the native
    `host/pty.rs::relaunch` refusal, shell start, launcher exit and committed
    successor branches. The public operation reuses the verified kept member
    or starts a replacement in its recorded workspace folder after proving
    the old endpoint lost. `MemberCallerEvidence.Relaunching` exposes the
    transitional view only to the exact launcher. `TestObserveMemberCallerPinsExactOwnedProcess`
    verifies that scope and rechecks before wait and publication.
    `TestOpsTerminalRelaunchRequiresExactIdentityAndKnownKind` and
    `TestOpsTerminalRelaunchRetainsBoundedFailureTail` map the native
    `api/terminal.rs` assertions. Twelve paired private wire cases matched,
    including same-supervisor kept resume, a kept login shell, replacement
    in the recorded folder after supervisor loss, and a missing-folder
    refusal. Every private endpoint closed. The paired scoped and unscoped
    Ops boards rendered Agents, Digest and Orchestration and exited 0.
    `shell.run` verifies the fresh tmux or built-in member cwd and uses the
    shared 120-second, 65,536-byte shell runner. Framed EOF cancels and reaps
    the shell without allocating a keep result. From `go/`, run
    `python3 internal/adapters/api/testdata/native_shell_run_wire.py "$NATIVE_TMT" "$GO_TMT"`
    for paired cwd, exit/signal, truncation, lossy output, spawn refusal,
    marker drift, repeat frames, cancellation and the registry comparison.
    Hidden `__pty-serve --terminal-owner` serves a private auxiliary
    terminal with native owner and detail replies, guarded one-shot shell
    submission and explicit close. Native `pty::tests`
    covers publish refusal, exact owner mismatch and closure after shell or
    owner exit. The matching Go assertions are
    `TestAuxiliarySupervisorFencesRunAndSettlesClose` and
    `TestAuxiliarySupervisorClosesOnReusedOwnerOrShellExit`.
    From `go/`, rerun
    `python3 internal/adapters/pty/testdata/native_auxiliary_supervisor.py "$NATIVE_TMT" "$GO_TMT"`
    with the main-derived native executable and a nativecompat Go build.
    The fixture checks the hidden launch, isolated shell environment, launch
    cwd, exact wire replies, command delivery and confirmed socket cleanup.
    `terminal.open` and both forms of `terminal.list` reuse the private
    socket and native per-member open lock. Single-member calls require
    fresh binding evidence. Batch reads filter stored bindings in one
    snapshot and query all auxiliary supervisors under one 500 ms deadline.
    `TestListAuxiliarySharesOneDeadlineAcrossUnresponsiveSockets`
    pins the shared scan deadline. From `go/`, rerun
    `python3 internal/adapters/api/testdata/native_terminal_auxiliary_wire.py "$NATIVE_TMT" "$GO_TMT"`.
    On one private tmux member, it compares launch cwd, unknown and unbound
    identities, the ID in unconfirmed open, the cap under concurrent native
    and Go opens, exact single and batched list bytes and socket cleanup.
    `terminal.close` uses the private peer and its busy state before sending
    one close, then confirms socket removal. It works without opening storage.
    `terminal.run` uses the fresh member proof and the supervisor's exact
    owner and foreground checks. A lost run reply is uncertain and cannot
    retry. The same paired fixture confirms mixed-runtime submission bytes,
    idle and forced close, busy refusal with no input, old capability refusal,
    stale and ended results, and one frame on a lost reply.
    `TestAuxiliarySupervisorFencesRunAndSettlesClose` exercises these adapter
    entry points against the real private Go supervisor. Owner-scoped
    stop and remove share one five-second budget across scan and close.
    `TestCloseOwnedAuxiliariesReportsStalledPeersInOrder` pins one close
    attempt on each exact peer and the sorted unresolved socket IDs.
    `terminal.saved.openShell` serves a standalone `saved_` endpoint. It
    reserves the shell ID before spawn, then publishes the authenticated
    supervisor PID and start. Open and remove share the native operation
    lock outside SQLite. Remove verifies the exact revision and lease,
    refuses a busy shell without force, and confirms the process is gone
    before deleting the result. A held supervisor lock or uncertain start
    retains the row and raw output. `TestSavedShellWritersRequireExactLeaseAndRevision`
    covers the stale writer fences. The paired saved-terminal fixture
    below covers lost startup, held lock, adoption, repeat attach, busy
    refusal and confirmed forced removal.
    `terminal.saved.list/get` use the exact native metadata/output reader.
    Native `api/shell.rs::decode_saved` and `output_document` map to
    `TestOpsSavedTerminalReadsRequireExactInputAndReturnEmptyOrMissing`
    and `TestOpsSavedTerminalPlacementAndNullableFields`. Both public
    binaries read the same native-written private database and return
    matching empty, ordered, exact-output and refusal responses, including
    malformed UTF-8. Reads leave the change cursor fixed.
    `terminal.saved.move` shares native's exact revision and available-parent
    checks in one immediate write. An unchanged raw placement retains its
    revision and change cursor. `TestMoveSavedTerminalPreservesOutputAndNoOpRevision`
    covers that boundary. From `go/` run
    `python3 internal/adapters/api/testdata/native_saved_terminal_wire.py "$NATIVE_TMT" "$GO_TMT"`
    for paired placement, typed refusals, raw rows and cursor parity.
    `terminal.command.target` joins the exact scoped host cwd to binding
    marker and current pane incarnation. It does not truncate the cwd for
    display. Native `api/shell.rs::member_target` and directory refusal map
    to `TestObserveCommandDirectoryUsesExactMarkerAndWholePath` and
    `TestOpsCommandTargetRefusesUnavailableDirectoryAndInvalidInput`.
    Paired private tmux requests matched exact live directory, missing,
    offline and changed-marker cases.
    `terminal.command.run` supports local, exact member, and saved targets. The
    native `api/shell.rs::execute_saved` dedicated-session and single-run gates
    map to `TestOpsRunCommandStreamsOnceAndKeepsExactFinalOutput`. Native
    `api.rs::decode` authority maps to
    `TestOpsRunCommandRejectsUntrustedEnvelopeAuthority`. Remote keeps
    the unchanged Rust `admission::scope` exclusion and
    `session/cloud.rs::message_policy` refusal. The existing
    `admission::tests::every_scoped_operation_has_an_explicit_class` passed.
    Native `process.rs::run_shell_in_interrupt` cwd, argv/env and shared
    output bounds map to the `TestRunShell` cases. Deadline and disconnect
    tests observe both exact group members before cleanup and prove the
    owning shell reaped and no live descendant. The Unix socket peek
    test pins non-consuming EOF detection. Paired public wire tests
    match admission, final bytes, sanitized progress, one-run refusal,
    65,536-byte truncation and signal versus exit. An additional pair
    matches exact member execution and cwd, binding, and incarnation
    drift refusals with no command effects.
    Native `api/shell.rs::execute_saved` and
    `api_command.rs::Response::with_keep_reply_tag` map to
    `TestOpsCommandKeepOwnsExactRunAndRawOutput` and
    `TestOpsCommandKeepPreservesReplyTagOnStaleSchema`. Saved reruns preflight the
    revision before starting, a keep uses only the exact session-owned run
    result, and exact replay returns the originally kept metadata. Refused
    keeps retain the pending result. Twelve paired native wire cases cover
    success and refusal frames, explicit zero reply tags, a tagged stale-schema
    exit, revision checks, the 65th-save refusal, and output reread from both
    private databases.
    `capabilities` matches native command order, including `room` and
    `notes`, and retains NDJSON session framing with
    `terminalCommandOutput: true`.
    `TestServerDiscoveryAndVersionFaultCreateNoState` maps the native
    `api.rs::capabilities` fields and their no-state discovery path.
    Four paired private Ops runs checked these fields, then rendered
    Agents, Digest and Orchestration in scoped and unscoped modes and
    exited zero on both binaries.
  - **CLI launch and recovery.** `host templates --json` differed on the same
    empty fixture. Native tmux launch wraps the command, keeps a shell and
    publishes the opened marker. The Go template omits that wrapper and
    marker. Built-in launch also requires the complete native template and
    PTY entry points (CLI-25, CLI-44, CLI-47). Remaining board paths rely on
    discovery + guarded `add --expect/--identity` (CLI-04, CLI-05), external
    and built-in `focus` (CLI-03), `resume --move` and tool switching
    (CLI-01), and workspace restore (CLI-34). These paths were identified
    from the board callers and existing port items. They were outside the
    private startup run.
  - **Companions and comparison boundary.** Board commands include
    `digest status`, `digest global`, `digest usage report`,
    `colab open` and `remote open --open`. No companion other than Ops was
    installed in either test PATH. Those commands need paired companion
    evidence. The comparison used no browser or provider process. Seed
    reads `ls`, `ls --room`, `room show`, `identity show` and the offline
    `whoami` refusal matched after normalizing fixture UUIDs and paths.
    No production paths or board fixtures were changed.
- First-use server ID race (#6938): native `tmux/mod.rs` ensure_server_id_on
  (:454-506) treats a set-only-if-unset that fails with an exit code as
  another initializer winning, reads the option back once and uses the
  winner's ID when valid; a cleanup failure, a denied socket or an invalid
  readback still refuse. `Client.EnsureServerID`, the bind's entry
  (`cli/binding_mutation.go` bind) and the direct talk's, now takes that
  branch as `SnapshotPane` already did; before, the loser of two first
  commands on a server answered "Could not verify the identity binding."
  `TestTwoFirstCommandsAgreeOnOneServerID` forces the race on one fake server
  option, `TestSnapshotServerIDReadsBackCompletedInitialization` pins every
  refusal through the same entry, and `TestTwoFirstBindsOnAFreshServerMatchNative`
  is the both-arm pair in a private tmux server. Hosted witness: TypeScript
  `claude-channel.e2e` 'a direct dispatch to an opted-in session uses the
  channel, or reports it unavailable, never paste', which starts two workers
  together. Open, owner go-2: `EnsureServerIDForPane` (guarded add) still
  returns a failed guarded set as is; its set runs inside an if-shell pane
  guard, so a lost race and a failed guard need telling apart first.

- Passive skill drift: native `skill_reminder.rs` eligible_for_drift and
  present(Outcome::None) plus `skill_installation/drift.rs`
  inspect_local_drift / `owned.rs` owned_drift map to
  `install.InspectLocalDrift` (read-only; the refresh managed-link rule) and
  the cli `driftEligible` table, checked after a successful human command on
  a terminal stdin and stderr. `TestInspectLocalDriftMatchesNativeReadOnlyScan`
  and `TestDriftEligibilityMatchesNative` pin them; the unchanged
  `skill-reminder.e2e.test.ts` case is the native pair. `extension
  install|upgrade|rm` are native ExtensionInstall and reach the same
  postamble; Go dispatches them before root resolution, so their return
  passes through `presentPostamble` (cli.go), which only reads the root
  from the environment. Drift after them is pinned by the table unit only:
  the private pair has no terminal.
- Listing with an unreachable recorded server: native `Tmux::probe`
  (tmux/mod.rs:644-654) turns a failed scoped probe into an error only for
  a cleanup failure or a denied socket; otherwise the recorded server is
  dead (ESRCH) or unknown, and `list_presence` keeps its rows. Go failed
  the whole `ls` with RECONCILIATION_FAILED. `tmux.ProbeFailureIsUnknown`
  applies native's rule on the listing path only (`listRows`); the other
  `ProbeBindings` callers keep their error.
  `TestFailedScopedProbeIsUnknownUnlessCleanupFailed` pins the rule. The
  `multi-server.e2e` 'fails closed with bounded probing…' cases pass their
  `ls` assertion (:259) with it on the Go arm (run 47787569836) and then
  stopped at :291; both are selected and pass on the Go arm since run
  48337357945 (12-10). The record of that stop: `check` and `talk` to the member
  on the unreachable server lack native `target.rs` recipient_failure's
  suggestion (:171-197, "Restore access to the <host> server at '<socket>'
  and retry this command."). Two halves, both needed before the rows are
  selected. Open, owner core-opus: talk refuses only at send time
  (`talk_live.go` liveDriverForInput), after the request is stored, where
  native refuses at preparation through target resolution; the row
  requires an unchanged durable state (:298). The helper
  `recipientEndpointFailure` with native's three cases comes with that
  port. `check`'s named-member branch (`check.go` checkTmuxMember) calls
  that helper for a probe that returned an error (native `target.rs`
  resolve_identity :147-153, recipient_failure :167-196): the command's
  text, the suggestion naming the server, and TMUX_PERMISSION_DENIED for a
  confirmed socket denial (`binding_error.rs` socket_failure). The
  denial's confirmation is a stat and a dial, no tmux command. Units:
  `TestCheckOfAMemberWhosePaneIsGoneReconcilesLikeNative`, two rows with
  the socket file present and one with no socket while the recorded server
  process lives (native's text on every platform: `current_snapshot` fails
  the command, `tmux/binding.rs` :279-285, with no look at that process;
  the row names its server process, since a fixed PID is a live process on
  a macOS runner and none on Linux). `check` has its own observation, as
  native (`Client.ObserveBindings`, the commands and count of
  `ProbeBindings`): a failed command is the error whatever became of the
  socket or the recorded server process, so the no-socket rows with the
  process alive and gone both print native's text. Rows that cannot be
  read are an `*tmux.EvidenceError` from that observation, with native's
  sentence (`evidence.rs` server :71-97, parse_snapshot :105-160) and the
  same suggestion, whatever became of the server process: "tmux server
  evidence is empty." (a first row under four fields), "tmux endpoint
  snapshot contains inconsistent server evidence." (server id, PID or start
  not valid, rows that disagree on the server, a row short of its fields),
  "… incomplete pane evidence." (pane id or pane PID), "… conflicting pane
  evidence." (one pane listed twice with different fields); checked in
  native's order, server first. `talk <name>` takes the same observation
  for its resolution (`talk_recovery.go` talkRecipientObservation; the
  status reads keep the probe, as native `delivery::status`), so a
  recipient whose rows cannot be read while its server lives is refused
  before anything is stored, as `resolve_identity` :147-153; Go used to go
  on, store the request, claim its wake and then, by the recipient's
  session, fail at the send with its own sentence, hand the paste to the
  binding's own re-proof, or (a reading, not proven) deliver through a
  Codex or Claude channel that does not observe the pane. Units:
  `TestCheckOfAMemberWhosePaneIsGoneReconcilesLikeNative`,
  `TestTalkResolutionRefusesWhatItCannotObserve`. Open, owner go-2: (a)
  refusals of Go's parser that native's does not make keep Go's fixed
  sentence in `check` and are no error in talk's resolution: a row of
  another socket or outside the scope (native compares after parsing),
  a server start that is not a number (native asks only that it is not
  empty, :79-83), more fields than the format has, bytes that are not
  UTF-8, and Go's own row escapes; the sentence is chosen from the decoded
  fields by what native accepts, never by Go's own admission (core-codex's
  read); (b) Go only: with no
  tmux client talk's resolution proves nothing and goes on
  (`TestTalkResolutionWithoutATmuxClientProvesNothing`); native has no such
  state; (c) native's window-index refusal (:125-127) has no counterpart
  on this path, whose listing does not read the window; (d) [x] marked raw-pane Talk, ported by Ben's decision 12-08.
  Native routes a pane with no active binding as unbound regardless of its
  marker (`target.rs` :95-113, `binding/observation.rs` :217-257,
  `talk_command/preparation.rs` :262-266). Go reconciles a stale binding
  and takes the raw route for either form of retained marker.
  `TestTalkToAMarkedUnboundPaneMatchesNative` requires equal documents,
  one durable pane request, removal of the stale binding, and the fake's
  reply to the exact prompt on both arms. Go still fences the raw paste
  against a change to the server, pane process or observed marker.
  A bind can publish its marker before activation (`binding/operations.rs`
  :728-756, :783-790). Both raw routes can therefore send if a binding
  activates under the same observed marker after resolution. Native's
  raw refresh finds the pane by ID (`target.rs` :199-208, :234-251), and
  its raw send never reads storage (`talk_command.rs` :564-573,
  `host.rs` :1276-1288).
  (e) the both-arm hidden-socket pair has had no run.
  The message is native's host error text (`binding_error.rs`
  endpoint_failure :35-40; for tmux `tmux/mod.rs` Display :228-266,
  "Could not execute tmux operation (tmux exit N | ETIMEDOUT | …)."), in
  place of Go's fixed sentence; a both-arm pair on the hidden-socket case
  compares the whole failure document. Separate finding, open, owner go-2
  to scope: a member whose pane is gone gets RECONCILIATION_FAILED exit 1
  from Go's `check` (ProbeBinding answers Unknown without an error) where
  native reconciles the binding as lost and answers NAME_NOT_FOUND exit 3.
  Divergence for the final gap review (Ben decides): native's failed-probe
  arm is probe_death (tmux/mod.rs:640, :653, :675, :835-843), Dead on ESRCH
  for the recorded server PID alone and Unknown otherwise. Go's probe
  (`adapters/tmux/binding.go` probeBindingsOnly) reports Dead only when the
  socket file is gone as well, so on this path a failed probe whose
  recorded PID is gone is Dead in native `ls` (the row is reconciled as
  lost) and Unknown in Go (the row is kept). The Go guard protects a
  binding whose server is alive but whose PID this process cannot see
  (another PID namespace, a container) from being detached or retired
  while its socket is still there.
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): a raw focus
  target carrying a marker with no stored binding returns
  `FOCUS_CHANGED` in Go. Native resolves it as an unbound pane and takes
  plain focus (`target.rs` :95-113, `binding/observation.rs` :235-255,
  `focus_command.rs` :168-187). The raw-pane rows of
  `TestFocusTmuxCommandsAgainstNative` use unmarked panes.
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): plain focus by
  name in Go rereads the binding by endpoint after the first probe
  (`cli/focus.go` `plainFocusTarget`) and refuses if the stored entry
  changed. Native reconciles during identity presence
  (`target.rs` :135-158, `binding/observation.rs` :292-316), then checks
  host presence before the action (`focus_command.rs` :189-198,
  `host/driver.rs` :346-368). Go's extra read is in storage and issues no
  tmux command.
- Reservation conflict on the target pane: native `binding/operations.rs`
  reserve (:519-543) reports a reservation of the pane that appeared since
  the observation, or whose publisher is alive, as PaneAlreadyBound
  (PANE_ALREADY_BOUND, status 5); `reserveBinding` reported it as
  RECONCILIATION_FAILED. The pane's reservation and its publisher are now
  observed before the write and compared inside it.
  `TestReserveRefusesAPaneAnotherBindIsPublishing` pins the three cases;
  the `publication-race.e2e` 'serializes … on the same pane' cases are the
  native pair.
- Dead publisher's reservation (#6938): native reserve
  (binding/operations.rs:540-569) finishes a stale reservation (lease
  expired, or publisher Gone, stale_reservation :355-370) and lets the bind
  proceed: the pane's own when the pane has no marker or exactly that
  reservation's marker, and one of the same identity for another pane; a
  live identity reservation elsewhere, a failed finish and a reservation
  that changed since the observation are Unverified. `reserveBinding`
  observes the identity's reservation with the pane's before the write and
  finishes both inside it (the marker case stays with orphanRecovery).
  `TestReserveRecoversADeadPublishersReservation` pins the five cases on the
  real store; `TestBindRecoversADeadPublishersReservationLikeNative` is the
  nativecompat pair (stale row seeded in each arm's store, `name` in a
  private tmux pane). The recovery needs a caller that read the pane's
  marker with the target (`bindingSelection.markerRead`): the tmux bind and
  the guarded tmux and external adds (guardedOwner refuses a fenced marker
  without a matching orphan claim). Open, owner go-2: the remembered bind
  (`hook_remembered_bind.go` bindRememberedPane reads no marker) and the
  built-in run (`run_pty.go` continues with a marker and a nil orphan) still
  refuse an unexpired dead publisher's reservation (RECONCILIATION_FAILED).
- Required caller budget (#4260): native `tmux/mod.rs` REQUIRED_CALLER_TIMEOUT
  and caller_pane_required (:49-66, :401-422) map to
  `tmux.RequiredCallerTimeout`, `Client.DiscoverRequiredCaller` and
  `tmux.ErrCallerBudget`. For `name`, `whoami`, `unbind` and `ls --here` the
  one command that checks a supplied TMUX and TMUX_PANE gets 5 s, not the
  1 s of every other tmux command, and running out of it is
  RECONCILIATION_FAILED 'tmux did not answer within 5 s while checking the
  caller pane (ETIMEDOUT).', never PANE_NOT_FOUND.
  `TestRequiredCallerCheckReportsItsBudget`,
  `TestOnlyTheRequiredCallerCheckLeavesTheOneSecondBound` (every other tmux
  command keeps the 1 s process bound) and
  `TestRequiredCallerBudgetIsNotAMissingPane` pin the bound and the mapping;
  the unchanged `native/caller-pane-budget.test.ts` cases are the native
  pair. Open: native gives an external host's driver the same budget for
  the same commands and reports 'Host driver <name> did not answer within
  N s while checking the caller pane' (host.rs:353, :436, :703-731, #6926);
  Go's external caller check has no such report yet.
- Herdr driver hint: native `skill_reminder.rs` eligible_for_driver_hint,
  driver_hint and present_driver_hint (:93-187) map to the cli
  `driverHintEligible` table, `driverHint` and `presentDriverHint`; native
  `hint_cadence.rs` due_today maps to `runtime.HintDueToday` over
  `hints.json` (serde_json's bytes: the file is shared with native on one
  root). It runs at native main.rs:206-214's position, whatever the exit
  status, and replaces the passive drift line when shown.
  `TestHintShowsOnceADayForEachPlace`,
  `TestUnreadableOrFullHintStateStillShowsTheHint` and
  `TestDriverHintEligibilityMatchesNative` pin the parts;
  `TestHerdrDriverHintCadenceIsSharedWithNative` runs every writer/reader
  pair of Go and native on one root (same hint, same silence, same bytes).
  The only TypeScript case with the hint, `native/herdr.test.ts` 'binds,
  lists, renames, unbinds and removes identities, and loses them with the
  server', needs a real Herdr and the pre-#1082 build. `extension
  install|upgrade|rm` show the hint through `presentPostamble`, whatever
  their status; the pair's rows are a removal of nothing, an upgrade of a
  product that is not installed and a local-archive install, each silent
  the second time. Outside a Herdr pane the postamble writes nothing
  (native `skill_reminder.rs` present_driver_hint returns before its paths
  are discovered, :166-177).
  While the default root waits for its managed move from the former
  default the postamble prints and records nothing (`rootCutoverPending`,
  the read-only `home.PlanNativeRootCutover`;
  `TestExtensionPostambleStaysSilentBeforeTheRootCutover`): a recorded hint
  would create the destination before the move.
  - [x] `extension rm` and the default root's move (go-2, run 47847123845):
    native discovers its paths before the removal reads or writes anything
    (`extension_install_command.rs` Uninstall :503). Go's removal resolved
    the root without that discovery, so with the implicit default root, a
    former `tmux-team` root holding a database and no current root it
    exited 0 and created the current root (`skill-install.lock`,
    `skill-owners.json`), after which discovery refuses to initialize it.
    It now takes the path every other command takes
    (`activatedWorkerRoot`). What a user in that state sees: from a
    managed release the root is moved first and the removal proceeds; from
    an unmanaged executable `extension rm` no longer answers "was not
    installed" but refuses, exit 1, with "Refusing to move Core data
    directory … from an unmanaged executable … Run the managed release or
    set TMT_HOME to an isolated directory", and nothing is created.
    `TestAbsentExtensionCommandsBeforeTheDefaultRootCutover` pins both
    arms to native's rows (listed in `test/parity/pair-evidence.txt`).
    With an explicit `TMT_HOME` both arms create the root on a removal of
    an absent product (go-4, run 47846592515: parity; native's directory
    is 0755, Go's 0700). `extension upgrade` of an absent product creates
    nothing on either arm.
  - [x] The three other places in `cli/extension_install_entry.go` that
    took the root with `adapterRoot` (go-4). Rows in the same world
    (implicit default root, former `tmux-team` root with a database, no
    current root, unmanaged executable), one fresh world per command and
    arm, from a private archive: `TestExtensionInstallPathsBeforeTheDefaultRootCutover`
    (listed in `test/parity/pair-evidence.txt`): all three rows equal on
    both arms in run 47883895107.
    `extension install <product> --skills`: Go exited 0, created the
    current root (`skill-assets/`, `skill-install.lock`,
    `skill-owners.json`) and published the skill, after which discovery
    refuses to initialize the root. It now discovers first, as native
    (`extension_install_command.rs` :339 `refuse_split_roots`, `skills.rs`
    `global_dir` :18-22): from an unmanaged executable it refuses, exit 1,
    with the same "Refusing to move Core data directory …" and creates
    nothing, not even the prefix; from a managed release the root moves
    first.
    An upgrade's skill refresh (`refreshExtensionSkills`) takes the same
    discovery (`skills.rs` `settle_publication` :166); a refusal is the
    publication's warning, not the upgrade's failure. Thin: an upgrade
    needs a published release, so no both-arm row reaches it; by reading.
    `extension install` without `--skills` never takes the root on either
    arm and wrote nothing outside the prefix before or after.
    Remote replaced by a newer Remote: native probes the replaced release
    with `/usr/bin/env TMT_EXECUTABLE=<core>` and the caller's own
    environment and discovers nothing (`native_install/post_upgrade.rs`
    `invoke`). Go computed the root without writing, but handed the child
    `TMT_HOME=<default root>` even when the caller had none, which names
    the not yet moved destination as an explicit root. The merged build
    now leaves `TMT_HOME` to the caller for that probe and its restart
    (`install/extension_remote_status.go` `remoteUpgradeEnvironment`); the
    row records what the child received. The isolated flavor is unchanged.
  - [x] Closed on present proof (Ben 12-09, final gap review, #6938): [proof] An upgrade's skill refresh while the default root waits for its
    move has no both-arm row: an upgrade needs a published release. Go's
    discovery there is by reading native (`skills.rs` :166) only.
  - [x] Native reads the release's skills before it discovers the root in
    `settle_publication` (`skills.rs` :151-152, then :166); Go discovered
    first, so with an unreadable release and a refused discovery at once
    it gave the other warning, and with only the release unreadable it
    had already taken the root. Ported (go-4; port (4) of the four kept
    under the freeze; cli read by go-2): `refreshSkillsInOrder` reads the
    release first (`WithActiveSkills`), answers
    `EXTENSION_INSTALLATION_INVALID` through `releaseSkillsFailure` and
    discovers nothing. `TestSkillRefreshReadsTheReleaseBeforeItDiscoversTheRootAsNative`
    holds the order with stand-ins for the three steps, red first; no
    both-arm row reaches an upgrade's refresh.
  - [x] The managed-executable side of these rows (go-4):
    `TestManagedExtensionInstallMovesTheDefaultRootFirst`, hosted-only,
    listed in `test/parity/pair-evidence.txt`. Each arm installs its own
    binary as a managed release with `__native-install` into a private
    prefix in the same world, then runs `extension install ops --skills`
    from it; the row keeps both steps: status and streams, whether the
    current root exists after each step (where the root moved), where the
    former database's bytes are, and the paths under HOME outside the two
    prefixes. Written, not yet run: open until its run is green.
- TS rows not runnable on the Go arm (LD_PRELOAD gate vs CGO-free static
  binary): `run-harness.e2e.test.ts` 'defers immediate terminal suspension
  until launch storage releases its close lock' (:1075) and 'retains a child
  stopped before admission as Unknown and refuses a duplicate launch'
  (:1138) wait on `fixtures/sqlite-close-gate.c`, a gcc-built libc
  interposer that a static Go binary using modernc SQLite never loads. The
  behavior has Go proof instead: :1075 (no database descriptor held by an
  admitted run, before or while suspended) is to map to
  `TestRunSuspendedHoldsNoStorageMatchesNative` (Linux, both arms), which
  found the Go arm's admitted run still holding the database (run
  47761473743); it lands with the production fix from branch
  go-2/suspend-holder (on go-3/bound-preset); :1138
  maps to go-3's CLI-27 units `TestStoppedLaunchKeepsExactOwnershipAsUnknown`
  (storage, record_stopped_launch's row against native's admission tests)
  and `TestStoppedObservationAdmitsOnlyTheExactStoppedChild` (cli, a Stopped
  observation through the new dispatch); a Ctrl-Z pair would race native's
  single observation. Test-technique
  note for the final review (lead 12-07), not a behavior divergence.

- [x] `check <name>` of a member bound on tmux reconciles like native
  (go-2; `cli/check.go` checkTmuxMember; native `target.rs`
  resolve_identity, `binding/observation.rs` current_identity_presence
  :277-325 and reconcile :124-159). A scoped listing that answers without
  the pane, or with a pane that is another process or has no marker of
  the binding, detaches the binding or retires a lost temporary identity,
  and the name is NAME_NOT_FOUND (exit 3, "is not active" or "was not
  found"); before, Go answered RECONCILIATION_FAILED for an absent pane
  and wrote nothing. The write needs a Live observation of the recorded
  server and the unchanged row (`reconcileTargetEntry`); Unknown and Dead
  keep the endpoint failure. Pinned by
  TestCheckOfAMemberWhosePaneIsGoneReconcilesLikeNative and the pair
  TestCheckOfAGonePaneMatchesNative.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides), stricter than
    native: a pane that is still listed but whose process Go cannot observe
    as alive. Native's read path does not observe the process (`tmux/
    evidence.rs` parse_snapshot :138-139 leaves the incarnation unset, and
    `Host::for_server` carries no discovery fence), so it finds the binding
    Active by pane PID and marker and captures. Go's ProbeBinding observes
    the process (`adapters/tmux/binding.go` :69-75) and `check` refuses
    with RECONCILIATION_FAILED. The Go guard keeps a capture from a pane
    whose recorded process has ended. Open read: the seven other callers
    of the same probe (`send_now.go`, `api_dispatch.go`,
    `run_foreground.go`, `talk_recovery.go`, `hook_agy.go`,
    `hook_codex_shared.go` twice) are not compared with native for an
    absent pane or unreadable evidence; they are unchanged here.
  - tmux commands of `check <name>`, read from source on both sides
    (native / Go), not yet counted in a run:
    - pane gone: 2 / 2, `list-panes` then `display-message`.
    - listed live pane, before flush and capture: 1 / 1, `list-panes`.
    - server unreachable (socket hidden, server alive): 1 / 1.
    - dead server: 1 / 1.
    - socket denied: 1 / 1.
    Native: a name reaches no tmux before the snapshot (`check_command.rs`
    :48-52, `target.rs` resolve :96-123, resolve_identity :134-157,
    tmt-core `binding/observation.rs` current_presence :287-313, one
    `current_snapshot`); the handle is on the recorded socket (`host.rs`
    for_server :640-641, :856-863, `tmux/mod.rs` on_socket :317-320) with
    no discovery fence (`tmux/binding.rs` :36, :279-284); the snapshot is
    one scoped `list-panes` and, only for an empty answer, one
    `display-message` (`tmux/mod.rs` snapshot :573-581, observe_snapshot
    :550-571, server_evidence :436-452); `execute` makes one attempt
    (:332-389) and a failed list returns at once to recipient_failure
    (`target.rs` :171-197), which issues nothing. Go: one `ProbeBindings`
    (checkListing; `adapters/tmux/binding.go` :172, :183, and no tmux
    command on the error branch :195-203). Units assert Go's lists for a
    gone pane, a listed pane, an unreadable listing and an unreachable
    server.
    Not read: what `main.rs` does around every command (the post-output
    caller-session step) and Go's equivalent.
  - [x] Closed on present proof (Ben 12-09, final gap review, #6938): Counted on both arms (go-2), green on both arms in run 48015013977
    (rows read in its pair-evidence log), one case still by reading: the
    gone-pane pair TestCheckOfAGonePaneMatchesNative now carries the tmux
    commands the check itself issued on each arm (through
    `tmuxtest.TraceWrapper`, the check alone on the traced PATH), with
    Go's pinned to `list-panes display-message` and the two arms compared
    whole; TestCheckOfAnUnreachableServerMatchesNative does the same for
    a server that has ended, a socket hidden while its server lives and a
    socket that refuses the user, Go pinned to one `list-panes`, status 1
    and no write, with RECONCILIATION_FAILED for the first two and
    TMUX_PERMISSION_DENIED for the third. The third was a difference the
    pair found (run 48010935691): Go answered the classified tmux error
    with the restore suggestion, because `tmux.PaneLookupSocketPermissionDenied`
    recognised a denied socket only from a failed `display-message`, and
    this path fails in the scoped `list-panes`. Native asks
    socket_permission_denied of whatever command failed (`target.rs`
    recipient_failure :171-197). The recogniser now also takes the listing
    of a recorded server on its recorded socket, the rest of its test
    unchanged (`adapters/tmux/resolve.go`; unit rows red first); check and
    channel by name share it (`TestChannelByNameReportsATmuxErrorAsNative`,
    the denied row, on a real socket that refuses the user). Its two other
    callers (`cli/binding_commands.go`, the caller's own pane lookup and
    resolve_target) pass a lookup's error and are not reached by a
    listing. Still by source reading and
    units only, with why: a listed live pane (its capture commands are
    outside this table).
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): for a listed
    pane Go also reads the pane process's start (ObserveStarts: kernel
    evidence in-process, 0 process spawns with the production runner; ps
    only as the fallback) and refuses when it cannot be read; native's
    snapshot on this path reads no process start (its start-reading
    branch, `tmux/binding.rs` :286, runs only with a discovery fence).
  - [x] The failure documents (go-2). A failed listing is native's
    classified tmux error with the Restore-access suggestion, or the
    socket-denied form: `checkTmuxMember` sends the listing's error to
    `recipientEndpointFailure` (`cli/check.go`, `cli/recipient_endpoint.go`;
    native `target.rs` recipient_failure :167-196). Rows in
    `check_pane_gone_test.go` (the classified sentences with their
    suggestion) and `check_test.go`.
  - [x] A dead server (go-2; go-1's read of e60e1c7512). The check reads
    through `tmux.ObserveBindings`, which has native's shape on this path:
    no death probe, so a command that fails is the error whatever became
    of the socket or the server process (`adapters/tmux/binding.go`;
    native `tmux/binding.rs` :279-285), and the check renders the
    classified failure and writes nothing. `ProbeBindings`, which the
    other readers keep, still answers Dead there. Pair
    TestCheckOfAnUnreachableServerMatchesNative; green on both arms in run
    48015013977.
- [x] GO2-12 focus, the caller-descendant guard. Decided (Ben, 2026-12-07,
  Colab question): per native, guard removed (go-2, branch
  go-2/focus-native-order). Nothing else is removed under this decision.
  - What the guard was: `adapters/tmux/focus.go` invokerPane required this
    process to run inside the process tree of the pane that TMUX_PANE
    names (`runtime.Observer.InProcessTree`), for every focus, `focus
    --client` and swap whose caller names a pane.
  - What it protected: a process that only carries another pane's
    TMUX and TMUX_PANE in its environment (a key-binding job, a hook, a
    script started elsewhere) could not move that pane's client or swap
    panes around it. Now the claim is believed once the pane is on the
    named server, as native believes it (`tmux/caller.rs` resolve :106-131,
    `tmux/focus.rs` invoker_client :114-169, which read no process
    ancestry when both variables are set).
  - Also on the branch: plain focus resolves the target before the
    invoking client, native's order (`focus_command.rs` run :131,
    `tmux/focus.rs` focus_pane :174-189), so a missing target is
    PANE_NOT_FOUND while no client is attached. Pair
    TestFocusFromOutsideThePaneMatchesNative.
  - Measured on this branch, which selects the rows:
    `typescript/test/e2e/focus.e2e.test.ts` (8 tests) and
    `typescript/test/native/ops.test.ts` "uses the installed tmux return
    command to select the live board for the caller squad" (Ops shells
    out to `tmt focus <board pane>`, `extensions/tmt-ops` effects.rs
    :487-497) pass on both arms (runs 47811715246 and 47820588565), and
    the pair passes in test, race and native-pairs (47820588565). No
    other Go-only check on the path stops any of the nine.
  - Focus guards reviewed by Ben on 12-08. Native selects the most recently
    active client of the invoking session (`tmux/focus.rs:119–169`).
    - [x] Second viewer, ported by Ben's decision 12-08: focus selects that
      client explicitly and the other client's view follows the session's
      selected window. No second `list-clients` (`verifyUnsharedFocus`).
    - [x] Linked or ambiguous row and claimed server PID, ported by Ben's
      decision 12-08 for plain focus: resolve the caller's session without
      the extra scoped `list-panes` or TMUX's PID equality. Ordinary target
      presence still coalesces compatible linked rows (`tmux/evidence.rs:148–163`).
      Swap retains its caller claim (`focus_command.rs:99–109`,
      `tmux/caller.rs:106–131`).
    - [x] Pre-action re-read and conditional command, ported by Ben's
      decision 12-08 for plain focus: select once and issue native's
      `switch-client`, `select-window`, `select-pane` chain
      (`tmux/focus.rs:174–209`).
    - [x] Final client re-read, ported by Ben's decision 12-08 for plain
      focus: report the prior view once the switch command succeeds
      (`tmux/focus.rs:189–209`).
    - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): Go's
      `readClient` observes the selected client process alive, requires
      an absolute TTY for a terminal client, and checks a control client's
      PID-derived name. Native selects using the session, activity, name
      and pane (`tmux/focus.rs:140–169`). This costs no extra tmux command.
    - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): `--into`
      retains the Go swap-specific target, geometry, and exact-client
      rechecks and its conditional action. Native verifies the caller
      before resolving the target (`focus_command.rs:99–109`), reads the
      visible geometry once, and issues one detached `swap-pane` unless
      the target is already beside the caller (`tmux/focus.rs:283–380`).
    `TestFocusTmuxCommandsAgainstNative` compares the command sequences and
    exact action targets for bound, unbound, first-use, shared-view and
    linked-window focus on private tmux servers.

## go-3 (cli, output)

- [x] `CLI-01` Complete resume with the remaining drivers, move, fresh start in tmux, and driver switching. Direct provider presence refuses only proved missing or unreadable transcripts before binding and respects retry and wrapper bypass. Saved presets with an exec-in-place launcher replay the pinned command and settings. Generic wrapper descendants receive no runtime admission.
  - Fresh plain Claude and Codex retain the selected driver even when their exact owned child is reaped before live admission. `TestFreshExitPassesOnlyTheReapedDirectIncarnation` pins the CLI fence. The unchanged `run-harness.e2e.test.ts` exact remembered-session and trustworthy stale-mark scenario passed on main Rust and nativecompat Go.
  Handoff. Exact resume and bounded direct presence are wired. `TestResumePresenceOnlyRefusesDirectMissingOrUnreadableSessions` and the private stored-selector fixture pin retry, wrapper bypass and refusal before binding. Stale-check (go-2, 12-07): the rest has landed and is paired with native on tmux. Every native driver with a resume (drivers/{claude,codex,pi,agy}.rs `resume`) resumes in Go (TestResumeFreshMatchesNative and the exact-resume rows for Claude and Codex, TestPiResumeProjectsTheConcreteModelLikeNative, TestManagedAgyExactResumeMatchesNative); fresh start is TestResumeFreshMatchesNative; move is TestResumeMoveMatchesNative and TestResumeMoveIntoMemberMatchesNative; driver switching is TestResumeDriverSwitchMatchesNative. None fails in native-pairs run 47648146608. What remains lives in GO1-15 (switch fences) and go-3's R1 ('foreign' same-pane switch), and the herdr destinations in CLI-25.
- [x] `CLI-02` Extend send-now to Pi's receipt window. Built-in delivery uses the same claimed wake with the native `delivery.rs::status` terminal refusals and `host/driver.rs::send` pane text conversion. `TestPTYServeReentryConfirmsCommittedRuntime/send-now` verifies visible input and a durable already-delivered result. External prompt selection and fallback follow `host/driver.rs::send` and `host/external/session.rs::prompt`. `TestExternalDeliveryFencesPromptAndPasteAndNeverReplays` verifies refusal when only prompt is advertised.
  - Slice 1 done: `channel.PiNeedsReceiptWindow` is native `drivers/pi/channel.rs::needs_receipt_window` over `claude/channel.rs::read_record` on `channels/pi` (`TestPiReceiptWindowFollowsTheRecordAndTheBindingsLaunchOwner`).
  - Slice 2 done: `channel.SendPi` is native `pi/channel.rs::send`: record, launch owner, session and socket-peer checks, the version 1 greeting, the 30-second deadline bound and the correlated `started` receipt (`TestSendPiStartsOnlyTheExactCorrelatedMessage`, `TestSendPiRefusesBeforeDisclosingTheMessage`).
  - Slice 3 (adapter) done: `channel.PreflightPi` and `channel.EnrollPi` are native `pi/channel.rs` preflight (exact 1.6.1, socket fit) and enroll (private `channels/pi`, byte-identical `channel-v1.mjs`, the lease record, `TMT_PI_CHANNEL_*` and `--extension`). Leases share `withLeaseRecord` with Claude. Also part of CLI-23 (Pi enrollment). `TestPiChannelExtensionIsTheNativeFile` pins the extension to the native source.
  - Slice 3 (run) done: Pi `run --channel` preflights through native `run_command/channel.rs` prepare (startup-prompt, version and path refusals with native ChannelError text), enrolls with the resume session before spawn, records the foreground before admission, and withdraws an unspawned or reaped launch (`TestPiChannelPreflightRefusesBeforeLaunchingAnything`).
  - Slice 4 done: send-now and talk reserve the receipt window before the claim (native `delivery.rs::receipt_window`, `deliver_released`, `talk_command.rs`), `InspectEnrollments` reads `channels/pi`, and a reserved window sends only through `SendPi`, never a paste (native `send_messages` `requires_channel`). Storage admits a Pi channel launch (`run_command/admission.rs` stores `input.channel` for every driver; a Pi lease has no lease session): `TestManagedPiChannelLaunchAdmitsAndRemembersTheChannel`. The paired `TestPTYServeReentryConfirmsCommittedRuntime/pi-channel` runs native's node fake Pi (`test/fixtures/fakepichannel`) under Go `run --channel`; Go and native send-now and talk each deliver the original request through Pi's `sendUserMessage`, and both refuse with `DELIVERY_CHANNEL_UNAVAILABLE` and no paste when the channel is unreachable.
  Pi `channel recover` landed under CLI-23.
  Claude/Codex choose one exact enrollment before pane fallback as in `delivery.rs::route_harness`. `TestPTYServeReentryConfirmsCommittedRuntime/channel-drift` replaces the live marker after the payload read, proves zero channel input, then restores the marker and verifies one retained reply. `TestCodexRecordValidatesStoredHostName` maps native `codex/record.rs::Attribution::valid`. For the paired built-in Codex probe, build the CLI and `test/fixtures/fakeprovider` with `nativecompat`. Use disjoint private roots for the two runtimes, enable experimental channels, queue a message containing an ASCII bang while the saved recipient is unbound, then run the explicit fake with `--host pty --channel --save`. Set the fixture's absolute `TMT_EXECUTABLE`, `TMT_GO_CODEX_FIXTURE`, and private `CODEX_HOME`. Verify `send-now` delivers one original frame and that `result` retains the correlated reply, then close the exact private supervisor.
  Handoff. Tmux, built-in and approved external terminal wakes and Claude/Codex channel selection are wired. The tmux and built-in fake Codex receipts and native paired built-in probe pass. Next compose Pi's native receipt window after managed startup and the Pi channel adapter. Keep guarded fallback for unenrolled panes and preserve no replay after uncertainty.
- [x] `CLI-03` Focus built-in members and approved external hosts. Built-in focus reuses authenticated attach; native `pty_host/attach.rs::focus_uses_attach_and_supervisor_loss_restores_without_claiming_program_exit` maps to `TestPTYServeReentryConfirmsCommittedRuntime/focus`. Tmux parsing, focus and swap retain the private Go equivalents of `focus.e2e.test.ts`. External selection maps native `Host::select_caller` and `Host::nearest_nested_external` to `TestSelectExternalFocusUsesApprovedCallerAndNestedTmuxPrecedence` and `TestSelectExternalFocusPropagatesUnconfirmedCleanup`. Aliases use native `external::resolve_target`; `TestResolveExternalFocusTargetRequiresVerifiedCallerAndDeclaredAlias` pins the exact socket, forged and undeclared alias refusals, and rejection of a non-pane result. A private fixed-path driver replay of `external_host.rs::an_external_focus_reports_the_driver_previous_and_the_server_as_its_client` passed on main Rust and nativecompat Go: outside refusal, client view without storage or focus, explicit pane and alias, bound name and pane, driver-reported previous and invalid previous refusal. Managed first-party driver admission remains under CLI-04.
- [x] `CLI-04` Read-only discovery for approved fixed-path and managed first-party hosts. Explicit and caller-selected approved fixed-path scans use `host.DiscoverExternal` and the single bounded `storage.ReadExternalDiscovery` snapshot for ownership and exact server ID. Shared native digest vectors cover tmux and external fences. `TestDiscoveryDriverMatchesNativeHints` maps native `suggested_names_include_exact_hyphenated_aliases_without_claiming_generic_agent`. Run `go/internal/cli/testdata/native_external_discovery_wire.py` with the main-derived Rust and nativecompat Go binaries. The replay maps `external_host/discovery.rs::discovery_lists_an_approved_hosts_panes_with_their_fence` and matches null locations, display-only agent names, exact digests, implicit host selection, absent storage, unapproved refusal, and known and stale ownership without database or marker writes.
  The paired fixture also matches missing and outdated companions, an unreadable registry, ordered ambiguous locators and active receipt admission. `TestDiscoveryReportsApprovalGapBesideTmuxWithoutRunningDriver` maps the nested tmux gap from native `CallerEnvironment::gap_beside_tmux`, including approval drift after the invocation snapshots the registry. The scan uses no driver for an approval gap. Guarded adoption remains in CLI-05.
- [x] `CLI-05` Implement discovery-guarded `add --expect` and `--identity` against fresh evidence.
  The tmux preflight maps native `discovery.rs::guarded_candidate` before the writable open. It checks the exact pane, selectors, discovery ownership and expected digest. Accepted adoption maps `binding_command.rs::run_guarded` and `binding/operations.rs::bind_guarded` to the existing reservation, publication, activation and compensation. Canonical name reuse refuses before host changes. Server-ID initialization checks the observed server and pane coordinates inside tmux's conditional command. Rechecks before reservation and publication fence late drift. The private paired tests verify matching live digests, stale refusals, UUID selection, name reuse, repeats, and two panes from one scan. The late-drift regression verifies that an admitted partial attempt releases its reservation and publishes no binding. Storage `HostServerID` maps native `storage/host_servers.rs::host_server_id`: one IMMEDIATE exact host/socket/PID/start lookup and UUIDv4 insert with preserved first-seen time. `TestHostServerIDKeepsFirstSeenAndFencesEachIncarnationField` pins replay, restart and the four distinct coordinates. The external CLI now calls it only after fresh driver socket and Core PID/start proof. It uses the same reservation, activation and compensation as tmux, with the driver’s conditional publish and exact binding-ID clear. The paired private `native_external_discovery_wire.py` fixture verifies result and row parity, replay, committed agent naming, a changed server before ID allocation, and exact cleanup after malformed publication output. Recorded parity exceptions. Go refuses legacy external drivers without conditional publication before provisioning, and still refuses when the selected UUID’s previous binding has a mismatched marker. Native can use legacy publication and allows further adoption checks after an old marker mismatch. Keep these ownership fences pending review.
- [x] `CLI-06` Explicit tmux bind, rename, unbind and remove update the
  optional pane badge after durable success. Native `tmux/binding/border.rs`
  ownership and styling map to `TestBindingBadgeRestoresOnlyItsExactPaneBorder`:
  disable restores inheritance, while a user override or replacement binding
  stays intact. A marked command without a caller claim reads the native default
  once to observe the exact socket before any mutation. All four unchanged
  `marked-binding.e2e.test.ts` cases passed on native and nativecompat Go.
  Tmux launch shows the saved badge and refreshes it from the same binding
  after committed admission and exit, per native `run_command/run.rs`.
  The private fake-Claude launch pins the running and ended labels.
  Committed Claude startup and Codex/Pi lifecycle callbacks reread the
  exact binding with the native 100 ms hook publication reserve. The
  private Codex lifecycle fixture pins accepted labels and no repaint on
  refused stale events.
  Explicit bind and launch emit the native border-status hint only with
  badges enabled and the pane's effective border status off. The private
  foreground fixture pins one exact hint while callback refresh remains quiet.
  Ordinary bind and rename load badge settings after host preflight and before
  opening the writable store, matching native `binding_command.rs:357–385`.
  Unbind uses the ended badge effect without loading those settings.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): the unchanged
    `pane-badge.e2e.test.ts:137` and `:497` cases (titles 'keeps the
    committed binding successful when border publication is denied' and
    'preserves successful binding and unbinding when badge writes are
    denied'; Go-red at :156 and :532 in run 47738571212) inject denial by matching
    separate tmux option-write argv. Native `tmux/binding/border.rs:106–125`
    writes the border option directly, and `tmux/binding.rs:520–535` writes
    the badge directly and treats cosmetic failures as best-effort. Go
    `adapters/tmux/badge.go:40–75,101–109,125–129` keeps the server-side
    `if-shell` guard for the exact binding and option evidence. Its action
    string does not expose those argv tokens to the fixture. Both rows stay
    unselected pending the final gap decision.
- [x] `CLI-07` Attach by name or UUID and support native `-d` on one authenticated built-in connection. Native `pty_host/attach.rs` refusal and end-state assertions → `TestAttachRefusesPipesAndJSONBeforeOpeningStorage` and `TestAttachEndMessagesAndStatuses`; resize notice bytes and restored input modes → `TestAttachResizeNoticeUsesNativeLineEndings`, `TestAttachReportsChangedLocalClamps` and `TestAttachScreenRestoresNativeModesAfterPartialEnter`. Private main Rust and nativecompat Go runs verify live ANSI bytes, detach and reattach, sole-viewer eviction, signal 143 without stopping the member, exit 7, initial and in-stream clamps, terminal size and mode restoration.
- [x] `CLI-08` Discover the caller pane from bounded native tmux ancestry when coordinates are missing. Keep complete and malformed claims separate from discovery, and prove the returned server and pane incarnations before using it. `TestCallerAncestryCompletesOnlyMissingEvidence` covers product routing and reused-pane refusal. Four unchanged `caller-context.e2e.test.ts` cases passed on pinned native Rust and nativecompat Go in private sockets: both missing-coordinate name variants, the `this` alias, and human `whoami`.
  - `talk` returns a name miss before caller discovery or any endpoint read. `TestTalkUnknownTargetReturnsBeforeCallerDiscovery` pins ordering, and unchanged `talk.test.ts` lookup-miss parity verifies the empty tmux tripwire and exchange tables.
- [x] `CLI-09` Reconcile orphaned and legacy tmux pane metadata during binding.
  Native `binding/operations.rs` checks both binding rows and pending targets
  before reclaiming a modern marker. A pending marker is replaceable only
  after the same reservation's lease expires or its publisher is proved gone.
  Explicit `name` and ordinary `add` compare exact legacy option bytes; runtime,
  resume, restoration and marked binding cannot claim them.
  `TestExplicitBindingRecoversLegacyAndOrphanMetadata` pins these paths and
  the live or unknown publisher refusal. The unchanged crash-and-retry case
  in `binding-reconciliation.e2e.test.ts` passed on native and nativecompat Go.
- [x] `CLI-10` Project native driver support for collection `ls`: remembered driver, then stored preference, then the exact active executable. Native `presentation/list_tests.rs` precedence, additive JSON and basic-note assertions map to `TestListingDriverSupportUsesRememberedThenPreferredThenExactActiveExecutable`, `TestListingDriverSupportJSONAndBasicNote` and `TestIdentityAndNotesUseTheSavedUUID`. Sampled account display comes from the remembered-session snapshot, and session-learning diagnostics render in named/full `ls` and `identity show`. Native `session_learning.rs::from_observation` maps to `TestBindingLearningShowsOnlyAdmittedStopDiagnostics`, and `TestListingAndIdentityShowReadTheSameLearningDiagnostic` verifies the stored diagnostic, absent detail and warning. Named/full `ls` now reconcile exact tmux bindings under one grouped observation budget. Rust `binding/observation.rs::list_presence` and `reconcile_observed` map to `TestListingMakesOneBoundedProbePerServer`, `TestListingReconcilesOnlyExactBindingEvidence` and the private `ls --here` fixture. Native `binding_command.rs::session_observation` maps to `TestListingProjectsOnlyCurrentRuntimeActivity`. Native `output.rs::resume_document` is shared by list and identity show and pinned by the prior tests and `TestIdentityAndNotesUseTheSavedUUID`. Unchanged `binding.test.ts` offline/no-host and `binding-reconciliation.e2e.test.ts` reservation/publication and live Unicode columns passed on main-native Rust and nativecompat Go.
- [x] `CLI-11` Scope `ls --room` to the active roster, including offline members.
- [x] `CLI-12` `ls --detected` runs the shared bounded discovery after
  closing listing storage, per native `binding_command.rs::prepare`.
  `TestListDetectedUsesExactPrivateSocket` pairs the exact tmux selection
  and JSON with native. The filter and partial-list tests pin the exact
  held host/socket/pane, advisory agent detection, guarded add hints and
  complete member output on cleanup failure.
  `TestListDetectedMatchesNativeOnApprovedExternalHost` pairs explicit
  host/socket, explicit host with caller socket, and implicit approved
  caller with native, ignoring only the observation time.
- [x] `CLI-13` Bounded `whoami --context` is wired for verified tmux callers.
  Implicit caller reconciliation (native binding::pane_presence, tmt-core
  binding/observation.rs:217-257): `reconcileCallerPane` commits the
  reconcile of the caller pane's binding (touch active; detach lost or
  marker-mismatched; retire temporary) in its own transaction before the
  command's, through `reconciled(store, selection)`. Map of the 17
  `verifiedCaller`/`resolveSelectedIdentity` sites (go -> native):
  reconciled: identity status, identity show (identity_command
  identity_context), incoming requestIdentities (exchange/listen
  identity_context), metadata (identity_command), profile role/preamble
  (profile_command), room join/leave (room_command), room dispatch sender
  (room_command/dispatch), talk sender (talk_command/preparation), terminal
  sender (terminal_command), nameless resume readResumeSnapshot
  (resume_command optional), whoami (binding_command:615 pane_presence),
  pane-id target listing (target.rs:55/113 pane_presence).
  Read-only, as native: explicit-name selections (orch config write, orch
  talks pairs, terminal member, every --identity form), which native
  resolves by name without a pane. `profile-binding.e2e.test.ts` :139 is
  selected; unit `TestImplicitCallerReconcilesItsPaneBeforeTheCommand`.
  Implicit external caller (native caller_context::host, Host::for_caller
  with the approved drivers): `observeImplicitCaller` serves
  callerSelector.observe (identity selection, talk sender, terminal
  sender). With an approved host's locator, the nearest verified pane wins
  and is observed through that host; doubt or a nearer tmux pane keeps
  tmux; a cleanup failure is an error. Pair
  `TestImplicitExternalCallerAttributesSenderMatchesNative` (unmarked pane
  anonymous; bound pane attributes whoami and talk); `check-routing.e2e.test.ts`
  :381 is selected.
  Talk to a raw tmux pane reconciles its binding first (native target.rs
  resolve :95-113 through pane_presence), through reconcileCallerPane: a
  marker-mismatched binding is detached and the pane routes unbound; an
  opted-in pane is still refused by its channel evidence
  (claude-channel.e2e :2429). Talk names each channel record no driver can
  attribute (native talk_command.rs warn_unattributed_record, both paste
  sites) from the guarded paste's result `talkPaste.Unattributed`; other
  deliver users ignore it, as native's other send callers do
  (claude-channel.e2e :2773).
  Shared runtime hosts: native `caller_context.rs` `require_independent_host`
  is `requireIndependentHost` over `runtime.IdentifyCaller` (one snapshot;
  codex, pi and cursor-agent classifiers in descriptor order with their
  session-marker rules and Conflict). A shared host refuses with
  CALLER_IDENTITY_AMBIGUOUS and the driver's `output.RuntimeRefusal`
  (codex-shared-server, pi-shared-rpc; none for cursor-agent) at
  `whoami --context` (unavailable), whoami, name, `ls --here`, unbind, run,
  unnamed resume and implicit identity selection; talk stays anonymous only
  without a refusal. STORAGE_NOT_WRITABLE carries the codex-sandbox refusal.
  `runtime-caller.e2e.test.ts` :122 is selected; units
  `TestIdentifyCallerMatchesNativeClassifiers` and
  `TestRequireIndependentHostMatchesNativeAllowHost`. The API's
  not-writable fault (`api/protocol.go` storageNotWritable) carries it as
  reason and fix. Human failures have one layout owner, `output.Failure.Render`;
  cli `styledFailure` only colours its labels.
  The read-only snapshot distinguishes unavailable and unbound panes, projects
  both attention counts, and reports an existing saved notebook path without
  opening its content. JSON and human output retain the 4096-byte native cap.
  Native `extension_hooks.rs::context_contributions` runs fingerprint-verified consented extensions after caller proof. The collector shares a 300 ms deadline, caps each stream at 1024 bytes and accepts only strict 240-scalar summaries. `TestCallerContextPublishesOnlyConsentedBoundedContribution` pairs Go and native Rust for consent, input minimization, quoted output, late omission, recursion and unbound bypass.
  The collector keeps native's order (`:578-610`, go-2 12-08): the consents are read and the core executable resolved before the shared 300 ms starts, and an answer the runner returned without error is kept with no second look at the clock; the caller's render deadline stays the outer bound, so no budget grows (`TestContextContributionKeepsAnAnswerTheRunnerReturned`). Before, Go started the clock first and dropped an answer that arrived as the cap passed, which native keeps: two Go-arm sightings of a hook answer without the extension's line (runs 47872225428, 47921616100). Open, not changed: Go's runner returns only after its pipes are drained and cleanup is confirmed, and any runner error is no contribution; native's runner tail is not read. Both context pairs now print, on failure, how often the fixture extension had run after each hook, so a next sighting shows whether the extension ran. The request an extension reads on stdin has native's member order, `{"version":1,"identityId":…}` (`:589`); Go wrote `identityId` first and its unit pinned that. The delivery request to observer extensions has native's order too (`:511`, events `:484-486`): `version`, `events`; an identity event `kind`, `identityId`, `lifetime`, `retired`; a room event `kind`, `roomId`, `revision`, `retired`. Go sorted every member name (`TestDeliveryRequestHasNativeMemberOrder`).
  Verified tmux command parity is complete for exact endpoint evidence:
  linked windows retain their shared pane identity, and a server without
  registered metadata yields unavailable without asking extensions. The
  same paired fixture pins both states against native
  `tmux/evidence.rs::parse_snapshot` and `context_command.rs::observe`.
  PTY-only callers match native's unavailable report, including recorded,
  stale-locator and unmarked panes. `TestPTYCallerContextMatchesNative`
  verifies both output modes, no extension invocation, and unchanged pane
  evidence and database bytes (hosted native-pairs run 47323925627).
  Competing locators use the verified caller ancestry before context reads:
  a nearer PTY yields unavailable, and a stale PTY leaves the tmux context.
  The guarded pair covers both with distinct pane identities, exact output,
  and tagged extension inputs. For a verified tmux endpoint, the
  context-only external selector reuses approved caller reads and compares
  pinned ancestry as in native host/nested.rs::nearest_nested_external.
  A nearer external caller makes context unavailable before storage or
  extension contributions, and an off-chain or null answer leaves tmux.
  The private pair verifies both output modes, including native JSON key
  order and nullable role, with no external server or snapshot call. Go's
  external-only path returns unavailable before probing, while native
  calls the driver then finds no resolved server. The probe in run
  47465132326 found native creates empty WAL and SHM sidecars on its first
  bound read; database bytes are unchanged. Provider startup and prompt
  context publish consented extension contributions (fd95a51ee9:
  hook_context.go, native context_command.rs render_verified and
  render_prompt); TestManagedProviderPromptContextMatchesNative pairs it.
  Empty locators and the shared 1 s selection deadline landed in
  dcd62f3146.
  Ordinary selection drops empty caller values before driver selection,
  matching host.rs::CallerEnvironment::declared. The paired empty locator
  leaves the verified tmux output and does not call the external driver.
  Tmux proof and external caller ranking share the same 1 s deadline from
  host.rs::for_caller_with_drivers and host/nested.rs::nearest_nested_external.
- [x] `CLI-14` Port direct-pane talk on non-tmux hosts. Verified bound tmux panes keep the Inbox route. Unbound tmux panes retain the request against the exact endpoint and require a fresh paste fence. Private Go tests map durable receipt, detach/result, and byte preservation from `durable-talk.e2e.test.ts`, `smoke.e2e.test.ts` and `response-integrity.e2e.test.ts`; the TypeScript go-native suite runs those three on both arms, green in integration run 47689997451 (274/166).
  - Slice 1 done: talk to an identity bound on the built-in terminal or an external host routes by the binding's host through the send-now channel, `pty.DeliverMember` and `host.PromptExternal`/`DeliverExternal` paths (native `delivery.rs::send_messages` with `Host::for_server`), with native MEMBER_PAUSED, MEMBER_ENDED, RECIPIENT_NOT_AGENT and DELIVERY_AWAITING_APPROVAL wording. `TestPTYServeReentryConfirmsCommittedRuntime/talk` (private built-in member), its `native-talk` case (native talk to a Go-supervised member, nativecompat) and `TestTalkDeliversToExternalHostMember` (fixture driver, paired with native) pin it. An unreachable built-in supervisor reports unverified delivery; native reports it as offline only when presence is gone.
  - Slice 2(a) done: a `pty_` target whose supervisor socket is missing is PANE_NOT_FOUND; a live bound member is addressed through its identity (native `target.rs::resolve` with `Host::for_target` and core `pane_presence`). The `direct-talk` and `native-direct-talk` PTY cases pin it. Go built-in binds take the server ID from the shared `host_servers` registry (native `host/pty.rs::resolve`), pinned by the registry check in every PTY reentry case.
  - Slice 2(b) done: a live built-in pane without an active binding takes native's Pane route: the pane is observed before preparation (`target.rs::refresh` via `pty.ObservePane`), the route records its `host_servers` ID, and `pty.DeliverPane` is `host/pty.rs::input` (paste, then Enter on a fresh connection; unsent only before the paste). The `unbound-talk` and `native-unbound-talk` PTY cases pin identical Pane routes and PANE_NOT_FOUND for a missing pane.
  - Slice 3a done: a target in an approved external host's syntax resolves through the resolver shared with channel (`resolveExternalTarget`, native target.rs resolve, pane branch); an active binding takes the member's Inbox route and a missing pane is PANE_NOT_FOUND. `TestTalkToExternalHostTargetMatchesNative` pairs both with native on the fixture driver (no tmux).
  - Slice 3b done: an external pane without an active binding is refreshed (native target.rs refresh, PANE_NOT_FOUND 'Recipient pane disappeared before request preparation.') and takes the Pane route through `host.InputExternalPane` (native Host::send, external input_at: paste, then Enter alone; unsent before a possible paste, uncertain after), sharing the staged input with `DeliverExternal`. The paired test adds an unbound pane and one whose driver refuses input.
  - Every host's Pane route reports a failed input like native talk_command.rs (:556-595): DELIVERY_PREPARATION_FAILED 'Message preparation failed before pane input.' or DELIVERY_UNCERTAIN 'Message delivery is uncertain during <stage>.' (host/delivery.rs Display), the stage each adapter records (`delivery.StageError`), the non-inbox inspection suggestion and no delivery state. The Inbox route keeps its own texts.
  - `check` of a built-in member by name or pty_ pane ID captures through `pty.CapturePane` (native host/pty.rs capture: one Capture, then the last lines as Rust str::lines splits them, `pty.TailLines`), sharing the Capture exchange with `ReadMemberScreen`; a refused reply is 'Host driver pty: the supervisor refused capture.'. The `check` and `native-check` cases of `TestPTYServeReentryConfirmsCommittedRuntime` pin both selectors and a missing pty_ pane.
  - `check` on external hosts: a name bound there (native target.rs resolve_identity with reconcile) and a target in an approved host's syntax (the shared resolver) are captured through the driver's `capture` (`host.CaptureExternalPane`, native Host::capture), and a failed capture reads as native check_command.rs capture_failure. `TestExternalHostPaneReadsMatchNative` pairs name, target, unbound pane, refused capture and missing pane with native on the fixture driver (no tmux).
  Handoff. Room and passthrough talk to an unbound external pane follow the existing Pane-route checks unchanged. A built-in member's check and channel name reconcile like native current_name_presence: `pty.SnapshotMember` (host/pty.rs snapshot_from, shared with verifyTerminal) gives the supervisor's live pane with its marker as is, then the shared reconcileTargetEntry; a snapshot error is an endpoint failure with no repair. The `check` reentry row clears the marker through conditional_clear and reads the detached binding back, Go and native. External presence has two native entry points over one observation owner (host observeScopedPanes): channel, talk and check use native current_snapshot through host.ProbeExternalBinding, whose errors read as endpoint_failure, while binding listing uses native ExternalDriver::probe through host.ProbeExternalServer, whose failures are Unknown (or Dead for a gone or replaced server). A pinned `--expect-name` capture of an external or built-in member follows native target.rs resolve_capture's order through the one pinnedRecheck (shared with tmux): presence and reconcile, then the pin again (a pin failure wins over an inactive name), then the unchanged binding; TestExternalHostPaneReadsMatchNative and the PTY check reentry case pair the matching and the renamed pin. Named PTY and external checks now use the shared idle claim guard for an exact live runtime and any recorded owner. Native `digest.rs::live_entry` and `idle_entry` map to the existing host endpoint evidence, process-start probes, saved idle fence and exact pre-send recheck. `TestExternalHostPaneReadsMatchNative` and `TestPTYServeReentryConfirmsCommittedRuntime` (check/native-check) pin held work on capture-only, working and owner drift, then one delivered idle checklist. The ordinary Digest flush now runs before an external or built-in check through flushBeforeCheck, sending through each host's session send (GuardedPaste; host.SendExternal, native's prompt then staged input, shared with send-now; pty.DeliverMember); TestExternalHostPaneReadsMatchNative pairs capture-only (held) and two ordinary checks (one delivered full checklist through the driver). The unmanaged built-in case (a member named by `tmt name` in a built-in terminal shell, no provider) is paired by `TestUnmanagedBuiltInMemberHeldDigestCheckMatchesNative`: a non-owner dispatch held and marked due, then `check --capture-only` and `check` with the checklist history and the member screen after each. GO1-03 remainder: the stricter external plain-bind edge cases listed under GO1-03.
  - [x] Named non-tmux idle flush prefers the binding's sole channel enrollment, then the preferred driver, per native `delivery.rs:470–546,596–614,704–714,808–816,1004–1019`. The guarded channel pairs in `TestExternalHostPaneReadsMatchNative` pin Codex queued, Claude unacknowledged, and Pi's exact advisory receipt without host input. The current channel senders preserve their terminal refusals and allow only Unsupported to reach the existing pane evidence guard.
  - [x] Remembered Pi idle readiness on non-tmux follows native `digest::idle_entry` and `drivers/pi.rs::state_activity`. `TestExternalHostPaneReadsMatchNative` exercises remembered Pi with verified advisory delivery and keeps the separate enrollment-precedence case with remembered Claude and preferred Agy. `TestCheckRememberedTmuxPiDigestMatchesNative` pins one tmux delivery on exact remembered Pi activity. Native tmux `binding/actions.rs::observed_runtime` uses `process/runtime.rs::binding_runtime`, with no driver allowlist. `TestLaunchGuardRechecksRememberedPiOnEveryHost` pins drift refusal.
  - [x] Fitting Claude and Codex non-channel idle checks paste the native
    checklist wake line (#7010, #6985); oversized input falls back to the
    complete checklist. Verified UserPromptSubmit expands its own open idle
    checklist and confirms it only after a successful prompt commit and
    context encoding. Tests pair named external and built-in delivery, the
    oversized external fallback, and independent Claude/Codex prompt expansion.
  - [x] Named non-tmux idle flush permits an absent owner and a live runtime on an ended or legacy unknown/ended row after a complete chain proves pane ancestry, per native `process/runtime.rs:153–196`. The idle claim compares the unchanged saved row, and the separate Stop fence still requires a running row and recorded owner.
  - [x] Named non-tmux idle readiness and its claim fence use decoded, exact remembered activity regardless of usage staleness or resume-pending, following native `digest.rs:625–655`. Token estimates keep usage freshness. The existing tmux reader and Stop fence keep their prior admission.
- [x] Talk failure texts (core-opus). Every talk failure is built by a
  native-shaped constructor in talk.go/talk_live.go: `talkReport.failure`
  (Correlation::error, no suggestion), `inspection` (three forms),
  `recipientRecovery`, `stateFailure` (state_error :191-238),
  `interrupted`, the timeout forms, `talkChannelFailure`
  (ChannelUnavailable and unverified_delivery), `paneRouteFailure`
  (Delivery::Transport :536-551, for a pane or a named recipient) and
  `hostTalkRefusal`. Go's own sentences are gone: a changed binding or a
  lost claim is not eligible for the wake, so Delivery::Unavailable
  (:402-404, :446); a store error, a failed reply-capture start
  (:412-413), a failed wait release (:639-641) and the wake-claim errors
  are state_error; the tmux readiness refusals take NotAgent,
  AwaitingApproval or Unavailable. `sendNowChannel` keeps the channel
  fault (route_harness, window Mismatch, requires_channel Inactive).
  Failure JSON keeps native document()'s key order. Pairs must compare
  the whole failure document: `TestTalkToExternalHostTargetMatchesNative`
  does for four rows, and a parsed-map projection there had hidden a key
  order difference and a deliveryState read from the wrong level, so a
  reviewer checks any other pair for the same projection.
  `TestTalkFailuresUseNativeInspectionForms` pins the literals no
  private fixture reaches as a failure; TS `talk-interruption.test.ts`
  (4 rows) is selected.
- [x] Talk preparation status (core-opus; core-codex reviews the talk.go hunk).
  Native delivery::status (delivery.rs :340-392) decides the recipient
  once, before the delay and before anything is stored
  (preparation.rs :53-71). Go's one owner is `talkRecipientAvailability`.
  Ported: Offline and NotAgent for a named member on every host: a
  present binding with a plain program is refused with not_agent
  (:468-479) and nothing is stored
  (`TestTalkRefusesAPlainProgramRecipientBeforeTheDelayAndTheStore`, and
  the external-host row of `TestTalkToExternalHostTargetMatchesNative`).
  Offline on a host other than tmux is native's one status sequence
  (host/driver.rs status :232-260) with that host's probe: the pane gone
  from an external driver's snapshot, or a present pane whose recorded
  runtime ended and was not replaced, after recovery's write
  (`talkBindingStatus`, `talkHostProbe`, which reads an external host
  with native's probe, `host.ProbeExternalRecipient`: an empty snapshot is
  the loss only on a server whose process start was verified,
  `TestExternalProbeOfAnEmptySnapshotNeedsTheServersStart`, and a
  returned pane whose start could not be sampled is kept, never read as
  a lost one, `TestExternalRecipientReadsKeepAPaneWithNoSampledStart`;
  `RecordRuntimeLost` and
  `RecoverRuntime` lost their tmux-only condition, native's recover has
  none). `TestTalkAvailabilityOnAnExternalHostIsNativeStatus` holds the
  rows on an injected probe; `TestTalkToExternalHostTargetMatchesNative`
  has the two rows back on both arms (queued offline with the
  recipient_recovery suggestion, nothing sent to the driver, the loss
  written). The built-in host takes the same path from its supervisor's
  state; it has no pair, and a terminal that ended is still native's
  Ended at send time. Not ported: the pane badge refresh after the loss
  on an external host (native refreshes on any host). Ported: recipient
  resolution at preparation for a named tmux member (target.rs
  :135-197): `resolveTalkRecipient` refuses a server that could not be
  observed with `recipientEndpointFailure` before the store, and
  reconciles a live pane, which touches an active binding. The two
  multi-server.e2e "fails closed with bounded probing" rows stay
  unselected until check's half (go-2) is in. Paused, Ended and Unavailable are still decided at send
  time. Known differences, both in the safe direction or older than
  this item: (1) an external binding that records a plain program is
  refused with RECIPIENT_NOT_AGENT at send time without a presence
  read, where native's send-time status (delivery.rs :471-484) answers
  NotAgent only for a present binding and Offline or Unavailable for a
  gone or unreadable one; nothing is typed either way, the code and the
  queued outcome can differ. (2) Native reads status for a passthrough
  talk to a name too (preparation.rs :52-71) and exempts only the
  NotAgent refusal; Go skips the step for passthrough, so its offline
  answer and the recovery inside status are not applied there.
  (3) A dead server whose socket file is still there: native's probe is
  Dead on ESRCH for the recorded PID alone (tmux/mod.rs probe_death), so
  status says Gone and the talk is queued offline; Go's
  absentRecordedServer also needs the socket file gone, so its listing
  returns the command's error and talk refuses at preparation with
  RECONCILIATION_FAILED and the Restore access suggestion, nothing
  stored. Before this item it refused at send time. Ben decides
  absentRecordedServer's extra condition at the gap review.
  tmux call count for a named talk (owner: core-opus; native's counts
  bind, Ben 12-05). Observed in run 47811977815
  (`TestNamedTalkPreparationMatchesNative`, a member bound with `add`,
  the whole command, caller resolution included; the ready row also had
  one first-use set-option on both arms, since removed by a warm-up).
  Ready, interrupted in the delay: native 5 list-panes (3 for the
  recipient, then display-message and show-options for the caller, then
  2), Go 4 (display-message and show-options for the caller first, then
  4). Pane gone: native 6 commands (list-panes, display-message x2,
  show-options, list-panes x2), Go 7 (display-message, show-options,
  list-panes x3, display-message, list-panes). Server unreachable:
  native 3 list-panes and nothing else, Go 6 (display-message,
  show-options, list-panes x4). From source and not yet separated in a
  run: at preparation alone native probes twice in status when the pane
  is present and snapshots once in resolve; Go has recoverTalkRuntime,
  observeTalkRuntimeOffline (no probe without a recorded runtime) and
  one listing that resolution reuses.
  `Prepare` errors still use `talkFailure`'s generic sentence where
  native is state_error(error, false) (:332).
- [x] Named talk reads the recipient's server as native does (core-opus;
  recovery functions with core-codex). Observed on both arms in the
  evidence step of run 47856044190, by server: ready, native three
  filtered list-panes where Go made two; pane gone, native one and the
  probe's own server identity read where Go listed twice; unreachable two
  on both. Every row ends with one unfiltered `list-panes -a` on the
  caller's server, the workspace capture, on both arms.
  `talkRecipientAvailability` is now native delivery::status (:339-392):
  one status read; Gone is Offline and nothing else is read; anything but
  Present decides nothing; for a present pane recovery runs from that
  observation without listing again, and a second status read after it,
  with a fresh sample of the recorded runtime also when recovery wrote
  the loss, alone decides Offline and NotAgent (the first sample is never the final
  answer; a pane lost between the two is undecided, as native's
  Unavailable). `resolveTalkRecipient` makes its own read, as target.rs
  does. The window between the status observation and recovery's
  compare-and-set write is native's: recover lists nothing (:274-334).
  `TestNamedTalkPreparationMatchesNative` holds both arms to native's
  reads per row and server, including a member with a recorded live
  runtime; `TestNamedTalkReadsTheRecipientAsNativeDoes` counts them per
  case. The dead server's row keeps its own lists (absent recorded
  server, open). Not changed: recipients on other hosts make the reads
  they made (one presence read for a plain program).
- [x] check.go direct-pane tmux error text through the tmux adapter's
  diagnostic (core-opus). The budget and not-started arms of
  `paneLookupFailure` print `tmux.OperationDiagnostic(err)`; only the
  text source moved. check keeps its gates (a tmux command failure with
  its cleanup confirmed, a spent deadline or output past its bound; a
  child not started for a permission or a missing file) and its LookPath
  case, which has no error of the adapter's to word. Existing units
  unchanged and green: `TestDirectCheckLookupErrorsMatchNativeFailure`,
  `TestDirectCheckClassifiesTmuxLookupFailure`,
  `TestDirectCheckReportsSpawnPermissionErrno`,
  `TestChannelByPaneReportsATmuxLookupErrorAsCheckDoes`. It missed the
  first commit after the decision that touched check.go and has its own.
- [x] A failed marker clear after a committed removal or unbind is the
  command's error only in native's cleanup class (core-opus; #7400, the
  built-in member's supervisor left alive by `rm`). Native clears the
  marker after the transaction and keeps the clear's error only when
  `endpoint.cleanup_failed` (binding/operations.rs end_captured_binding
  :1252-1265; host.rs `HostError::cleanup_failed` :362-374: a tmux or
  process error, or a driver's process error, whose child cleanup was not
  confirmed). Go answered CLEANUP_ERROR for every clear error, and `rm`
  then returned before `CloseOwnedAuxiliaries` and `CloseRemovedMember`:
  the identity was gone, later `rm` said NAME_NOT_FOUND, and the kept
  terminal's supervisor was never asked to close. One predicate,
  `markerClearCleanupFailed`, at `retireIdentity` (rm, the API's remove,
  the failed automatic launch) and at `unbindProbed` (unbind on tmux, on
  an external host and on the built-in host).
  `TestAFailedMarkerClearAfterTheCommitIsNativesCleanupClass`, five rows
  red first (rm and unbind on tmux with a plain failure and with a spent
  deadline; rm on the built-in host with no supervisor to reach); the
  cleanup-unconfirmed rows hold CLEANUP_ERROR on both sides of the change.
  In that one class native's `?` at verified_stop/identity.rs :200 skips
  its kept-terminal close too, and so does Go.
- [x] check.go direct-pane tmux error text through
  `tmux.CommandDiagnostic` (core-opus, folded by decision 12-07). Done in
  the commits that followed, closed by reading (go-2, 12-08): the
  pane-target failure of check takes its text from
  `tmux.CommandDiagnostic` in both places (`cli/check.go`, the pane
  lookup's default arm and paneSnapshotFailure), since 074f5cd8f8
  (core-opus) and bbbb371724 (core-codex, the shared paneLookupFailure
  order); check keeps its gate and its LookPath case.
- [x] Named talk settles the recipient before the caller (core-opus).
  Native order (preparation.rs): the implicit caller's host is selected
  (:20-24), then the recipient's status and resolution (:53-97), the
  handoff recheck against what resolution observed (:99-143), the
  caller's observation and identity (:144-157), room membership
  (:177-190), the delay. Go did the handoff recheck and the whole caller
  first, and room membership before the recipient. talk() follows
  native's order; an offline recipient gives the recheck no observed
  binding, as native. Pinned by
  `TestTalkReportsTheRecipientBeforeTheCallerAndTheHandoff` and three
  rows of `TestNamedTalkPreparationMatchesNative` (an unknown sender or a
  room the recipient is not in, each with an unreachable server; an
  unknown sender with a healthy recipient, comparing what was written).
  The caller's step is native identity_context::optional whole: the
  runtime's refusal (codex, pi) and the anonymous-sender warning
  (identity_context.rs :117-131) come after the recipient was
  reconciled, so such a caller is refused after the recipient's touch.
  Thin evidence: no both-arm row is possible without a provider ancestor
  in the fixture; the unit through the `identifyCaller` seam and
  native's lines are the proof. The handoff recheck has no command-line
  surface (the driver switch sets it) and is unit only. In the room row
  of the pair the sender is not a member either.
- [ ] Claude background no-pane hint through native `identity_context::optional` (`identity_context.rs:102–142`). Ported (go-2, 12-08): room dispatch (`room_command/dispatch.rs:111`) and an orchestration job's send (`orch_command/jobs.rs:188–192`), which share `roomDispatchSender`, and resume (`resume_command.rs:98`), through one function, `hintMissingCallerPane` (`cli/room_dispatch.go`); row `TestOptionalCallersHintForClaudeBackgroundWithoutPane`, red first in its own commit. Remains open: orchestration writes (`orch_command/write.rs:88–93`): Go's orchestration write commands select no actor from the caller, so there is no optional caller there to hint for.
- [x] The caller's host choice comes before the recipient (core-opus).
  Native talk chooses which host an implicit sender runs in before the
  room and any recipient work (preparation.rs :21-25,
  caller_context::host, Host::for_caller) and hands that choice to the
  caller's observation (:145). `selectImplicitCaller` is that choice
  alone; talk() takes it first and the later observation uses its
  result, so the driver is read once. An explicit sender reads no host.
  Unit only (`TestTalkReportsTheRecipientBeforeTheCallerAndTheHandoff`,
  the two unstopped rows): it needs an approved external host whose
  read cannot be stopped.
- [x] Accepted (Ben 12-09, final gap review, #6938): `tmt rm --force` of a built-in member whose marker is not active
  (go-2). Divergence for the final gap review (Ben decides). Native closes
  a removed member's kept terminal only for a binding observed Active:
  core `binding/operations.rs` remove_entry :1373-1378 returns the binding
  only then, and `verified_stop/identity.rs` close_kept_terminal :208-213
  closes what it is given, on rm (:200) and on the API (:257-260). Go's
  API remove follows native (`api_identity_action.go`, 'active &&'; pair
  TestAPIRemoveKeptBuiltinMemberMatchesNative, mode
  claude-marker-cleared-ended, socket=kept on both arms). Go's CLI rm
  closes for ANY built-in binding (`binding_mutation.go`
  'binding != nil && Host == "pty"'), so in that state native keeps a
  supervisor serving a terminal nothing is bound to and Go's rm asks it
  to close: Go differs from native and from its own API. No row holds
  either answer on rm: TestRemoveKeptBuiltinMemberMatchesNative has no
  marker-cleared mode.
- [x] Closed with its children (Ben 12-09, final gap review, #6938): What a removal leaves running without saying so, same on both arms
  (go-2, read after run 48027610191's hung race shard; no port). (1) The
  kept terminal's close is advisory: a supervisor that cannot be reached,
  lacks the close capability or loses the Close reply is sent nothing
  more, the wait is 3 s and its result is dropped (native `host/pty.rs`
  close_terminal :351-372, `identity.rs` :211 'let _ ='; Go
  `pty.CloseRemovedMember`, dropped by rm and the API). (2) An extra
  terminal whose supervisor does not answer the ownership question in
  time, or names no owner, is never asked to close and is not in
  terminalsLeft (native `pty/terminal.rs` list_owned :293-323 feeding
  close_all :801-837; Go `scanAuxiliaries`). A test that starts a real
  supervisor must end it itself.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): inside the 3 s
    wait native returns at once when the process cannot be observed
    (`host/pty.rs` wait_for_supervisor_end :784-785); Go's loop polls to
    the 3 s. The result is dropped by every production caller, so no
    caller sees the difference: only the time spent differs. No seam is
    added for it (lead).
- [x] Message of an unstopped host choice (go-2). Native: CLEANUP_ERROR
  "Could not tell which host this command runs in: a process started to
  look for the caller's pane could not be stopped. Nothing was changed;
  run the command again." (`caller_context.rs` selection_failed :66-73,
  used by every host selection: :33, :42, :52, `binding_command.rs`
  :1070). Go said "Could not clean up the host driver. Inspect it before
  retrying.", a sentence native does not have. Now `hostSelectionFailure`
  at the selection's two reads (`cli/focus_external.go`
  selectExternalFocus). Row
  `TestHostSelectionCleanupFailureSaysNativeSentence`, red first in its
  own commit. Left as it was, with why: the same Go sentence for a
  cleanup that fails AFTER the selection, in the caller's observation and
  in the focus operations (`externalFocusFailure`'s other six sites):
  native's text for those is the host error's own and is unread. Two
  tests pass a failure with the old sentence through fakes as a fixture
  value (`caller_split_test.go`, `talk_live_test.go`); they assert the
  pass-through, not the text, and are unchanged. Green in run
  48001142024; on poc/go.
  - [x] Ported (go-2), four of six sites; the fifth is the divergence
    line below and the sixth is reached on neither arm: the
    failures AFTER the selection (`externalFocusFailure`, six sites in
    `cli/focus_external.go`). Ported: the result of the driver's focus
    itself (`externalFocusReport`) prints the driver failure's own text as
    RECONCILIATION_FAILED, native `host/external/session.rs` focus
    :805-807 (ActionError::Evidence); row
    `TestExternalFocusFailureIsTheDriversOwnText`, red first in its own
    commit; green in run 48027610191. Also ported, same function
    (`externalFocusDriverFailure`): the pane route's two driver calls, the
    target's resolution and its discovery (native target.rs :54-55,
    resolve_servers through endpoint_failure and pane_presence through
    binding_failure's Endpoint arm; focus_command.rs :176-180,
    focus_external_pane through endpoint_failure); the row holds the
    function, not the two call sites, which no unit can drive without a
    driver; green in run 48038955820.
    - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): the caller's
      observation before an identity focus
      (`host.ObserveExternalFocusCaller`) is a Go-only check and STAYS;
      native's focus route asks the caller's pane only for a swap
      (`focus_command.rs` :99-110, inside 'if into.is_some()') and an
      external identity focus goes straight to session.focus (:190-199).
    - [x] Closed as READ, not ported (go-2): the selection's other
      failures, next sentence.
    Read to the end and settled: the selection's other failures do not
    exist on either arm (native Host::for_caller, `host.rs` :684-695,
    'only a failed cleanup is an error'; Go's `SelectFocus` returns an
    error only for an unconfirmed cleanup, each of its six returns), so
    `hostSelectionFailure`'s fall-through is not reached. The implicit
    caller's probe is ported through the same function: native
    `identity_context.rs` selected :176-183 maps resolve_servers with
    endpoint_failure and pane_presence with binding_failure, so its one
    error, a driver call whose cleanup is unconfirmed, reads
    RECONCILIATION_FAILED "Driver <name>: External command failed: <kind>
    (cleanup failed)" where Go said CLEANUP_ERROR "Could not clean up the
    host driver...". NO row was red for that site: the probe runs a real
    driver and has no seam; the function's row holds the text only. Open
    until a run is green. For the one site not ported, Go
    answers CLEANUP_ERROR "Could not clean up the host driver. Inspect it
    before retrying." for an unconfirmed cleanup and RECONCILIATION_FAILED
    "Could not verify the selected pane. Inspect the client before
    retrying." for every other error; neither sentence is in a native
    source. Native, read: a focus action's host error is
    `ActionError::Evidence(HostError)` and prints through endpoint_failure
    (`focus_command.rs` identity_failure :52-64, pane_failure :43-50;
    `binding_error.rs` :35-40): RECONCILIATION_FAILED with the HostError's
    own Display ("Driver <name>: External command failed: <kind> (cleanup
    failed)", a driver's refusal, Core's evidence sentence), and any other
    ActionError is "The identity's pane changed before it could be
    focused; nothing changed." Go already has that Display
    (`host.DriverFailure.HostText`, used by check and channel). Not read
    yet, and needed before the port: which driver errors native's external
    focus turns into HostUnsupported or Unverified instead of Evidence
    (`host/external/session.rs`, `host/driver.rs` focus :346-368), and
    whether the caller's observation at the last site is the selection's
    failure (`caller_context.rs` :33) rather than a focus one.
- [x] Closed on present proof (Ben 12-09, final gap review, #6938): Thin row: the live inspection for a named recipient's staged
  transport error (core-opus, open, low). For a named, bound recipient
  whose wake was claimed and whose host input then failed, the
  suggestion (the live form) and the pane in the envelope rest on a Go
  unit (`TestTalkFailuresUseNativeInspectionForms`, the staged rows)
  and a source reading of talk_command.rs :118-124 and :138-149, with
  Correlation.inbox set only at preparation.rs :170 and :336-340 and
  talk_command.rs :388 and :454. Three selected TypeScript rows reach
  the case on both arms (transport-safety.e2e :122 and :263,
  request-state.e2e :181) and assert the code and the stage only; they
  are not edited for the port. A both-arm pin needs a tmux wrapper that
  fails after the real paste (about an hour on tmuxtest.TraceWrapper)
  and a mock-agent member both arms type into, which is the real cost.
- [x] Talk resolution edges (core-opus; from go-2's review).
  A listed pane that is there but not Active (its marker missing or
  another binding's), or gone, is reconciled at preparation as native
  does for every snapshot (target.rs resolve_identity :135-168, core
  binding/observation.rs current_presence): the binding is detached (a
  temporary identity on a lost pane retired) and the name refused with
  NAME_NOT_FOUND before anything is stored
  (`TestTalkResolutionReconcilesAListedPaneThatIsNotActive`; two rows of
  `TestNamedTalkPreparationMatchesNative` with what each arm stored).
  The same for a recipient on an external host, from its driver's
  snapshot (`TestTalkResolutionReconcilesAnExternalHostsSnapshot`, and
  the marker row of `TestTalkToExternalHostTargetMatchesNative`). An
  error of the observation that is not a tmux command's prints the
  operation sentence with its cause (`tmux.OperationDiagnostic`, native
  TmuxError::command(Evidence, error), tmux/binding.rs :288-291), no
  longer Go's endpoint sentence. Go only: native reads the pane
  processes in that snapshot only under a discovery fence, so for a
  recorded server it cannot fail there; Go reads them always and can.
  - [x] A pane an external driver returned whose process start could
    not be sampled is not a lost pane. `host.ProbeExternalBinding` and
    `host.ProbeExternalServer` drop such a pane and still answer Live,
    where native keeps the row with no start (host/external/session.rs
    observe :524-534) and core decides by PID and marker; the readers
    that write on the answer detached a saved binding or retired a
    temporary identity that were there. They read with the keeping
    forms now (`host.SnapshotExternalBinding`,
    `host.ProbeExternalServerPanes`): check, channel by name and by
    target, the binding list, the API's lifecycle evidence (remove left
    the driver's marker on a live pane, stop reported the pane gone) and
    guarded add (a saved name was bound to another pane).
    `TestExternalPaneWithNoSampledStartIsNotLostMatchesNative` runs each
    command on both arms with what it left stored, beside the snapshot
    that really has no pane. Still on the dropping form, because they
    fail closed and write no binding: the usage sample
    (cli/consumption_sample.go, skipped), digest's idle proof
    (adapters/digest/transport.go, nothing sent) and the Ops auxiliary
    terminal (adapters/api/ops_terminal_auxiliary.go, refused); and
    every reader that fences on the start itself (focus, delivery,
    adoption, discovery, the agent name).
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides), Go stricter,
    not changed: native's remove and guarded bind observe an external
    binding with the PROBE (core binding/operations.rs remove_entry
    :1361, bind_guarded :908, through ExternalDriver::probe), so a
    recorded server whose process is gone is Dead and the command goes
    on. Go's two callers read the snapshot form and turn its error into
    unknown: the API remove refuses with AGENT_RUNNING (the host could
    not be observed) and guarded add is unverified.
  - [x] An installed external driver whose capabilities declare no
    capture op is called for a capture, as native calls it
    (host/external/session.rs capture :923-945 asks nothing of the
    capabilities; only a host with no approved driver is "not
    installed"). Go refused before starting the driver and said "Host
    driver fixture is not installed."; it now reports the driver's own
    failure, "Driver fixture: External command failed: Exit { code:
    Some(93), signal: None }" (`host.CaptureExternalPane`;
    `TestCheckOfADriverWithoutACaptureOpMatchesNative`, check by name
    and by target on both arms). Go only: a pane ID outside the
    driver's declared syntax is still refused before the call.
  - [x] Named Talk reconciles a fresh built-in supervisor snapshot before
    storing the request, as native `target.rs` :135-168 and `host/pty.rs`
    :545-636 do. A different or missing marker detaches the binding and
    returns NAME_NOT_FOUND. A snapshot error refuses without detaching
    (`TestTalkResolutionReconcilesABuiltInSupervisorsSnapshot`).
  - [x] External named check keeps an Active pane with an unsampled start
    for the idle readiness check (`check_command.rs:53–66`). The scoped
    snapshot preserves its PID and marker, and the guard still verifies
    the separate recorded runtime and any owner before the claim and
    again before sending. `TestExternalDigestIdleKeepsActivePaneWithoutSampledStart`
    covers the unsampled readiness observations and one prompt after the
    final sender gets a fresh start sample. A conflicting start or marker
    refuses before runtime proof. The host input guard still requires its
    own fresh evidence.
  - [x] Closed with its children (Ben 12-09, final gap review, #6938): "Could not verify the recipient's tmux endpoint." and its
    sibling "…built-in terminal endpoint." are in no native source.
    Ported, each
    with a failing row first: channel by name on tmux
    (`TestChannelByNameReportsATmuxErrorAsNative`; it also read a
    failed listing as a lost pane), a pane target's lookup in channel
    and the pane snapshot's command and evidence errors in check
    (`paneLookupFailure`, `paneSnapshotFailure`), a failed process
    read after an external driver's snapshot
    (`TestExternalObservationProcessReadFailureIsTheDriversAsNative`),
    and a built-in pane target whose socket cannot be looked at
    (`TestBuiltInPaneTargetLookupErrorIsNativeHostError`). Remaining
    paths and the direct Talk slice:
    - [x] Direct tmux Talk and send time. An absent target lookup reports
      `Pane target '<input>' was not found.`; an empty successful scoped
      listing reports `Pane '<id>' was not found.` (exit 3,
      `target.rs` :95-113, `binding/observation.rs` :217-234).
      Confirmed socket denial, server-ID refusal, shared snapshot field
      errors and typed tmux command failures use native's diagnostics
      (`tmux/mod.rs` :157-195, :228-265, :454-507,
      `tmux/evidence.rs` :71-155). At send time a failed endpoint status is
      unavailable before input (`host/driver.rs` :293-324,
      `adapters/delivery.rs` :561-577). Send-now reports a transport
      failure as uncertain, even when preparation failed and the wake
      settles unavailable (`adapters/send_now.rs` :52-66, `delivery.rs`
      :89-95). The red-first fake-command and send result tests pin these
      transitions. A named Talk transport preparation failure keeps
      its prepare stage and cleanup detail (`talk_command.rs` :536-551).
    - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): direct Talk
      keeps its claimed server PID, exact socket/pane, scoped discovery,
      topology and process start proof, including compatible linked
      panes, truncated or ambiguous discovery, incompatible display
      fields, and changes during the re-probe. Native's pane presence
      uses the ordinary snapshot without those extra proofs
      (`target.rs` :95-113, `binding/observation.rs` :217-255,
      `tmux/binding.rs` :279-299, `tmux/evidence.rs` :148-163).
      A failed extra process read or an inconclusive discovery retains
      Go's endpoint refusal. Go also stops on caller-context cancellation
      after buffer staging and before literal input or paste
      (`adapters/tmux/transport.go`). Native's buffer transport proceeds
      to the input command after staging (`tmux/transport.rs` :166-205).
      Go treats those stops as caller cancellation. A binding without
      matching identity evidence after reconciliation also remains
      refused. Built-in resolution is unchanged.
    - [x] 4 built-in sites (check by name, channel by name, two in
      talk_direct.go) print the host error's own text (core-opus):
      `adapters/pty` carries the cause as `pty.HostFailure`, native's
      reason per condition ("Host driver pty: <reason>.", host/pty.rs
      decode_state :164-190, verify_pair :382-396, resolve :491-534,
      snapshot_from :595-642), a failed process read as the command's
      own failure, a failed look or exchange on the socket as "Built-in
      host: <io error>". `builtInEndpointFailure` is the cli owner.
      `TestMemberSnapshotSaysNativesReasonPerCondition`,
      `TestDirectPaneEvidenceSaysNativesReasonPerCondition`,
      `TestBuiltInEndpointFailureIsTheHostErrorsText`. Units only: the
      built-in host has no pair. The four sites keep Go's sentence as
      the answer to Go's own refusals, next entry.
      - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides), stricter
        than native: refusals of the built-in adapter that native does
        not make and that therefore have no native sentence: the socket
        entry's type and mode and the peer's user and process
        (`dialVerifiedPTY`; native `connection` :75-90 asks only for a
        private directory), a supervisor that is not the connection's
        peer, a relaunched launcher for a pane named directly (native's
        resolve does not ask), a recorded binding whose fields do not
        name a member (`inspectMember`'s first test). They print "Could
        not verify the recipient's built-in terminal endpoint.".
        One of them shows under native's prefix: check's capture
        prints `pty.HostErrorText`, which for such a bare refusal is
        "Built-in host: could not verify the built-in terminal
        binding", a sentence native never prints (go-2's read). A
        caller's own spent deadline during an exchange reads as the
        host's io timeout, "Built-in host: timed out"; native's
        connection has one deadline, so it is taken as the same class.
      - [x] Ported (go-2): a pane whose process is gone when its parent
        is asked answered "the supervisor is not the pane process owner"
        where native says "the pane ancestry is unverified"; the pair check
        now builds native's pinned chain (`verifyPanePair`, see the parent
        check entry near the top), so a gone link is "the pane ancestry is
        unverified"; landed in 3cc3dd2ac8. Native lets the launcher itself observe its own relaunching
        pane (`snapshot_from` :599): already in Go by its route (go-2,
        2026-12-08). The general snapshot refuses every reader, and the
        launcher does not read through it: it observes its own pane
        through `ObserveMemberCaller` (`observeCaller`,
        `adapters/pty/member_caller.go`), which admits a relaunching pane
        only to the pane process itself with no marker; used by
        `cli/run_pty.go`.
    - [x] An unbound built-in Talk pane reports server-record errors as
      "Could not record the host server: <operation>" (`host.rs` :433,
      `storage/host_servers.rs` :20-58, `storage/identities.rs` :222-254),
      with the bounded StorageError display, or "Host driver pty: the
      server UUID is invalid." (`host/pty.rs` :518-526).
      `TestDirectTalkBuiltInServerRecordFailureMatchesNative` checks
      both diagnostics and the distinction between read and insert errors.
    - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): 6 sites
      where no error is in hand. Go answers its sentence for a probe
      that is not Live, or a pane that is not active, with no error;
      native's snapshot is Ok or Err (target.rs resolve_identity
      :135-168, current_snapshot), so it has no such outcome and no
      sentence. Three of them, after an external probe, cannot be
      reached as far as the code reads.
    - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): 9 Go-only
      guards, none of which native has a line for: missing wiring (a
      nil client factory, no capture, a store that cannot record a
      server), a duplicate built-in row (binding_commands.go; native's
      schema allows one binding per pane), a pane or a scan other than
      the one resolved.
    - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): 4 Go-only
      refusals that keep the sentence on purpose: the process proof of
      a pane target, which native's snapshot does not make
      (tmux/binding.rs :279-299); an external error that is not a
      driver's (a pane outside the requested scope; native
      host/external/session.rs observe :504-536 returns what the driver
      listed); a tmux client that cannot be built for a reason with no
      errno, in check and in channel (native builds no client: it runs
      tmux and words the spawn error).
- [x] Closed on present proof (Ben 12-09, final gap review, #6938): [proof] Exact tmux command lists in `TestNamedTalkPreparationMatchesNative`
  (core-opus, open). The pair logs both arms' lists and holds them to
  list-panes, display-message and show-options; the commit after its
  first run asserts each arm's exact list, every excess and shortfall
  labelled.
- [x] One tmux trace wrapper: not folded, by decision (tmt-go-lead,
  12-07). The workspace wrapper (restore_e2e_parity_test.go tmuxWrapper)
  must pass server-less calls inside the private namespace that clitest
  pins through TMUX_TMPDIR (its `tmux -V` warm-up, runs outside tmux),
  and test/tmuxtest TraceWrapper refuses every call that names no
  server; the two have different contracts. TraceWrapper stays that
  simple because it guards the host tmux rule.
- [x] Channel evidence detail edges (go-2). Native writes the names in
  the Codex details with Rust's Debug (`{:?}`, `codex/record.rs` recovery
  :556–582, `codex/pane.rs` :67–68); Go wrote them with %q, which differs
  for a control character (`\a` against `\u{7}`) and for a non-ASCII
  letter. Now `output.RustDebug`, the function `ls --detected` and the
  root-move notice already used, moved from cli to `internal/output` so
  an adapter can call it; its limits are the ones written on it
  (printable is Go's table; a path that is not UTF-8 prints U+FFFD where
  native's Path Debug prints the bytes). Native's manual-removal guidance
  has a second form for a path that is not UTF-8 (`claude/channel.rs`
  recovery :703–713); the own-record refusal now prints it
  (`removalAction`), as the unreadable-record refusal of inspect and
  recover already did. Rows `TestEvidenceDetailsQuoteNamesAsRustDebug`
  (red first in its own commit) and
  `TestOwnRecordGuidanceForANonUTF8PathNamesNoCommand` (seen red before
  the change, same commit). Left: `EvidenceError.Error()`'s own sentence
  ("Channel evidence … at %q") is Go's diagnostic text, in no native
  source, and keeps %q. Green in run 48007792906; on poc/go.
- [x] Talk socket permission during staged transport. Native
  `talk_command.rs` :249-256, :536-551, :588-590 reports a confirmed
  denial from the prepare operation as TMUX_PERMISSION_DENIED with the
  retained request. `TestTalkReportsTransportSocketDenialBeforeInput`
  pins named and raw Talk, and holds the existing result for a different
  socket, a secondary cleanup denial, and a failure after paste starts.
  Also open: a both-arm tmux pair for paste and submit faults
  (TS transport-safety :159/:273 and request-state :194 assert only code
  and stage; the whole document is pinned by a unit).
- [x] `CLI-15` Removed with native's Remote relay (#7263, Step 0): `talk --remote`, its
  parse rules and `adapters/remotemsg` are gone; `--remote` is an unexpected argument.
- [x] `CLI-16` Scope `talk --room` to the selected member and recheck membership in the request writer.
- [x] `CLI-17` Compose tmux `talk --passthrough` through the exact person gate, dedicated wake and guarded raw input. Native `talk_command/preparation.rs::passthrough_gate` and `tmux/transport.rs::send_on` map to `TestTalkPassthroughTypesOnlyThePersonsMessage` (refusal order, no durable refused request, exact terminal input, no Inbox attention, and result exemption). New-turn capture correlation remains with the storage/provider hook follow-up. Other hosts follow CLI-02 and CLI-14.
- [x] `CLI-18` Removed with CLI-15: `talk --expect-name` left talk with the Remote route.
- [x] `CLI-19` Complete unchanged notification and batch parity. CLI uses the exact detached worker, fixed window and real typing observation, the worker-owned frame and joined paste admissions, and the final Digest diversion. Native `delivery/notices.rs::full_reply`, short/hostile/limited bodies, Unicode alignment and joined budget map to `TestReplyNoticeFullDigestBytes`, `TestReplyNoticeQuotesExactDisplayLines`, `TestReplyNoticeTransportBounds`, `TestReplyNoticeBatchAlignsUnicodeColumns` and `TestReplyNoticeBatchKeepsLaterRowsAfterBodyBudget`. Native `host/driver.rs::send` unmanaged input and recorded-runtime refusal map to `TestLiveInputDoesNotDowngradeAnUnverifiedManagedRuntime`. Named Talk keeps the original queued attempt and acknowledges its retained incoming revision through the exact wake generation. Direct pane attempts keep their original path. `TestLiveTalkFencesDeliveryAndSettlesBeforeReadingFinal` pins the claim, final read and settlement order. The final Digest, denial, uncertainty, and unsupported-channel fallback match `TestNoticeFinalDigestFoldAndChannelOutcomes`. Unchanged detached callback and offline observer crash recovery cases passed on main-native Rust and nativecompat Go. All seven unchanged batching cases passed on main-native Rust and nativecompat Go, covering coalescing, person bypass, zero-window sends, no uncertain replay, binding replacement, serialized typing deferral and quiet-window reset on actual terminal input. Native log-name bounds map to `TestOnlyGeneratedNoticeLogNamesQualifyForPruning`.
  Native #7001 receipt-based `reply --quiet` uses the quiet final writer. `TestQuietReplySelectsQuietFinalWriter` pins exact input and the acknowledgement without a notice; the private dual-runtime replay check preserves the first final and its quiet marker in both replay orders.
  Native `talk_command.rs::deliver` settles an offline acceptance as unavailable after claiming its one-shot wake. Go uses the same wake owner as live named Talk and skips transport even if the pane reappears. `TestOfflineTalkSettlesItsClaimWithoutReadingForTransport` pins the exact generation. The unchanged offline timeout in `session-routing.e2e.test.ts` captured the original Go states `not_attempted/not_attempted` (wake/reply) and now matches native `unavailable/not_attempted`. It also verifies the timeout hint, observer cleanup, unread incoming item and no replay after binding. The offline timeout, detached callback and lost-observer cases passed together on main-native Rust and nativecompat Go in private sockets.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): the hidden Go reply
    notice worker validates both UUID arguments before work. Native writes
    the header before retrieving the batch even for a malformed batch ID
    (`reply_notice_command.rs:128–139`), and only checks a malformed log ID
    while cleaning up a successful run (`:182–184`, `main.rs:98–112`).
    Normal worker producers supply both IDs in the accepted form.
- [x] `CLI-20` Ordinary named tmux `check` flushes eligible Digest work before capture. Native `check_command.rs::run` and `digest.rs::flush_idle` map to the shared checklist claim, exact settlement, quiet-result gate, and verified idle launch. An unmanaged pane with no recorded driver takes one guarded full checklist. `TestOrdinaryCheckDeliversDueChecklistOnceBeforeCapture` verifies no input or claim for capture-only, the exact retained prompt in the private peer, an intact capture result, and one delivered full checklist across two ordinary checks. It passed against native Rust and nativecompat Go. The keyless tmux fallback uses native descriptor hook classes (`storage/requests/delivery.rs::can_report_idle`). A preferred driver with no hooks, or one with per-launch hooks and no owner, takes the same guarded full wake. The preferred Gemini, ownerless Pi and preferred Claude control ran in the nativecompat pair gate 47737349257. Explicit API flush shares this predicate in its preclaim and send-time checks. `TestAPIChecklistFlushLiveMatchesNativeBytes` pairs the explicit API cases separately.
  An exact tmux %id selector uses the valid TMUX socket without requiring
  TMUX_PANE. An absent or empty TMUX allows one read-only default lookup.
  Indexed targets still require a complete locator.
  Open (go-1): direct %id check rejects a nonempty TMUX that fails
  parseTmuxClaim before lookup. Native target.rs:95-113 and host.rs:644-658
  select the explicit target with an ambient tmux client, whose socket
  selection reads the path prefix independently of the claimed PID and
  session. Keep ResolvePane's exact returned-socket check for a selected
  socket and pin subsequent operations to the observed socket and pane.
  TestDirectCheckExactPaneUsesSocketWithoutCallerPane pins the target
  lookup and capture. Direct tmux selectors now read candidates for the
  exact pane and transport before the live probe, then reconcile only the
  row for the observed server ID. Active bindings supply the identity and
  ordinary Digest flush; capture-only skips Digest. The selector cases,
  active touch, stale saved detach and same pane ID across servers are
  covered by `TestDirectCheckBoundSelectorMatchesNative` and
  `TestDirectCheckBoundSelectorDigestMatchesNative`. Server ID initialization
  and other snapshot failure diagnostics remain open.
  A direct tmux lookup deadline now reports the native exit 1 and
  `RECONCILIATION_FAILED` with `Could not execute tmux operation (ETIMEDOUT).`
  before capture. `TestDirectCheckLookupErrorsMatchNativeFailure` maps
  native `binding_error.rs::expired_target_lookup_preserves_the_cli_error_without_terminal_writes`
  and pins absence after a completed lookup and the command's own
  diagnostic for unconfirmed cleanup. Check, channel, and Talk
  use the same lookup classifier.
  The same direct lookup maps a typed output cap with confirmed cleanup
  to native exit 1 and RECONCILIATION_FAILED with ENOBUFS
  (tmux/mod.rs TmuxError::fmt), before capture.
  A completed lookup that names the exact selected socket and has a
  kernel-confirmed permission denial reports native exit 1
  TMUX_PERMISSION_DENIED and the sandbox advisory. The fake-runner fixture
  uses a non-root effective UID and an owned Unix socket without running
  tmux. A selected executable that cannot start with typed ENOENT,
  EACCES or EPERM also reports native exit 1 and RECONCILIATION_FAILED
  before capture (tmux/mod.rs TmuxError::fmt). The sys classifier keeps
  EACCES and EPERM distinct from a generic permission error. For a failed
  initial PATH lookup, direct check classifies a proven absent or
  non-executable tmux candidate in an absolute PATH as ENOENT or EACCES.
  `TestDirectCheckPATHLookupMatchesNative` pins both refusals with an
  isolated PATH, no tmux process and no capture. Relative paths, unclear
  access and other execution failures retain the existing refusal.
  Handoff. Expand native ordinary fallback for basic drivers and managed Pi without startup-idle support, channel delivery and host/target parity. Bound pane selectors and non-tmux check resolution still need their host adapters.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): a direct %id
    check with a nonempty TMUX that fails the claim parse. Go refuses
    before any lookup (`cli/check.go` checkDirect: caller pane missing);
    native's tmux client takes the socket from the path before the first
    comma, independently of the claimed PID and session (the 'Open (go-1)'
    sentence above). Porting loosens a Go refusal for a malformed
    environment. Unsettled from the entry's lines: a TMUX that begins with
    a comma; whether the bad PID matters after the lookup.
  - [x] Known gap, not ported before the switch (Ben 12-09, final gap review, #6938): Not compared, needs a read of native (frozen): server ID
    initialization and other snapshot failure diagnostics; the ordinary
    fallback for basic drivers and managed Pi without startup-idle
    support, channel delivery and host/target parity.
- [x] `CLI-21` Read and rebucket content-free exchange flow. Rust `parser/tests/messaging.rs::exchange_flow_has_a_bounded_window_and_no_identity_selector` → `TestExchangeFlowNativeDurationAndSelectorRules`. Native `exchange_flow_command.rs` JSON name exclusion and UTC human totals → `TestExchangeFlowJSONDoesNotReadCallerOrIdentityNames` and `TestExchangeFlowHumanUsesCurrentNamesAndUTCBucketTotals`. Main Rust and nativecompat Go were cross-checked on independent snapshots of one offline exchange for matching human bytes and JSON rows.
- [x] `CLI-22` Resolve `x listen` participant names by exact UUID, including
  retired identities, per native `exchange_command/listen.rs` and
  `storage/identities.rs::find_identity_by_id`. A missing row keeps UUID-only
  output. `TestListenNamesExactRetiredParticipant` pins a same-name replacement
  and a missing UUID against a seeded private database.
- [x] `CLI-23` Port remaining channel enrollment and remembered-channel resume. Fresh opt-in Codex `run --channel` qualifies before binding and samples its exact non-npm child before Wait, including across exec. It admits the foreground and thread in one write, then publishes readiness after launch storage closes. Claimed Talk selects the Codex record before paste readiness, and only unsupported reaches guarded paste. The unchanged TypeScript case `explicit opt-in enrolls on a qualified build and cleans the owned endpoint on Ctrl-C` passed on main Rust and nativecompat Go. Native `run_command/channel/tests.rs` disabled preflight → `TestCodexChannelRequiresConfigBeforeLaunchingAnything`; channel refusal and uncertainty → `TestClaimedCodexChannelCanReachPasteOnlyWhenUnsupported`. `TestFreshCodexOptInGetsOneDurableChannelReply` uses the shared fake in a private tmux pane to verify one receipt frame, retained reply, and exact lease/generation withdrawal in both Go builds.
  - Pi channel enrollment, `run --channel` and delivery landed under CLI-02. Pi `channel inspect` and `channel recover` are native ClaudeChannel inspect/recover on `channels/pi` (`inspectAt`/`recoverAt` over the record directory): `TestPiRecoveryRemovesOnlyTheNamedPiEnrollmentAndSocket` and the paired `TestChannelInspectAndRecoverAPiEnrollment`.
  - Fresh Claude opt-in qualifies before binding, enrolls the hook-prepared command without claiming a session, and records the exact owned foreground before admission. Unacknowledged delivery settles uncertainty and observes the same durable request without paste or retry. The unchanged Claude receipt/durable reply and never-ready/no-paste cases passed on main Rust and nativecompat Go.
  - Exact Codex reaping accepts session changes from the admitted lifecycle writer, including Unknown/Ended, under the original owner and runtime fence. `TestReapedCodexSettlesExactLifecycleChanges` pins the refresh and refuses a superseding binding or incarnation.
  Handoff. Fresh Claude and Codex enrollment plus remembered Codex choice are wired. GO1-17 (11331ea458, 615e8e4b40) ported resume_mode, remember_channel, explicit `--channel`/`--no-channel` resume overrides and the remembered Claude resume preflight (`TestResumeChannelPolicyMatchesNative`). Fresh `run --channel` through the npm Codex launcher (native `codex/launch_process.rs` observe_selected, `codex_launcher.rs` layout with a node-named fake) is paired in `TestNpmCodexOptInChannelMatchesNative`. The remembered Claude channel resume pair (TypeScript parity `resumes a saved bound Claude identity with remembered channel=%s`) passes with the Claude start-model port (CLI-23 claude-model, db584807be).
- [x] `CLI-24` Channel inspect and recover support exact binding IDs, named identities, and tmux and built-in pane targets. `TestChannelExactAbsentSelectorsDoNotCreateState` and `TestChannelInspectAndRecoverExactAbandonedGeneration` pin absent output, read-only inspection, generation refusal, exact removal, and repeat recovery.
  Handoff. Eleven private channel reports match Rust. The unchanged Claude acceptance is tracked in CLI-53. A name bound on an approved external host resolves through its driver like native target.rs resolve_identity, and an unavailable or unapproved driver gets native recipient_failure. Text in an approved host's target syntax resolves like native target.rs resolve's pane branch: `server`, `resolve-target`, then pane presence keyed by the host_servers record of the observed server. `TestChannelInspectExternalHostTargetMatchesNative` pairs these with native on the fixture driver (no tmux), including a pane ID that stays a name. A caller inside the external host takes the same path, since native Host::for_target carries no caller. A driver's error answer reads as native endpoint_failure (`Host driver <name>: <message>`), with the restore-access suggestion only for a named recipient. A drifted approved driver keeps its recorded syntax; a target in it reads native `Host driver <name> is not installed.` tmux and external targets reconcile like native reconcile_observed (touch when active, retire a lost temporary member, detach a lost or mismatched binding), with the paired test reading the rows back. A built-in member reconciles against its supervisor snapshot (see CLI-14). A driver's process and decode failures read as native HostError::Driver Display through `host.DriverFailure` (the one driver-failure type, refusals included): `Driver <d>: External command failed: Exit { code: Some(n), signal: None }` (also Timeout, OutputLimit, Spawn, Io, cleanup) and `Driver <d>: <DecodeError>`, paired as fx5/fx6. CallError::Untrusted is ported: an executable that changes after the driver opened makes externalDriver.run return a DriverFailure of kind DriverUntrusted (native driver_protocol/process.rs:208-214, Display 'Driver <d> is not trusted until it is approved again: the executable changed or is no longer private'), counted as nothing ran; TestExternalDiscoveryRefusesForeignAnswersAndExecutableDrift 'changed executable' pins it (native host/external/tests.rs a_changed_executable_is_not_run_until_approved_again; the row previously expected ErrDriverUnavailable). A change before open stays native's Unavailable. A driver killed by a signal reads as native CommandFailure::Exit { code: None, signal: Some(N) } (ports.Bounded.Signal from sys.WaitChildResult); the fx7 channel row and the fx4 check row pair a SIGTERM exit. A failed host_servers record is HostError::ServerIds 'Could not record the host server: <error>' through endpoint_failure (recordExternalServer, TestRecordExternalServerFailureIsNativeServerIdsDisplay). HostError::Process is not on these paths: native raises it only in host/nested.rs:29 (caller ancestry) and host/pty.rs:785, and external discovery maps process failures to HostError::Driver. Divergence for the final gap review (Ben decides): the ServerIds inner text is Go storage's error, not native StorageError Display; a driver answer that is not JSON reads with Go's encoding/json reason text, not serde's. HostError::Evidence for a server that is no longer the resolved one (native external/session.rs snapshot) reads 'Host driver <d>: the server is no longer the one this command resolved.' through DriverFailure kind DriverEvidence (TestExternalSnapshotOfAnotherServerIsEvidence); channel and check render it with the other driver failures (Go's encoding/json reason text is not serde's).
- [x] `CLI-25` Explicit built-in PTY launches compose confirmed member readiness
  and exact saved-session or fresh re-entry. Native `run_command/pty.rs` argv,
  known startup exits, and committed readiness map to
  `TestPTYLaunchArgumentsMatchNativeReentry`,
  `TestPTYStartReportsReentryFailureAndClosesPrivateSocket`, and
  `TestPTYServeReentryConfirmsCommittedRuntime`. Approved external hosts and
  built-in callback context for the remaining providers stay open.
  The kept case reuses the exact launcher exception from native
  `host/pty.rs::snapshot_from`. `TestPTYServeReentryConfirmsCommittedRuntime/kept`
  verifies a successor binding and running foreground on the same supervisor,
  socket and pane after the original foreground ends.
  Built-in Pi callbacks use native `host/pty.rs::caller` evidence from the
  authenticated supervisor, with the exact running member and marker. The
  private `TestPTYServeReentryConfirmsCommittedRuntime/pi` launches a fake Pi,
  rejects a forged owner and verifies persisted late startup and clean exit.
  Set `TMT_GO_PI_BRIDGE_NODE` to an absolute Node executable to run the actual
  rendered extension for the successful startup in that fixture.
  Claude callbacks inside a built-in member observe the caller through the
  member (native host/external/caller.rs adds host::pty::caller when
  TMT_PTY_PANE or TMT_PTY_SOCKET is set), shared with Pi in
  hook_builtin_caller.go; `TestClaudeBuiltinHooksMatchNative` pins startup
  admission, the digest hook and exit against native.
  Codex lifecycle, activity and digest callbacks take the same built-in
  caller first (native provider_hook_command observed_hook_pane uses
  Host::for_verified_caller for every provider); `TestCodexBuiltinHooksMatchNative`
  pins start, end, resume and a refused stale end against native.
  Handoff (go-2, 12-04 night, branch go-2/codex-cb): the hook_codex.go
  hunk is one change in withCodexHookEvidence (observeBuiltinHookCaller
  first, observeHook only without TMT_PTY_*). The built-in launch already
  matched native (observer override, CODEX_HOME and TMT_PTY_* reach the
  member); the test lacked the provider-owned Stop hook the tmux test
  installs, so the fake refused the two-group Stop shape. An embedded
  launch's start after a SessionEnd is refused like native
  Learning::defer (session_learning.rs:637-747): once the launch is
  admitted, only a start on the exact running process is admitted
  (prepareCodexHook). Native probes on tmux and in a built-in member refuse
  every after-end start, and TestPrivateEmbeddedCodexSessionEndThenResume
  now pins those rows, with activity and Digest asserted on the running
  first thread (fake stages `<stage>@1`). Next: port external launch.
  Like native, a managed provider inherits the core selector instead of
  receiving `TMT_EXECUTABLE` (native sets it only for extensions,
  extension_command.rs:71); hook registrations name the launcher, and
  private fakes get it from their test env. Isolation-era difference
  (revisit when home/ moves to the native root at the trial): Go still
  overlays the data root (cli/hook_launch.go, Codex channel
  run_foreground.go) so an isolated member's hooks stay on TMT_GO_HOME.
- [x] Shared retained thread previews in live request frames. The output fixture ports `request_frame.rs::the_thread_line_is_one_display_normalized_bounded_line` and verifies the frame preserves the exact child bytes after the one-line prefix.
- [x] `CLI-26` Support bare provider launches, automatic names and remembered or configured launch selection.
  Handoff. Ported in 679d477f36 (run.go selectRunCommand: native run.rs naming and resume.rs select_command_in; a fresh run has no configured default, LaunchPreset only replays on resume). TestRunCommandSelectionMatchesNative pairs bare, bare-save, remembered, none, collision and dash for Claude on tmux. A bare provider on the built-in host (`run --host pty --save -- codex`, the fake Codex) binds a saved codex-<12 hex> identity and shows native's automatic-name line on the member terminal; native lists that member identically (TestPTYServeReentryConfirmsCommittedRuntime/bare): binding listing observes a built-in member through pty.ProbeMember (native PtyDriver::probe: Dead for a gone or replaced supervisor, Unknown when unobservable, else the Live snapshot with the running program's directory) and the shared reconcile, so ls reports it active with native's built-in pane document. As in native ls, the same reconcile applies to a Dead probe: a built-in member whose supervisor is gone or replaced is detached (a temporary identity retired) when listed, while an unobservable supervisor stays as recorded. Open before ticking: a bare Pi row (fakepi on tmux, CI-only); go-3 added it as `TestRunBarePiMatchesNative` (12-07), green on both arms since 47737122898.
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides) [`CLI-27`]: a child
  Stopped before admission, for Agy and Pi (go-3, 12-08; shown by both
  sides' lines, not ported by the lead's word: an existing guard with
  rows is Ben's to decide). Native `run_command/admission.rs` :172-186
  records a Stopped child for every driver (`record_stopped_launch`, the
  key and the owner kept for duplicate refusal, no delivery; a staged
  session is dropped, :168). Go's storage refuses it for Agy and Pi on
  purpose (`adapters/storage/launch_intent.go` validLaunchChannel
  :352-354, "Stopped holds no lease", held by `pi_launch_test.go` :192
  and :253), and the cli offers it only for a Claude or Codex launch
  without a lease or an npm launcher (`cli/run_foreground.go` :249-252).
  So a stopped Agy or Pi child, and a stopped child of a channel or npm
  launch, stays on Go's live loop.
- [x] Known gap, not ported before the switch (Ben 12-09, final gap review, #6938): Not compared: needs a read of native, for the final gap review
  [`CLI-27`] (go-3, 12-08; under the freeze nothing is read now). Three
  cases the entry below still called open: an exit before admission
  behind an npm launcher; the same on a Claude channel lease; and an Agy
  resume, which Go's resume branch may already cover. Native's lines:
  `run_command/admission.rs` :61-62, :168-176, :279-290 and `run.rs`
  :868-918.
- [x] `CLI-27` Launch arbitrary foreground programs and remaining managed drivers.
  (Closed 12-08, go-3: what stays open of it stands on the two lines
  above. In the tree: the owned child is observed once before Wait,
  `cli/run_foreground.go` :229-237; a Stopped Claude or Codex child is
  admitted, :249-252; an exit before admission is recorded for a fresh
  plain Claude, Codex or Agy, a fresh Pi, a fresh Codex lease and a
  resume, :262 on and :471-482. The text below is the record as it was.)
  Open (go-3, in progress 12-07): native admit_foreground observes the
  unreaped owned child once and admits Live (admit_launched),
  UnreapedZombie (client_exit, ended) or Stopped (record_stopped_launch)
  for every claimed driver, lease or not (admission.rs:61-62, :168-176,
  :279-290). Go's launchForeground starts Wait at the spawn and polls for
  Alive: an exited launch is recorded only for a fresh plain-direct
  Claude/Codex/Agy (settleFreshReapedLaunch) and a resume (SettleResumeLaunch
  BeforeAdmission, da1841c034); 17b52e9fe8 only drops the false warning.
  Still open: a launch stopped before admission, and an exit before
  admission on a channel launch (lease session), a fresh Pi, an npm
  launcher or an Agy resume. Port: observe once before Wait and dispatch
  the three states, with pairs for the fast-exit shapes. Stopped has no
  deterministic pair (a self-stopping child is briefly Live to native's
  one observation): storage units pin record_stopped_launch's exact row
  against native's admission tests and a cli unit feeds a Stopped
  observation through the single dispatch. Those units are the Go proof
  for typescript/test/e2e/run-harness.e2e.test.ts:1138 ('retains a child
  stopped before admission as Unknown and refuses a duplicate launch'),
  whose LD_PRELOAD sqlite-close-gate never loads in the CGO-free Go binary
  (go-2's test-technique note).
  The Live arm admits the exact owned child (spawned pid and start
  identity) for a Claude, Codex or Agy launch without a lease or an npm
  launcher owner, fresh or resumed (ownedChildIsForeground, run.rs:868-900).
  The 'codex' / 'claude' process-name check (ProveLaunchChild) was dropped
  on that route to match native, which never names the owned child; the
  npm-owner and lease routes keep their own proofs. Evidence: core-opus's
  probe 47763354659 (18 codex-channel rows and the resumed-Claude rows of
  claude-channel.e2e.test.ts:1904-1927 never reached running).
  Exited before admission: fresh plain Claude/Codex/Agy, a fresh Pi
  (recordPiExit) and a fresh Codex lease that proved its thread
  (TestCodexChannelExitBeforeAdmissionMatchesNative) are recorded. A Codex
  lease whose foreground proof fails is still admitted like native
  (run.rs:900-918; evidence: run 47768850015's native arm): its two notes,
  no lease session, the enrolled channel remembered, Running or Ended.
  Open: the npm launcher and an Agy resume.
  Open, held pair: a fresh `run --channel` Codex foreground that exits at
  once (TestCodexChannelExitBeforeAdmissionMatchesNative, not in the tree).
  Both runtimes end with the same row (ended, no session, owner kept) and
  status 0, but native's lease proof fails at once (run 47784086527, 0.3 s;
  an earlier native pane also has the readiness note, so native saw the
  child Running) while Go polls an empty thread/loaded/list for the 5 s
  discovery budget (codex_lease.go discoverThread; native
  MAXIMUM_FRESH_DISCOVERY_DURATION, codex.rs:35) and so outlasts the pair's
  wait. Excluded: the plain wrapper layout (native proves its lease on it,
  the 'native talk' control in run 47789938721, so capability, connect and
  initialize work), a liveness or exit check on native's path
  (supervisor.rs:192-207, :381-413 observe no process), and a Go retry of a
  failing step (only a well-formed empty list polls). Remaining candidates
  for native's instant error: store.foreground (record.rs:429-442) or a
  thread/loaded/list call that errors. No Go change until one is shown.
  Launch-pair audit (go-3, 12-07; driver x host, private pairs against
  native). tmux: Claude, Codex, Pi, Agy and plain/basic programs are paired
  (run-select, resume, run_pi_*, run_agy_managed, run_plain). Built-in
  host: Claude and Codex callbacks (hook_builtin_*), Pi and Codex
  (run_pty_test), Agy (run_agy_managed --host pty) and plain/basic
  (run_pty_plain). herdr: only Claude launches and callbacks are paired (run_external:
  run, plain program, resume, naming; TestClaudeCallbacksInHerdrPaneMatchNative).
  Codex, Pi and Agy launches and callbacks are paired in herdr since
  47753615689 (TestRun{Codex,Pi,Agy}InHerdrPaneMatchesNative); CLI-25 is
  ticked. CLI-27 stays open only for the observe-before-wait port above.
  Plain programs and basic drivers landed on tmux (go-2, 12-02) and in a
  built-in member (go-2, 12-03); see the run checklist above.
  CLI stop checks the remembered session in the bound identity snapshot
  before host or process proof, following native `verified_stop/identity.rs`.
  `TestRunPlainProgramMatchesNative` pairs running and ended plain refusals
  with and without close, unchanged rows, cursors, pane and running process,
  plus the remembered ended agent and unbound success controls.
  Handoff. Explicit tmux Pi launch is wired through the versioned private bridge and pre-Wait exact owned-child admission. Native empty and prompted managed startup, forged-owner refusal, late admission and exit were replayed on main Rust and both Go flavors using fixture inputs at 53a36640a2; `TestPrepareExplicitPiPreservesNativeLaunchOrder` and the Pi variants in `TestPrepareHookLaunchScopesHooksAndRecordsIntentBeforeSpawn` pin CLI composition. Next port native plain programs and remaining managed drivers with exact ownership and delivery gating. Built-in Pi callback context and its private replay are covered under CLI-25.
  Pi parity inputs. Seed a private current-schema root and launch an explicit fake executable named `pi` with `run --host tmux --no-channel --save -- Member <fake>`, once with no extra arguments and once with `-- "initial prompt"`. Use `pi --version` output `1.5.2`, independent private provider homes, a fake-only provider PATH and a guarded private tmux socket. Strip inherited launch scopes before run. The fake records its argv and child PID, then sends `session_start` with `reason:"startup"` and `startup_ready:true` through the exact fixture Core. Mutate only the launcher start token for the first callback (native `TMT_LAUNCH_OBSERVATION.owner_start`, Go `TMT_GO_HOOK_LAUNCH.owner.StartIdentity`). Check no session after forgery, exact late session and PID on the real callback, idle only without an initial prompt, and the same stored PID/session with runtime ended after exit 0.
- [x] `CLI-28` Return the native shell status for a signaled foreground. The Ctrl-C status 130 and lease cleanup assertions in `typescript/test/e2e/codex-channel.e2e.test.ts` are covered by `TestFreshCodexOptInGetsOneDurableChannelReply` with the shared private fake.
- [x] `CLI-29` Codex SessionStart warns when both channel locators are set
  and the binding is empty, as native's parent admission does before it
  reads a record (`drivers/codex/channel_hooks.rs:108–137`). The hook
  still exits successfully. `TestCodexStartWarnsForEmptyScopedBinding`
  pins the warning, partial locators, empty generation and SessionEnd.
- [x] Closed with its children (Ben 12-09, final gap review, #6938): `CLI-29` #7373 hook storage diagnostics. Verified launch-bound
  Claude and embedded Codex startup transactions report the first bounded
  packet under `TMT_HOOK_DEBUG=1` (`session_learning.rs:47-52,69-111`,
  `provider_hook_command.rs:1853-1865`). The Codex test pins the packet and
  untagged ordinary, pending, and terminal callbacks. Pane-context, deferred
  startup, session open, close, preference, preset and refresh, and remaining
  provider paths stay open.
  - [x] An exact admitted Claude startup whose write declines reports
    `session-start-transaction - refused - -` with debug enabled. At the
    hook deadline its class is `deadline` (native
    `provider_hook_command.rs:1984–1989`, `session_learning.rs:115–137`).
    The private pair induces a zero-row preference write with debug on
    and off and checks output and the unchanged binding and preferences.
  - [x] Known gap, not ported before the switch (Ben 12-09, final gap review, #6938): Session-open diagnostics stay open. Native opens the writer after
    caller proof (`provider_hook_command.rs:1844–1852`); Go's
    `openExistingHookStore` also serves the earlier caller read.
  - Moved to "Found after the freeze" at the end of this file (session-refresh diagnostics).
- [x] `CLI-29` Compose the verified tmux lifecycle, provider context and
  Digest continuation paths. The remaining lifecycle slices are named below.
  Existing Claude, Codex and Pi hook entry points are wired. The Antigravity
  startup decoder shares the bounded main payload parser with Digest.
  `TestAgyStartupMatchesNativeShapeAndModel` pins unnamed SessionStart,
  first-invocation Resumed decoding, native model normalization and shape
  exclusions. Native dispatch still routes PreInvocation through the prompt
  handler before its lifecycle fallback. For an existing empty, unowned
  tmux binding, `__hook agy` now proves the actual main provider ancestry
  and rechecks its placement and incarnation before the IMMEDIATE binding
  and current/retained preference CAS. `TestPrivateAgyStartupMatchesNative`
  pairs the native `injectSteps` context and stored binding and preference
  bytes on the same private pane, normalizing only the observed timestamp.
  Forged ancestry and stale binding/current/retained fences grant no write.
  The pure PreInvocation
  decoder pins first versus later invocation and first-only prompt text
  in `TestAgyPreInvocationMatchesNativePromptShape`. An exact unowned
  running tmux session now renders native incoming-only ephemeral context,
  rechecks the selection after consented extensions render, and commits
  the activity and prompt boundary together. The shared uncorrelated
  capture path preserves Pi semantics. The private paired test covers
  first, promptless, later Waiting-to-Working, foreign session and later
  no-op callbacks. Binding/preferences drift and batch failure are pinned
  in storage. An unowned PreInvocation on an exact default binding with
  no remembered or retained session now adopts the current Agy runtime as
  Started while preserving the nullable preferred driver and channel. It
  then rereads for the ordinary prompt writer. The paired child and exec-pane
  fixture pins preference and observed-only model bytes, the pane-PID
  SessionStart refusal, no activity on a later first-seen invocation, and
  adoption surviving prompt rollback without emitting context. An
  independent non-interrupted Stop also adopts an empty session after
  installed-observer arbitration. The paired child and exec-pane fixture
  pins NoAdmittedStart with an unbatched failure only for a supplied final,
  activity-only disposition, empty interrupt refusal and exact pane
  interruption. **Divergence for the final gap review (Ben decides): Agy
  independent Stop with a conflicting stored tmux pane start.** Native's
  scoped hook snapshot omits the observed pane start
  (`provider_hook_command.rs:1180-1186`, `tmux/mod.rs:550-571`,
  `tmux/evidence.rs:131-141`), so PID and marker can still prove the binding
  (`binding/observation.rs:61-87`). Go's `ProbeBinding` observes the current
  start and refuses a known conflict, preserving the guard against PID reuse.
  The paired fixture creates that conflict by editing the stored token
  while keeping the pane and marker intact, and pins both outcomes.
  First PreInvocation on an exact default unowned tmux binding with a
  current matching remembered Agy session follows native
  `observe_bound_main_event_with` into the Resumed lifecycle writer.
  It reuses the independent movable-child proof and full binding/preference
  fence, then commits prompt activity against the admitted reread before
  emitting lifecycle system context. The same paired fixture pins preference
  reselection, stale and pending clearing, closure of a previous batch,
  rollback of the prompt alone, and ordinary context on replay. A later
  invocation or pane process cannot admit the session.
  Independently proved movable tmux children can replace a different
  incumbent with a current Agy/default selection. Native
  `AgyObservation::propose` requires the exact incumbent to be Gone,
  including PID reuse, or Alive with an Ended transition. The binding and
  preference CAS clears the previous owner, start refusal and capture
  boundary and preserves the launch row. Native `set_state` also confirms
  the old run's open Digest continuation in the same write, keeping the
  checklist row and stamping `confirmed_at_ms`. The paired private fixture
  pins the retained row and confirmation on replacement, including when
  the later prompt rolls back. SessionStart can
  name a new session. First PreInvocation must match the remembered
  session, and prompt rollback leaves the replacement admitted.
  The private Go/Rust fixture pins admitted rows, output and refusal
  boundaries. The Go storage test pins no-write evidence drift and
  unrelated authority.
  Independent bound Agy SessionStart and exact remembered first-prompt
  fallback now use native `refused_start` precedence and write the
  `encode_refusal` bytes under the full binding and preference CAS.
  The private pair pins provider stdout and diagnostic stderr separately,
  pane process and driver precedence, current live and suspended incumbents,
  unverified caller ancestry and same-incarnation native proposal rejection.
  A forged ordinary prompt does not write a refusal. The non-Running writer
  closes capture and confirms the open Digest continuation atomically, with
  no change to runtime, owner, preferences or launch rows. Storage tests pin
  rollback and unchanged rows on binding or preference drift.
  Ordinary Stop now queues bounded supplied text and model for an exact
  unowned running Agy tmux binding using the native selection fence.
  `TestPrivateAgyStartupMatchesNative` pairs the empty provider output,
  activity-only observer arbitration, supplied final, duplicate, successive
  continuation ends, and interrupt with no final or usage. The storage
  pins keep a historical final with its original batch and leave newer
  activity untouched.
  Main Agy tool callbacks now apply exact unowned tmux activity:
  `PreToolUse` with a bounded `ask_question` moves Working to Waiting,
  and `PostToolUse` moves Waiting to Working. The separate native form
  writer keeps the first tool-ID row and its sent mark, prunes only the
  binding's earlier periods or other sessions, and leaves Waiting visible
  when it fails. The paired fixture checks form document bytes, terminal-only
  API visibility, and retired waiting periods.
  Verified unmarked tmux SessionStart now uses the sole current saved
  Antigravity session and the existing binding reservation/publication path.
  It fences the exact candidate at reserve and activation, then reproves
  the published binding and runtime. The private Go/Rust fixture pins
  fixed naming hints, active and lost prior attachments, excluded
  identities, marker preservation, stale-candidate compensation, and
  native startup model/channel bytes.
  Explicit fresh plain tmux launches stage the early exact SessionStart
  and consume it only on exact owned foreground admission. A sessionless
  foreground keeps the intent and may learn from its exact late SessionStart.
  Native `session_learning.rs::defer`/`finish_records`,
  `run_command/admission.rs::admit_foreground` and
  `drivers/agy.rs::AgyLifecycle::prepare_launch` are pinned by
  `TestManagedAgyStartupStagesAndFencesExactForeground` and
  `TestManagedAgyLaunchMatchesNative`, including the native v6
  `noStartupIdle` document and launch-row settlement on exit.
  The exact unnamed owned foreground now learns Agy's first PreInvocation
  as Resumed before a fresh snapshot admits its first working turn and input
  batch. A failed second transaction keeps the learned session and emits no
  context. Named owned first prompts take the ordinary ephemeral context path.
  `TestManagedAgyLaunchMatchesNative` compares context and durable session and
  capture rows through exit, including a promptless batch, keep and repeated
  uncorrelated turns. A foreign prompt after exact managed admission
  records native's `input/not_admitted` note. The managed first prompt
  records `input/worker_error` when its separate turn write fails, keeping
  the learned session. Later managed
  PreInvocation uses the exact current owned session and native ToolFinished
  transition. Only Waiting advances to Working and records its observed model.
  The paired fixture pins unchanged Working, ephemeral context, absent prompt
  capture, and the unchanged batch set. Managed question-tool callbacks reuse
  the same owner and runtime fence. The paired launch fixture pins the
  original waiting period and exact form bytes on replay, Waiting-to-Working
  on tool completion, and Waiting remaining after a failed form insert.
  Ordinary managed Stop and BeforeDigest now carry the same frozen Agy
  capture selection into preparation. The paired launch fixture pins
  observer ownership, bounded supplied finals, duplicates, continuation,
  activity-only Stop and interrupt. Native's learning-only receipt when an
  installed observer owns Stop is pinned separately with the deferred
  hook-supervision diagnostics.
- [x] Closed on present proof (Ben 12-09, final gap review, #6938): [proof] `CLI-29` Open (go-1) pending hosted parity: ordinary ownerless Codex app-server lifecycle.
  The unscoped Resume and Compact route attributes the shared host and resolves
  the exact thread before pane lookup (`provider_hook_command.rs:926-1000`).
  Foreign and ambiguous threads stay quiet. An exact thread resumes from a gone
  embedded runtime and compacts its unchanged running shared key
  (`drivers/codex.rs:188-217`). A live or stopped incumbent keeps its key and
  records the native shared-runtime refusal. The private pair and unchanged
  Codex e2e row compare the stored-pane context and badges. Same-process
  shared Resume uses the existing exact-key transition, admits again from
  Unknown after the provider end, and records a fenced refusal for an Ended
  runtime (`drivers/codex.rs:199-225`, `provider_hook_command.rs:1825-1839`).
  Unscoped Started, Cleared and Forked also use the exact stored thread.
  Started and Forked admit on the same key or move a gone key.
  Cleared acts only on the same process and refuses a competing incumbent
  (`drivers/codex.rs:188-242`, `binding/session.rs:476-499`). The exact
  thread and incarnation govern admission across remembered modes. The
  attributed app-server supplies the new shared mode (`drivers/codex.rs:1075-1084`).
  The private pair covers embedded and legacy modes on the same key, a gone
  shared incumbent, and live and stopped refusal controls. Different-incarnation
  Compact warns and records a fresh fenced refusal while keeping the stored
  key and preferences. The private pair clears the refusal first and pins
  `shared_runtime` for live and stopped incumbents and `admission_refused`
  after Gone (`provider_hook_command.rs:1750-1757,1800-1838,2117-2126`;
  `binding/session.rs:476-499`). Explicit channel lease routing is separate.
  Independent keyless Started with a different remembered thread of the same
  harness carries the unreported model (`binding/session.rs:150-178`).
  `TestCommitIndependentSessionKeylessStartedRetainsOnlySameHarnessModel`
  pins the Claude and Codex documents and the unchanged admission CAS.
- [x] `CLI-29` Independent provider hooks on a pure external host (go-3,
  12-08; the hosted proof that was owed is in, see the end of this entry). The entry of every independent
  Claude and Codex hook now serves a caller with no tmux locator when its
  variables name exactly one approved external host unambiguously
  (`cli/hook_context.go` `independentCallerHasHost`; the proof is the existing
  `observeVerifiedHookCaller`), and six storage writers take a tmux pane or an
  external host's pane (`storage/agy_hook.go` `independentHookHost`); half a
  tmux locator, an unapproved host and an ambiguous one stay not handled, and
  the built-in PTY host keeps its launched paths. Native's writers have no
  host condition (`provider_hook_command.rs` `commit_session` :2384-2470,
  `commit_main_event_turn_with` :2804-2960, `storage/responses/capture.rs`
  `capture_turn_end` :60-260). No pane badge on an external host needed no
  change: native `refresh_pane_badge` returns for `HostKind::External`
  (`provider_hook_command.rs:2228`), and Go's hook refresh already returns
  for any host but tmux (`refreshRuntimePaneBadge` called with external
  false, `cli/binding_commands.go:425-430`). Compact uses the same
  external caller proof and retains the exact session key, model, turn
  activity and consumption (`drivers/claude.rs:91-109`,
  `drivers/codex.rs:199-209`, `runtime/driver_state.rs:436-469`).
  `TestExternalIndependentCompactionAndRememberedRefusalMatchNative` also
  checks the unbound hint, intact bindings and markers when the remembered
  identity is active elsewhere, and binding of an eligible remembered
  identity (`provider_hook_command.rs:1034-1143`). Hosted proof, in: the
  two `external/<provider>: refuses a live replacement, then adopts an
  ended session and records its next turn` rows are selected
  (`.github/workflows/go.yml`, the `hand-resume.e2e.test.ts` block, beside
  the tmux pair and the `completes its own session before any hook` rows)
  and a leg is green only when every selected case passed on its arm: the
  four e2e legs, Go and native, 270 and 197 selected cases each, were
  green in seat run 47996254484 and in the landing run 47995593813.
  - [x] Legacy external bindings with a NULL pane incarnation use the
    verified caller's matching PID and marker
    (`binding/observation.rs:61-76`). Compact commits the exact running key
    under the binding and preference fence (`provider_hook_command.rs:2384-2416`)
    and leaves the saved pane incarnation NULL. The storage regression
    covers Claude and Codex, and refuses a different runtime and built-in PTY.
    The same optional-start proof reaches independent lifecycle, prompt,
    Claude activity and Stop preparation/direct writers (native
    `provider_hook_command.rs:424-474`, `:551-589`, `:1636-1673`,
    `:1728-1735`, `:2473-2573`, `:2629-2644`).
    `TestIndependentWritersAcceptLegacyExternalBinding` pins admission in all
    seven writers and refuses a known conflicting pane start on both Stop
    paths, including when the provider runs at the recorded pane PID.
- [x] `CLI-29` Claude activity events and their forms (go-2, #6424): a main
  session's approval prompt (a `Notification` of a permission prompt, a
  `PreToolUse` of `AskUserQuestion` or `ExitPlanMode`, a `PermissionRequest`
  for any other tool) and finished tool (`PostToolUse`, `PostToolUseFailure`)
  were silent in Go. Native `runtime/hook_protocol.rs:152-175` names them,
  `runtime/provider_form.rs` decode_claude builds the form,
  `provider_hook_command.rs` observe_activity_event `:2473-2512` observes
  them for a verified caller whose session is admitted, and `:2917-2980`
  keeps the form for the waiting period it shows in. Go:
  `drivers/claude/activity.go` (`DecodeActivity`, `DecodeForm`),
  `storage/claude_activity.go` (`ObserveClaudeActivity`: Working to Waiting
  and back, per tmt-core `activity.rs` Activity::observe; the returned
  period is attribution by phase, not admission) and
  `cli/hook_claude_activity.go` for a launched and an independent caller,
  then the existing `RecordProviderForm`. Units from native's tests;
  `TestClaudeActivityEventsStoreFormsLikeNative` pairs the stored activity
  and `provider_forms` rows after each hook; the TypeScript case "Claude
  form hooks record forms that close with waiting and refuse every answer"
  is selected.
  - [x] Native's read-only shortcut for a finished tool (`:2484-2507`):
    unless the stored activity of the session is Waiting, nothing is
    verified, read from the host or written. Go
    `storage.HasWaitingClaudeToolSession` (the read the Agy shortcut uses)
    before the caller observation; the pair traces each hook's tmux
    commands and requires none for a `PostToolUse` while Working.
  - [x] After the observation native returns the binding's server with
    every observed main event, changed or not (`:2757-2783`): the hook's
    workspace note, now `noteHookWorkspace` in Go. Native refreshes no pane
    badge there (`refresh_pane_badge` is called at `:1994` and `:2052`,
    the lifecycle paths), so there is nothing to port for the badge. The
    traced pair compares the tmux commands the note costs on both arms.
  - [x] The permission summary writes an object as serde_json's Value under
    `preserve_order`: a repeated member once, at its first position with
    its last value (`readSerdeValue`, unit at two depths).
  - [x] A launched caller: `TestLaunchedClaudeActivityEventsStoreFormsLikeNative`
    runs the shared fake Claude under `run` and compares the stored
    activity and forms after each hook (the fake's new `payload <name>`
    step sends a payload the test wrote).
  - [x] A callback checks its supplied tmux claim once before it waits
    (go-2; go-3's hosted row; lead, 2026-12-08, superseding the earlier
    'count difference in Go's favour, nothing to port'). Native proves a
    callback's caller pane with ONE `display-message -p -t <TMUX_PANE>`
    reading pane id, socket path and server pid against `TMUX`
    (`tmux/caller.rs` resolve `:104-131`, asked first by
    `provider_hook_command.rs` observed_hook_pane `:1153`), and only then
    lists the pane. Every mismatch or failed command there is no pane at
    all (`tmux/mod.rs` optional_observation `:827-833`) and the callback
    ends as one without a caller, silently; a failed cleanup, a denied
    socket and a deadline already past stay the pane's failure. Go took
    the claim from the two variables and polled its listing every 10 ms to
    the hook deadline while the pane was missing or the command failed:
    about 100 `list-panes` and the 'lifecycle context unavailable' line
    for a `TMUX` whose socket path differs as text (a link, a moved
    path), a stale server pid with the pane absent, a closed pane, a
    server that is gone (run 48042252174). Now `cli/caller.go`
    checkHookClaim makes the same one check on both callback routes
    (observeCallerWith and Agy's), with `tmux.Client.DiscoverCaller`'s
    existing display-message; the snapshot wait stays for a claim that
    passed (native `:1355-1387`). A start observes its caller on two
    routes in one process (the callback's own and the start context's),
    where native asks once per event (verified_caller `:1636-1651`); the
    two do not share an observation, so the selector remembers the settled
    answer of its one check for the process and the same complete claim
    (an error is not remembered). Three units whose fake discovery
    refused every call on this route were restated to answer that one
    check, once, and still refuse any other discovery
    (TestEmbeddedCodexDigestPreservesCallerSnapshotRefusals,
    TestClaudeDigestNamesOnlyProvedCallerAndBindingRefusals,
    TestAgyDigestPinnedCallerPaneRefusals); they rest on native's lines,
    not on a pair. THE COST, plainly: one more tmux command
    per independent hook event with a matching claim, 2 where Go had 1,
    equal to native. Unit `TestHookCallerChecksItsClaimOnceBeforeWaiting`,
    red first in its own commit; hosted pair
    `TestClaudeActivityThroughALinkedTmuxSocketMatchesNative` (go-3).
    'Not observed' is the no-caller answer (IDENTITY_REQUIRED inside the
    hook, never printed): Claude and the activity hook return the empty
    report, Codex and Pi print their unavailable line only for
    PANE_NOT_FOUND, the Digest worker refuses nothing for an unprobed
    caller without an error, the context reader treats it as no pane
    claimed. Open until a run is green.
    - The first start differs in kind at the same count (6 and 6): after
      the caller proof it is the pane badge of a committed start. Native
      `pane_badge.rs` refresh `:12-55`, `tmux/binding.rs`
      update_binding_cosmetics_until `:456-534` lists the pane and writes
      `@tmt.badge` with a plain `set-option`; Go
      `adapters/tmux/badge.go` updateBindingBadge `:40-67` reads the
      marker with `show-options` and writes under `if-shell` only while the
      marker is still this binding's. That guarded write is the pane-badge
      divergence already on the list for Ben (#6938, comment 7476460130).
  - [x] An independent Claude on a pure approved external host has its
    approval prompts and finished tools observed (`ObserveClaudeActivity`
    takes `independentHookHost`; go-3, 12-08). Hosted pair
    `TestExternalIndependentClaudeFormsMatchNative`: the external
    independent fixture's forms mode sends, after the eligible start, a
    prompt, a question, a permission request and a finished tool; per
    event the hook's output and diagnostic, the stored activity, the
    stored forms and whether the host driver was asked to write are
    compared whole with native, and Go is pinned to working, waiting
    [question], waiting [question permission], working. Green on both arms
    at its first run (48046936537); the storage unit
    `TestClaudeActivityOfAnIndependentCallerOnItsHost` stays.
  - [x] A repeated envelope member (go-3, 12-08): the typed envelope
    refuses a repeat of a member it names and takes a repeat of one it
    does not, on both arms (serde: `duplicate field` for a struct field,
    an unknown member ignored each time; `hook_protocol.rs`
    `decode_activity` :152-175; Go `repeatsActivityField`). Rows: the unit
    `TestDecodeActivityNamesApprovalPromptsAndFinishedTools` holds both
    halves for all eight named members (each shown red by one change of
    the decoder's list), and the launched pair
    `TestLaunchedClaudeActivityEventsStoreFormsLikeNative` sends its
    finished-tool payload with `cwd` twice, so both arms must still take
    it (first run of that input declared).
- [x] `CLI-29` Usage at a Claude or Codex turn end (go-3, 12-08). Every case of
  usage-hooks.e2e was red on the Go arm: no hand-run Claude or Codex Stop
  recorded usage, because Go never queued native's usage follow-up for them
  (`provider_hook_command.rs` `observe_turn`: `usage_on` :504-507,
  `CaptureFollowUp` :537-541, flushed by `flush_capture_follow_up` :648-710);
  only Agy and Pi set it, and storage refused it for an independent capture.
  Written, proof owed in hosted CI: the independent Claude and Codex turn
  ends set the follow-up when `setup::usage_consented` holds
  (`claude.UsageConsented`, `codex.UsageConsented`, the same files the queued
  collectors read) with the payload's transcript path, which is only read;
  `storage/hook_capture_prepare.go` admits it for an independent capture.
  Pair `TestHandRunStopRecordsUsageMatchesNative` (both arms; a no-consent
  row queues and records nothing). Still open:
  - Written, proof owed (go-3, 12-08): an independent Codex Stop with no turn
    id. Native has no activity event for it and still queues the consented
    follow-up as a usage-only event (`provider_hook_command.rs:513-521`,
    `:556-560`; `hook_queue/capture.rs:235-246` keeps the capture's
    coordinates and any real batch and clears the response, the admission
    and a provisional batch). Go: `codex.DecodeTurnlessStop`,
    `observeIndependentCodexUsageStop`, and `HookCapturePreparation.UsageOnly`
    in `storage/hook_capture_prepare.go` (go-1's shape: no capture-less
    record, no invented turn id). Without consent nothing is prepared.
    First runs declared: the pair's `codex without a turn id` cases and
    usage-hooks `records codex usage only for the remembered conversation`.
  - [x] With the hook queue unavailable the usage-only Stop still gets
    its usage follow-up (go-1 storage, go-3 cli, 12-08). Native skips the
    capture when there is no activity, writes no receipt
    (`provider_hook_command.rs:586-592`) and runs the usage follow-up
    (:619-623, :648-683). Go wrote nothing. Storage has a receipt-free
    seam for exactly this shape (`ReadDirectUsageOnlyHookTarget`,
    `CommitDirectUsageOnlyHookSample`, `storage/hook_usage.go`; the queued
    pair and its receipt rule are unchanged); the cli takes it only on
    `storage.ErrHookQueueUnavailable` from the publication, for the
    independent and the launched Stop alike
    (`cli/hook_codex_activity.go` `settleUsageOnlyPublication`,
    `cli/hook_flush_usage.go` `finishDirectUsageOnlyHook`), is silent
    there as native's arm, and notes a hook failure for every other
    unpublished answer, which reads nothing. Rows:
    `TestDirectUsageOnlyHookReadsCollectsAndCommitsWithoutAReceipt`, the
    unavailable case of
    `TestLaunchedCodexStopWithoutATurnQueuesTheUsageOnlyEvent`, and the
    hosted pair's new case `codex without a turn id/missing queue` of
    `TestHandRunStopRecordsUsageMatchesNative` (both arms; first run
    declared). Native's third arm, a publication whose outcome is
    unknown, fails without recording the failure; Go notes it (go-2's
    read; a diagnostic only).
  - [x] A launch-scoped Codex Stop with no turn id queues the same
    usage-only event (go-1 storage, go-3 cli, 12-08). Native builds it for
    any Stop with no activity, launched or not (`provider_hook_command.rs`
    :510-518, :559-561). Go sent the independent one only; a launched one
    ended in the lifecycle classifier and wrote nothing. Storage admits
    the owner-present shape (`storage/hook_capture_prepare.go`,
    `TestOwnedCodexUsageOnlyStopAdmitsNoCapture`); the cli proves the
    launch's evidence as for its ordinary turn end and queues the event
    (`cli/hook_codex_activity.go` `observeLaunchedCodexUsageStop`,
    `queueLaunchedCodexUsageStop`; row
    `TestLaunchedCodexStopWithoutATurnQueuesTheUsageOnlyEvent`, on the
    preparation and the publication with a recording store). Limits: no
    pair drives it on both arms: under `run` the sampler reads the same
    transcript within its cadence, so the arms' stores agree with or
    without this event; the route in `hook_callback.go` has no row of its
    own. An unavailable queue: the line above.
  - Written, proof owed (go-3, 12-08): the usage follow-up after a DIRECT
    capture, taken when the hook queue file is missing or its schema is not
    this binary's. Native runs the same `flush_capture_follow_up` there as
    the queue's flusher (`provider_hook_command.rs:619-623`, `:648-725`).
    Go now does for every provider with a collector after
    `commitDirectProviderCapture` (it was Agy only, so Pi and the launched
    Claude and Codex turn ends dropped it) and after the independent Stop's
    `CommitIndependentDirectCapture` (`finishDirectHookUsage`). The
    independent direct writer no longer closes the wake turn before a usage
    follow-up that can measure it. Pair: the `missing queue` cases of
    `TestHandRunStopRecordsUsageMatchesNative`, first run declared.
    As in native, that follow-up shares the hook's own work deadline: a
    slow collector can spend it and turn the hook's answer into its failure
    output although the capture and its receipt are committed
    (`cli/hook_callback.go`, the spent check after dispatch); the queued
    path does this work in the flusher, outside the hook. No guard added
    that native lacks (go-2's read).
  - [x] The independent direct Stop adopts its real batch after a committed
    provisional capture and an exact fresh Idle observation, as native
    `adopt_direct_batch` does (`hook_queue/capture.rs:250–289`). The original
    receipt keeps its nil batch. `ReadHookUsageTarget` proves the real batch
    against the original binding fingerprint, runtime, session, turn and
    Stop timestamp; `CommitHookUsage` rechecks the receipt, adopted batch
    and sampled snapshot before recording telemetry and closing the wake.
    `TestProvisionalDirectHookUsageAdoptsOnlyTheExactIdleBatch` pins the real
    batch, stale and newer Idle, closed-batch drift, unpublished diagnostic
    and replay controls.
  - [x] Route of a turn end with no follow-up (go-3, 12-08 review: read,
    equal; the premise of this line was wrong). It said native commits such
    an event directly and queues nothing (`provider_hook_command.rs:586-600`).
    Those lines are the direct path of an UNAVAILABLE queue only
    (`Unpublished` with `IncompatibleSchema`, :583-623). Every prepared
    turn end, with or without a follow-up, goes through `enqueue` (:572):
    `hook_flush_command.rs` enqueue :27-42 opens the queue, calls
    `enqueue_observed` (`storage/hook_queue.rs` :440-452) and starts the
    flusher; `enqueue` (:395-430) inserts the `hook_writes` row for any
    valid event and has no early return for an empty follow-up. Go
    publishes it through the hook queue the same way. The one queued write
    seen on Go and none on native in seat run 47906141008 is therefore
    when the row was counted (native's flusher had drained it), not a
    different route; that run's count was not re-read.
  - First run declared (go-3, 12-08): usage-hooks `records claude usage only
    for the remembered conversation` is selected; it also asserts the
    consumption record, which this port did not touch, so a red there names
    the next gap rather than this one.
  - Written, proof owed: the launched Claude and Codex turn ends set the
    same follow-up for a full, uninterrupted turn end (`recordClaudeStop`,
    `commitCodexActivity`); the before-digest capture does not, as native
    `TurnMode::BeforeDigest` (:538).
    Pair for the launched Claude turn end, first run declared:
    `TestLaunchedClaudeStopRecordsUsageMatchesNative` (a Claude started
    through `run` with the compiled fake, consent and no consent, both arms).
    The launched Codex turn end: `TestLaunchedCodexStopRecordsUsageMatchesNative`,
    first run declared, through a `payload <name>` stage added to the
    compiled Codex fake's hook fixture (`test/fixtures/fakeprovider`). It
    has the consented case only: without the owned Stop entry `run`
    registers another Stop observer and the fake's registration check
    refuses to start, so a launched Codex no-consent row needs the fake to
    accept that registration first.
  - usage-hooks.e2e on Go (12-08): four of its six rows are selected and
    green on both arms, `records <provider> usage only for the remembered
    conversation` and `persists <provider> model changes and cache-write
    separately through the CLI` (seat runs 47930963231, 47936963195). The
    cache-write pair needed no production change: the per-model deltas, the
    history baseline and the consumption bucket were already ported and were
    unreachable only while no hand-run Stop queued its usage. The two rows
    left, `samples <provider> before Stop`, wait for the item below.
  - [x] go-3's sweep of api, workspace, usage and drivers/claude for what
    native does outside its report (12-08, read-only at ef7552b8ff: stderr,
    created files and modes under umask 022, environment reads, exit
    statuses; 67 native non-test files). Ported: the sampler's debug line
    names the worker's failure kind, native `tmt: sampler worker {kind}`
    with `CommandFailure`'s Debug text and a non-zero exit as
    `Exit { code: Some(n), signal: None }`, taken from the one owner of
    those kinds, `process.RunFailure` and `process.ExitFailure`
    (consumption_sample_command.rs
    :76-91, process.rs :74-84); row
    `TestSamplerDebugLineNamesTheWorkersFailureKind` (on the wording
    function; that Go's runner reports a deadline as
    `context.DeadlineExceeded` is not proven by it). Named, not changed:
    Go's worker is given `TMT_SAMPLE_DEBUG` (empty when not debugging) and
    the home variable, native's inherits unchanged. Labelled, Go differing
    only where native never goes or being stricter: the home directory is
    0700 when a tmux capture is its first creator (native 0755,
    workspace.rs :467), and the built-in capture and the restore report
    need the home to exist where native creates it; the Claude channel
    directory and record are accepted only at exactly 0700 and 0600
    (`channel/record.go`), native accepts any mode without group or other
    bits (private_file.rs :63-70) and its record read checks no mode; a
    staged file is `.{name}.{random}.tmp` (native `.{name}.{pid}.tmp`),
    seen only after a crash; `HOME` set and empty gives the Ops auxiliary
    terminal `/` (native the empty string), and a non-UTF-8 `HOME` that is
    a directory is used by the restore's fallback (native `/`); with
    `HOME` unset the Claude usage and digest-launch paths have no
    password-database fallback (native `env::home_dir`), unless the
    prepared environment is filled upstream, not traced; the adapter's own
    over-limit fallback for the restore report drops the four members
    without adding `truncated` (the command adds it before calling).
    Also ported: the api command's I/O failure prints native's line,
    `error: Could not write CLI output: {error}` (main.rs :98-112;
    `cli/api_entry.go`; row `TestAPIOutputFailureSaysNativeLine`, on the
    prefix and the status: the cause after the colon is Go's error text,
    `write |1: broken pipe`, where native's is the io::Error's Display,
    `Broken pipe (os error 32)`, here and at the other five sites that say
    the line; one helper for Rust's text would fix all six and is open);
    its two
    Go-only sentences (`api requires stdin`, `api --session requires
    redirected stdout`) and its report of a close failure after a status-1
    session stay, labelled. Read to the end and equal: the api command's
    statuses; the shell answers' `exitCode` and `signal`, which both sides
    copy, nullable, from the capturing runner (the derivation is the
    process runner's, not read); the allowance writer, where Go
    additionally refuses to replace an unreadable store that is not a
    regular file. Open, other owners: the `CLAUDE_JOB_DIR` hint
    (core-codex's Talk follow-up, with `whoami`; native's other
    optional-identity callers, room dispatch, orch jobs, orch write and
    resume, print it too). Not read: what the terminal supervisor gives
    the api's shell and terminal children.
  - [x] Agy's and Pi's files and the limits operation are found below the
    process home with HOME unset or empty (go-3, 12-08; from go-1's HOME
    inventory). Native reads all three through `ProviderEnvironment`'s
    home, `env::home_dir` of the process, the account's entry when `HOME`
    is unset or empty (`skill_installation/providers.rs` :29-47):
    `drivers/agy.rs` `config_root` :56-58 and `app_data_dir` :60-65,
    `drivers/pi.rs` `agent_dir` :50-60 and `sessions_root` :62-64,
    `api/consumption.rs` `limits` :166-171 (unavailable only when no home
    is found at all). Go asked `os.UserHomeDir`, which fails without
    `HOME`: no Agy observer seen and no Agy usage read
    (`drivers/agy/usage.go` `agyUsageRoot`, `hasSetupAgyObserver`), no Pi
    usage read (`drivers/pi/usage.go` `piSessionsRoot`), and
    `consumption.limits` answered `API_UNAVAILABLE`
    (`adapters/api/usage_limits.go`). Each now asks `invoke.HomeDir`, the
    one owner, through a package variable. Rows:
    `TestAgySettingsAreFoundBelowTheProcessHomeWithoutHOME`,
    `TestPiSessionsAreFoundBelowTheProcessHomeWithoutHOME`,
    `TestConsumptionLimitsReadBelowTheProcessHomeWithoutHOME`. Limits: a
    guarded test may not read the account's entry, so each row holds two
    things apart: that the site's home IS `invoke.HomeDir` (by function
    identity; red before the port), and that with a stand-in for the
    account's home the site finds its files without `HOME`; the lookup
    itself is `invoke`'s own row. The other callers of
    `invoke.UserHomeDir` (install, skills, cli; thirty-odd sites) were
    not read here.
  - [x] Claude's files are found below the process home when the prepared
    environment names none (go-3, 12-08; from the sweep). Native
    `config_root` (drivers/claude.rs :337-342) and `config_path`
    (allowance.rs :92-97) join onto `ProviderEnvironment`'s home: a `HOME`
    override that is not empty (`with_child_overrides`, providers.rs :74),
    else `env::home_dir` of the process (`capture` :30-47), which is the
    account's entry when `HOME` is unset or empty. Go read `HOME` from the
    prepared environment alone, which nothing fills upstream (the launch
    passes the child's environment, the Stop-observer check and the usage
    reading pass `os.Environ()`), so without `HOME` it refused: no launch
    hooks composed, no setup observer seen, no usage read.
    `digestLaunchSettings.home` now falls back to `invoke.HomeDir`, the
    one owner, for all three and for the account file. Kept, Go-only: the
    home must be absolute. Row:
    `TestClaudeConfigRootFallsBackToTheProcessHome` (on a seam for the
    process home; `invoke.HomeDir` itself is go-4's and has its own row).
  - [x] A model row carries the one-hour cache write count (go-3, 12-08;
    found by go-4). Native `ModelUsage.cache_write_1h_tokens`
    (`runtime/consumption/attribution.rs:8-63`): written as
    `cacheWrite1hTokens` when not zero, a sixth member of the stored
    compact row (`consumption.rs` `State::document` :323-343, `State::read`
    :296-305), valid only inside a known write count, merged with the
    writes and zeroed when the write count is unknown, read from Claude's
    `cache_creation.ephemeral_1h_input_tokens` (:428-435) and taken out of
    a wake turn's share (`storage/consumption_history/wake_turns.rs`
    :199-221). Go had no such member: `usage.ReadCounterModels` wanted
    exactly five members, so a state native wrote for a Claude session
    with one-hour writes read as no state at all. The sampler then began a
    new epoch at sequence 1 with zero totals at the transcript's end,
    marked as a gap (`runtime/usage/appended.go`, `usage_admission.go`),
    once per session; the resume document's reader dropped that
    consumption from the listing (`storage/resume_state.go`
    `readResumeConsumption`), and a family member's stored state with such
    a row failed the whole family read (`storage/usage_family.go`,
    `errUsageFamily`; only Claude fills the count, so not reached by a
    Codex family today). Ported: `core.UsageModel.CacheWrite1hTokens`,
    the reader and writer of five or six members, `usage.LongWritesFit`
    and `usage.MergeLongWrites`, the Claude parse, the resume row, and the
    store's validity, bucket merge and wake-turn subtraction. Units, red
    first: `runtime/usage` `TestCounterModelsReadNativeOneHourRow`
    (go-4's row, tightened), `TestCounterModelTuplesWriteTheOneHourCountOnlyWhenNotZero`,
    `TestGroupMessageMergesOneHourWrites`; `drivers/claude`
    `TestClaudeUsageMessageReadsOneHourCacheWrites`; `storage`
    `TestResumeConsumptionReadsNativeOneHourRow`,
    `TestUsageModelsRequireOneHourWritesInsideKnownWrites`,
    `TestMergeUsageModelsAddsOneHourWrites`,
    `TestSubtractWakeModelsTakesOutOneHourWrites`. The pair is
    `internal/cli` `TestLaunchedClaudeStopRecordsUsageMatchesNative`, case
    "one-hour cache writes" (go-3/usage-1h-pair): a transcript whose 569
    cache writes are all one-hour, appended after a first turn end; the
    latest reading's and the bucket's model row and the driver state's
    six-member row are the same bytes on both arms (run 47976944894). One
    transcript shape. Open: Digest's pricing of the count
    (`extensions/tmt-digest`) was not read.
  - [x] The first consumption sample inside the prompt hook
    (`commit_main_event_turn_with` :2836-2884, source remembered
    :2936-2960; go-2's reading), which the two `samples <provider> before
    Stop` rows and the two claude-channel `resumed channel` rows need.
    The cause, from the pair below on both arms (seat run 47955687644):
    Go took no reading at the prompt, so its first reading was the
    sampler's tick, after the turn had grown the transcript, and that became
    the baseline (Claude's locator seed at SessionStart was already equal).
    Ported for a launched Claude and Codex (12-08): `cli/hook_prompt_usage.go`
    `promptUsageSample` takes the reading before the prompt's write under
    native's four terms (a payload, a launch owner, no consumption
    remembered, usage consent), from the payload's own `transcript_path`
    through the drivers' consent-checked `CollectQueuedUsage`, bounded by
    the hook's deadline less its commit reserve; the reading rides the
    prompt's own observation (`core.PromptUsageSample` on
    `DigestPromptObservation` and `CodexHookObservation`) and storage
    writes it in that transaction: the sampled state under the activity,
    the source, the sample, and a wake turn the prompt opens measured from
    that sample (`storage/usage_prompt.go`, native
    `consumption_history.rs` :403-427, :455-456, :542-556,
    `wake_turns.rs` :49-83). A supplied sample that is not valid fails the
    whole prompt, as a write error inside native's transaction; no reading
    leaves the prompt as before. `TestLaunchedPromptSampleFactsMatchNative`
    pins both arms after the prompt (sequence 1, a gap, one bucket) and
    after one tick (sequence 2, the bucket sum of output tokens: 5609 for
    Claude, 10 for Codex). The two TypeScript rows are selected by the lead
    once seen green on Go (both are selected and green, 12-08). The
    differences kept are lines of their own after this entry: Codex's
    locator and its prompt without a path, and the two of Go's own
    reading.
    The reading's bound drops a late answer: a collector that returns
    after the bound leaves the prompt to commit without a reading. It does
    not make a collector return; one that blocks past the hook's deadline
    still fails the hook, as on native. Whether a collector returns when
    its context ends (go-3, 12-08 review, by reading, no row): the Claude
    collector and the shared usage reader (`runtime/usage` `source.go`,
    `appended.go`, `drivers/claude/usage.go`, `account_limits.go`
    `readAllowanceInput`) start no process, open no socket and take no
    lock; every open is `O_NOFOLLOW|O_NONBLOCK` and refuses what is not a
    regular file (`sys.OpenEntryNoFollow`, `sys.OpenReadOnlyNoFollow`), as
    native `bounded_file.rs` `read_no_follow` :40-42, so a named pipe at
    the path cannot hold them; reads are capped (the tail limit, the
    allowance limit) and the line scan checks the context per line. What
    is left is a regular-file read on a filesystem that does not answer,
    which no context ends on either arm. Codex's collector reads through
    the same shared reader; its own file and Pi's and Agy's collectors
    are other seats' and were not read here.
  - [x] The woken-turn half of the same native condition (go-3, 12-08): a
    prompt that starts a turn with a wake pending takes a reading too
    (`woken_turn_start` :2839). "A wake pending" is
    `stored.requests.pending_wake`, which is `requests::turns::has_pending`
    (`storage/context.rs` :430, `storage/requests/turns.rs` :7-35): an
    inbox request handed to this identity inside the bound window, sent,
    not withdrawn, with no response, no passthrough and no turn yet. It is
    not the `orchestration_pending_wakes` row that Go's `WakePending`
    reads. Ported: the selection of the prompt's write is one constant
    (`storage/hook_prompt.go` `handoverPendingFrom`) with the read
    `handoverPending` beside it; `ports.RuntimeUsageStore` gains
    `HandoverPending(ctx, identity, nowMs)`, native's `has_pending` by
    name and signature, which only the prompt's reading asks, and only
    where it can decide (a consumption remembered and a prompt with
    text); and `cli/hook_prompt_usage.go` takes the reading under
    `first_sample || (pending && the prompt has text)`. A first version
    carried it as a member of the usage target; the lead and go-1 refused
    that shape (a clock-dependent value in a struct the hook path compares
    whole, paid for by the sampler and the startup read), and core is
    unchanged. Rows: `TestPromptUsageSampleFollowsNativesCondition` (four
    woken cases, and how often the store is asked),
    `TestHandoverPendingIsWhatThePromptsWriteWouldOpen` (the read against
    the write's selection, nine cases; green at its first run, shown red
    with one condition of the clause removed) and
    `TestHandoverPendingReadsTheRequestTables`.
    Limits: units only, on `promptUsageSample` itself and not through the
    prompt's closure; no pair drives a woken launched turn on both arms.
    Timing, labelled (go-1's read): native has the pending handover in
    the caller's snapshot taken at the hook's entry
    (`provider_hook_command.rs` :939, `storage/context.rs` :389, :430);
    Go asks at the reading, after the prompt's context is rendered
    (`renderPromptBoundary` writes nothing) and before the prompt's write
    opens the request turns, so a request at the edge of the bound window
    can be pending on one arm and not on the other. It is also a
    second read after the usage target's and not the same snapshot
    (go-2's read): a handover settled between the two is seen as settled;
    a failed read counts as not pending, so no reading is taken.
  - [x] The second half of the woken turn, for Claude (#6582; go-3,
    12-08): with no path in the payload native falls back to the stored
    locator for a woken turn start (:2847-2859) and samples it through
    `sampling_turn`, which for Claude is `sampling::located`
    (`runtime/sampling.rs` :49-57): the projects root joined with the
    locator, taken only when that path gives the same locator back.
    Ported: `drivers/claude` `CollectStoredUsage` (consent as for the
    payload's path; `CollectQueuedUsage` keeps its rule of the payload's
    path only, both share one tail) and `cli/hook_prompt_usage.go`, which
    without a path reads only for a prompt with text whose handover is
    pending and whose target holds a stored locator. Cost, as the lead
    allowed: a prompt without a path now reads the usage target and asks
    the pending handover, where it returned before touching the store.
    Rows: `TestClaudeStoredLocatorIsSampledLikeThePayloadsPath` (the same
    reading as the payload's path gives; five locators refused) and
    `TestPromptUsageSampleReadsTheStoredLocatorForAWokenTurnWithoutAPath`
    (six cases). Units only; no pair drives a woken prompt without a
    path on both arms. A payload path the driver does not take as a
    locator counts as none, as native's `or_else` (go-2's read): the
    collector's answer with no locator sends a woken turn start to the
    stored one, the pending handover asked once
    (`TestPromptUsageSampleReadsTheStoredLocatorWhenThePayloadsPathIsRefused`,
    six cases).
- [x] The learning failure a LAUNCHED session's hook saves when its
  observation fails is already Go's, for the Claude activity route too
  (go-3, 12-08, by reading; the offer of 9e882dfd61 said "not ported and
  not checked", which was wrong on the first count). Native `execute`
  (`provider_hook_command.rs` :168-182): on a failed result with a launch's
  learning it calls `learning.fail`, prints `tmt: session-learning
  diagnostic could not be saved.` when that fails outside a worker, and
  enqueues the learning's terminal, which `enqueue_terminal`
  (`session_learning.rs` :250-253) does only for a deferred learning, a
  turn end. Go's hook wrapper does the first two for EVERY failed
  callback with a launch scope (`cli/hook_callback.go` :209-228: `run.failed`
  is the budget's `failed`, which `noteHookFailure` sets, or a failed
  report; then `recordHookLearningFailure`, `worker_error` or
  `budget_timeout`, and `hookLearningUnsaved` when it cannot be saved),
  and a turn end records nothing there, as native defers it. So the
  failed Claude activity observation of the port reaches it with no new
  code. No row drives a launched Claude activity failure end to end.
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides) [`CLI-29` usage]: on a replayed
  launched Codex prompt (the same turn delivered a second time) whose
  first delivery found no readable source, native takes the reading at
  the replay and Go leaves it to the sampler's next tick (go-1's
  reading; the lead's decision, 12-08). Native drops the duplicate
  activity transition (`binding/session/activity.rs` :92-113), takes the
  reading's own state as the next state (`provider_hook_command.rs`
  :2898-2906) and commits it with no turn boundary (:2936-2960). Go's
  hook stages the same reading, and `storage/codex_activity.go` returns
  at the unchanged turn before the sample is written, by intent: the
  context half is ported (c78d798f84, pair
  `TestLaunchedCodexPromptReplayShowsItsContextMatchesNative`) and its
  storage rows assert that the staged sample stays unwritten. What
  differs: which writer takes that first reading and when, at most one
  sampler cadence (five seconds) later on Go, and the wake-turn
  measurement if that replay opened one. No row: a hosted pair would
  race the sampler, whose first reading has the same shape (sequence 1,
  a gap) and which the store does not tell from the prompt's; native has
  no test of the case (searched 12-08: `provider_hook_command/` tests,
  `activity.rs` tests, `consumption_history/tests.rs`). No such replay
  has been observed from Codex.
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides) [`CLI-29` usage]: the rule that
  turns a payload's path into a locator differs in two corners, both
  needing a path a provider does not write. Native `sampling::locator`
  (`runtime/sampling.rs` :33-47): absolute, extension `jsonl`, under the
  root by `strip_prefix`, every component normal, at most 4096 bytes, no
  control character. Go `usage.RelativeLocator` and `ValidLocator`
  (`runtime/usage/source.go` :65-83) add `filepath.Clean(path) == path`
  and test the extension with `filepath.Ext`. (a) A path that is not
  clean (`<root>/a//b.jsonl`, `<root>/a/./b.jsonl`): native has the
  locator `a//b.jsonl` and samples that path; Go has none, so a woken
  turn with a stored locator reads the stored one instead and every
  other prompt or Stop takes no reading where native takes one. (b) A
  file named exactly `.jsonl`: Rust's `extension()` is none and native
  refuses it; Go's `filepath.Ext` is `.jsonl` and Go samples the
  payload's path where native falls back or reads nothing. Found on
  go-2's read of the stored-locator fall-back; no row.
- [x] Known gap, not ported before the switch (Ben 12-09, final gap review, #6938): [`CLI-29` usage] Stays open, Codex (another seat's collector): Codex
  stores no locator at a launched SessionStart (native does; on Go the
  prompt's write stores it), and a launched Codex
  prompt without a path takes no reading on Go, woken or not. Native
  discovers the rollout by session for ANY locator-less sample
  (`sampling::codex_turn`, `runtime/sampling.rs` :59-, `drivers/codex.rs`
  :846) and reads the stored locator for a woken one. What it needs:
  a stored-locator entry in `drivers/codex` beside `CollectQueuedUsage`
  (as Claude's `CollectStoredUsage`), passed as the stored collector at
  `cli/hook_codex_activity.go`, and the discovery by session.
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides) [`CLI-29` usage]: what
  counts as "no consumption remembered" for the prompt's first reading
  differs in two stored states, both shown by the two decodes' lines
  (go-3, 12-08; neither is a state the writers are known to leave, and
  there is no row). Native asks
  `lifecycle.state_consumption(state).is_none()`
  (`provider_hook_command.rs` :2836-2838), which is `Document::read` of
  the WHOLE stored document (`runtime/driver_state.rs` :193-240: "one bad
  field makes the whole document unreadable", and the members must fit
  the state's version); Go asks `usage.Previous` of the `consumption`
  member alone (`runtime/usage/state.go` :31-80; `usage.Document` checks
  the version range, the size and the member names only). (a) A document
  whose consumption is good and whose model, usage, activity, observed
  or noStartupIdle member is not: native has no consumption and takes a
  reading; Go has one and takes none. (b) A consumption without a
  cursor: native reads it (`runtime/consumption.rs` :313, the cursor is
  optional) and takes no reading; Go's `Previous` returns nothing
  without a cursor (:53) and takes one. Not compared beyond these two:
  the member-by-member validity of `State::read` against `Previous`
  (totals, the family carry, the model rows). Cost note, not a
  difference in outcome: Go reads the usage target once more before the
  prompt's write, where native has it in the stored entry it holds; one
  more store read per prompt, no tmux command.
- [x] Accepted (Ben 12-09, final gap review, #6938): `CLI-29` Divergence for the final gap review (Ben decides): an
  independent prompt whose binding another writer changes between its
  adoption and its observation (go-3, read to the end 12-08; no code, no
  row: it needs a second writer inside one hook). Both arms adopt the
  session in a write of its own and then check again; a prompt that is no
  longer current answers nothing, exit 0, empty stderr, with the session
  already recorded, on both arms (native `provider_hook_command.rs`
  `adopt_initial_session` :287-355, called at :2595; the checks
  :2630-2646; `run.stopped(Stop::NotCurrent)` :2685-2686 and :2607-2611,
  which writes only into a launch's learning, :1586-1592. Go
  `admitIndependentHookKey` (`cli/hook_context.go`), the first read of
  `commitManagedPrompt`, `ObserveDigestPrompt` returning false). The
  first reading of integration run 47930377158 said native has no such
  shape; that was wrong. The one difference: after the adoption Go
  re-reads the snapshot from the store and native goes on with the one
  it holds, updated by hand (:351-353). A writer that changes the binding
  in that gap stops Go at the re-read: silent, before the context is
  rendered, so no extension callback runs. Native renders the context
  (the callback runs), then reads the stored context again because a
  prompt or an adoption happened (:2725-2749) and returns `Err(())` when
  the binding or the preferences are no longer the ones it holds (its
  writer would refuse the same way, `commit_main_event_turn_with`
  :2936-2960: `commit_observation` false, `return Err(())`); the hook
  ends as a failed callback: no context, the lifecycle diagnostic of a
  failed hook (execute, :150-162). Go has that second check too, with
  the same failure (`commitManagedPrompt`'s recheck); the silent return
  is the extra read before it. So in that race Go is quiet where native prints
  its failure line and has run the extension. None of the three Go
  returns is known to have fired; the pair's failure message tells them
  from a dropped extension line.
- [x] `CLI-29a`. Agy same-process turnover and independent SessionStart admission.
  Independent tmux SessionStart refreshes the exact Agy/default session of
  an unowned process and can change the key only after a provider Ended
  boundary in Unknown. `TestPrivateAgyInitialPromptAdoptionMatchesNative`
  compares the same-key refresh, conflicting key refusal, ended-process
  refusal and turnover, including capture and continuation state.
  `TestAgySameIncarnationTurnoverFencesAndRollsBack` pins binding and
  preference drift and rollback in the same transaction.
  Independent SessionStart also admits exact non-pane replacements over
  plain programs and when no current session is remembered. It applies
  native `SessionPreferences::launched` before remembering the new session,
  restoring the retained Agy model and channel while preserving other
  history. `TestPrivateAgyStartupSelectionsMatchNative` compares the native
  admissions and refusals, and `TestAgyPlainStartupFencesSelectionAndRollsBack`
  pins the binding and retained-selection CAS and rollback.
  The unowned first PreInvocation fallback admits the exact same child
  with matching remembered Agy coordinates. It follows native
  `observe_bound_main_event_with` and `AgyObservation::propose`: a current
  Running key is ordinary activity, and Unknown allows a key change only
  after Ended or Resumed. The separate prompt write follows an exact
  successor reread. `TestPrivateAgySameChildFirstPromptMatchesNative`
  compares ordinary prompts, recovery, refused starts and prompt rollback,
  including the capture and continuation before the prompt transaction.
  Managed Running SessionStart replay verifies the exact named process
  and live owner, then uses the current binding and preferences fence.
  Native `Learning::defer` and `commit_session` let this path refresh a
  model and preset even when its launch observation has expired or been
  pruned. `TestManagedAgySessionStartReplayMatchesNative` compares preserved
  Working activity and captures, the no-startup-Idle marker, refusals and
  optional settlement. `TestManagedAgyReplayFencesCurrentSnapshot` pins
  drift and settlement rollback.
  Managed prompt and eligible tool callbacks continue an exact owned
  Unknown binding at a Cleared, Resumed or Ended boundary, then process
  the callback against the reread successor. `ContinueAgySession` follows
  native `continue_awaiting_session`: it remembers the reported session
  without selecting a driver or changing the existing owner, transition
  or provider document. The old capture closes on a key change; a known
  previous key also confirms its continuation.
  `TestManagedAgyAwaitingContinuationMatchesNative` compares the paired
  callback paths and `TestAgyContinuationFencesScopeAndRemembersWithoutSelecting`
  pins the writer. Approved external Agy callbacks accept a NULL recorded
  pane start after the live ancestry, pane PID and marker proof
  (`binding/observation.rs:61-85`). The provider at the pane PID still has
  to match the observed start. `TestAgyWritersAcceptLegacyExternalBinding`
  pins startup, start refusal, prompt, tool activity, continuation and
  Stop, with an exact-binding drift refusal in each writer.
  `TestRunAgyInHerdrPaneMatchesNative` pins callback admission with NULL
  and refusal when the known start conflicts with the live pane.
  Ordinary managed Stop also continues the exact session
  before capture. `TestManagedAgyAwaitingStopMatchesNative` compares same
  and changed keys, interrupt, installed-observer refusal and publication
  failure after continuation, including the definite-unpublished failure
  entry and receipt described in CLI-29e.
  For capture-only replies (#7128), the Agy Stop worker ends after
  BeforeDigest capture, ahead of launch continuation or checklist claim.
  `TestManagedAgyAwaitingDigestMatchesNative` verifies scoped and discovered
  Stop leave awaiting sessions and pending items in place and that a Running
  Stop still records its final.
  Independent SessionStart also admits a recorded sessionless plain runtime
  that execs Agy in place. Native `refused_start` and
  `AgyObservation::propose` admit the pane process only for this exact
  PID/start match. Admission keeps the recorded owner, if any, and closes the
  old capture on the first provider key while leaving the continuation open.
  `TestPrivateAgySameProcessPlainExecMatchesNative` compares context, retained
  preferences, exact launch and preset, and the owner's activity or startup
  Idle fence. `TestAgySessionStartPaneProcessRequiresExactSessionlessPlainRuntime`
  pins the pane exception, and `TestAgyPlainStartupFencesSelectionAndRollsBack`
  pins drift and rollback.
- [x] `CLI-29b`. Closed (tmt-go-lead, 12-09): nothing below is missing; every test it names is in the tree and green in integration 48262121936 (poc/go 3cc3dd2ac8). The Stop scope test was renamed `TestAgyPTYStopCaptureRequiresExactScope` in 5d60cc2bf4. Agy built-in PTY and remaining host callbacks.
  Fresh managed plain Agy SessionStart now uses the verified PTY member
  and exact launch owner, following native `observed_hook_pane`,
  `host/pty.rs::caller` and `Learning::defer`. The callback requires a
  matching live supervisor, member and marker; malformed or mixed claims
  cannot select the tmux path. `TestManagedAgyPTYSessionStartMatchesNative`
  checks the fake executable, pre-admission staging with a frozen private
  binding, late startup with context, exact v6 state and launch exit.
  `TestManagedAgyStartupStagesAndFencesExactForeground` pins early stage
  consumption and refuses a mismatched child and an unscoped prompt.
  Managed PTY PreInvocation and tool callbacks now reuse that proof and
  the native `observe_bound_main_event_with` writer boundaries. The first
  admitted prompt learns a session before a separate prompt transaction.
  Awaiting callbacks continue only the exact owner and child, and reaping
  that child settles its continued Running session. The paired
  `TestManagedAgyPTYPromptAndToolsMatchNative` covers prompt capture and
  context, continuation, and the separate Waiting/form writes. The storage
  test refuses pre-admission managed prompts. Native refusal diagnostics
  remain in CLI-29e.
  Ordinary managed PTY Stop now follows native `observe_turn`: the
  same scoped owner and child are proved before continuation and exact
  capture preparation. `TestManagedAgyPTYStopMatchesNative` compares
  supplied, duplicate and continued finals, activity-only and interrupt,
  setup observer authority, and awaiting continuation through a failed
  queue write. `TestAgyPTYStopCaptureRequiresExactScope` pins an
  ownerless or changed binding, owner, runtime, session or selection
  and refuses other drivers using the Agy scope.
  Independent SessionStart now learns a named child on an already bound
  empty PTY. It resolves the exact recorded supervisor UUID before admission,
  matches the marker and both live starts, and keeps the new session unowned
  per native `host/pty.rs::resolve` and `AgyObservation::propose`.
  `TestIndependentAgyPTYSessionStartMatchesNative` pins the child, pane and
  foreign-driver outcomes and rejects registry, marker and start drift.
  `TestAgyIndependentPTYStartupFencesIncarnation` pins exact current
  binding and refusal of unproved replacement.
  Independent PreInvocation and non-interrupted Stop also use native
  `adopt_initial_session` on the default empty PTY binding, including an
  exact provider pane process. They preserve the preferred driver and
  channel, and reread the unowned session before the separate operation.
  `TestIndependentAgyPTYInitialAdoptionMatchesNative` compares prompt
  context, promptless and later prompts, rollback after learning, and
  batchless no-start Stop receipts. Empty interrupt and setup observer-owned
  activity refuse before adoption. `TestAgyInitialAdoptionRejectsOccupiedOrChangedSnapshots`
  covers both hosts and pins the binding and current/retained preferences CAS.
  Already-admitted unowned PTY prompt, tool and Stop callbacks now require
  the exact Running Agy/default session and incarnation before the existing
  writers. Native `main_ancestor` permits the provider as the pane process;
  `TestIndependentAgyPTYRunningCallbacksMatchNative` compares child and pane
  prompts, forms, duplicate/continued finals, and interrupts.
  `TestAgyPTYToolActivityFencesPaneAndOwner` pins the pane start, owner and
  preference fence. Fresh SessionStart refuses the pane process.
  Independent SessionStart on an unmarked PTY rebinds the sole current
  saved Agy/default identity through native `bind_remembered` and
  `publish_reserved`. The recorded supervisor UUID is read-only, marker
  publication expects an empty slot, and an unproved old attachment stays.
  `TestIndependentAgyPTYRememberedRebindMatchesNative` compares child and
  pane startup after PID reuse and pins the unregistered, ambiguous and
  marked refusals. Activation drift clears only the exact published marker.
  An occupied independent PTY now admits a different proved Agy child
  only when native `AgyObservation::propose` would. The incumbent must
  be gone, including exact PID reuse or an unreaped zombie, or alive with
  a recorded Ended transition. Native's pane-process, live Running, and
  unknown diagnostics leave admission and preferences intact.
  `TestIndependentAgyPTYStartupReplacementMatchesNative` compares the
  durable results on both binaries. The storage CAS also fences binding
  and preference drift and ends the replaced run's capture and continuation.
  Bound independent SessionStart with tmux and built-in PTY locators
  follows native `Host::for_verified_caller` and `host/nested.rs`. One
  parent/start ancestry precedes both probes. The nearest conclusive pane
  wins after its ancestry prefix and scoped snapshot are rechecked.
  `TestIndependentAgyPTYNestedStartupMatchesNative` pins both host outcomes,
  the read-only winning PTY UUID and partial, conflicting or inconclusive
  locators. Exact shell ties, PID reuse, failed cleanup and evidence drift
  refuse in the focused selector tests.
  Bound independent SessionStart now also accepts one approved external
  caller, alone or beside tmux. Native `Host::for_verified_caller` orders
  the protocol caller inquiry before server resolution. A null or off-chain
  loser leaves the registry untouched. An external winner needs the exact
  recorded server UUID, pane incarnation and binding marker.
  `TestIndependentAgyExternalStartupMatchesNative` checks both winners,
  locator classification, driver call order, failure without fallback,
  and the unregistered, changed and unmarked cases. Unmarked external
  remembered rebind uses the existing registered UUID, conditional
  empty-marker publication, exact prior-attachment loss and the same
  reserve/activate transaction as PTY. CLI-29b2 covers the prior binding's
  separate pre-reservation reconciliation.
  Inconclusive publication keeps the reservation until exact compensation
  can confirm the marker is absent or clear the invocation's binding ID.
  `TestIndependentAgyExternalRebindMatchesNative` pins the provider proof,
  bound child and pane-before-refusal ordering and prior-attachment cases.
  Bound ordinary PreInvocation and tool callbacks reuse the strict external
  caller selection and require an exact unowned Running Agy/default session
  and current preferences. The verified external pane process or its verified
  Agy child can submit activity. The paired
  `TestIndependentAgyExternalPromptAndToolsMatchNative` covers standalone
  external, nearer external and nested tmux selection, prompt capture and
  context, tool transitions, form replay and best-effort form writes. A
  synthetic stale tmux pane-start row can still yield read-only context in
  native, while Go refuses. Neither writes in that case.
  Ordinary external Stop follows native
  `provider_hook_command.rs::observe_turn` for an exact unowned Running
  Agy/default session, with the same capture fingerprint and queue.
  `TestIndependentAgyExternalStopMatchesNative` pins standalone and
  nested host selection, exact child and pane proof, retained payload
  final, activity-only Stop, interrupt closure, and marker/runtime/session
  and preference refusals. `TestAgyExternalStopCaptureRequiresUnownedBinding`
  pins storage refusal with a matching owner and on selection drift.
  Managed and unbound external Stop remain separate.
  A named unowned PTY runtime with the exact current Agy/default session
  now accepts a model refresh for the same key. The already-admitted pane
  process qualifies with the exact start, per native `refused_start`.
  `AgyObservation::propose` permits a different key from Unknown with last
  transition Ended, while refusing a conflicting live key and terminal
  Ended. `TestIndependentAgyPTYSameIncarnationStartupMatchesNative` pins
  both pane and child results, capture and Digest closure on turnover, and
  their preservation on refresh. The binding/preference and rollback
  tests cover both tmux and PTY. Keep Digest in CLI-49f and consented
  transcript/usage in CLI-29c.
- [x] `CLI-29b1`. External remembered rebind with legacy drivers (runs 47730450002, 47732821698).
  Native `host/external/session.rs::publish_if` publishes unconditionally
  for drivers without `conditionalPublish`. Ported (12-07): every external
  adoption (`openExternalAdoption`) admits a driver without it; publish
  sends the expected binding, and reads Refused as not published, only for a
  conditional driver (:675, :692). The legacy variant of
  `TestAddExternalHostTargetMatchesNative` pairs guarded add, listing, an
  occupied pane and the same name again. The legacy variant of
  `TestRememberedClaudeStartInHerdrPaneRebindsMatchesNative` pairs the
  remembered rebind itself in a herdr pane.
- [x] `CLI-29b2`. Agy remembered rebind uses native
  `binding/operations.rs::reconcile_before_bind` before reservation.
  It reuses the binding presence writer to touch an active attachment or
  detach a lost or marker-mismatched saved binding. The write compares
  the frozen binding and remembered selection. Paired private tmux and
  external fixtures pin active touches, unknown refusals and detaches
  that survive a later conditional publication refusal. The PTY fixture
  pins detach surviving a later activation conflict. A kept PTY reports
  its supervisor's pane PID without claiming a live child incarnation.
  Native production calls to `bind_existing_identity` are
  `provider_hook_command.rs::bind_remembered` and
  `run_command/run.rs::run_bound`. The Agy SessionStart path of
  `bind_remembered` is covered here. The unchecked entries below track
  the other eligible provider hooks, the run caller, and the separate
  non-automatic named callers of `binding/operations.rs::bind_with_origin`.
- [x] `CLI-29b2` follow-up: Claude, Codex and Pi starting hooks
  (`bind_remembered`) on tmux. A SessionStart (Pi session_start) in an
  unmarked tmux pane with no binding binds the sole saved, unretired
  identity that remembers that session for the harness
  (`ReadRememberedStart`, native storage/context.rs
  context_by_remembered_session), through the Agy binder now shared in
  hook_remembered_bind.go, then continues as Bound; any refusal keeps the
  unbound hint. `TestRememberedProviderSessionStartRebindsMatchesNative`
  pins the binding, marker and absent hint for all three.
- [x] `CLI-29b2` follow-up: the same starting-hook rebind in a built-in
  member or an approved external pane. unboundStartContext observes such a
  caller through the Agy caller owner (observeAgyCaller, unmarked allowed)
  and bindRememberedStart publishes through its member or host evidence.
  `TestRememberedClaudeStartInHerdrPaneRebindsMatchesNative` pairs the
  external case (run, unbind, a hand-started Claude in the herdr pane).
  With nothing remembered such a start prints the unbound hint, like
  native: provider_hook_command.rs observed_hook_pane (:1133) resolves the
  caller through Host::for_verified_caller for any host, bind_remembered
  refusals fall to Caller::Unbound{marked: false} (:1058-1063), and a
  starting event on it encodes context_command::unbound_text (:1640-1648);
  Go was silent off tmux. A caller Go cannot observe stays silent (native
  Unobserved when there is no caller pane; a host failure is native Err).
  `TestRememberedClaudeStartInBuiltInTerminalMatchesNative` pairs the
  built-in case: a hand-started Claude in a built-in terminal gets the hint
  for an unremembered session and binds saved Worker for its remembered one.
- [x] `CLI-29b2` follow-up: ordinary `resume` and `--retry` on tmux and
  PTY (`run_bound` → `bind_existing_identity`). Reconcile after the
  existing preflights and before reservation. The writer verifies the
  frozen identity, binding and resume fence, and only the successor
  binding reaches reserve. `TestExactResumeReconcilesPriorBindingMatchesNative`
  pins the active touch and lost or mismatched saved attachment detaches
  surviving later refusal, unknown evidence, and one exact retry launch.
  `TestResumeUsesExactSnapshotThroughPrivateBinding` pins binding and
  preference drift. `TestPTYServeReentryConfirmsCommittedRuntime/resume_detached`
  requires the exact prior binding to be detached before reservation.
- [x] `CLI-29b2` follow-up: `resume --driver` and `--move` (run 47732821698; `--new` landed
  with 5c) only where
  native falls through to `bind_existing_identity` after selection and any
  stop. A completed native move uses its own operation. Kept PTY relaunch
  also retains its separate binding path. Coordinate with GO1-15.
  Both fall-through cases share the reconciling bind:
  `TestResumeMoveMatchesNative` modes `move-unbound` (no binding,
  move_session.rs:114-115) and `move-driver-same` (same-pane --driver
  switch, :127-140) equal native.
- [x] `CLI-29b2` follow-up: explicitly named fresh `run` of an existing
  saved identity on tmux and PTY (`run_bound` →
  `bind_runtime_identity_with_creation`). After command and destination
  preflight, freeze the exact name and binding. The shared writer checks
  them before committing a touch or detach, and reserve consumes only
  the resulting entry. `TestNamedRunReconcilesPriorBindingMatchesNative`
  pins the three writes surviving destination refusal, unknown and
  drift refusals, and one fresh launch. The `run_detached` PTY re-entry
  fixture requires detach before reservation.
- [x] `CLI-29b2` follow-up: explicitly named fresh `run` of a temporary
  identity in tmux uses the shared reconciliation and promotion before
  pane reservation. `TestNamedRunReconcilesTemporaryNameMatchesNative`
  covers three refusal rows, a lost-name replacement launching once,
  and an unbound saved replacement after an occupied-pane refusal.
- [x] `CLI-29b2` follow-up: explicitly named fresh `run` of a temporary
  identity in the built-in PTY reuses the exact prior-entry reconciliation
  after verifying the member, and pins any replacement through activation.
  `TestNamedPTYRunReconcilesTemporaryNameMatchesNative` covers a live
  marker mismatch and lost-name replacement with and without `--save`.
  Generated names and kept relaunches skip temporary-name reconciliation.
  The same fixture covers a verified different PTY occupant refusing the
  launch with PANE_ALREADY_BOUND, while a created saved successor stays
  unbound. Unproved occupants and absent unsaved successors retain the
  existing refusal and remain separate parity gaps.
- [x] `CLI-29b2` follow-up: ordinary tmux `add` of an existing saved name
  (`binding_command.rs::operation` → `bind_identity_with_creation`).
  Reuse the frozen name and binding verification after target and legacy
  preflight. `TestOrdinaryAddReconcilesPriorBindingMatchesNative` pins
  active touch and lost or marker-mismatch detach surviving a later
  refusal, unknown evidence, and exact rebind with an empty or legacy
  destination marker. Guarded `add --expect` uses native's separate
  `bind_guarded` operation.
- [x] `CLI-29b2` follow-up: ordinary tmux `add` of a temporary identity.
  The exact prior entry commits an active touch, an endpoint-loss retirement
  preserving identity content, or a marker-mismatch detach before destination
  reservation. `--save` promotes the surviving identity before final destination
  validation. `TestOrdinaryAddReconcilesTemporaryNameMatchesNative` covers
  the three prior-entry outcomes, unknown refusal, and promotion surviving
  an occupied destination.
- [x] `CLI-29b2` follow-up: after a lost temporary name, `--save` commits a
  saved replacement before destination validation in ordinary `add`, `name`
  fallback and `marked` (`binding/operations.rs:217-256`,
  `identity.rs:143-168`). Private fixtures cover a later pane refusal
  leaving the replacement unbound and a free pane binding the replacement.
  Go's exact vacancy fence refuses a concurrent reuse of the name where
  native `create_or_resolve` can resolve the intervening identity.
- [x] `CLI-29b2` final gap review (superseded by GO1-03 `settleCreation`,
  82b8680c10, paired with equality): after a lost temporary name without
  `--save`, an occupied pane refuses with the same status in both runtimes.
  Native commits and retires a second temporary UUID
  (`binding/operations.rs:217-256,1022-1058`); Go never creates it before
  reservation. The private probe confirmed the row difference for
  add, name and marked (run 47337435231). Production change is deferred.
- [x] `CLI-29b2` follow-up: `name` of an existing saved identity when
  native `name_auto_identity` falls through to
  `bind_identity_with_creation`. Verify the automatic source and check
  its rename collision before the requested name can enter fallback.
  `TestNameFallbackReconcilesPriorBindingMatchesNative` pins the fallback
  touch, both detaches surviving later refusal, exact bind, and unchanged
  rows after a collision or an unverified automatic source.
- [x] `CLI-29b2` follow-up: `name` fallback on a temporary identity.
  When the automatic rename probe returns no identity, ordinary name
  binding uses the temporary reconciliation, preservation and promotion
  path shared with add. `TestNameFallbackReconcilesTemporaryNameMatchesNative`
  covers the same five private rows. The automatic collision and
  unverified-source controls continue to run first. Pre-reservation
  replacement creation and abandonment on a later refusal remain tracked
  with the ordinary add gap.
- [x] `CLI-29b2` follow-up: `marked` with an existing saved name
  (`binding_command.rs::operation` → `bind_identity_with_creation_at`).
  Reconcile after the frozen marked-pane and legacy checks, then recheck
  the same target. `TestMarkedReconcilesPriorBindingMatchesNative` pins
  the three prior-row writes surviving destination refusal, unknown
  refusal, and exact rebind. Both runtimes refuse a changed pane process
  at conditional publication and retain the committed detach. A moved
  mark still binds the original pane.
- [x] `CLI-29b2` follow-up: `marked` of a temporary identity.
  The frozen marked-pane selection uses the same exact temporary lifetime
  reconciliation as ordinary add and the name fallback, after the legacy
  marker check. `TestMarkedReconcilesTemporaryNameMatchesNative` covers
  the five temporary rows with the marked destination. The saved-name
  fixture still tests mark movement and changed pane evidence.
- [x] `CLI-29c`. Agy Stop transcript fallback and usage observations.
  `agy.ResolveStopFinal` mirrors native `turn_observation` and
  `runtime/transcript.rs::latest_pair` for the final projection. It uses
  existing setup consent, a canonical or supplied scoped locator, and the
  no-follow 1 MiB tail. Payload text wins and interrupts skip the read.
  Ordinary `captureAgyStop` uses the reader after read-only preparation
  and prepares again against the same exact selection when it finds text.
  `TestAgyStopFallbackRechecksFrozenSelection` pins refusal on drift.
  `TestAgyStopFinalFallbackMatchesNative` compares full Go and native
  callback rows on private files, including tool-only masking, scope
  bounds, UTF-8 truncation, and an activity-only Stop that leaves both
  activity and finals unchanged even with newer text in the transcript.
  BeforeDigest reuses the fallback under its independent launch proof,
  with no usage follow-up, matching native `capture_before_digest`.
  `TestManagedAgyBeforeDigestTranscriptMatchesNative` checks final and
  tool-only captures without a handoff, including an unrelated supplied
  scope and retained-session drift. Ordinary Stop reads setup
  usage consent after read-only preparation and passes the bounded
  transcript coordinate to GO1-43's receipt- and batch-fenced worker.
  Native's incompatible-queue path runs the same follow-up after the
  direct receipt. `TestAgyStopUsageMatchesNative` compares source and wake
  rows for baseline, append, missing counters, unreadable sources, opt-out,
  oversized coordinates, activity-only Stop, interrupt and selection drift.
- [x] `CLI-29d`. Plain tmux Agy remembered managed launch.
  The existing runtime presence probe now checks only the exact Agy UUID's
  `brain/<uuid>/.system_generated/logs/transcript.jsonl` using the injected
  `ANTIGRAVITY_APP_DATA_DIR` or native HOME fallback. It checks metadata and
  opens without following links below the brain root, and reads no body.
  `TestAgySessionPresenceMatchesNative` checks the same private files
  against `RuntimeRegistry::session_presence` and native `probe_exact`.
  To repeat the native comparison, link
  `internal/adapters/runtime/testdata/native_agy_presence_peer.rs` with
  the native build's matching Rust toolchain, `-L dependency=<target>/debug/deps`
  and `--extern tmt_adapters=<rlib> --extern tmt_core=<rlib>`. Set
  `TMT_GO_AGY_PRESENCE_ORACLE` to the peer's absolute path when testing
  `./internal/adapters/runtime`. The Go assertions run without the peer.
  Plain tmux resume uses native `AgyRuntime::resume` and
  `AgyLifecycle::resume_settings` to resume exactly the retained UUID in
  default mode with the replayed model. Native direct-child admission,
  the owned SessionStart check and the exact pending settlement are
  paired in `TestManagedAgyExactResumeMatchesNative`. An accepted
  PreInvocation can advance model and activity without confirming the
  resume or changing the persisted launch hash. Native exit still settles
  that exact Agy generation, while before-admission and other drivers
  keep the full fingerprint check. The exact owned startup associates the
  preset in the remembering transaction (native `provider_hook_command.rs:1798`).
  `TestManagedAgyLaunchMatchesNative/startup` compares the `resume.launch`
  row for `run --save` after verifying the exact binding and launch owner.
- [x] Closed with its children (Ben 12-09, final gap review, #6938): `CLI-29e`. Agy managed, unbound and other-host hook diagnostics.
  `storage.PrepareHookDiagnostic` mirrors native `CaptureEvent::diagnostic`:
  one zero-wait, current-schema snapshot of the exact active binding,
  launch owner and driver, and optional current remembered batch. The
  read publishes nothing. `TestPrepareHookDiagnosticMatchesNative` pairs
  event fields and refusals against the GO1-43/44 native queue peer (see
  its build recipe above). Set `TMT_GO_HOOK_DIAGNOSTIC_ORACLE` to the built
  peer's absolute path when running that storage test.
  The activity-only managed Agy callback records the named Stop or unnamed
  observer note from native `provider_hook_command.rs::observe_turn` without
  changing provider output, activity or responses. Learning application
  reuses native `hook_queue/capture.rs::current_event` for the exact remembered
  batch. On definite unavailable publication (missing queue or unsupported
  version), `CommitHookDiagnostic` applies the note without a queue or
  capture receipt, matching native `session_learning.rs::enqueue_terminal`.
  Private tmux and PTY pairs pin both notes, the durable receipt and the two
  receiptless cases. Unknown publication grants no replay.
  After exact active binding, launcher and runtime verification, a Stop
  naming a different session takes native `observe_turn`'s `NotCurrent`
  branch. The private tmux and PTY pairs pin the named and unnamed notes,
  null-batch receipts, missing-queue receiptless application and unchanged
  provider response, activity and finals. The consented fake transcript's
  calibrated access timestamp pins refusal before provider reads. A forged
  owner grants no note.
  Known red, native regression #7382: `TestIndependentClaudeStopMatchesNative/missing-queue`
  fails on the native arm only. Since #7010 (digest wake, #6985), native's Claude
  prompt hook (`observe_bound_main_event_with` prompt_handoff) uses an ordinary
  `Storage::open`, whose `HookQueue::initialize_missing` recreates a deleted
  `hook-writes.db`, against native's own rule that hooks never initialize the
  queue. Go keeps the rule, and the test stays unchanged.
  For a managed first PreInvocation, a storage error in the separate turn
  write records native `input/worker_error` on the exact live owner's
  existing launch. Native `provider_hook_command.rs::execute` and
  `session_learning.rs::diagnostic_fenced` use a zero-wait writer for this
  non-deferred error. Private tmux and PTY trigger-failure cases pin the
  same diagnostic, learned session and empty provider response. The
  writer leaves settled and Digest-owned rows intact. An exact running
  managed owner reporting a different session in PreInvocation records
  `stopped:unknown:not_current` before rendering context or writing a turn,
  as in native `observe_bound_main_event_with`. This non-deferred note
  uses the ordinary hook wait and shares the direct launch-row update with
  worker failure. Private tmux and PTY pairs pin the row, zero receipts,
  unchanged activity and provider output, and the forged-owner refusal.
  An ordinary Agy Stop whose prepared final is definitely unpublished
  records native `CapturePublication::record_failure` and
  `responses/capture.rs::finish_capture_disposition` in one transaction.
  The exact event receipt wins on replay. The recorded batch or current
  unbatched authority fences the failure entry, and a retained duplicate
  suppresses it. Typed SQLite contention records `budget_timeout`; other
  eligible errors record `storage_error`. Blocked-queue tmux and PTY pairs
  compare both rows. `TestRecordUnpublishedCaptureMatchesNativeDisposition`
  also pairs the receipt-only attribution drift with the GO1-43/44 peer
  compiled above, selected by `TMT_GO_UNPUBLISHED_CAPTURE_ORACLE`.
  A missing or incompatible queue that selects the direct writer uses the
  same disposition if the Agy final commit fails. A private Core trigger
  pins the paired rows, and the native peer preserves the original event
  ID and commit timestamp when the event already has a receipt.
  Ordinary Agy Stop opens a separate bounded direct writer only when
  the queue is definitely missing or incompatible. It closes after
  capture, gives commit errors precedence over close errors, and passes
  close failure to the existing disposition before any usage follow-up
  (`provider_hook_command.rs:565-607`). The original committed receipt
  still wins. Pure spies pin phase order and the single attempt.
  Ordinary tmux Stop records native `stopped:turn:Stop:unbound_session` for
  a named event and `stopped:unknown:unbound_session` for an unnamed event,
  following `provider_hook_command.rs::observe_turn`, only after the exact caller pane and
  Agy process are verified, endpoint lookup proves it is unbound, and the
  live managed launcher is on the same pane ancestry. The paired fixture
  moves only the recorded endpoint to another private pane and pins the
  original caller's note, diagnostic-only receipt and unchanged activity.
  Missing or mixed panes, lookup errors, missing scope, forged owners and
  failed process proof leave both diagnostic and receipts untouched.
  - [x] Match the managed PTY unbound Stop diagnostic.
    `TestManagedAgyPTYUnboundStopMatchesNative` pins native `observe_turn`: moving
    only the stored pane ID leaves the live supervisor and caller intact.
    Named Stop returns `{}`, records `stopped:turn:Stop:unbound_session`
    and one null-batch `not_applicable` receipt, and preserves the working
    activity and open capture batch with no retained final. Go requires the
    exact recorded supervisor as native does; wrong socket, supervisor
    drift, missing scope and forged owner leave diagnostic and receipts alone.
  - [x] Match ordinary Stop diagnostics for an unobserved caller.
    `TestManagedAgyUnobservedStopMatchesNative` leaves the managed provider in
    its original private tmux pane and selects a second private server
    without a pane locator. Native caller discovery finds no pane on the
    hook's ancestry there. `observe_turn` returns `{}`, records
    `stopped:turn:Stop:unbound_session` and one null-batch
    `not_applicable` receipt, and retains the working activity and open
    batch without a final. Go requires a successful nonempty inventory of
    the selected exact socket and server PID with no pane locator and no
    ancestry match. Only an ordinary managed Stop with the exact live
    launcher on its callback ancestry consumes this absence. The adapter
    tests refuse malformed, ambiguous, mismatched or empty inventories and
    failed lookup or process probes.
  - [x] Match the verified-unbound managed PreInvocation diagnostic.
    The paired tmux and built-in PTY cases preserve the live caller while
    relocating its recorded endpoint. Native `observe_main_event` returns
    `{}` and records `stopped:unknown:unbound_session` directly, with zero
    receipts or finals and unchanged working activity and open batch. Go
    shares the Stop caller and launcher proof and uses the non-deferred
    learning writer. Forged owners, launch drift and PTY supervisor drift
    refuse without updating the diagnostic.
  - [x] Match the unobserved managed PreInvocation diagnostic.
    `TestManagedAgyUnobservedPreInvocationMatchesNative` keeps the managed provider
    in its original private pane and selects a second private tmux server
    with no pane on the caller's ancestry. Native `observe_main_event`
    returns `{}` and records `stopped:unknown:unbound_session` before any
    queue drain, with zero receipts and finals and the same working
    activity and open batch. Go uses the same typed tmux absence and live
    launcher ancestry checks as Stop, then writes the note directly.
    A forged owner or drifted launch row writes nothing.
  - [x] Match the managed PostToolUse diagnostic for an exact Working session.
    `TestManagedAgyPostToolUseNotWaitingMatchesNative` sends a named completion to
    the exact live managed session while Working, before any question form.
    Native `observe_activity_event` returns `{}` and writes
    `stopped:activity_session:PostToolUse:not_waiting` directly. The driver
    state and open batch are preserved, with zero forms, receipts or finals.
    Go proves the live launcher on the callback's ancestry, then rechecks
    the sole Working session, binding, owner and runtime in the direct
    writer transaction. Forged owners and launch or activity drift refuse.
  - [x] Match managed PreToolUse approval-form NotCurrent. After the exact
    live endpoint, runtime and owner proof, an approval form for another
    session records native `stopped:unknown:not_current` directly
    (`provider_hook_command.rs:2605-2620,2661-2662`). The tmux and PTY tool
    pairs pin the note, empty provider output, and unchanged activity,
    forms, batches, receipts and finals. A forged owner writes no note.
  - [x] Match later managed PreInvocation refusals before context rendering.
    The private tmux and PTY fixtures start with a clear admitted diagnostic
    and wait for a fresh result for each missing session, different session,
    and different harness. Native records `input/not_admitted` with
    `stopped:unknown:not_current` (provider_hook_command.rs:2606-2662,
    session_learning.rs:404-433). All three cases preserve the binding and
    capture state and return empty provider context.
  - [x] Later launch-owned Agy PreInvocation accepts a valid remembered mode
    and preserves it through the exact binding and preference CAS, as native
    (`provider_hook_command.rs:2605-2620,2982-2987`,
    `storage/consumption_history.rs:403-418`). Private tmux and PTY pairs
    exercise Waiting-to-Working with a non-default remembered mode.
  - [x] Already-running initial and unscoped prompts and tool events accept
    a valid remembered mode and preserve it through the activity write.
    Native uses the same harness/session gate without comparing mode
    (`provider_hook_command.rs:2449-2493,2506-2549,2564-2620,2982-2987`).
    First-session adoption and awaiting continuation take the driver's mode
    (`provider_hook_command.rs:282-287,313-328,2589-2601`, `drivers/agy.rs:995-1000`).
  - [x] Fenced Agy Stop accepts and preserves a valid remembered mode.
    Native matches the running key and remembered harness/session
    (`provider_hook_command.rs:461-489,528-541`). Preparation fences the
    observed mode alongside the rest of the selection. After enqueue,
    settlement uses the existing binding and batch fence and updates activity
    without resetting the remembered mode
    (`storage/hook_queue/capture.rs:404-433,926-943,996-1029`).
  - [x] The initial scoped PreInvocation target read reports native's caller
    storage, busy, or deadline detail before remembered-session admission.
    The existing launch-note writer requires the exact live callback owner,
    then the failed hook uses the usual lifecycle output
    (`provider_hook_command.rs:1184-1192,1388-1413,184-219,2520-2538`).
  - [x] Agy PreInvocation reads the remembered selection, role and counts in
    one read-only caller snapshot, following native `storage/context.rs:373-396`.
    This path makes no display usage/account query. The storage and managed
    prompt fixtures pin context with the account source unavailable.
  - [x] Known gap, not ported before the switch (Ben 12-09, final gap review, #6938): Agy PreInvocation first-read timing: native
    `provider_hook_command.rs:1184-1192` reads the full caller context during
    initial pane observation. Go's initial read resolves binding and preference
    fences, and reads the render snapshot after the exact runtime proof. Errors
    in that later read remain quiet. Open failures and broader callback
    supervision also remain open.
- [x] `CLI-29f`. Agy stale pane-start fences (go-3, closed 12-07).
  Independent Stop adoption has a separate recorded divergence pinned by
  the paired test. Divergence for the final gap review (Ben decides): Go's
  tmux hook probe carries the pane start and refuses on a stored-start
  drift (`hook_agy.go` PreInvocation: `EvaluateBinding` plus the exact
  `PaneIncarnation` match); native's hook snapshot has none
  (`tmux/mod.rs:543` sets `pane_incarnation: None`; `tmux/binding.rs`
  fills starts only under a discovery fence), so `evaluate_binding`'s
  `incarnations_differ` (`observation.rs:63-66`, two known starts) never
  fires and native proceeds through `observe_bound_main_event_with`
  (ephemeralMessage with the incoming count). This is not a read-only mode
  in native. Go returns `{}`. `TestIndependentAgyExternalPromptAndToolsMatchNative`
  (nested tmux, `pane_incarnation` drift) records both outcomes.
- [x] `CLI-29g`. Agy plain-exec prompts and unscoped owned activity (go-3, closed 12-07).
  First PreInvocation from the exact running sessionless plain tmux pane
  records `admission_refused` and emits the native lifecycle warning when
  the remembered Agy thread matches. It leaves the runtime, preferences,
  turns and captures unchanged. `TestPrivateAgyInitialPromptAdoptionMatchesNative`
  pairs that refusal with absent, wrong-thread and later-invocation controls
  (native evidence from hosted run 47322860514).
  Unscoped callbacks on a retained launch owner: native
  `observe_bound_main_event_with` (`provider_hook_command.rs:2553-2760`)
  never compares `launch_owner`, so a prompt, tool or Stop from the exact
  running runtime and session is admitted while the binding retains its
  owner. Go admits them on tmux and external hosts (`hook_agy.go`, storage
  `readAgyActivity` and `readCapturePreparation`); the exact row, runtime,
  session and fingerprint fences are unchanged, an owner-scoped callback
  still needs its exact owner, and the built-in host keeps its exact-owner
  scope (unpaired). The retained-owner blocks in
  `TestIndependentAgyExternalPromptAndToolsMatchNative` (tmux and external
  routes) and `TestIndependentAgyExternalStopMatchesNative` pass on both
  arms (run 47673362563 at b06fac1488).
- [x] `CLI-30` Compose `api` over its stdio server and typed operations (go-3 from 12-03).
  All 80 operations of native `api.rs` are registered in Go (12-08 count; 60
  when this row was written). Coverage on 12-08, by a mechanical read of
  which cases name an operation: admission is paired for every advertised
  operation; 43 operations are named by TypeScript cases and 37 by none
  (those rest on the Go response pairs in `internal/adapters/api`,
  `internal/adapters/workspace` and `test/e2e`). Five expanded TypeScript
  cases that name api operations have no selection row and are red on the
  Go arm, green on native (seat run 47880198606), each a provider-hook item:
  activity-hooks `Claude form hooks record forms that close with waiting
  and refuse every answer (#6424)` (`forms.list` answers no form, :433);
  claude-channel `a resumed channel=true|false Claude records activity and
  consumption after an identity rename` (no consumption row, :1927);
  usage-hooks `samples claude before Stop and seeds closed history without
  recounting` (the foreground counter never advances, :421) and `samples
  codex before Stop without recounting` (output stays 0, :534).
  State of those five (go-3, 12-08 review): three have a selection row now
  and run on both arms (`.github/workflows/go.yml`: the activity-hooks
  form case and the two usage-hooks `samples ... before Stop` cases; the
  e2e legs were green in landing run 48002690628). The two claude-channel
  `a resumed channel=true|false Claude records activity and consumption
  after an identity rename` cases are selected too (b562c71022, 12-08)
  and pass on both arms: their cause then, no consumption row at :1927,
  was the first reading inside the prompt hook, ported 12-08 (the `CLI-29`
  usage entry); the e2e legs that run them were green in the head's own
  run and in landing run 48046483408. So all five run on both arms and
  none is red. Batch A (12-03):
  the ten `typescript/test/native/api.test.ts` cases that the TS-parity
  manifest lacked pass as paired native/Go tests in
  `internal/adapters/api/api_native_parity_test.go` (outside `internal/cli`,
  whose nativecompat run is near its time budget), with no Go change needed.
  Batch B, scoped separately: an admission and response audit against native
  decode for the operations with no TS coverage (terminal.*, keptReplies.*,
  user.*, identity.stop/remove, rooms.retire, skills.list, shell.run,
  drivers.models, digest.wakeTurns, consumption.limits/retired,
  requests.sendNow). The go-4 section keeps the earlier API handoff.
  Batch B started (12-03): `TestAPIAdmissionAnswersMatchNativeBytesForEveryOperation`
  sends every advertised operation eight admission inputs on both runtimes
  and requires identical stdout, stderr and status bytes, masking only
  observedAtMs values, the path-derived skills rootsStamp, the sandbox root,
  the created identity and user.* generated ids. Fixed to native order:
  the capabilities operation list and fields, `consumption.limits`,
  `responses.timeline` top-level fields and the skills inventory.
  `responses.timeline` entries follow native capture_batches/read.rs
  insertion order through an ordered object; `TestAPITimelineEntriesMatchNativeBytes`
  pages a retained final, an unavailable final and a failure entry byte for byte.
  `identities.status` rows follow native api/identities.rs and runtime.rs
  activity order (`TestAPIIdentitiesStatusMatchesNativeBytes`, unbound rows;
  bound, paused and terminal rows keep the same appended order).
  `keptReplies` list items and show answers are typed structs in native
  storage/requests/kept.rs order (`TestAPIKeptRepliesMatchNativeBytes`).
  Request answers follow native request_history.rs: item_document (and its
  final, passthrough and messageState), history rows, room pages, detail,
  conversation items and pages, and answers items
  (`TestAPIRequestAnswersMatchNativeBytes`, unanswered requests). A replied
  request is paired by `TestAPIRepliedRequestAnswersMatchNativeBytes` on the
  live world: a talk delivered into the member's pane, `tmt reply` with the
  exact delivered receipt, then requests.list (recipient, results, answers,
  and conversation without a configured person), requests.show with its
  retained final and responses.recent. Passthrough stays ordered by reading
  only. `consumption.changes` pages and
  rows follow native api/consumption.rs (`TestAPIConsumptionChangesMatchNativeBytes`).
  The consumption history page, identity, window and bucket documents follow
  native storage/consumption_history.rs (`TestAPIConsumptionHistoryMatchesNativeBytes`,
  an unsampled identity, a seeded sampled bucket with its Details and an
  unknown id).
  A rollup window (resolutionMs, availableFromMs, retainedFromMs) and a
  rollup bucket's rateLimits, credits and serviceTier are paired by
  `TestAPIConsumptionRollupMatchesNativeBytes` (a seeded consumption_tier5m
  row). It found that API answers spelled an integral usedPercent as `3`
  where native serde writes `3.0`; core `UsageRateWindow.MarshalJSON` is now
  the one serde f64 spelling for every writer (it replaced the stored
  snapshot's and the Claude allowance store's copies). Native serde_json
  1.0.151 formats f64 with zmij 1.0.23, not ryu: fixed notation for decimal
  exponents -5..=15, otherwise `e+N`/`e-N`; NaN and infinities are null
  (`TestSerdeF64MatchesNativeSerdeJSON` cites the rows).
  `digest.wakeTurns` answers typed rows in native wake_turns.rs order
  (`TestAPIWakeTurnsMatchNativeBytes`: a measured turn with a model split and
  an unmeasured one without tokens).
  Valid-input audit, batch 1 (`TestAPIValidInputAnswersMatchNativeBytes`):
  one minimal valid input per operation from native's decoders, run in order
  on one seeded world; answer bytes, exit, stderr and changed rows compared
  (only ids, times, the state root and rootsStamp normalized). Covered:
  tick.status, consumption.limits, consumption.retired, drivers.models,
  user.identity, user.person, digest.policy.show/set/clear, digest.stats.show,
  digest.checklist.dueNow, digest.checklist.read (default and paged),
  digest.receiving.sync, extensions.uses, identityHooks.register/pending/
  attempt/ack, skills.list, forms.list (with and without identity),
  forms.answer (unknown form), dispatch.show (unknown), rooms.roster,
  rooms.retire (unknown), references.resolve, notes.read, requests.sendNow
  and requests.ack (unknown request), keptReplies.remove (unknown key),
  identity.meta.apply, identity.rename. Fixed by it: the digest answers
  (policy view, stats, dueNow, checklist read and history, items, claim) and
  identity.meta.apply and identity.rename now keep native json! order.
  Batch 2 is paired: the live-host operations (terminal.*, shell.run,
    identity.stop) and skills.install/remove (three TS cases in the
    typescript-parity allowlist), and valid inputs that find seeded
    records. Only a seeded form is left; it needs CLI-29's activity hooks
    (go-1). A kept reply is `TestAPIKeptRepliesMatchNativeBytes`; a
    retained room is `TestAPIRetainedRoomAnswersMatchNativeBytes` (rename,
    retire at a stale and the current revision, roster by the retired name
    and id, write and retire again); a form needs the Claude activity hooks
    (CLI-29, go-1). pane.screen on a
    live host runs as the unchanged `test/e2e/pane-screen.e2e.test.ts` case
    in the typescript-parity allowlist (go-3, 12-05, lead mandate for that
    go.yml line). Slice 2 (`TestAPIMemberTerminalsMatchNativeBytes`, a live
    world per runtime: its own private tmux server with a named shell
    member and a short /tmp sandbox, since terminal sockets are
    <root>/pty/term_<32 hex>.sock): terminal.list (one and batch),
    terminal.open, terminal.stream on a tmux member, terminal.close and its
    misses. Fixed to native order: terminal.open's answer (terminal_json,
    then identityId and directory, then four fields swap_removed under
    preserve_order: terminalId, socket, pane, directory, identityId),
    terminal.close (terminalId, closed) and terminal.run (identityId,
    terminalId, submitted). Slice 3
    (`TestAPIMemberTerminalCommandsMatchNativeBytes`, the same world, what
    one `tmt api` envelope reaches): terminal.run in the member's open
    terminal once its shell is idle and for an unknown terminal,
    terminal.command.target, terminal.command.run and keep without a framed
    session, terminal.saved.* misses, terminal.resume and terminal.relaunch
    on a tmux member. Slice 4 (`TestAPIMemberShellAndStopMatchNativeBytes`):
    shell.run in the member's verified directory (stdout, stderr, exit) and
    for an unknown identity, then identity.stop's not-found and conflict
    answers and its refusal for a shell member with no recorded agent
    session, keeping or closing, with the pane's survival compared by its
    exact pid. skills.install and skills.remove already run as three
    unchanged `test/native/api.test.ts` cases in the typescript-parity
    allowlist. Framed session slice
    (`TestAPISavedTerminalCommandsMatchNativeBytes`): on `tmt api
    --session`, read frame by frame, terminal.command.run with a member
    target once per session (SESSION_USED after), keep and its repeat,
    then the saved terminal's list, get, move local and back, openShell
    (its shell's exact pid verified gone after the forced removal), remove
    at a stale and the current revision, and a streamed local run's
    commandOutput frames. Fixed to native order: the saved placement
    (internally tagged: kind, then its fields; Go's json/v2 map order was
    not even stable) and openShell's answer (terminalId, revision, shellId,
    socket, cwd). Batch 2 is complete pending the pairs. Built-in slice, live
    rows (`TestAPIBuiltinMemberResumeAndRelaunchMatchNativeBytes`, a world
    per runtime with its own `__pty-serve` supervisor running
    `run --host pty --save Member` and a gate-file program, no tmux, launch
    confirmed through the shared pty protocol, cleanup by exact recorded
    pids): terminal.stream and terminal.resume on the live member,
    terminal.relaunch refused while its program runs, then relaunch and
    stream once it ended. Offline rows (`TestAPIOfflineRelaunchMatchesNativeBytes`,
    native relaunch_offline for an identity with no binding): shell needs a
    kept terminal, resume and new need a recorded folder; nothing starts.
    Both built-in pairs take readiness from the supervisor's own report
    that the program ended (terminal.stream answers `ended`): the launcher
    records the end in the store before it exits, so the binding row runs
    ahead of the supervisor. After that, relaunch kind shell opens a shell on
    the kept terminal and stream reports foreground shell, as native. The
    API stop with close on a built-in member now settles first (native
    host/pty.rs settle_ended_program, pty.SettleEndedProgram within
    STOP_ALLOWANCE 3 s) and so closes the pane (`pane: closed`) where it was
    kept before.
    Stop of a running agent (`TestAPIStopRunningAgentMatchesNativeBytes`):
    a built-in `run --host pty --save -- Agent claude` with the fakeclaude
    fixture, its session remembered by the SessionStart hook, then
    identity.stop keeping the pane (and a repeat) and closing it, with the
    fake's exact pid survival per row.
  `identity.remove` follows native verified_stop remove_by_id: the active
  marker clears through the binding's own host (tmux and built-in members in
  the shared writer, an external driver right after the retire), then
  close_kept_terminal (`TestAPIRemoveKeptBuiltinMemberMatchesNative`, ended
  and running members; the answer is native's outcome, identityId, name,
  terminalsLeft, pane, paneReason order). The `claude-marker-cleared-ended`
  row observes removal after the private supervisor's exact marker is cleared.
  API removal evaluates the verified PTY snapshot (native `host/pty.rs`,
  `snapshot_from`), so missing marker is a mismatch and runtime proof still
  applies. Native `remove_entry` returns a removed binding for terminal close
  only when its evidence was active. The pair requires retirement and an
  empty binding table while the same markerless supervisor and socket stay
  reachable, then verifies private fixture teardown.
  A binding that moves to another server is not a divergence. Native
  remove_by_id reads the server for its host (verified_stop/identity.rs
  240-244) and then the entry (core binding/operations.rs 1338-1342);
  AgentRunning::HostUnobserved (identity.rs 255-262) fires only for a move
  between those two reads. A later move misses end_captured_binding's Remove
  check (BindingError::Changed), which api/identities.rs maps to
  IDENTITY_CONFLICT. Go reads the identity and binding once and chooses the
  host from that row (cli/api_identity_action.go), so only the later move
  exists, and Go answers IDENTITY_CONFLICT as native does. Native `tmt rm` is
  remove_by_name on the caller's host session, with no server check.
  Resume and terminal consumer rows (go-3/day, run 47649536188 against
  baseline 47649165336). The Go allowlist runs the Ops live-screen case
  (#3536), driver-switch 2 and run-harness 3 (move, auto-name, exact
  remembered resume) and direct-session 4 (refusals). The rows this entry
  listed as parked on 12-04 (hand-resume's 32, direct-session's
  'preserves successful commands and admits only exact main sessions',
  resume-address and output-first rows, run-harness 'resumes a verified
  bound seat through its recorded wrapper, observed model and bounded
  preset') are selected in `.github/workflows/go.yml` now and run on both
  arms (go-3, 12-08 re-read of the selection: 16 hand-resume lines, the
  run-harness case at its own line, 18 direct-session lines of which 10
  are the 'preserves ... exact main sessions' rows, 3 name a resume
  and 1 the flush; the landing runs' e2e legs are green). `TestResumeDriverSwitchMatchesNative` runs
  its `foreign` mode with the others (`resume_switch_private_test.go`);
  whether the 12-04 difference there (native resumes over another
  identity's marker, Go refused) was ported or pinned as it stood was not
  re-read for this note.
  A root that cannot be resolved is rendered per command family as native
  renders it (`CLI-48i`, landed, its own entry below, with
  `TestDefaultRootCutoverMatchesNative`). The mapping it rests on is kept
  here, its only copy.
  Native's 78 non-test discover() sites in tmt-cli/src, by mapping:
  - Failure::from, INTERNAL_ERROR with the raw text (22): attach, binding,
    channel, check, focus, resume x2, room dispatch, run, send_now, setup
    x5, stop, talk, talk remote, uninstall, workspace show, workspace
    snapshot x2.
  - The command's own failure (6): answer, exchange, exchange listen,
    identity, notes, response.
  - Silent (9): allowance, completion x2, context, session_learning,
    workspace_snapshot, provider hook observation, Digest hook, consumption
    sample.
  The other 41 sites, read and classified (12-05):
  - Raw text through Failure::from, ? or explicit (10): driver
    install/list/remove, extension hooks, host, config, init, install, skill
    refresh (in its report), builtin workspace restore, extension skills x2
    (global_dir and publication).
  - The command's own failure (9): exchange flow (X_ERROR 'Could not read
    exchange flow.'), profile (its error_code, 'Could not discover profile
    storage.'), tick status and execute (CONFIG_ERROR 'Could not resolve
    clock paths.'), orch and room (CONFIG_ERROR 'Could not resolve
    configuration paths.'), storage (STORAGE_REPORT_FAILED 'Could not read
    the local stores: <error>.'), mcp (MCP_UNAVAILABLE 'The local MCP server
    could not continue.'), api (Fault::unavailable per request).
  - Text inside a report, command continues (2): native upgrade rename hints
    ('Pane option cutover unavailable: <error>; rebind each affected pane
    with tmt this <name>'), guided setup upgrade (each approved row failed
    with the error text).
  - Silent, the step is skipped (13): skill reminders x2, session learning,
    driver auto-approval, binding remove and rebind workspace refresh x2,
    binding host registration (paths as an Option), binding session
    completion, workspace hook capture, workspace command refresh, provider
    hook pending ingest, appearance, retired squad consent.
  - Detached workers (7; an io error ends the worker, nothing user-facing):
    hook flush, request observer, reply notice x2, caller session
    ('storage'), provider hook caller probe (CallerProbeFailure::Config,
    fail open), Digest hook worker (DigestStop::WorkerConfig).
  The shared bounded prompt renderer and event envelope map to native
  context_command/presentation.rs::bounded_prompt and
  runtime/hook_protocol.rs::encode_event_context. Agy uses the shared
  renderer. Managed Claude and Codex prompts use verified current sessions,
  render before the turn commit, and recheck binding and preference rows
  before and inside the existing writer. The dormant AdoptInitialSession
  CAS maps native provider_hook_command.rs::commit_initial_session to the
  default observed state plus empty remembered and retained sessions.
  It preserves the preferred driver and channel, with no launch owner or
  intent. Independent already-bound tmux Claude prompts use the proved
  main process and the same render fence, with no synthetic launch owner.
  Ownerless tmux Claude startup for an already learned same key commits
  native after_start before rendering SessionStart context. Same-key ends
  use the existing lifecycle commit. Ordinary Stop prepares against the
  exact ownerless binding and capture selection and uses the existing queue
  and definite-unavailability fallback. Verified ownerless Codex
  `SessionStart` with source `startup` adopts an empty key, sets the
  preferred driver and remembers the session without a launch owner
  (`hook_codex_activity.go::independentCodexLifecycle`,
  `TestIndependentStartupAdmitsInitialKeyAndPreferredDriver/codex`).
  Managed Claude and Codex prompt boundaries use the same transaction as
  activity admission, as independent Claude already does (native
  consumption_history.rs). A supplied prompt binds the oldest exact input,
  including Codex's session and turn; an omitted prompt opens only the batch.
  Codex handoff above 6fb8367bae: production functions changed are
  drivers/codex/hook_payload.go::DecodeActivityHook,
  cli/hook_codex_activity.go::runCodexActivity and
  storage/codex_activity.go::bindingRows.observeCodexTurnStart. Resolve the
  introducing SHA with `git log -1 --format=%H -S 'Codex handoff above 6fb8367bae' -- go/PORTING.md`.
  Ownerless Claude direct capture rechecks the recorded batch under the
  writer, including absence. A final requiring a new batch uses a fresh ID
  and its receipt keeps the recorded null coordinate, as in native
  responses/capture.rs::capture_turn_end.
  Ownerless Codex prompt admission over 5a981a29c6 covers an exact independent
  tmux caller, empty-key adoption from a verified prompt, current-session
  rendering on a repeat or turnless prompt, and one batch per admitted turn.
  `TestIndependentCodexPromptContextMatchesNative` pairs this path.
  Codex handoff:
  `hook_callback.go::dispatchHook`, `hook_codex_activity.go::independentCodexLocatorsAbsent`,
  `withIndependentCodex`, `runIndependentCodexPrompt`,
  `drivers/codex/hook_payload.go::DecodeIndependentPrompt`,
  `storage/codex_hook.go::ObserveCodexHook` and `codex_activity.go::observeCodexTurnStart`.
  Same-key ownerless Codex SessionStart commits after_start before rehydration;
  SessionEnd closes the exact batch and preserves the remembered key.
  Codex lifecycle handoff above 6fac3c9b82: `hook_codex.go::runCodexLifecycle`,
  `hook_codex_activity.go::runIndependentCodexLifecycle`, and
  `storage/codex_hook.go::ObserveIndependentCodexLifecycle`.
  Ownerless Codex ordinary Stop prepares only the embedded binding and
  exact correlated turn. The stale-turn receipt records no_admitted_start
  without retaining a final; definite queue unavailability uses the same
  original-batch fence as Claude. Codex Stop handoff above 5b56c4ba8b:
  `hook_callback.go::dispatchHook`, `hook_codex_activity.go::observeIndependentCodexStop`,
  `hook_digest.go::publishIndependentStop`, `storage/hook_capture_prepare.go::readCapturePreparation`,
  and `storage/hook_capture.go::CommitIndependentDirectCapture`, `commitIndependentDirect` and `commitHookFinal`.
  Selected and running on both arms (go-3, 12-08 re-read of `go.yml`):
  extension-context's three e2e rows, extension-install and setup-guided
  (22 and 8 lines naming them). Not re-read here: setup's 32-backup case
  and the four known-blocked it.each templates. skill-refresh's 'over
  occupied entries' and setup's stalled probe have their own record under
  the install-area sweep.
  For go-1 (Digest): the paste closing is native now
  (output.RequestWithReply, one SharedClosingGuidance after the last
  replyable item, the line counted in the fitting budget).
  For Core: native's unmanaged root-move refusal prints 'files.. Run'
  (rename.rs formats a cause that already ends with a period); Go matches
  the bytes, so a fix starts in native.
  Reserved for the final gap review: Go's restore guardAt (CLI-34), #7163's
  empty-array admission, mcp_direct's job-style advisory wake, and native's
  hard-wired release source (CLI-38). The macOS ENXIO probe
  (go-3/enxio-probe 75526f4b47, never for poc/go) waits for the next real
  hit. The host-templates ENOTEMPTY flake is a harness race in
  typescript/test/support (it hit the native arm too); the issue draft for
  the e2e squad is with tmt-go-lead. Core issue #7245 (/clear defer) is
  mirrored as native.
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides) [`CLI-30`] (#7163): native serde admits an
  empty JSON array as the input of `forms.list`, `references.resolve` and
  `terminal.saved.list`; Go refuses it with API_INPUT_INVALID until Core
  says positional arrays are intended. The admission test pins both answers.
- [x] [`CLI-30`] Direct ownerless embedded Codex hooks replace a different recorded
  process after proven Gone or exact Alive with a recorded End
  (`drivers/codex.rs:227–242`). The private pair distinguishes two
  sibling processes and pins the live and stopped refusals, exact
  replacement, and closure of the old capture batch when the key changes.
  The pure test moves the stored key after the one incumbent observation
  and requires the original CAS to refuse it.
- [x] Known gap, not ported before the switch (Ben 12-09, final gap review, #6938): [`CLI-30`] A live Codex incumbent independently proved non-main can still be
  superseded without an End in native. This requires the matching
  single-snapshot ancestry and incarnation proof
  (`runtime/evidence.rs:134–165`, `provider_hook_command.rs:1764–1785`)
  and stays open.
- [x] [`CLI-30`] Ownerless embedded Codex `Cleared`, `Forked`, and `Resumed` use
  the exact same running process and remembered key
  (`drivers/codex.rs:199–242`). Clear or Resume can name the successor
  before End; Fork admits only the current thread and records an
  admission refusal for another. `TestIndependentCodexRunningKeyTransitionsMatchNative`
  pins caller proof, remembered model, batch ownership and End on the
  successor; `TestCommitIndependentSessionKeepsRunningCodexTransitionModel`
  pins model carry and the preference CAS. The exact remembered Codex
  embedded key qualifies even if the preferred driver is unset or differs:
  native checks the remembered harness first and uses the preferred one
  only when there is no remembered harness
  (`provider_hook_command.rs:2115–2130`).
- [x] `CLI-32` Compose durable `room send` and `room broadcast` over the frozen roster and immutable receipt.
- [x] `CLI-33` Compose `orch` jobs, plans, previews, lead and route mutations, retained talks and focus with go-4.
  Every native orch command is dispatched in Go. Native pairs:
  TestOrchConfigWriteMatchesNative (focus, leads, plan writes, route allow,
  talks resume), TestOrchJobsAndReadsMatchNative (the job lifecycle, the
  overview, plan, preview, why, routes and talks reads) and
  TestOrchJobSendMatchesNative (an unbound owner, queued only); they share
  runOrchParitySteps. The populated `orch why` pair mirrors native
  `why_reads_actual_transactional_events_and_preserves_uncertainty`: both
  arms page four seeded facts through the real CLI, retain the uncertain
  outcome, and leave the change cursor untouched. The preview rows mirror
  `preview_is_in_memory_and_bad_candidate_or_future_schema_preserves_state`:
  a valid preview changes only its projection, duplicate keys and future
  schema refuse, and each operation leaves the change cursor untouched.
  The paired plan selector rows keep the competing plan's effective state
  while filtering the timeline. An exact UUID wins over a same-spelled
  name, and a missing UUID refuses without falling back to that name.
  The timed route pair checks both directions before a once plan pauses them,
  then checks the grant's direction and its exact expiry without advancing
  the storage cursor. The retained talks pair pins the count after a
  resume mark, both live and expired holds, and the unchanged cursor.
  `orch job import|import-receipt` left with native's
  legacy jobs-file import (#7097, Step 0): CLI, adapter, storage, port and
  core types are gone; both are unrecognized subcommands. A live 'orch job send' into
  a member whose pane runs cat is TestOrchJobSendLiveMatchesNativeBytes
  (api package, hosted CI only). Its first run found Go's job wake
  needing a live provider driver; a job run now uses the API dispatch
  wake, like native dispatch::wake_direct.
  The API configuration pair covers native
  `consent_stale_snapshot_and_corrupt_digest_cannot_save`'s roster-only
  case. An unchanged configuration revision does not validate a stale
  approval, the refusal leaves the cursor and plan inventory intact, and
  renewed consent publishes one exact plan. The CLI paging rows check
  filtered job-list continuation and cursor-scope refusal
  (`orchestration/jobs/read.rs:75-92,163-175`), plus exclusive continuation
  for retained talks and directional routes (`orchestration/talks.rs:53-66,111,210-212`).
  Each read and refusal leaves the change cursor intact.
- [x] `CLI-34` Compose `workspace` save, inspect, listing, restore and removal (go-3 from 12-03).
  Method: each TS case is ported 1:1 as a paired native/Go test named after it
  (`internal/cli/workspace_show_parity_test.go`). The fake tmux tripwire comes
  first on the private PATH and logs into the test's temp dir, and the data
  root is explicit because clitest refuses the default XDG_CONFIG_HOME/tmt.
  Batch A landed (12-03): all six `test/native/workspace-show.test.ts` cases and
  both `workspace-refresh.test.ts` cases pass on main Rust and Go. Fixed: native
  grammar/workspace.rs value parsers (SnapshotName, SnapshotSelector, --expect
  digest, --host) now fail like clap, with exit 1 and its invalid-value text,
  before selection (`TestWorkspaceValueParsersMatchNative` compares both).
  Smaller-workspace consent now precedes layout preparation, with document
  counts, as in workspace_restore_command.rs. Native clap `--fresh` requires
  `--host` and `--layout-only` conflicts with `--host` now sit in the parse.go
  constraint table (lead grant 12-03), pinned in the same comparison.
  Batch B landed (12-03): the 11 restore cases of
  `test/e2e/workspace-snapshot.e2e.test.ts` (exact resume and board argv,
  three live-encoding layouts, fresh server after clean and crash exit, fresh
  default merge, beside a session in use, retained bootstrap after link and
  pid faults, named bytes and frozen input) pass on main Rust and Go in
  `internal/adapters/workspace/restore_e2e_parity_test.go`. That fixture
  mirrors withE2EFixture/withRestoreFixture on a private server; it lives
  in the adapter because cli tests may not observe process exit through
  internal/sys. Gated fakes and the tmux fault wrapper are inline Go
  programs in the private wrapper directory. Fixed (lead grant,
  `adapters/tmux/workspace_restore.go`): native remove_bootstrap,
  kill_bootstrap and bootstrap_checks keep an unproven placeholder with
  native's reason (`TestWorkspaceRestoreKeepsAnUnprovenBootstrapWithItsNativeReason`
  pins pid, start command, terminal and split rows); the native stale-socket
  branch starts over a crashed server's inode only after a tmux exit that is
  not a permission denial, a socket path and an ECONNREFUSED connect
  (`TestWorkspaceRestoreNeverTakesALiveOrUnprovenSocketAsStale` pins live,
  permission, file and datagram refusals). Batch C: the 10 workspace-only
  capture cases pass as paired tests in the same file. Topology capture now
  reads native's 26 raw formats joined by `__TMT_FIELD_4f1c__` and split on
  newlines (tmux/workspace.rs capture and parse), so a newline or the
  separator inside a value refuses the capture and keeps latest.json; rows
  pin both. Capture-cost probe :340 is
  `TestWorkspaceCapturesAnUnchanged32PaneWorkspaceWithOneTopologyReadAndNoRecoveryRewrite`
  (capture-meter.ts's meter through `api workspace.capture`: one list-panes,
  no ps, recovery bytes, inodes and mtimes kept, then the publish control).
  Ready if seen again (go-3, 12-08; lead's word): its native arm once
  answered `{attempted:1, published:0, skipped:0, reasons:{deadline:1}}`
  on a slow runner (run 47980066356; native's own 200 ms, no Go fault;
  one rerun per sighting, recorded on #7431). At a second deadline loss on
  either arm: when an arm's report is exactly that one, repeat that arm's
  capture on the same unchanged world at most twice more, require one
  published report, log each loss; any other reason or three losses still
  fail, and the cost assertions stay on the attempt that published.
  Before it observes the host a capture reads what native's
  `read_previous` reads (workspace.rs :477-509): `latest.json`, the index
  and the latest generation. The stat of every retained generation and
  the read of a protected generation that is not the latest happen in
  `commitCapture`, for a changed snapshot only, as native `publish_with`
  does (generations.rs :203-211) (go-3, 12-08, from core-codex's read: Go
  did both before the observation on every capture, inside the same
  200 ms). One behaviour moved with it, native's by construction, and it
  is exactly these two checks (core-codex's read): a retained generation
  whose file is missing or is not a private regular file, and a protected
  generation, not the latest, whose bytes, digest or index entry do not
  read back, refuse a changed capture and no longer an unchanged one,
  which now observes the host and publishes nothing. Unchanged by the
  move: a damaged latest generation still refuses every capture
  (`previous` always reads it), and an older generation that is not
  protected, private but with corrupt bytes, passes on both paths as
  before and as on native, since only its file is stat-checked. It holds for the event, refresh, hook and
  recorded captures, which share `previous` and `commitCapture`. Go's own
  guards are where they were. Row:
  `TestWorkspaceUnchangedCaptureDoesNotCheckTheOtherRetainedGenerations`
  (by the refusal, not by counting opens: a healthy file that is read
  without need would not turn it red). The built-in store has the same order (go-3, 12-08; it
  shares native `read_previous` and `publish_with`, workspace.rs :186-188):
  `builtinPrevious` is the three reads, and `builtinBaseline` (the stat
  of every retained file; the read of a protected generation that is not
  the latest) runs in `commitBuiltin` after the unchanged answer. Its
  only gate, the hook capture's `admitPeriod`, reads the attempt stamp
  and runs before the previous read on both sides, so nothing before the
  capture needed the baseline. The same two checks moved to the changed
  path there. Row:
  `TestWorkspaceBuiltinUnchangedCaptureDoesNotCheckTheOtherRetainedGenerations`.
  Go-stricter, as before and not budget-bound: an explicit stop
  (`forgetBuiltinMember`) still reads latest.json, the latest generation
  and every retained file's stat before the protected generation;
  native's `forget_builtin_member` reads the index and the protected
  generation only (workspace.rs :215-223).
  :448 tests the TS harness's StageBudget, not tmt: harness-only, no Go row.
  Case 891 (run, resume and hook capture) is paired by
  `TestWorkspaceCaptureAdmittedLaunchResumeAndProviderHookObservations`
  (see below).
  A bare `tmt workspace` keeps clap's usage error (#7153).
  Capture ancestry (12-04) is native tmux/workspace.rs native_path:
  `workspace/native_ancestry.go` walks each link in-process over
  `sys.ReadProcessStarts` with one per-capture cache, 64 links, the
  deadline and native's start-order refusal, and never starts ps.
  Fixed gap: Go read one `ps -A` table for the caller and command-owner
  proofs, spent 13-25 ms of the 200 ms budget native does not, and
  accepted a reused PID whose parent started after its child.
  `sys.ProcessStart` gained additive `Micros`/`Precise` (darwin
  P_starttime usec, Linux tick remainder, as native process_info.rs).
  `TestCaptureAncestryIsSharedAndNeverFallsBackPerPane` ports native's rows;
  the foreground-extension case asserts the capture runs no ps on both
  runtimes. The e2e wrappers are warmed before measured commands (a new
  executable's first exec on macOS cost 185-300 ms inside that budget).
  Hook worker and hook capture (go-3, 12-05; row from CLI-01 by lead
  12-05). `__hook P --worker` (cli.go, hook_worker.go) is native
  provider_hook_command.rs execute(worker=true) in process: deadline
  hook_worker_duration (default and cap 2000 ms, no parent reserve), stdout
  workspace_hook::Observation `{"version":1,"context":..,"workspace":
  {host,id,socket,pid,start}|null}` in native's preserve_order, failure with
  no stdout, the lifecycle line unless a turn ended, exit 1. The parent stays
  in process (Go-only; there is no self-spawn, so native's worker_arguments
  rows have no Go row and there is no probe group to abort). Observations
  name their server as native does (lifecycle commit, prompt or activity
  main event, turn capture committed or duplicate) for Claude, Pi and Agy
  through hookBudgetState; a turn end's unpublished capture fails the worker
  silently. After publishing, the parent runs workspace.CaptureHook (native
  capture_hook: tmux coalesces per server incarnation on capture-attempt.json,
  built-in per period via admit_period) under min(publication deadline,
  now+200 ms) only when the remainder exceeds HOOK_CAPTURE_BOUND 1.2 s plus
  HOOK_RESERVE 200 ms. The work-budget-ms value parser is native's for
  `__hook` and `__digest-hook` (clap invalid-value text), paired in
  TestOptionValueStartingWithDashMatchesNative with a spent-budget worker.
  Codex hook paths name their committed observation's server (2a530ac828,
  paired by 4227fa1a23). Agy tool activity names
  the bound server when its write was observed: ported (ports: lead;
  storage: go-1; cli: go-2, 2026-12-08). `ObserveAgyToolActivity` returns
  `observed`, and `recordAgyToolActivity` (`cli/hook_agy.go`) names the
  server only then, as native names it for a bound main event that was
  verified and either committed or needed no change
  (`provider_hook_command.rs` observe_bound_main_event_with `:2755-2758`,
  commit_main_event_turn_with `:2910-2937`); row
  `TestAgyToolActivityNamesItsServerWhenObserved`, green in run
  48064664664. Open (go-2): an Agy tool activity whose write is declined
  returns an error from storage (`storage/agy_hook.go`) and the cli stays
  silent on it; native returns Err there (`:2910-2937`); what the caller
  then sees is go-3's reading, and the cli line follows it. Go's Claude
  activity route names the server only for an observed event, ported by
  go-3 (`noteClaudeActivity`, `cli/hook_claude_activity.go`; row
  `TestClaudeActivityHookNamesTheServerOnlyForAnObservedEvent`). An earlier
  sentence here said the cli had no check for the finished-tool shortcut:
  that was wrong; it is the first lines of `runClaudeActivity`. `__hook --caller-session` is native
  caller_session_command::worker (`caller_session_worker.go`, go-3 12-07)
  on the tmux, approved external and built-in hosts, and `add`/`name` run
  native complete_binding plus the Bound session completion
  (`caller_session_completion.go`). Each driver's starting propose
  (Codex same-runtime turnover as Resumed) commits through one generic
  writer, storage `CommitIndependentSession` (native commit_session, go-3).
  Native refused_start runs on the stored state before admission and
  records through the same writer (record_start_refusal, diagnostic only).
  In both runtimes the parent captures after the session commit
  and Pi runs its hook synchronously, so the Pi channel listens only after
  that capture: channel readiness trails session admission, and the
  pi-channel reentry case waits for the channel socket first.
  Claude non-start lifecycle (go-3, 12-05, lead mandate for core): native
  drivers/claude.rs decode_hook is `claude.DecodeLifecycle`; a SessionEnd
  (clear, resume, logout, prompt_input_exit, other) proves the pane's main
  Claude, proposes ClaudeObservation::propose's non-starting state through
  core `BindingSessionState.Transition` (native binding/session.rs
  transition; `HoldSwitch` is hold_switch for the starting clear/resume
  slice), and commits with storage `ObserveClaudeLifecycle` (whole-binding
  fence, one session CAS, capture batches closed once the runtime leaves
  running or the key changes). Only a recorded `ended` runtime refuses an
  end: a repeated end of the same key on an unknown runtime commits again, as
  go-2's hosted probe3 shows for Codex. A refused proposal or commit, an
  unreadable input and a payload no decoder admits are native's Err (worker
  exit 1, parent lifecycle line); native ACTIVITY_EVENTS stay silent until
  CLI-29 ports them. Case 891
  (`TestWorkspaceCaptureAdmittedLaunchResumeAndProviderHookObservations`)
  runs the scripted parent as `claude`, as the e2e image installs
  claude-hook-fixture. SessionStart compact (step 1 of the starts) goes
  through the existing start owner, storage ObserveLaunchActivity: a
  compaction of the running launch-owned key takes core Transition and keeps
  the driver state's activity and consumption (after_compaction then
  after_launch_start, compactedLaunchDocument shared with Codex's
  compaction), a sessionless launch is named by it (name_launch through
  adoptLateLaunchSession), and anything else admits nothing. Steps 2-3
  follow native observe_bound_lifecycle_event_with for these launch-owned
  hooks. Unless the binding runs this launch's exact process
  (running, same owner and process), native Learning::defer
  (session_learning.rs 637-755; TMT_LAUNCH_OBSERVATION makes every tmt-run
  Claude hook a learner, and Claude host evidence is always Independent)
  only stages the start: an intent row takes it, the same pending start is
  success, another pending start settles the row as a storage conflict, and
  everything else (row admitted, settled, expired or missing) is Err with no
  refusal (stageLaunchActivity). For the running exact process
  ClaudeObservation::propose decides (observeClaudeSwitch, observeClaudeFork,
  observeCompacted): a clear or resume of the same conversation is a plain
  transition, a clear or resume to another conversation is held
  (HoldSwitch: unknown, key kept, capture batches closed), a fork names an unnamed launch (core
  Admit, owner kept, usage from context tokens), and a committed start clears
  any recorded refusal. A start propose refuses records admission_refused
  through the one start-refusal writer (recordStartRefusal, shared with Agy;
  provider_hook_command.rs 1750-1765), and every uncommitted start is the
  hook's Err (claude.ErrLifecycleRefused). The hosted pair
  TestClaudeResumeStartupForAnotherSessionMatchesNative ("refused when
  keyed") sends fakeclaude's `startup` source, so it pins admit refusing a
  startup of another conversation on a named key, not a resume. Candidate upstream issue (lead raises it with Core; pinned
  by TestClaudeClearInRunMatchesNative): /clear in a tmt run Claude fails
  the hook (defer Err): the end commits (unknown, cleared), the next start is
  deferred against the admitted launch row and fails, so the binding never
  learns the new conversation. Follow-up for one owner (go-2's area):
  storage/codex_hook.go implements the same session rules inline in SQL
  (TestCodexHookEmbeddedTransitions*); it should move onto the core
  Transition/HoldSwitch functions.
  Capture on `name` is advisory in both runtimes (12-05): native
  binding_command refresh -> workspace::refresh_server and Go
  refreshBoundWorkspace capture once after the binding commits under the
  200 ms CAPTURE_BUDGET, drop any failure and exit 0, and nothing publishes
  later. On loaded CI runners that skipped the first generation, so cases
  failed reading latest.json (native-pairs jobs 145114350193, 145122128547).
  No non-advisory path writes a first generation (`workspace save` copies
  latest, `api workspace.capture` refreshes only recorded stores, both under
  the same budget). The restore fixture therefore seeds explicitly:
  `nameCaptured` requires this event's own capture (`capturedAtMs` at or
  after the command start) and otherwise repeats the identical idempotent
  bind, at most 3 attempts, logging each skip with its elapsed time. Its guard
  requires each repeat to leave identities, preferences, bindings except
  last_verified_at, and the pane's options unchanged. Refusal and
  unchanged-topology cases keep a plain `name`.
  - [x] Tmux restore failure text. At live socket inspection,
    `BeginWorkspaceRestore` retains the command cause and displays native's
    socket permission or ordinary tmux exit summary. `runWorkspaceRestore`
    appends the native Full report suffix only after the failed report is
    written. The private Go/Rust cases in
    `TestWorkspaceRestoreNeverTakesALiveOrUnprovenSocketAsStale` pin the
    permission, datagram and regular-file JSON, human text, saved failure and
    unchanged socket inode. A regular file at the socket path is still
    refused with nothing restored and the file untouched; the type check
    moved from Go's own pre-check to tmux's failure to connect (go-5, 12-07),
    as in native `workspace_restore_layout`
    (`tmux/workspace_restore.rs:208-239`), so the text and saved report are
    native's ordinary tmux exit. Only a socket inode can be taken as stale
    (`staleRestoreSocket`), so tmt never starts a server over the file. The
    file row compares the inode before and after on both runtimes and fails
    if either ever unlinks or replaces the file.
  - [x] `tmux/command_directory.go` reads the raw cwd from native
    `tmux/evidence.rs::endpoint_format` and retains the exact binding and
    incarnation checks. `TestCommandDirectoryWireMatchesNative` pairs
    `terminal.command.target` and `shell.run` on a private bound pane:
    ordinary paths and literal tabs/backslashes preserve the exact cwd,
    while newline and separator paths match the native refusal and never
    start a shell. Go explicitly filters separators in cwd before parsing
    to prevent a shifted row from naming another directory, and rejects
    conflicting cwd values across linked appearances.
  - [x] The tmux restore's two documents are native's bytes (go-3, 12-08;
    found by go-4's member-order read; `workspace_restore_command.rs:572-584`
    and `write_report` `:30-48`). `cli/workspace_restore.go` `settle` writes
    the report file from the document before `report` is assigned, so the
    file has no `report` member (Go wrote `"report":null`) and always has
    `revival`; what is printed ends with `report` and loses `revival` only
    when a layout-only restore revived nothing (Go dropped an empty
    `revival` from every restore). A document over 1 MiB loses `windows`,
    `panes` and `revival` and gains `truncated`, in the file and in print,
    since native prints the document it wrote (Go truncated the file only,
    with sorted members and no `truncated`). The failed restore's file is
    `version`, `status`, `error` (Go wrote a sorted map). Rows:
    `TestWorkspaceRestoreDocumentsAreNativeBytes` (pure, on the bytes,
    one through the real writer).
  - [x] The report writer over the limit is native's (go-3, 12-08; the
    lead's ruling on the Go-only refusal). Native `write_report`
    (`workspace_restore_command.rs:30-48`) is one writer for both hosts:
    over the limit the object loses `windows`, `panes`, `revival` and
    `members` and has `truncated` set, and what is left is written whatever
    its size. The object is serde_json's map under `preserve_order`
    (`rust/Cargo.toml`), so each removal is a `swap_remove` (the last member
    takes the removed one's place) and `truncated` is set where it is or
    added last. Go's `adapters/workspace` writer rebuilt the document
    through a map (no `truncated`, map order) and refused a remainder still
    over the limit with the topology sentence; it now does native's steps
    on the encoded object (`LimitRestoreReport`). Units only
    (`TestRestoreReportOverTheLimitIsWrittenAsNative`, six cases through
    the real writer, native's own unit `:1168-1177` copied): no hosted pair
    restores more than 1 MiB of rows.
  - [x] The built-in restore's two documents are native's bytes (go-3,
    12-08; `workspace_restore_command/builtin.rs:441-457`).
    `restore-last-pty.json` is written before `report` is assigned, so it
    has no `report` member (Go wrote `"report":null` at every built-in
    restore); what is printed is the document as it was written, ending
    with `report` (null when the file could not be written), so over the
    limit it is without `members` and with `truncated` (Go printed its
    whole struct). `cli/workspace_builtin_restore.go` `settle`; unit
    `TestBuiltinWorkspaceRestoreDocumentsAreNativeBytes` (file and print,
    three cases), units only for the same reason.
  - [x] Decided (Ben, 2026-12-07, Colab question): per native. Go's window-size release (`tmux/workspace_restore.go` `ReleaseWindowSize`) no longer requires the window's `window-size` to still be `manual`; the condition was removed because the decided behaviour is impossible with it (lead reading, reported to Ben): it is evaluated at the created pane, and once that pane sits in another window the release would still be refused. The release is native `release_window_size` (`tmux/workspace_restore.rs:983-998`): one unset with no condition of its own, so a release of an override that is gone unsets again and changes nothing. `TestWorkspaceRestoreReleasesOnlyTheWindowsOwnManualSize` pins the exact words, the unset, the repeat and the untouched global option.
  - [x] Window-size release follows native (go-5, 12-07; `tmux/workspace_restore.rs:860-864`, `:983-998`): `adapters/workspace/restore.go` `releaseHeldWindowSize` reports only the build's own failure when the release fails too (Go joined both), fails a clean restore whose release fails, and releases under the later of the restore deadline and now plus the 2 s grace (Go always took 2 s). Native rows `tests.rs:658`, `:696`, `:712`, `:741`, `:752` are `TestRestoreReleasesTheWindowSizeOverrideOnEveryExitPath` and `TestRestoreReleaseRunsAfterTheRestoreDeadlineHasPassed`. Native rows with a ported behaviour and no Go row until now: `tests.rs:833` is `TestRestoreDirectoryFallsBackToTheNearestExistingParent`, `workspace_restore_command/builtin.rs:790` is `TestWorkspaceBuiltinFailedStartKeepsOnlyTheEndOfItsOutput`, `workspace_restore_command.rs:1125` is `TestRestoreGivesALargeWorkspaceMoreTimeButNeverMoreThanTwoMinutes`, `builtin.rs:646` is `TestWorkspaceBuiltinRestoreReportsMembersNotReachedInTimeWithTheirRetry`, and `core/src/workspace/generations.rs:160`, `:179`, `:190`, `:206`, `:237` are the five `TestGenerations*` rows in `adapters/workspace/generations_test.go`.
  - [x] A recorded directory with no existing parent follows native nearest_directory (go-5, 12-07; `tmux/workspace_restore.rs:802-813`, `:1245-1257`): `adapters/workspace/restore.go` `restoreDirectory` gives HOME when it is a directory, else `/`, for an empty or relative record (Go returned `.`, the server's own directory), and `parentPath` is Rust's `Path::parent`, so `..` is never resolved. `TestRestoreDirectoryWithoutAnExistingParentUsesHomeThenRoot` covers empty, relative, missing, empty, file and unset HOME.
  - [x] Traceability table below: its N rows were read on both sides (go-3,
    12-08, at 7a0c4971dd; nothing run). The reading replaces the N marks:
    Y = the Go row holds every assertion of the native test; P = it holds
    part, the gap named; G = the cited Go row is about something else.
    This line stayed open until the P and G gaps had rows or a decision.
    Closed 12-08: every P and G gap has a row or a label (the list ends
    with that sentence below), and the rows are in `poc/go` (the six pure
    rows and the ten gap rows, landed with 2d1be6c9fd; each gap row was
    shown able to fail, and the hosted suites that hold them were green
    in landing run 47995593813). The marks in the table itself are the
    12-08 reading and were not rewritten.
    Rows written since (go-3, 12-08, pure, no tmux): `:541` is
    `adapters/workspace` `TestWorkspaceTmuxStoreBytesAreNativeBytes`
    (native's digest over the store's files for its sample's four
    captures; through `PublishRecorded`, not a capture, the directory made
    by the test); `:115` and `:188` are
    `TestWorkspaceDispatchMarkerReadsOnlyTheSelectedTTYAndOwnerThenWritesTheMarker`
    and `…RefusesAForeignOrUnknownSelectedTTYAfterItsOneRead`, through a
    foreground check handed to `prepareDispatchMarker` as native's test
    hands it (native's start read is a ps, Go's is in process); `:892`,
    `:935`, `:987` are `adapters/tmux`
    `TestWorkspaceRestorePlaceholderIsProvenWithoutItsShellName`,
    `…RefusedPlaceholderRemovalNamesWhatNoLongerHolds` and
    `…AcceptedPlaceholderRemovalKillsItUnderEveryCondition` on a scripted
    tmux. The marks below for those six are superseded by these rows.
    Gap rows (go-3, 12-08, pure, no production change, each shown able to
    fail by one mutation of the line it guards): `:208`
    `TestSnapshotRefusesAnUnknownVersionAndAPaneOfAMissingWindow` (its
    second subcase is guarded twice: the pane's window lookup and the
    window's active pane; it turns red only with the consistency check
    off); `:593`
    `TestWorkspaceBuiltinAndTmuxCodecsRefuseEachOthersDocuments`; `:614`
    `TestWorkspaceBuiltinLogoutKeepsTheFullBaselineDownToNoMembers`; `:691`
    `TestWorkspaceBuiltinNamedSavesListAndRemoveBesideTheGenerations` (the
    tmux reader is asked directly, with no socket, for the built-in
    store's file: Go has no public call that points it there); `:476`
    `internal/cli`
    `TestWorkspaceRefreshWithoutASelectedTmuxPaneCreatesNoSnapshotOrDatabase`
    (native's input, `TMUX` set and no pane); `:321`
    `TestWorkspaceEventContenderSkipsWithoutObservingAndTheLastWriterWins`
    (an event capture that meets a capture in flight answers "not
    published" with no error and no observation, on both arms). Not the
    explanation of the one red sighting of
    `workspace-snapshot.e2e.test.ts` :994 on #7400: in that case the
    run's completion capture is the only writer of the pane's session
    (`__hook --worker` does not capture), it runs under the 200 ms
    `CaptureBudget` and its result is dropped, on both arms, so a spent
    budget leaves the earlier snapshot; unproven, the report carries no
    diff. `:285` is `TestWorkspaceDisabledFromTheStartObservesNothingAndCreatesNoStore`
    and `internal/cli`
    `TestConfigSetKeepsOpaqueMembersAndTheOtherWorkspaceSetting` (the
    mutation shown takes the other workspace setting away; the opaque
    member has no mutation of its own); `:388` is
    `TestWorkspaceFailedDueRefreshKeepsTheBytesAndASmallIntervalIsHonoured`.
    `:447` is `adapters/tmux`
    `TestWorkspaceRestoreStaleSocketNeedsAKernelRefusalInsideTheDeadline`
    (a private unix socket; the spent deadline is guarded three times and
    has no single mutation). `:784` is
    `TestWorkspaceRestoreLiveSessionsAreToldApartByWhatIsInThem` (red
    when any one of the four fresh conditions is dropped; the two
    divergences labelled below keep no row). No P or G gap of this table
    is left without a row or a label.
    `workspace_restore/tests.rs`: `:212` Y (both halves: a replaced server
    reaches no write, and a refusal inside the queued `if-shell` with pid
    and start time). `:404`, `:423` Y (`TestSettleDirectory…`, on the pure
    function: read counts and the last path; the elapsed bound itself is
    not asserted). `:870` Y (all four notes, byte for byte). `:447` P: the
    e2e rows hold live-is-not-stale, one tmux call, the inode kept and a
    dead socket taken; no row for a spent deadline or a missing path, and
    nothing calls `staleRestoreSocket` directly. `:784` P: fresh, in-use
    and restored are held by the e2e pairs and the plan row; no row for a
    lone pane bound to an agent or a two-pane window not being fresh. By
    reading, two behaviours differ there and neither has a row: native
    drops a session whose name holds a control character (`:754-760`),
    Go keeps it (`TestWorkspaceRestoreSessionList…` expects
    `"line\nbreak"`), and Go takes a lone pane as fresh only when its
    process is observed alive (`tmux/workspace_restore.go` RestoreSessions),
    native without that. Their effect on the plan is not traced. `:892`,
    `:935`, `:987` P: the eleven checks, their labels and the kept reasons
    are native's by reading; the e2e row holds four reasons; no row for
    the absent `pane_current_command`, the attached-client reason with one
    kill and eleven questions, every check holding again, a pane gone by
    then, or the accepted kill carrying every condition.
    `workspace/tests.rs`: `:222` Y (capture-cost e2e: bytes, mtime and file
    identity; the publication row for the unpublished repeat). `:254` Y for
    retention (publication and generations rows); the restarted server of
    the later captures is not in them. `:366` Y (failure keeps the bytes,
    a corrupt projection refuses with the index unchanged, a foreign file
    stays); the corrupt bytes are `{`, not a version 2 document. `:115` P:
    the marker's argv and owner after exec are held; no row drives
    `PrepareDispatchMarker` through a tracer, so its three commands, the
    one deadline, no `list-panes` and no store or database before exec are
    by reading only (`workspace/capture.go`). `:188` G: the cited row is
    the capture trusting a marker; no row for a foreign or malformed
    selected tty refusing after its one read. `:208` P: inconsistent
    structure is held; no Go row refuses an unknown version. `:285` P:
    bytes kept while disabled, events at interval zero and no capture call
    when disabled are held; opaque config members surviving `config set`
    and no store created when disabled from the start are not in these
    rows. `:321` G: the cited row is CaptureRecorded's timed coalescing;
    the contender row (`:443`) holds a refresh skipping without capture;
    no row for an event contender or for the last writer winning. `:388`
    P: strict interval, rollback, event-only and disabled are held; a
    failed due refresh keeping the bytes and a configured small interval
    are not. `:476` P: the pair runs with `TMUX` absent or malformed and a
    pane set; native's case is `TMUX` set and no pane, and no-database is
    not asserted. `:541` G: there is no Go row; the cited built-in oracle
    rows are another subject. A Go row computing native's fingerprint over
    the same sample must equal native's constant, which would pin the tmux
    store's bytes. `:593` P: the round trip and the repeated binding are
    held; neither codec refusing the other kind, host `tmux`, version 2
    and a members object are not. `:614` P: the baseline through one
    shrink and an unpublished repeat are held; members ending down to
    none, the listed zero-pane shrink and the index bytes are not. `:691`
    P: the pair compares empty list, save, show and rm with native; a
    second save refusing and a tmux reader refusing the built-in store
    are not in it.
  - [x] Native workspace unit rows from go-5's mapping of all 92 (12-07), written as Go rows on a private server; they ran green on Linux and macOS in the integration run 47872225428 (poc/go 1de6038097) (they are Go rows for a native unit, not pairs: native scripts tmux and Go's restore host has no scripted runner). `tmux/workspace_restore/tests.rs:549` owned_window_layout_detection_is_fenced_and_precedes_application is `adapters/workspace` `TestWorkspaceRestoreReadsTheLiveLayoutThroughItsFenceBeforeApplyingIt`: one real restore per case on one server, the fence broken just before the detection. Matched: the live `#{window_layout}` is read through the fence after the resize and before any `select-layout`, and a refused read applies nothing; the intact case is the positive control (layout applied, size released). After the refused read the window is released, as native does (decided, two items below); Go's stricter fence on the read itself is the open divergence below. Fold candidate: test code now has two tmux trace runners with a `before` hook, `traceWorkspaceRestore` (`adapters/tmux/workspace_restore_test.go`, go-5) and `restoreFenceRunner` (`adapters/workspace/restore_fence_test.go`); a test in package workspace cannot reach the one in package tmux's tests, so sharing them needs a small non-test helper package. `:92` only_selected_created_panes_keep_revival_shell_ownership is `adapters/tmux` `TestWorkspaceRevivalStartsOnlyInThePaneCreatedAsARevivalTarget`. The mapping: native keeps the created shell as owned only for panes named as revival targets; Go has no per-pane owned shell, a revival target is created as an idle `/bin/sh -i` and `StartRevival` is fenced on that start command, so the row asserts that of two created panes the revival starts in the target and is refused in the other, whose process is unchanged. Traceability table (go-3, 12-08; replaces go-5's mapping, which the tree could not confirm): the native `#[test]`s of `tmux/workspace_restore/tests.rs` and `adapters/src/workspace/tests.rs` that were cited nowhere by name or line, each with the Go row that proves it. V = both sides read; N = matched by name and subject only, to be read before it is claimed. `workspace_restore/tests.rs`: `:23` literal hash argv = e2e `…StartsExactResumeAndLiteralBoardArgv…` (V); `:47` shell words run by a real shell = `TestWorkspaceRevivalShellWordsReachTheProgramAsLiteralBytes` (V, new); `:65` = `TestWorkspaceRevivalRefusesReplacedBootstrap`, e2e `…RefusesStartupAfterItsCreatedShellIsReplaced…` and the revival row (V); `:212` = `TestWorkspaceRestoreEveryWriteCarriesSameQueueServerFence` (N); `:267`, `:340`, `:496` = e2e `…RetainsTheBootstrap…` and `…KeepsAnUnprovenBootstrapWithItsNativeReason` (V); `:379` fallback refusal = `TestSettleDirectory…` and the e2e settle pair, newline half = `TestWorkspaceRestorePaneDirectoryKeepsALiteralNewline` (V, new, not yet run); `:404`, `:423` = `TestSettleDirectoryRereadsAnyMismatchUntilTheSettleBound` and the e2e pair (N); `:447` = e2e `…NeverTakesALiveOrUnprovenSocketAsStale`, `TestWorkspaceRestoreBootstrapsOnlyAbsentPrivateSocket` (N); `:784` = e2e `…AddsTheSavedWindowsToTheFreshDefaultSession…`, `…BesideASessionInUse…` (N); `:822` a shapeless session list = `TestWorkspaceRestoreSessionListThatCannotBeReadIsRefusedWithItsCause` with native's sentence (V, new, not yet run); `:853` = `TestRestoreDirectoryReachedThroughALinkIsTheSameDirectory` (V, new); `:870` = `TestRestoreSessionFailureReportsOnlyProvedPartialSession` (N); `:892`, `:935`, `:987` placeholder proof = the four e2e reasons (pid, tty, command, split), the other conditions not each proven (N, partial). `workspace/tests.rs`: `:115`, `:188` = cli `TestWorkspaceExtensionMarkerSurvivesExecAndClearsOnFailure`, `…RequiresExactForegroundCommandMarker`, e2e `…DoesNotTrustInheritedPaneCoordinates…` (N); `:208` = `TestSnapshotRequiresNativeWireAndConsistentTopology` (N); `:222` = the capture-cost e2e (N); `:254` = `generations_test`, `publication_test` (N); `:285` = e2e `…KeepsBytesWhileDisabled…` (N); `:321` = `TestWorkspaceCaptureRecordedCoalesces…` (N); `:366` = `TestWorkspacePublicationRefusesCorruptProjectionAndKeepsForeignFiles` (N); `:388` = `TestWorkspaceCommandRefreshUsesStrictNativeInterval` (N); `:443` = `TestWorkspaceCommandRefreshContenderSkipsAndThenSeesTheCommittedTimestamp` (V, new); `:476` = cli `…SkipsSnapshotFilesystemEffectsOutsideASelectedPane` (N); `:541` = the built-in oracle rows (N); `:593` = `TestWorkspaceBuiltinCodecAndGenerationInventory` (N); `:614` = `…BuiltinPublicationProtectsMissingMembersAndAddsNewOnes` (N); `:638` = `TestWorkspaceBuiltinExplicitStopLeavesTheBaselineAndANewMemberAdvancesIt` (V, new); `:665` = `TestWorkspaceBuiltinMemberStartedAfterAnUnexplainedEndIsProtectedAtOnce` (V, new); `:691` = cli `TestWorkspaceBuiltinManagementAndImplicitSelection` (N); `:724` = `TestWorkspaceRecordedSocketsNameEachTmuxStoreAndNeverTheBuiltInOne` (V, new). Not test rows, still open as product gaps: native refresh_server's external workspace capture and the caller workspace event. Closed in the same mapping: `:512` and `:4` are `TestWorkspaceRestoreCommandQuotesEverySavedWordAsLiteralBytes` (native's own expected bytes), and `adapters/src/workspace/tests.rs:750` needs none: the built-in preview is bounded at 3 s on both sides (native `host/pty.rs:57` BUDGET through `workspace.rs:275`, Go `adapters/workspace/builtin_preview.go:36`).
  - [x] Decided (Ben, 2026-12-07, Colab question): per native, a failed restore always releases window-size. Native `window()` releases on every exit path once `manual` was attempted (`tmux/workspace_restore.rs:846-848`, `:862`) with one command asked at the created pane and fenced on the server alone (`release_window_size`, `:983-998`, `&[]`; `tests.rs:549` has it as the last of six calls after a refused detection). Go's release carried the created pane's fence (its live process, `pane_id`, `pane_pid`, `window_id`), so a window whose pane was replaced or moved during the restore stayed pinned at the saved size; it now goes through `serverGuarded`, native's guard, keeping the server-process check and the in-memory check that this restore created the target. The fence row above asserts the release for both triggers and that it is the one call after the refused read. Both arms through the CLI: `TestWorkspaceRestoreReleasesTheWindowSizeAfterItsLayoutReadIsRefused` moves the created pane just before the layout read (a `BreakLayout` trigger in the e2e tmux wrapper) and asserts a partial restore, no `select-layout` and the released window on native and on Go; a respawned pane cannot be a pair because of the divergence below.
  - [x] Go's general restore refusal, mapped per site (go-3, 12-08) and
    ported where native has a sentence. `adapters/tmux/workspace_restore.go`
    returned the one sentence `ErrWorkspaceRestoreChanged` at 28 sites that
    are its own checks. Those with a native sentence now say native's
    (`tmux/workspace_restore.rs:1202-1228`), as error values that are still
    `ErrWorkspaceRestoreChanged` to `errors.Is`: `server_changed` for a
    first server read that is not three fields or names another socket, a
    server process that is not observed alive, a later row naming another
    server, a write with no fenced server or a replaced one, a created
    pane whose process is not there (native's wording for it), a new window
    in another session and a split in another window; `unexpected(what)`
    for a pid, start time or window index that is not a number, a created
    row without its shape or ids, a default shell that is not an absolute
    path, and more than 1024 sessions; native's own sentence for an agent
    command that is empty or holds a NUL byte; `pane_changed` when the
    pane's terminal foreground is not the bootstrap shell. A revival looks
    at the terminal before the default shell, as native, and the inner
    error now passes through `BeginWorkspaceRestore`, `CreateWindow` and
    `SplitWindow`. Rows: `TestWorkspaceRestoreRefusalsSayNativeSentences`
    (pure, a scripted tmux). Not proven by a row: the default-shell
    sentence, which needs the terminal check to pass first.
    Still the general sentence, Go-only checks with no native point, their
    reachability from `adapters/workspace/restore.go` not traced: the
    target is not the one this host recorded (guardAt, ReleaseWindowSize);
    the target pane's process is not alive and the same (guardAt: the
    labelled divergence below); a fresh session's pane asked for a command
    other than new-window, link-window or set-option; the socket appeared
    between the first look and new-session; a window index over int32; a
    new window whose index is not the one asked; a split in another
    session; a border status other than off, top or bottom; the
    SelectWindow and LinkWindow preconditions; a session-list row naming
    another server; rows of one session disagreeing on name or marker; a
    fresh candidate's pane pid that is not a number; a zero server start
    time; a revival read that is not two fields; RemoveBootstrap on a
    target that is not a bootstrap.
    Native's `timed_out` (`:1207`) is said as native's `gone_or_late`
    says it (`:389-395`): at the four places a process is observed (the
    server read, a fenced write, the created pane's process, a
    server-fenced write), a context that is already done gives the
    time-limit sentence and anything else `server_changed`. The layout
    deadline is the same on both sides (20 s plus half a second per pane,
    at most two minutes, from the start of the layout: native
    `workspace_restore_command.rs:24-27`, Go `layoutBudget`), and a
    revival has 3 s on both. Only a passed deadline says it; a context
    cancelled for another reason says `server_changed` (go-2's read). The
    session list parses the window index of every listed row as a decimal
    u64, as native `inspect_live` (`:761-769`), not only a fresh
    candidate's (core-codex's read).
  - [x] The revival's context, traced (go-3, 12-08): each revival has its
    own three seconds on both arms. Native gives `workspace_start_pane`
    `Instant::now() + 3 s` per pane (`workspace_restore_command.rs:388`),
    independent of the layout deadline. Go's `revivePane` takes
    `context.WithTimeout(ctx, 3 s)` (`adapters/workspace/restore.go`) on the
    context `Restore` received BEFORE it applied the layout budget
    (`callerCtx`, kept for exactly this call), and that is the command's
    own: `runWorkspaceRestore` adds no deadline and `cli.go` starts from
    `context.Background()`. So a layout that used its whole budget leaves a
    revival its three seconds on Go as on native. By reading; no row.
  - [x] Restore's cwd check is native settle_cwd (3f2e157862, #7162; cherry-picked into poc/go's rust tree as 4b924c4a8b): `adapters/workspace/restore.go` `settleDirectory` re-reads every 10 ms until the pane reports the saved directory (or the same one through links) and refuses with the last path only after the 2 s settle bound, every read under the restore deadline. The earlier Go-only rule re-read only the server's own cwd, so an empty early read refused at once (CI dispatch 47218810625). Unit-tested with a scripted reader and paired with native through a faulted `pane_current_path` read (`TestWorkspaceRestoreWaitsForARestoredPaneDirectoryAndRefusesOneThatNeverSettles`: a late directory completes, a never-settling one refuses after 2 s with the same text).
  - [x] Private SQLite oracle reads wait for transient WAL contention.
    `f19602a6fd` routes `piSnapshotDSN` and the exchange fixture's
    `readOnlyDB` through `storagetest.ReadOnlyOracleDSN`
    (`mode=ro`, `busy_timeout(5000)`), matching the existing bounded API,
    workspace and schema parity fixture reads. Pi retains its bounded
    retry for busy recovery that bypasses the SQLite busy handler.
    Production workspace reads keep native's zero wait.
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides) [`CLI-34`]: Go's restore guard (`tmux/workspace_restore.go` `guardAt`) is stricter than native `guard`; besides the server it observes the target pane's process and adds `pane_id`, `pane_pid` and `window_id` to the `if-shell` condition, where native checks only the server `pid` and `start_time` (plus the caller's extra conditions).
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides) [`CLI-34`]: one malformed row in tmux's session list refuses the restore on Go. Native skips a row without its fields and refuses only when every row is shapeless (`tmux/workspace_restore.rs:744-752`, `:771-773`), so it restores from the valid rows; Go refuses at the first such row (`adapters/tmux/workspace_restore.go` `RestoreSessions`), with native's sentence (`ErrWorkspaceSessionListUnexpected`). Native needs the skip because a session name with a line break reaches it as fragments; Go's field encoding escapes the break into one row (`tmux/evidence.go` `fields`), so that name restores on both. No real server was found that shows the difference; the row `TestWorkspaceRestoreSessionListThatCannotBeReadIsRefusedWithItsCause` pins it.
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides) [`CLI-34`]: a live session whose
  name holds a control character. Only the restore marker is affected:
  both sides refuse a saved name with a control character before any host
  read (native `prepare_layout`, core `workspace/layout.rs:293-295`; Go
  `adapters/workspace/restore_geometry.go`), so no saved or generated
  name can equal such a live name. Native drops the live row before it
  records anything (`tmux/workspace_restore.rs:754-760`), so its marker
  never reaches the plan (`layout.rs:164-166`); Go keeps the row and its
  marker (`adapters/workspace/restore_plan.go`). A session made by an
  earlier restore of the same snapshot and since renamed to such a name
  is therefore restored a second time by native and skipped as already
  restored by Go. Native's 1024 cap also counts only the kept sessions
  (`:771`), Go's every session. Not ported; the Go case `a session name
  with a line break` stays. Reachability is unverified: whether a current
  tmux lets a session name hold a raw control character at all.
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides) [`CLI-34`], beside the `guardAt`
  line above: Go takes a server's lone untouched session as the fresh
  default only when its single pane's process is observed alive
  (`tmux/workspace_restore.go` RestoreSessions); native asks nothing of
  the process (`tmux/workspace_restore.rs:775-788`). Where that process
  cannot be observed alive (a dead pane kept by remain-on-exit, or a
  process the observer cannot read), native adds the saved windows to
  that session and reports `merged`; Go leaves it alone, creates
  `<name>-restored` beside it and reports `created` with `restoredAs`.
  Nothing is lost on either side; Go leaves one extra, nearly empty
  session.
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides) [`CLI-34`]: a pane replaced during a restore fails the restore on Go and not on native. (The user-visible instance of the general `guardAt` line above, which is for the reviewer of the code.) Native fences the layout read on the server and `window_id` only (`tmux/workspace_restore/tests.rs:568-570`); Go also fences it on the created pane (`pane_id`, `pane_pid` and its live process, `adapters/tmux/workspace_restore.go` `guardAt`). User-visible effect: when the first pane's process is replaced while the window is being rebuilt, native reads the layout, applies it and the restore succeeds, while Go refuses the read, applies nothing and reports the session part restored (the window size is released either way). A pane moved to another window is refused by both. Not changed under the release decision; the fence row's respawned case asserts today's Go result.
- Note, a sighting and not a port or a label (go-3, 12-08 review; no checkbox by the lead's word; whether #7400 has it is the lead's check) [`CLI-34`]: it
  is tmux and the macOS kernel under load on a hosted runner, the same
  on both arms, so it ends neither as a port nor as a label for Ben; a
  new sighting is reported to the lead with its leg and lines and not
  rerun by a seat. Whether it has been seen since the runs named here
  was not checked for this review.
  macOS `fork failed: Device not configured` (ENXIO) from tmux
  on the macos-latest `go test ./...` job. Hits: 47177252108 (its log was
  replaced by a rerun), 47198759353 job 144584179438
  (`TestWorkspaceRestoreStartsExactResumeAndLiteralBoardArgv...`/go,
  restore_e2e_parity_test.go:1798, a revival's `respawn-pane -k`, 16
  panes on that server) and 47335905630 job 145051096121
  (`TestWorkspaceRefreshCapturesAManualLayoutEditOnlyAfterTheConfiguredInterval...`/go,
  restore_e2e_parity_test.go:2552, a plain `new-window` for
  `refresh-bulk-27`). Both fail inside tmux's forkpty after
  internal/adapters/workspace had run for 120-140 s while other packages
  (internal/cli, ~450 s of private tmux servers) ran beside it.
  Mechanism, ranked from Apple's public xnu (bsd/kern/tty_ptmx.c,
  tty_dev.c): (1) most likely, reuse of a just-freed minor. ptmx_clone
  hands out the lowest free minor, and ptmx_free_ioctl marks the slot
  free under DEVFS_LOCK but removes the old /dev/ttysN (devfs_remove)
  only after unlocking. A pty that is closed and at once reopened gets
  the same minor while the old node is still being torn down: that is
  respawn-pane -k (tmux closes the old master and calls forkpty at once)
  and window churn in a bulk test. The new node's devfs_make_node then
  fails, and the kernel logs "devfs_make_node() call failed for
  ptmx_get_ioctl()". openpty's open of /dev/ttysN can then land on the
  dying node: ENXIO, or ENOENT once it is gone. This is not Go-specific,
  but Go's extra replica open before respawn (TerminalForeground) could
  widen the window. A fix candidate (reading the foreground without
  opening the replica) waits for evidence. (2) Weakened: the clone cap.
  ENXIO comes once pis_total - pis_free >= ptmx_max (511), with the log
  line "ptmx_get_ioctl failed due to ptmx_max limit". devfs keeps exactly
  one /dev/ttysN per allocated minor, so `ls /dev/ttys*` measures the
  count. Three probe runs of go-3/enxio-probe (47399071338 and two on
  75526f4b47) were green on macOS, and the count peaked at 27, 26 and 48.
  (3) Unlikely: the replica open itself exhausting minors.
  The probe branch go-3/enxio-probe (75526f4b47; never for poc/go)
  samples /dev/ttys* every 10 s. On failure it prints both kernel log
  lines and the holders of /dev/ttys*. Dispatch it again at the next real
  hit: the devfs line confirms (1), and a count near 511 confirms (2).
- [x] `CLI-35` Compose `tick` runs, status and timer controls.
  Bare timer matches native preview, help remains read-only and preview
  refuses consent flags. Human holder JSON follows native declaration order.
  `TestPrivateTickReadOnlyRoutesMatchNative` verifies stopped, running,
  unconfirmed and stale holders without opening Core.
  `TestPrivateTickForegroundReceiptAndCancellationMatchNative` compares
  native-style competing clocks, the exact accepted job receipt and lease
  release after interruption. The finite-minute clock uses the existing
  deterministic clock fixture. User timer status and mutations are tested
  exclusively with injected fake managers, with exact owned files and
  consent ordering.
- [x] `CLI-35a`. Apply the native 8192-byte clock component stderr cap.
  `TestFiniteClockAdmitsOneMinuteAndJoinsBothComponents` pins that cap for
  both the Digest and workspace child, with a separate 1 MiB stdout limit.
- [x] `CLI-35b`. Match native clock cleanup and output errors.
  `TestFinishClockMatchesNativeCleanupOrder` pins storage close followed by
  lease release, their error precedence over work, and the failed-open error
  per `tick::clock::run` and `Lease::Drop`. The shared clock report writer
  preserves write and flush errors as `TICK_IO` per `tick_command.rs`;
  `TestTickReportPreservesRenderAndFlushErrors` pins human and JSON output.
- [x] `CLI-36` Compose explicit native provider `setup` and read-only status.
  Claude, Codex and Agy publish consented hook settings and Pi records
  per-launch consent. Native `driver/descriptor.rs::GEMINI` has no hooks.
  Guided setup is paired by its preview
  (`TestGuidedSetupFullPreviewMatchesNative`), its read-only JSON
  (`TestGuidedSetupCurrentJSONMatchesNative`) and its applied form
  (`TestGuidedSetupAppliedMatchesNative`: 'setup --yes', its repeat and
  'setup --json', in human and JSON form, with Claude, Codex and Pi on
  PATH and the four official extensions pre-installed from local archives
  so nothing is acquired; a loopback-only proxy fences the network).
- [x] Closed with its children (Ben 12-09, final gap review, #6938): `CLI-37` Compose `install` with managed skill ownership, approved provider integrations and the Herdr back key.
  Install is dispatched in full: guidance by --dir, by provider, all and
  bare, the picker hint, the Pi extension and the Herdr back key, each with
  a native pair in `install_guidance_test.go` and `install_herdr_test.go`.
  `TestInstallProviderMatrixMatchesNative` pairs every registered provider
  in human and JSON form (install, its repeat, --force, an unknown provider,
  a bare install, an upper-case provider and an upper-case HERDR) with the
  written tree, and proves by stat that the real home's guidance targets
  stay unchanged. Run 47762697614 (poc/go dea4487b03, native-pairs) passes
  every install pair.
  Aligned with native on 12-07 (go-4/cli-37-install):
  - The operand stays as typed (`main.rs` `Invocation::Install`): only the
    exact word herdr selects the back key, so `install HERDR` is an unknown
    agent, while a provider and "all" match without case.
  - The hook launcher (`drivers/pi/user_extension.rs::detect_launcher`) is
    the first executable `tmt` on PATH, unresolved, else the running
    executable; an empty PATH is the working directory. Merged build only:
    the standalone flavor installs beside a native `tmt`, and the trial runs
    on the real root before the merge, so both keep the same-file rule and
    never write another build into Pi's extension or Herdr's keys. Native
    does not validate the detected path and neither does the merged build
    (Pi validates what it renders). The Pi and Herdr pairs compare the
    launcher as written; under the trial their Go rows expect the running
    executable.
  - Pi's version is asked of the `pi` a spawn by name would run, and more
    than 1024 bytes of output fails the check (`drivers/pi.rs::check_version`).
  - An occupied skill target is published over like native
    `files.rs::replace_link`, in install (a regular file or a link to one)
    and in refresh (`refresh.rs`: every recorded target that exists and
    carries a current bundled name, whatever is there, through a linked
    parent too, a second spelling of one entry dropped; a name outside the
    bundle is the conflict). Owner decision 2026-12-05, merged build only:
    the standalone flavor keeps its guard, and trial keeps
    preserve-and-report until the merge (lead 12-07, from Ben 12-05
    merged-build-only). In the merged build this removes a guard: an
    executable file or a user's directory at a recorded skill path is
    replaced without a backup, as native does. One seam, `install/guidance.go`
    `replacesOccupiedSkillTargets`, pinned per flavor by
    `TestOccupiedSkillTargetSeamByFlavor`.
    `TestGuidanceRefreshWorkerRepublishesOccupiedTargetsLikeNative` pairs
    refresh; guided setup keeps its own refusal (CLI-48e).
  - The skill installation lock refuses in native's words
    (`file_lock.rs::exclusive` under `files.rs::lock`).
    `TestInstallLockDirectoryAndFileLeavesMatchNative` pairs a directory at
    the lock path and both file leaves; `TestHeldSkillInstallLockMatchesNative`
    (adapters/install) pairs a lock another installer holds.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides), stricter than
    native: Go also refuses a skill installation lock file another user
    owns ("Invalid skill installation lock.", `install/guidance.go`
    `withSkillInstallLock`); native has no owner check. No paired row: a
    test cannot create a file of another user.
- [x] Closed with its children (Ben 12-09, final gap review, #6938): `CLI-38` Compose `upgrade` and its update alias with version selection, preview and consent.
  Upgrade is dispatched in full (entry, preview, consent, progress,
  integrations, pane and root cutover, extension plans). Native pairs: the
  unmanaged and invalid refusals in JSON
  (`TestUpgradeUnmanagedAndInvalidArgumentsMatchMainWithoutReleaseRequests`)
  and in human form (`TestUpgradeHumanRefusalsMatchNative`, behind a
  loopback-only proxy and a real-home stat guard), the pinned retired-squad
  hint, the pane cutover and the schema export; the preview and progress
  frames are pinned to text extracted from native.
  Final review item: native's release source is hard-wired
  (`release_http.rs` allows only GitHub and Azure blob hosts, with no
  override), so an offline managed upgrade (discover, preview, consent,
  activate) can be paired only through extracted text unless native gains
  a test-only release seam. That is Core's decision.
  Run 47699948402 passes all 11 selected `native-installation.test.ts`
  cases on both executables (refresh, cutover, pin/unpin, candidate
  handoff, tampered-receipt refusal, help/completion). Run 47705773579
  confirms the Go pairs ran and passed (none of their trial or oracle skip
  guards holds in native-pairs), and passes the 8 `extension-upgrade-proof`
  cases on both executables. Only the release-seam item above remains open
  (Core's decision).
  Aligned with native on 12-07 (go-4/cli-38-upgrade):
  - An unmanaged executable is refused as such for every selection:
    `prepare_upgrade` (`native_install/upgrade/preview.rs`) inspects first,
    after the schema-ahead warning on stderr. Both unmanaged pairs add
    `--channel pr5`, `--allow-schema-ahead`, `--channel stable|alpha`, `--to`
    (valid and invalid), `--unpin`, `--yes` and `update --unpin`. A managed
    PR upgrade still stops at Go's dormant guard (CLI-48c).
  - The Core progress block follows native `show_progress`: the selected
    version differs or the selection was explicit. A same-version move to
    the current layout draws none (`TestUpgradeProgressFollowsNativeShowProgress`;
    no native pair, it needs a managed upgrade).
  - The rename, compaction and integration workers run whenever the upgrade
    has not failed, also when an interrupt arrives during them
    (`native_upgrade_command.rs::finish`); the extension phase reports it.
  - The upgrade account is native's (`summary.rs`, `integrations.rs`
    `write_setup` and `native_upgrade_command.rs::publish_products_with_hints`),
    owned by `upgrade_report.go` alone. JSON: the `guidance` key beside a
    report; a failure told with a report says that the pin is kept and names
    its retry as `suggestion`; `cause` only for NATIVE_UPGRADE_FAILED;
    `releaseUrl` on the changed CLI and on every changed extension row (pull
    request for a PR channel, the release list for a build version, else the
    product's tag). Human: the integration and provider-setup tables first,
    one table of every component that is not current, a failed extension as
    an error line, one "Up to date" line, the summary line and its mark, one
    `Next:` list (required, then optional, each said once), and the PATH
    warning and the failure on stderr after the account whatever the status.
    Behaviour change: the PATH warning is now printed on a non-zero status
    too, as native (`native_upgrade_command.rs:677-682`); Go printed it only
    on status 0.
    Proof and its limit: native's release source has no test seam
    (`release_http.rs`), so a native arm never completes an activation under
    test. `TestUpgradeAccountMatchesNativeSummaryText` gives Go the product
    rows of native's own `summary/tests.rs` cases and expects their text
    (file:line beside each row); the pinned upgrade, which asks no server, is
    compared whole on both arms, human and JSON
    (`TestPinnedUpgradeRetiredSquadHintMatchesNative`).
    That pair found two differences in the suggested installs, both fixed:
    a prefix other than the default is named (`non_default(prefix)`,
    `list_upgrade.rs:398`), and every word of a suggested command goes
    through core's command word (`install_guidance.rs:89-94`,
    `names.rs:132-142`), so a path is always quoted. The second applies to
    every command the CLI prints through `extensionCommand` (guidance
    actions, repair and listing hints), as native writes them all with that
    function; the wider `ExtensionCommandWord` stays with the declared-use
    lines (`uses.rs:211`).
    What changes: a word made only of characters the old set left bare and
    the new one quotes (`/ : = @ % + ,`), in practice a plain `--prefix`
    path, on five surfaces: the upgrade account's Next lines, the guidance
    lines of bare `tmt` and of guided setup, the EXTENSION_REPAIR_REQUIRED
    message, and the listing hints (rm, install, repair, move or remove).
    No row caught it because every prefix in the existing rows has a space
    or a quote (`extension-install.test.ts:668` and its neighbours), which
    both sets quote the same way: a plain path was never exercised. The Go
    pin is `TestExtensionCommandQuotesWordsAsNativeCommandWord`; the pinned
    pair is the both-arm one.
  - An activated executable without whole-plan support whose older plan
    cannot be read, or names other targets, reports native's rows
    (`complete.rs:99-123`, `extensions.rs:85-93`): one failed `extensions`
    row, every offer left waiting with the missing-item sentence. Go rows
    only (`TestRevalidateCompleteExtensionChildPlan`), for the same seam limit.
  - Read line by line against Go on 12-07 (base dea4487b03): `preview.rs`,
    `summary.rs`, `complete.rs`, `integrations.rs`, `rename.rs`,
    `compaction.rs`, `database.rs`, `extensions.rs` and the plan type
    (`extension_install_command/upgrade_all.rs`, `upgrade_all/protocol.rs`,
    `upgrade_all/complete.rs`). The two code findings are the two bullets
    above; the whole-plan apply order is CLI-41f.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): Go escapes control
    characters in a provider hint shown in the upgrade chooser; native prints
    the label as it is (`upgrade_preview.go` `reviewUpgradeOffers`).
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): Go also stops on
    an interrupt between preview steps; native checks only at its own
    checkpoints.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides), stricter than
    native: before the whole-plan probe Go inspects the activated executable
    and requires its prefix to be the approved one
    (`extension_upgrade_parent.go` `finishCompleteExtensionUpgrade`).
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides), stricter than
    native: Go confirms the activated release is still the active one after
    the probe and before every child (`ConfirmActive`).
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides), stricter than
    native: every stderr byte of the applying child must belong to a
    progress record; native only requires a complete record stream.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides), stricter than
    native: Go bounds the nesting depth of the apply report as it does the
    plan's.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): Go ends the
    read-only planning probe on an interrupt; native finishes planning first
    (`extensions.rs:216-219`, `:249` pass no interrupt).
- [x] `CLI-39` Compose `uninstall` with go-4.
  Uninstall plans and removes, in native's order, TMT's provider hooks
  (native setup::removal: the recorded and each hook driver's settings file,
  remove/forget/keep, a hooks-only file deleted, the Claude allowance mod,
  the record entry and setup's lock, with settings backups listed as kept
  and setup-record.json and its lock removed afterwards), every official
  extension's exact command link and real lib/tmt-<name> directory in the
  selected prefix (native Product::ALL order, CLI last), the prefix's own
  CLI commands and files, the --purge data, TMT's Pi extension (a marked
  directory, rechecked after it is set aside; anything else at its path is
  kept), the managed Herdr back key block (every other byte kept), and
  (native skill_installation::uninstall) the installed skill links proven
  TMT's by install's retirement proof, keeping retired bundle names and
  unproven recorded targets. Native pairs: the empty prefix in JSON
  (`TestUninstallEmptyPrivatePrefixMatchesMainJSON`) and installed state in
  human and JSON form (`TestUninstallInstalledGuidanceMatchesNative`:
  without --yes, --yes, its repeat, --purge --yes). Its first world has
  Claude and Codex setup, TMT's Pi extension, the Herdr back key and an
  extension, installed from a local archive into the uninstall prefix, that
  owns a skill; its purge world has the keeps: an edited Codex hook, an
  unparsable Agy file, a recorded hook for an unknown driver and a foreign
  Pi extension. A guard refuses any HOME, XDG, data, provider, settings or
  prefix path outside the test's world. Closed on run 47705773579: both
  pairs ran in native-pairs (nativecompat, `TMT_GO_PARITY_NATIVE` set, so
  neither skip guard holds) and passed, and all 7 `uninstall.test.ts`
  cases pass on both executables.
  The CLI's FORMER layout in `uninstall` follows `native_install/remove.rs`
  (merged build only). A command link is TMT's when its text is the managed
  target or the former one, "../lib/tmux-team/current/tmt"
  (`plan_current_product_removal` :131-137), whether or not an installation
  stands behind it (:169-171); a VERIFIED former installation under
  `lib/tmux-team` is listed after the current one and removed after it,
  under its own install lock and verified again there
  (`former_product_removal` :9-58, `remove_product` :156-180). Go listed
  such links as kept ("it is not TMT's command") and had no reader of
  `lib/tmux-team`, so an upgraded machine kept it after uninstall. The
  verification is `readNativeInstallation(..., nativeRetainedInstallation)`,
  the reader the layout move already uses; it also verifies the payload,
  where native's `read_former` verifies the receipt's identity: Go can
  refuse where native removes, never the other way. A `lib/tmux-team` that
  is not a verified installation REFUSES the whole uninstall on native
  (`Layout::existing_former`, "Former product has no verified
  activation."); Go refuses too and lists nothing, with native's words for
  the three states read: a missing layout directory is the lstat's own
  text, an entry that is not a real directory is "Native installation
  directory is occupied by another entry.", a layout with no activation is
  the sentence above; then the pointer's own refusals
  (`publication.rs` current_directory :190-204): a `current` that is not
  a link is the readlink's text, one that is not exactly
  `releases/<uuid>` is "Native current pointer is not an owned release.",
  a missing release is the lstat's text, a release that is not a real
  directory is "Native current release is not a real directory."; any
  later failure is Go's reader's. Between the layout and the pointer the
  plan takes the former namespace's install lock, as native does in its
  plan too (`remove.rs` :24): this CREATES `lib/tmux-team/install.lock`
  when absent, so the plan is not read-only there on either runtime. A
  linked prefix is refused before all of this by the plan's own
  "Installation prefix must be a real directory." (native: the occupied
  sentence from `existing_identity` :97; words differ, unproven by a run). This is a CHANGE
  for the user: a leftover `lib/tmux-team` that does not verify now stops
  `uninstall` where Go went on and left it; the user removes that
  directory by hand and runs uninstall again. A `lib/tmux-team` that
  links to another prefix's former installation is refused (the layout
  check, and the receipt's prefix must be the uninstall prefix). Label,
  older and the other way: for the CURRENT `lib/tmt` Go refuses when its
  receipt does not verify, where native lists the directory on its being
  a real directory (`remove.rs` :142-151); stricter, never wider.
  Pure rows `TestNativeUninstallPlanCoversTheFormerLayoutAsNative` (ten;
  the first four were red first). Hosted pair
  `TestUninstallFormerCLILayoutMatchesNative`: plan, `--yes` and its repeat
  over four worlds, human and JSON, status, streams and the world tree on
  both arms; it refuses to run outside GitHub Actions by its own check,
  since clitest's guard reads a command's argv and the Go arm calls the
  application in process. UNRUN here (an uninstall); open until a run is green, and
  whether native admits the fixture's hand-written receipt as verified is
  part of what that run shows. A moved installation with its former one
  retained is held by the plan rows only.
- [x] `CLI-40` Official extension receipt inventory and release checking.
  Local `extension ls` and `--prefix` reuse the verified receipt reader.
  Native `extension_install_command/setup.rs::inventory` and `list_upgrade.rs::listing`
  map to `TestExtensionListingUsesPrivatePrefixReceipts`. Paired Go and Rust
  output covers a verified pinned release, partial removal, unmanaged and
  missing commands, declared uses, guidance, and canonical PATH shadowing.
  Native `repair.rs::required` and `safe_layout` also map to the same
  fixture. A verified local receipt and safe owned tree yield archive and
  manifest repair guidance on payload damage. Unsafe control permissions
  yield invalid status. The fixture pins unchanged receipt and payload
  bytes, no command execution and no Core provisioning. Explicit `--check`
  uses the shared bounded native release metadata reader. Native
  `release.rs::discover_latest` maps to `TestLatestExtensionVersionUsesOnlyFixtureMetadata`
  for product, tag, exact pointer/record read bounds and authentication.
  The listing fixture tests available, current and unknown guidance, and the
  ordinary listing does not contact the publisher. Check tests use injected
  fixture publishers. The same paired fixture maps native
  `receipt.rs::parse_metadata_identity` and `pr_json.rs::parse` for malformed
  published receipts, including size, syntax, duplicate keys, nesting,
  ownership, installed version/channel/pin, provenance, CLI requirement and
  file inventory. Both outputs stay invalid with unchanged receipt bytes and
  no repair authority. Detailed Actions provenance validation remains part of
  the PR receipt work under CLI-48c.
- [x] `CLI-41` Compose stable/alpha extension install, repair, upgrade, rm and hook management.
  The human form of a local-archive lifecycle in one private prefix
  (install with skills, its repeat, ls, rm without --yes, rm --yes, ls,
  the rm repeat) is paired by `TestExtensionLifecycleHumanMatchesNative`.
  Extension inventory, command execution and hook consent are wired. Local
  archive validation maps native `native_install/artifact.rs::acquire_product`
  and `decode` to `verifyLocalExtensionArchive`, sharing the bounded tar reader
  with Core acquisition and the file inventory with extension receipts.
  `TestLocalExtensionArchiveMatchesNativeValidation` compares admitted Colab
  bytes and refusal diagnostics with native on a private prefix. The trial
  refuses `extension install` (including local repair and skills arguments)
  before acquisition with `NATIVE_INSTALL_TRIAL_REFUSED`.
  `TestTrialUpgradePreservesEveryPrivateInstallEntry` pins the unchanged tree.
  Fresh publication accepts explicit local archives after consent. Native
  `publication.rs::publish_checked` maps to the shared staged release and
  current-pointer publisher under the product install lock. The paired fixture
  cross-inspects Go and native receipts and compares normalized receipt fields.
  `TestFreshLocalExtensionInstallRequiresConsentBeforeAcquisition` covers the
  CLI entry and consent ordering. `TestNativeStageFencesReplacedPointerAndRetainsActivatedRelease`
  pins exact pre-activation cleanup and post-activation retention.
  The paired same-release replay fixture maps `native_install.rs::plan_numeric_version`
  and the unchanged branch of `native_install/mod.rs::activate_with_local_schema`.
  Go rechecks the verified receipt and owned links under the existing install
  lock, inherits an omitted channel and reports `changed=false`. The only
  effect is syncing the existing bin directory. An extra gzip member changes
  the archive SHA without changing any extracted bytes, and both runtimes
  refuse with the same integrity diagnostic. The fixture also pins unchanged
  pin and source, missing command refusal, pinned replacement and receipt drift.
  The private native predecessor-retention fixture maps
  `publication.rs::publish_with_finalization` and `retention.rs::prune`.
  The third installation leaves the immediate predecessor byte-for-byte,
  deletes the older verified UUID generation, and preserves damaged, foreign
  and linked entries. Go replacement activation shares locked current-receipt
  proof and staged publication. It inherits an omitted channel, preserves the
  pin policy, rejects downgrades and equal-precedence build changes, and keeps
  the existing command link and every prior generation.
  The private native local-archive repair fixture maps
  `repair.rs::repair_using` and `publication.rs::publish_repair`. Verified
  installations return unchanged even with missing inputs. Damaged releases
  refuse mismatched artifacts, GitHub provenance and unsafe linked entries.
  Exact local repair preserves version, pin and damaged bytes, publishes a
  new UUID, reports `retainedRelease` and restores a missing owned command.
  Go local repair applies the same two lock observations, rechecks exact
  receipt and safe layout before activation, and keeps the damaged UUID.
  The paired fixture compares normalized repaired receipts and pins refusals
  for a wrong archive, repository provenance, a linked entry and stale receipt.
  The CLI fixture verifies consent and the JSON retained path or null.
  Published acquisition mirrors native `release.rs::download_product_observed`
  over one 60-second deadline. `TestAcquireExtensionUsesOnlyFixtureTransport`
  pins product-tag exact selection, latest pointer/record binding, four
  targets, manifest selection, archive verification order and release ID plus
  manifest SHA provenance. The release package test guard refuses construction
  of the default transport. Extension payload tests reuse the strict local
  archive verifier. Fresh published activation uses the same consent,
  absence and locked staging boundaries as local installation. The injected
  CLI fixture pins latest alpha with a null pin, exact stable with a pin,
  GitHub source evidence, an incompatible CLI floor and a concurrent winner
  left current. Trial refuses before source construction. Existing published
  install and upgrade share native `select_upgrade` intent. The verified
  pinned branch returns current without source construction or writes.
  CLI fixtures pin the receipt, command and current inodes, with no lock
  creation. `TestPublishedExtensionSelectionKeepsInstalledSemVerSeparate`
  covers channel inheritance, pin decisions and exact-version refusals using
  installed SemVer independent of the published index validator.
  Existing published install and upgrade now activate through the same
  locked replacement writer as local archives. As in native
  `native_install/upgrade.rs::upgrade_product_with_options`, an implicit
  same-channel lagging pointer returns current after authenticated download
  and before strict archive verification. The transport fixture proves the
  download and progress order. `TestPublishedExtensionUpgradeActivationAndLaggingPointer`
  pins no stage creation, no lock on the lagging return, equal-version
  integrity and receipt preservation, exact pin and unpin, and refusal when
  the command link changes during acquisition. All earlier generations stay
  in place. Published repair maps native `repair.rs::repair_with` and
  `repair_using` to the shared repair observation and activation. It resolves
  only the recorded release, checks GitHub release ID and manifest SHA before
  strict verification, and compares the exact archive and file digests. Healthy,
  local-archive and unsupported PR cases make no online source calls.
  `TestPublishedExtensionRepairRequiresExactRecordedSource` pins those cases,
  consent, CLI compatibility and locked drift refusal, and checks that success
  preserves the pin and the damaged generation. The deactivation adapter
  maps native `remove.rs::uninstall_extension` to the existing product lock
  and receipt verifier. It checks the exact symlink and target before each
  unlink, syncs bin before removing current, and retains the release tree.
  An empty slot stays unchanged, and an active slot with a missing lock
  refuses rather than creating any new entry. Trial refuses before touching
  the prefix. Private tests pin repeat and partial-missing removal, foreign
  and substituted entries, contention, and the retained tree. The guarded
  native fixture confirms matched deactivation and replay. Native
  `uses.rs::affected` maps to the shared verified declaration and availability
  readers, iterated in CLI product and declaration order. The read-only
  projection powers the exact-upgrade and removal consent warnings.
  `TestExtensionAffectsNamesOnlyCurrentlyWorkingFeatures` ports the missing,
  removal and exact-minimum cases and compares ordered affects with native rm
  on a private prefix. CLI rm and its uninstall alias use the consented
  preview, then the deactivation adapter and the existing `RemoveOwnedSkills`
  writer also used by the skills API. The guarded private Go/native fixture
  pins exact owned removal, edited and foreign retention, retained releases
  and hook consent, replay, and the skill-failure report after deactivation.
  Trial refuses before prefix or ledger access. The read-only skill loader
  follows native `managed.rs::release_skills` under the existing product
  lock. It reads only receipt-listed skills through bounded no-follow opens,
  rehashes their bytes, and refuses the whole result on receipt or activation
  drift. `TestWithActiveSkillsReadsExactActiveTree` pins sorted exact
  and empty output, changed, linked and oversized files, and lock refusal.
  Explicit `extension install --skills` follows native split-root admission
  before activation, and reads the verified release before passing its skills
  to the existing owned-skill publisher without force. A publication warning
  preserves successful activation. Native release publication can recursively
  replace an unmanaged skill directory. That difference is tracked in CLI-41d.
  Private tests pin same-root and alias admission, outside-root no-write refusal,
  guarded native publication, unmanaged retention and repair replay. Upgrades
  refresh only when the extension already holds a skill claim, with no ledger
  access for pinned no-op. The previous names come from the exact starting
  receipt for upgrade and explicit replacement. The shared no-force
  publisher runs before the existing owned remover, which receives only
  previous names still owned and absent from the verified new tree.
  `TestExtensionUpgradeRefreshesOnlyOwnedSkills` pins unchanged refresh,
  native explicit replacement, unrelated/edited/transferred retention and
  partial warnings with activated bytes preserved. The read-only Remote
  predecessor observer follows native `post_upgrade.rs::capture`. It invokes
  only the captured, verified release path with `status --json`, a 2-second
  deadline and 64 KiB streams, filtering both GitHub token variables from
  the Core callback environment. The guarded private fixture proves the
  exact path and malformed/uncertain classification. The standalone Remote
  restart adapter follows native `post_upgrade.rs::observe`: an actual version
  change and prior Running allow one restart only after the activated UUID
  path and receipt digest are reproved. Its deadline is 155 seconds, with the
  same token filter and stream cap. Unknown permits one status probe of the
  same executable. The guarded private restart fixture pins exact argv, native
  outcomes, same-version refusal and superseded activation. CLI install and
  upgrade bind status to the exact predecessor receipt before acquisition.
  Actual replacement can finish once, with native `restartHint` on success or
  a suggestion on an activated failure. The guarded CLI fixture pins
  predecessor/replacement paths, ordering, and no process on pinned, fresh,
  repair and other products. Hook enable, disable and list are covered by
  `TestExtensionHooksConsentMatchesNativeWithPrivateExecutable`. Bulk and
  hidden updater composition is covered by CLI-48 and CLI-48a.
- [x] Accepted (Ben 12-09, final gap review, #6938; deferred after merge with CLI-48c, Ben 12-11): Divergence for the final gap review (Ben decides): `CLI-41a`. Explicit PR-channel extension install and upgrade. Open:
  two lines for Ben; no production change was made (go-4, 12-07).
  Native cannot install an extension from a PR. Its installer is shared by
  every product (`extension_install_command/install.rs:13-95`,
  `native_install/online.rs:176-221`, `:527-541`, `upgrade.rs:430-442`), but
  the resolver reads the local schema before it returns a download
  (`pr_resolver.rs:607`) and `native_install/mod.rs:514-519` knows it only
  for the CLI; `pr_receipt.rs:170-188` refuses a non-CLI product too. Both
  gates are in the commit that introduced PR channels (2a76506e49, #1918),
  and the only other writers of PR provenance are the CLI handoffs, so no
  native could ever write a PR extension receipt.
  - Divergence for the final gap review (Ben decides): for an extension PR
    channel native accepts the channel, requires invocation authentication,
    does the authenticated discovery and download, and ends in the
    schema-unknown refusal ("Candidate, latest alpha and local application
    schemas must all be known.", `tmt-core native_install/pr.rs:111`), or in
    the missing-authentication refusal without a token
    (`release_http.rs:23-27`). Go refuses before any network or credential
    use with USAGE_ERROR and its own sentences ("Local extension
    installation requires the stable or alpha channel.", "Published release
    channel required.", `extension_install_entry.go`). Neither installs
    anything; the code and the text differ.
    `TestExtensionPRChannelRefusalWithoutCredentials` pins the tokenless half
    on both arms: each arm's code, text and exit status, and no connection
    opened by either before it refuses (observed on the native arm in run
    47833373260, not only read). A refused install creates no prefix on
    either arm. What a refused upgrade leaves behind also differs: native
    leaves `lib/tmt-ops/install.lock` (empty, mode 0600) in the prefix,
    because it takes the installation lock before it refuses (observed in
    runs 47833373260 and 47845676764; `file_lock.rs` creates the file with
    that mode, the line that takes it on the upgrade path is not cited),
    and nothing else; Go leaves nothing, because it refuses first. The half
    with a token needs GitHub and is not paired.
  - Divergence for the final gap review (Ben decides), on an input that
    cannot occur with any released native: a hand-made extension receipt
    with PR provenance. Native reads it (`receipt.rs:275-296`,
    `pr_receipt.rs:70-100`, any product) and then refuses by its own rules:
    repair without fallback (`tmt-adapters native_install/repair.rs:208-209`,
    `:250-254`), no prefetch
    in a whole plan (`upgrade_all.rs:204-213`), and the published
    transition on the schema (`upgrade.rs:472-476`). Go calls the receipt
    invalid when it reads it ("Invalid native PR provenance.", "Native PR
    channel requires matching Actions provenance.",
    `install/extension_receipt.go` decodeExtensionReceipt), so those three
    rules are never reached. Neither changes anything.
- [x] Extension `rm` and `upgrade` of a product that is not installed, on an
  empty prefix with no data root yet (go-4, found by go-2).
  `TestAbsentExtensionCommandsListWhatTheyCreate` lists everything each arm
  leaves behind, with modes (run 47846592515, explicit root). `rm` exits 0
  with the same document on both arms and creates the data root with
  `skill-install.lock` (0600, empty) and `skill-owners.json` (0600, 25
  bytes): native does it, so the merged Go build follows. `upgrade` exits 1
  `EXTENSION_NOT_INSTALLED` and creates nothing on either arm. The isolated
  flavor creates nothing for either command, also not under the native root.
  The default-root world before the root move is go-2's row.
  - Divergence for the final gap review (Ben decides): data root created by
    extension rm of an absent product: native 0755, Go 0700 (run
    47846592515). Go is the stricter one; no Go change (lead, 12-08).
- [x] `CLI-41f`. Whole-plan apply order (go-4). Native
  `upgrade_all/complete.rs::run` against `extension_upgrade_complete.go`.
  Proof and its limit: no TypeScript row drives the whole-plan worker (no
  test passes `--complete`) and no native arm can complete an activation
  under test (the release source has no seam), so the Go rows are its only
  automated proof on either arm. They replace the network and the activation
  as native's own `complete/tests.rs` does, and cite its lines.
  - [x] The one restart of a replaced, running Remote is deferred to the end
    of the plan (`post_upgrade.rs` DeferredRestart; `RemoteUpgradeHooks.Deferred`,
    set only by the whole-plan worker): it runs once after every item, also
    when a later item failed or the upgrade was interrupted, its hint lands
    on the Remote row (`details.restartHint`, or appended to
    `error.suggestion`), and Remote's final progress line follows it. The
    older worker and `extension upgrade` keep the restart inside the step.
    `TestCompleteApplyRestartsRemoteOnceAfterEveryItem` (tests.rs:544-654);
    the real slot runs in `TestExtensionRemoteNoticeBindsExactReplacement`
    ("frozen whole plan").
  - [x] An item waits for a Remote item of the same plan that may change
    (Colab for Remote, `waits`), and rows keep their plan positions:
    `TestCompleteApplyHoldsColabBehindRemote`,
    `TestCompleteApplyRemoteFailureSkipsColabOnly` (tests.rs:153-194),
    `TestCompleteApplyInstallerInterruptStopsLaterItems` (:196-215).
  - [x] A release that fails verification is EXTENSION_REPAIR_REQUIRED with
    its one repair command in a plan's rows too (native `failure()`), from
    both row mappers.
  - [x] Every item that can download does so at once, missing installs and a
    single item included (`Item::prefetch`), and each activates on the
    worker's own goroutine when its own download is ready, subject to the
    hold; a download shown while it ran is not replayed at activation, and
    a block left open closes as stopped. The replay filter belongs to the
    item run, as in native `Run::apply`: the upgrade step
    (`applyInstalledExtensionUpgrade`) takes the observer it is handed, so
    the rows' fakes cannot re-implement the rule.
    `TestCompleteApplyActivatesEachItemWhenItsDownloadIsReady` fixes the
    readiness order with channels as native's Staggered steps do
    (tests.rs:362-509, :544-597). Behaviour changes that follow: an
    interrupt during a download stops the item as "Upgrade interrupted; no
    later item was changed." before its installer runs, Colab's archive is
    fetched before its Remote check refuses it, and in a whole plan the
    Remote status probe precedes the activation, not the download. The older
    worker keeps its ordered prefetch of two or more installed products.
- [x] `CLI-41b`. Standalone extension admission and presentation.
  Slice 1 resolves the prefix before install and upgrade consent using the
  existing prefix owner. Upgrade mirrors native `installed` with lstat of
  the exact command leaf and then, only when absent, the activation leaf.
  Missing and partial slots refuse before consent. A present leaf passes
  only the preflight and still needs the existing locked checks.
  `TestStandaloneExtensionPreConsentAdmissionMatchesNative` pins diagnostics
  and unchanged private namespaces. Its Rust comparisons run in hosted
  native-pairs. Slice 2 pins the existing print-only Ops offer: a changed
  first install emits one human line when TMUX is present, before agent-skill
  guidance. JSON, replacement, replay and non-Ops omit it. The hosted pair
  sets TMUX only in guarded children, uses an asserted non-host socket
  pathname without a server, and uses fake-only PATH with failing command
  stubs. Standalone published install is silent during acquisition: native
  `extension_install_command.rs::run` uses a no-op observer and Go
  `InstallPublishedExtension` supplies nil. Final reports still render.
  Offered-install progress belongs to its callers. Guided setup tracks it
  under CLI-48e; the missing-command interactive offer is a separate flow.
  Handoff: go-1/cli41b-wip, guarded hosted native pairs pending.
- [x] `CLI-41c`. Release pruning. Ben authorized on 12-02 (Colab 4a0ea428 questions), in the merged build only.
  Native `publication.rs::publish_with_finalization` and `retention.rs::prune`
  map to one locked post-finalization step for in-place CLI upgrades and
  extension replacements. Verify the active receipt and real readable
  inventory, keep active and exact previous, and skip noncanonical, foreign,
  damaged and linked entries. Stop at the first removal failure without
  syncing, and leave the successful activation result intact. Trial and
  publications without a predecessor skip pruning, as do link repairs.
  Go’s `sameNativeStageEntry` rechecks the inventory and release directory
  identities immediately before removal. Native has no matching fence.
  `TestLocalExtensionArchiveMatchesNativeValidation` compares surviving
  generations on private Go and Rust prefixes. The CLI activation fixture
  checks active and predecessor payloads plus historical retirement, and
  the trial fixture pins no pruning. CLI-48b protocol 1 shares this policy
  in either selected layout, including under lib/tmux-team.
- [x] `CLI-41d`. Release skill replacement. Ben authorized on 12-02 (Colab 4a0ea428 questions), in the merged build only.
  Native `skill_installation/owned.rs::install_release_skills` and
  `files.rs::replace_link` map to the verified active release publisher.
  After consent or the existing owned refresh gate, a registry claim by
  another owner refuses before publication. Otherwise record owner intent,
  symlink an absent target, or stage a UUID v4 link, remove only a real
  directory, and rename. Release publication creates no backup and reports
  staging cleanup failures. Go additionally fences the frozen destination and
  exact directory entry before replacement. Trial refuses before opening
  the release. The API publisher retains its existing conflict and forced
  backup policy. Paired `TestExtensionExplicitSkillsUsesOwnedPublisher` and
  `TestExtensionUpgradeRefreshesOnlyOwnedSkills` pin replacement, the exact
  source, nested external bytes, replay, and the cross-owner refusal.
- [x] `CLI-41e`. Native #3859 removed Squad from the product table, so the
  former frozen product, listing and explicit removal scope is superseded.
  `TestRetiredSquadIsNotASelectableExtension` pairs the current native and Go
  install, upgrade and rm refusals byte for byte. Bulk upgrade excludes
  Squad from discovery and product rows. Its surviving advisory is covered
  by CLI-48h.
- [x] `CLI-42` Compose driver approval, removal and registry verification for `driver ls` and host routing.
  Read-only `driver ls` inventories recorded host and runtime approvals and
  checks the fixed path and digest. Native `driver_command.rs::list_approved`
  and `driver_protocol/registry.rs::state` map to
  `TestDriverInventoryUsesOnlyRecordedApproval`, which checks the same JSON
  on a private native registry and pins unchanged bytes and no driver runs.
  Ordinary `identity create` and explicit `identity show` use one immutable
  approval grammar, following native `host/external.rs::register`. The
  paired fixture pins reserved targets from missing and changed path drivers
  and exact lookup of an identity created before the approval.
  Ordinary `add`, `name`, `mv` and `rm` use that same grammar for name
  admission and identity selection. Existing tmux-only pane routing stays
  scoped to tmux. The paired fixture pins refusal to rename into a current
  reserved target and an exact UUID-preserving rename from a legacy name.
  `driver rm` reuses the native `drivers.lock` and publishes a private
  atomic registry replacement. Missing names and contention write no registry
  bytes. The paired fixture pins native host/runtime removal, shipped-name
  decline, and no driver execution; `TestRemoveDriverApprovalUsesNativeLock`
  pins immediate contention and its text.
  A failed publication lock says native's sentence with nix's Display of
  the errno for EVERY flock failure (`file_lock.rs` exclusive :24-29):
  `sys.FlockErrorText` is the one source, used by the driver registry lock
  (both branches; a failure other than contention used to return Go's raw
  error) and by the skill lock in `adapters/install` (both branches; its
  other failures had Rust's io::Error text). The other locks of
  `adapters/install` follow (go-4): the setup lock at publication
  (`setup/publication.rs` :143) and at its removal (:222), the setup
  record lock (`setup/record.rs` :258, :281) and the installation lock
  (`native_install/mod.rs` :330) passed a failure other than contention on
  bare; all five sites now take the lock through `takePublicationLock`,
  the one place of the package that calls `sys.TryLockExclusive`.
  `TestEveryFailedPublicationLockSaysNativesSentence` holds the sentence
  for a failure that is not contention (a closed descriptor, the one a
  unit can make without a second process; red before, "use of closed
  file") and that no other file takes a lock itself. nix's
  descriptions are its own table, not libc's, and for the errnos flock(2)
  documents they are the same on macOS and Linux (nix 0.31.3 `errno.rs`
  desc :198-240): a held lock is `EAGAIN: Try again` on both, where Go had
  printed libc's macOS text there; read from nix's source, with no native
  run on macOS behind it. An errno outside that list is its name with Go's
  description: nix's table is not copied whole. `adapters/install`'s
  `publicationLockHeld` (the Lock shapes item) takes its errno text from
  the same source. Open, go-4's: the sites there that print
  `sys.IOErrorText` after a failed flock other than contention. The driver's
  `External command failed: Exit { … }` copy in
  `adapters/host/external_driver.go` moves onto the shared process helper
  once that helper is on the base.
  Fixed-path host `driver install` mirrors native `registry::inspect`,
  `process::probe` and `registry::commit`. The capability request advertises
  1000 ms with a 10 s approval wait and a 4 KiB output cap, inheriting cwd and
  environment with `TMT_DRIVER_CALL=1`. Unsafe owner or modes refuse before
  exec. Consent follows the preview, and the same locked writer rechecks
  conflicts before publication. The two driver approval tests pin the probe
  and locked recheck, private consent, and native reading a Go approval.
  Fixed-path runtime install also validates the native `locations` answer
  before consent. Its request contains only declared env keys. The private
  paired fixture pins location refusal without a registry write, admitted
  location rows, and no provisioning of provider paths. The claim check
  shares the native executable descriptors with CLI parsing and discovery.
  Explicit `driver install herdr` uses the active managed companion receipt
  for the same owned probe and consent path. The private paired managed
  fixture verifies digest refusal before exec and persisted first-party source.
  First-party renewal has a pure declaration comparison
  (`driver_protocol/registry.rs:624-664`,
  `TestFirstPartyApprovalExpansionMatchesNative`). It keeps the approved
  protocol, exact syntax and launch approval, and permits removing
  operations, environment keys or the launch template. The verified
  companion probe follows native `registry::shipped_current` using the active
  receipt, one bounded capabilities request on drift, and no registry access
  or runtime locations. `TestPrepareFirstPartyRenewalUsesOnlyActiveReceipt`
  pins trust and refusal order on private prefixes. Compatible adoption
  follows `registry::resolve_first_party`: under the existing registry
  lock, recheck the recorded approval, preserve its approval timestamp
  and publish the sorted replacement. Go also requires the checked
  declaration's stored JSON bytes to match, so a concurrent
  formatting-only rewrite can refuse a renewal native would accept.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): that byte match
    is stricter than native's typed comparison.
  `TestCommitFirstPartyRenewalKeepsExactApprovalUnderLock` pins removal,
  replacement and contention without a registry write.
  `TestFirstPartyRenewalRegistryMatchesNative` compares the typed durable
  rows on one private receipt and fake driver. The merged CLI now uses
  compatible renewal in `driver ls` and before ordinary host admission.
  Ordinary admission also maps `registry::approve_shipped` and
  `replace_unless_changed` to one first or widened Herdr approval and a
  post-commit stderr notice. Default and trial leave approvals alone.
  `TestShippedHerdrCommandAdmissionMatchesNative` covers first, quiet
  renewal, widened, decline, path, digest, lock and discovery cases on
  private managed releases. Compatible renewal on an ordinary command
  uses one receipt-bound probe in Go. Native `main.rs:163-168` runs
  `approve_shipped_automatically` first, which probes without publishing
  a compatible candidate (`registry.rs:401-409`). `register_approved`
  then probes again and adopts it through `host/external.rs:67-84` and
  `registry.rs:676-707`. Go also probes once for a widened `driver ls`
  row where native registration and listing can each probe.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): Go probes the
    shipped Herdr companion once where native probes twice. Registry bytes,
    output and status are the same, with one fewer driver process, and only
    on a drifted declaration.
  Go keeps
  detected listings, workspace recovery, explicit driver management and
  paths that bypass ordinary dispatch on their existing approval policy.
  Approved host grammars are registered once per process like native
  main.rs:173 register_approved (tmt-core host.rs register_external_hosts):
  core.RegisterExternalHosts runs at CLI dispatch for every invocation but
  discover, guarded add (each registers its own admitted drivers) and
  providers show, and at `api` entry, since native's api also reaches
  main.rs:173. The package-level name and identity helpers (ValidateName,
  IsPaneTarget, ResolveIdentity, FindIdentityByName, AddressesPane) consult
  it, so every command and api operation reads approved targets as native.
  Only ProcessMain (cmd/tmt-go) registers; in-process callers of Main and
  app.run never do.
  `TestRegisteredHostsReserveTargetsOncePerProcess`,
  `TestRegistersExternalHostsLikeNativeMain` and the pair
  `TestApprovedHostTargetIsNoNameMatchesNative` ('run h1 claude', 'stop h1',
  'identity create h1' with an approved h{n} herdr driver) pin it.
- [x] `CLI-43` Compose external command dispatch, prefix diagnostics and dynamic completion.
  Installed extension help uses the native opaque tail plus `--help`, keeps
  core precedence, and skips workspace dispatch markers. The unchanged
  `extension-command.test.ts` nested help and alias case pins forwarding and
  missing-extension JSON diagnostics on both runtimes.
  Installed extension prefixes are refused using native root option arities
  before any workspace or process action. `TestAdapterCommandEntry` pins
  the exact paired JSON refusal and that an option value cannot name an extension.
  Root help inventories the same PATH selections, grouping names by resolved
  file with the longest alias first and listing reserved collisions without
  executing them. The private paired fixture pins the complete section.
  Missing executables report native Core usage, installed-name suggestions,
  retired squad names, or the explicit official install hint. The
  `TestAdapterCommandEntry` private PATH oracle pins both streams and statuses,
  including JSON after a missing command and option-value boundaries.
  Native extension completion enumerates the private PATH without executing
  candidates and delegates only the exact selected extension to the one-second,
  64 KiB adapter. The generated shell scripts receive literal candidates and
  use file completion when the extension declines or fails.
  `TestExtensionCompletionUsesPrivatePathAndNativeBounds` maps to native
  `completion.rs::extension_candidates` and the literal delegation case in
  `extension-command.test.ts`.
  Read-only identity completion uses the native normalized literal prefix,
  saved-first ordering, and remembered-session filter. The runtime names for
  the first `run` word follow the native first-party catalog.
  `TestIdentityCompletionRanksPrivateCandidatesWithoutWriting` maps to native
  `identities.rs::identity_candidates` and `completion.rs::query`; it pins
  aliases, inline identities, an absent home, and unchanged older-schema bytes
  without new sidecars.
  Core completion emits the native static and command-offset tags. A stored
  identity takes precedence over the same runtime executable. An unreadable
  database keeps that ambiguous completion static. Bash, Zsh and Fish delegate
  at the command offset and retain static, literal and file fallbacks.
  `TestBashCompletionDelegatesWithShiftedWords` exercises a registered Bash
  completion with private argv fixtures. Generated Bash, Zsh and Fish script
  bytes differ from native: native embeds Clap's static tree, while Go asks
  its existing grammar renderer through `__complete --literal`.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): the unchanged
    `cli.test.ts` case 'generates valid shells without offering rejected or
    unrelated options' reads the script text for option names (`--save`,
    `marked`), which only native's static tree contains, and
    `retired-commands.e2e.test.ts` 'omits retired names and flags from help
    and shell completion while retaining neighbors' parses the bash script's
    `opts="..."` line; both are Go-red in run 47738571212 and stay unselected. Candidates are paired by
    `TestGeneratedCompletionMatchesNativeShellCandidates`.
  `TestGeneratedCompletionMatchesNativeShellCandidates` sources both scripts
  in private Bash and Zsh and compares ordered Core and extension root words,
  run flags, inline identities, extension tails and file fallback candidates.
  Hosted Fish coverage runs syntax and one real root completion; paired
  candidate comparisons cover Bash and Zsh. The interactive missing-product
  offer is tracked below; managed receipt guidance is under
  CLI-40.
  The Zsh half skipped unseen in hosted CI until the pairs step listed its
  skips (the runner had no `/bin/zsh`), and with zsh installed its driver
  hung for the helper's 8 s on the first arm (run 47914940039). `compinit`
  stops to ask a question when a completion directory is writable by
  others, and the driver's blocking pty read then waited for a marker that
  never came. The fixture now runs `compinit -u`, and the driver reads the
  pty without blocking and fails after 6 s with what the pty showed. The
  runner installs zsh and prints `compaudit`'s list; the allow-list is empty.
- [x] Isolated installation fences. Slice 1 requires a disjoint explicit
  extension writer prefix in default builds and rejects canonical overlap
  with the native prefix. Isolated self-upgrade keeps its own release
  activation and does not plan shared offers or dispatch native refresh
  workers. Direct shared worker entries refuse before inputs or discovery.
  `TestIsolatedStandalonePrefix*` pins the default admission and disjoint
  prefix. Slice 2 refuses isolated guided/file-provider setup, shared skill
  writers and Herdr/Pi publication before planning. Standalone isolated
  extension writers leave shared skill targets and their ledger alone.
  Setup status and isolated per-launch Pi consent remain available. For
  explicit `install --dir`, the resolved directory must be a strict child
  of the isolated state root, which must be disjoint from native install
  and provider roots. The writer opens the destination relative to that
  state directory and excludes recorded former shared targets. The isolated
  CLI/API refusal fixtures pin consent and force bypasses and unchanged
  namespaces. Merged from go-1/isolation-wip; the refusal rows run in the
  default flavor of the hosted test job.
  Audit of 12-07/08 (go-4), finished: every top-level and hidden command
  read for writes outside the isolated root or an explicit prefix; one hole,
  fixed; the table is on #6938.
  - Hole found: `uninstall` had no fence and planned provider hooks, the
    Claude mod, the Pi extension, Herdr keys and skills in the isolated
    flavor too, where a hook counts as TMT's whatever launcher it names.
    Fixed on go-4/isolated-uninstall: the isolated flavor plans only its own
    prefix namespace and data root (`TestIsolatedUninstallLeavesNativeIntegrations`,
    hosted CI only).
  - `TestIsolatedInstallAndSetupLeaveSharedTargets`: a successful extension
    install on an explicit prefix, `setup --status` and the per-launch Pi
    consent change nothing outside the isolated root and that prefix, and
    the install keeps no skill ledger.
  - `extension rm` and `upgrade` of an absent product create nothing in the
    isolated flavor (`TestAbsentExtensionCommandsListWhatTheyCreate`).
  - Read, no hole: the data root guard (`home.Guard`), tmux user options
    (all under the flavor's namespace, no hooks set), driver registry,
    channel records, sockets, leases, hints, allowance store and notes
    (all under the root), launches (provider arguments only). Outside the
    root by design: `tick timer install` writes its own launchd or systemd
    user unit, labelled by the root, after consent; `init` and local
    `config` write the workspace file in the current directory. `terminal`,
    the terminal-send request kind, `mcp`, `orch` and the api operations
    stay in the root's store and directories; `providers show` reads. The
    api's skill publication is refused in the isolated flavor.
  - `TestIsolatedFlavorWritesOnlyItsOwnTmuxNamespace` (hosted CI, private
    server): after two bindings, `whoami` and a talk, no user option in
    native's `@tmt.` or `@tmux-team.` namespace exists at any level.
  - Gap list: the isolated `setup --status` suggests
    `tmt-go setup <provider> --usage`, which the isolated flavor refuses.
  - [x] `uninstall` and the Antigravity hooks (go-4). The earlier seed was
    the gap, not a planner: native keeps Antigravity's named hooks under
    the container key `tmt`, not `hooks` (`setup/document.rs`
    `container_key` :66-70; flat entries for SessionStart and
    PreInvocation, the `ask_question` matcher group for PreToolUse and
    PostToolUse, `setup/shipped_hooks.rs` :25-35), and both planners list
    Antigravity (`setup/removal.rs` `plan_hook_removal` :32-90;
    `install/setup_hooks.go`). The seed is now in that form: the merged
    control asserts the hooks removed and the user's key kept, the isolated
    arm that the file is untouched. Pair, hosted-only:
    `TestUninstallRemovesProviderHooksMatchesNative` (exit, the --json
    removed and kept lists, and the Claude, Codex and Antigravity files
    afterwards): both arms equal in run 47896113021, each leaving the
    user's key and empty TMT event lists.
  - [x] Closed on present proof (Ben 12-09, final gap review, #6938): Limits of that pair: Antigravity is seeded with two of its four
    events (SessionStart flat, PreToolUse under `ask_question`), not
    PreInvocation or PostToolUse; the Claude allowance mod and the skill
    link are seeded but stay bystanders no arm is shown to remove
    (uninstall removes a skill link only through the root's owner record,
    and none is seeded).
- [x] Isolated Ops hotkeys delegation. The installed Ops companion receives
  the isolated Core root, but its `hotkeys install` and `hotkeys rm` commands
  can still modify shared tmux configuration and load keys on a selected
  live server. The Go dispatcher does not own those effects. Ops owns
  `extensions/tmt-ops/rust/tmt-ops/src/hotkeys.rs`. Decided (Ben, 2026-12-05,
  Colab tracker): delegate as native in every build, including isolated and
  trial; the Go dispatcher does not refuse these subcommands. No companion
  behavior changes here.
- [x] `CLI-43 interactive install offer`. Native
  `extension_command/missing.rs::execute` offers an official PATH miss only
  to a verified human terminal caller. Only merged Go offers it. Isolated and
  trial refuse before preview or prefix resolution.
  [Run 47668288026](https://github.com/tmt-ninja/tmt/actions/runs/47668288026)
  passed the unchanged `extension-install.test.ts` no, interrupt, Enter and
  agent rows on both arms. No and interrupt stop before acquisition, the agent
  receives no offer or release request, and Enter reaches acquisition against
  the non-forwarding fixture proxy.
  Native `consent.rs:238` covers EOF declining the default-yes prompt.
  `TestMissingExtensionOfferPrivateRoute` covers EOF and decline with no
  acquisition or writes, accepted synthetic installation with an active
  unpinned receipt and owned skills, and the quoted rerun hint without replay.
  `TestAdapterCommandEntry` pairs piped, help and JSON refusals.
  A successful end-to-end accepted offer needs live release metadata.
- [x] `CLI-44` Built-in and recorded external launch templates follow native. The tmux wrapper
  preserves the pane process across the return to a login shell and writes
  the opened-intent marker on the pane it creates. Closing still requires
  the separate process-bound ownership record. All six unchanged
  `host-templates.test.ts` cases passed on native and nativecompat Go on
  private sockets.
  External host rows use the same read-only approval inventory as `driver ls`.
  Only current approvals with a valid stored launch publish argv, and runtime
  drivers are omitted. Native `host/launch.rs::compose` and `advisory_host`
  map to the paired fixture in `TestDriverInventoryUsesOnlyRecordedApproval`,
  including invalid stored argv, nested callers, and the omitted ambiguous
  versus null unnamed caller. First-party renewal remains part of CLI-42.
- [x] `CLI-45` Native `learn` quick start, guide bytes and reference topics.
  The quick start uses the ordered native driver inventory from
  `drivers.NativeExecutables`. The standalone Go flavor uses its own binary
  spelling and preview banner. `TestLearnMatchesNativeBundledGuidance` pins
  nativecompat quick-start bytes, both guide entries, topic order, all seven
  reference bodies and absent state on private roots. It maps to native
  `guidance_command.rs` and `learn_references.rs`.
- [x] `CLI-46` Native storage diagnostics and one-time compaction.
  Native-compatible `storage` matches the native read-only page report and
  pending `tmt upgrade` hint. `TestStorageCompactionReportMatchesReadOnlyNative`
  maps to `storage_command.rs` with absent, legacy, full, incremental and
  unreadable private databases. It pins null pending state on unreadable
  pages, unchanged database bytes and no new files. The standalone Go preview
  reports pending state without suggesting native upgrade for its isolated root.
  The hidden `__native-compact-database` worker uses one existing SQLite
  connection, zero busy timeout, no close checkpoint, and native's two-times
  space check before the immediate probe and rewrite. Trial validates the
  exact schema and file/sidecar evidence and takes the daily backup before that
  probe. `TestCompactDatabaseChecksSpaceAndKeepsRetainedRows` and
  `TestTrialCompactionRefusalsPreserveDatabaseAndWAL` pin busy and trial
  refusals on copies. `TestNativeCompactDatabaseUsesOnlyPrivateCopies` pairs
  the worker report against the native executable.
  Upgrade invokes the exact active executable's compaction worker with the
  native 60-second and 16 KiB bounds after a completed unpinned upgrade.
  Unchanged and changed releases both report the advisory JSON and retry
  guidance; pinned and failed upgrades skip the worker. A changed executable
  under trial cannot inherit the running executable's backup authority.
  `TestUpgradeCompactionUsesExactActivatedExecutableAndAdvisoryReport` and
  `TestUpgradeCompactionDoesNotUseChangedExecutableUnderTrial` pin these
  boundaries with a scripted runner. Database rename is tracked under
  CLI-48. The public status command only observes footprint.
- [x] `CLI-47` The ordinary hidden `__pty-serve` member worker accepts the
  native re-entry argv and reports one owned readiness line. Auxiliary and
  saved-shell forms use the terminal owner and the lifecycle checks covered
  by the private terminal API wire fixtures above. The saved-shell form
  refuses a nonzero member PID or a nonempty member start with exit 2 before
  entering the launch directory or opening the socket
  (`pty_serve_command.rs:36-50`, `TestPTYServeSavedShellOwnerRefusalMatchesNative`).
  The shared worker reads omitted `--created-ms` as zero
  (`parser.rs:312-320`); `TestPTYServeAuxiliaryCreatedTimeMatchesNative`
  covers omitted, zero and nonzero time in the live terminal reply. The
  direct worker creates the terminal directory and any missing root parents
  with mode 0700 before opening the socket, as in native
  `supervisor.rs:347-364` and `private_file.rs:74-86`. The same pair starts
  with an absent nested root and checks the new directories and the preserved
  mode of an existing ancestor.
  `TestPTYServeTerminalDirectoryRefusalMatchesNative` pairs omitted, missing,
  regular-file, dangling-link, missing relative and non-searchable
  directories for both terminal forms. The worker reports the native
  directory refusal before opening a socket. It checks search access with
  effective credentials, and the guarded pair admits execute-only
  directories. On older Linux without `faccessat2`, x/sys may emulate the
  permission check with inode mode bits and miss ACL permissions. Relative
  terminal launch directories resolve against the worker's cwd without
  cleaning the operand's path components or changing
  the worker's cwd, matching the child placement in `pty_serve_command.rs:43`.
  `TestPTYServeRelativeTerminalDirectoryMatchesNative` pairs the child's
  physical cwd for a relative directory and a symlink followed by `..`.
  The parser checks `cols` and `rows` within clap's u16 range before the
  worker applies the 1–1000 PTY limit (`grammar/launch.rs:162-165`).
  `TestPTYServeValidatesTypedSizeBeforeWorker` pins first-error precedence
  and the opaque program tail; the guarded parser pair compares both reports.
  Optional `--member-pid` and `--created-ms` use clap's u64 validation at
  scan time (`grammar/launch.rs:140-155`).
  `TestPTYServeValidatesOptionalNumbersDuringScan` pins unsigned validation
  before owner requirements and accepted numeric spellings.
  The opaque tail starts at the first program value, after the four scalar
  operands. Known flags still parse before that value. An unknown dash token
  can start the program, and a later separator stays in argv
  (`grammar/launch.rs:162-173`, `TestPTYServeStartsOpaqueTailAtProgram`).
  `TestPTYServeProgramBoundaryMatchesNative` pairs these routing decisions
  through the size and saved-owner refusals on absent private roots.
  Channel, reply notice and bounded request observer entry points are wired.
  Final gap review (Ben decides): native enters the launch directory before
  supervisor setup (`pty_serve_command.rs:36-50`) and the child inherits it
  (`supervisor.rs:1385-1402`). Go checks the directory first and resolves its
  pathname again through `exec.Cmd.Dir` at child spawn. If the directory is
  moved in between, native keeps the original directory while Go can enter
  a replacement or fail the launch. The process-only cwd change is deferred.
- [x] `CLI-48` Compose stable/alpha managed upgrade, recorded hook and guidance refresh, and database maintenance.
  The nativecompat `__native-rename-database` worker follows
  `storage/database_rename.rs`. It holds one zero-wait SQLite connection
  through the exclusive fence, checkpoint, DELETE journal mode, sidecar
  cleanup and relative compatibility link publication. Upgrade invokes the
  verified active executable's rename before compaction and reports both
  outcomes as advisories, following `native_upgrade_command/database.rs`.
  Worker failures use the shared command error envelope and exit status 1.
  Trial reads the names locally and tells the user to run native tmt first
  when migration remains. It accepts the current name and native compatibility
  link. `TestNativeRenameDatabaseMatchesMainOnPrivateRoots` pairs nine native
  outcomes. The storage tests pin WAL row retention and exact link rollback.
  `TestTrialWorkerDeclinesFormerNameAndAcceptsNativeLink` and
  `TestTrialDatabaseRenameRefusesWithoutOpeningFormerStore` pin unchanged
  trial files, links and sidecars.
  The managed `__native-refresh-skills` worker holds the active release lock
  before the skill publication lock. Upgrade calls that executable before the
  database advisories with native's 30-second and 4 MiB bounds. Refresh
  verifies the recorded link against an intact TMT-owned generation, walks
  the parent without following links, and rechecks before atomic publication.
  Missing targets stay missing. Unmarked entries, foreign links, linked
  parents and edited or missing generations are preserved and reported.
  `TestGuidanceRefreshWorkerMatchesNativeOnPrivateHomes` compares empty,
  changed and repeated reports with Rust. The private activation and safety
  tests pin the lock, stale executable refusal and untouched conflicting paths.
  Staged offline archive verification reuses the download path's inventory,
  target and build-flavor checks. The verifier additionally checks bounded
  no-follow manifest and archive files against the transferred release
  evidence. `TestNativeArchiveAdmitsOnlyTheMatchingGoFlavor` verifies both
  acquisition paths and refuses changed bytes, release drift and a linked
  manifest on private fixtures.
  The nativecompat protocol 3 child advertises that capability only. It uses
  a five-second, 16 KiB input bound, verifies the requested current receipt,
  and reuses the release publisher and pin policy. The private managed
  activation fixture compares the Go and Rust probes, refuses stale receipts,
  publishes a pin change and observes an exact replay.
  Nativecompat upgrade stages the verified executable and original files in
  a private directory, removes release tokens from the child environment,
  probes once and issues one bounded protocol 3 request. It validates the
  response paths and preserves partial or uncertain completion without
  replay. The fixture publisher covers admission, interruption, lost reports
  and cleanup without network acquisition. Trial refuses both upgrade and
  installer handoff before installation discovery, input or staging.
  `TestTrialUpgradePreservesEveryPrivateInstallEntry` pins exact bytes, modes,
  links and inventory under a private prefix.
  Recorded integration preflight follows `setup/refresh.rs::refresh_one`.
  It reads the bounded consent record and only the recorded provider settings
  filename through unlinked paths. It requires an exact installed hook and
  the same launcher, freezes the settings proposal and preserves the recorded
  usage scope. Private fixture tests pin missing, linked, edited and unowned
  refusals, exact file bytes, and no lock, backup or stage on preflight.
  Publication follows `setup/record.rs::refresh`. It holds the setup-record
  lock through the exact consent recheck and settings publication. It records
  a legacy usage opt-out before adding an answer Stop and retains the choice
  on publication failure. `TestRecordedIntegrationPublication` pins consent
  and lock refusal, settings drift, linked-parent refusal and exact backups.
  The hidden integration worker verifies the active managed release under
  the installation lock before reading recorded scopes. It returns one JSON
  report and refreshes or removes only an existing owned allowance mod.
  The private managed activation fixture pins a superseded executable refusal,
  legacy usage, repeat refresh, missing settings and allowance removal, with
  a paired Rust report under nativecompat.
  Upgrade calls the active worker once after database advisories, with
  native's 30-second and 4 MiB limits. It admits only the complete typed
  report and keeps unconfirmed or invalid replies advisory without replay.
  `TestUpgradeRunsRenameCompactionAndIntegrationsInOrder` and
  `TestUpgradeIntegrationsValidatesTheBoundedWorker` pin ordering, exact
  shape, bounds and reporting. Trial upgrade and direct hidden installation,
  integration, skill refresh and extension-upgrade entry points refuse before
  root lookup, receipt reads or provider settings reads.
  `TestTrialUpgradePreservesEveryPrivateInstallEntry` pins exact install and
  provider bytes, modes, links and inventory.
  Native `native_install/handoff.rs` gates compiled/manifest schema evidence
  on PR-capable protocols 2 and 4. `native_install/mod.rs::activate_with_local_schema`
  also checks local data when the current receipt has PR provenance. The
  published-to-published protocol 3 path has neither gate. Go supports only
  that published path. PR preparation and admission are tracked in CLI-48c.
  Read-only former-layout admission follows `native_install/managed.rs::installed_layout`.
  It selects the former release only when the replacement namespace is absent
  or has real directories, no current pointer and exact known command links.
  Both the inspection and companion reader reject damaged replacement layouts.
  Private prefix snapshots pin unchanged bytes, modes, links and inventory.
  Nativecompat protocol 3 moves an exact former release into the current
  namespace, even at the same version. It takes the current installation lock
  before the former lock. Both stay held through pointer and link publication.
  The move does not touch the skill namespace. The former pointer and release
  stay intact for rollback. A post-pointer finalization failure reports the
  activated release, and a stale former request cannot move it again.
  The private activation fixture covers lock ordering and contention,
  exact-receipt drift, equal-version activation and partial finalization.
  The unchanged protocol 3 arm also repairs a previously activated move.
  Under current-then-optional-former locks it rechecks the exact current
  receipt and equal-version artifact, then finishes exact known command
  links without staging or changing the active UUID. The private fixture
  pins stale, foreign and contended refusal and unchanged replay.
  The read-only former reference audit mirrors `former_prefix.rs::blockers`.
  It compares normalized command symlink targets by component and scans the
  first 4 MiB of each installed-hook provider settings file for the literal
  former path. Missing settings are skipped and linked settings fail closed.
  Private snapshots pin the size boundary, provider scope and unchanged files.
  The hidden `__native-upgrade-extensions --plan` worker follows native
  `upgrade_all.rs::execute/plan_entries` and `upgrade_all/protocol.rs` for
  fresh and prior-plan input. It verifies the active Core release before reading the
  exact prefix, omits absent products and discovers updates only for verified
  unpinned products. The bounded release-index reads preserve native product
  order in the JSON result. Private fixtures pair the empty, pinned, partial
  and invalid rows byte for byte with native and pin discovery, no writes
  and trial refusal. Revalidation rereads the exact inventory, uses valid
  frozen targets without discovery, and falls back to fresh discovery on
  malformed input. Paired fixtures cover missing prior selections, version
  drift, invalid frozen versions and build metadata ordering. Hidden
  `--yes` accepts only an empty products array and exact installed pending
  tuples. The existing verifier requests the frozen target and publishes
  against the same unpinned predecessor receipt, preserving its pin policy
  and retaining every prior generation. Private fixtures pin replays,
  wrong artifacts and same-byte receipt replacement during acquisition.
  Frozen Remote applies share the bounded status probe after predecessor
  admission and restart only after exact replacement. The worker retains the
  native notice on the success row or in the activated failure's suggestion.
  Guarded private binaries pin process order and stale, pinned and drift
  refusals. The optional `--progress` emits the native plan capability
  before stdin and version-1 apply frames on stderr. Acquisition and
  activation supply the existing observations. The per-product sender
  matches native's byte bounds and download coalescing; delivery failure
  leaves the final stdout report intact. Guarded native fixtures pin the
  capability and failed event bytes; the injected activation pins the full
  success sequence. The read-only parent planning client follows
  `native_upgrade_command/extensions.rs::plan_child`. It reverifies the
  same activated receipt for each 180-second, 64 KiB child, preserves the
  approved input and decoded report, and permits one legacy planning call
  only after a clean exit 2. Private guarded binaries pin capability and
  report validation, and injected failures pin fallback and receipt drift.
  The one-shot legacy apply client compares frozen and revalidated targets
  and sends only pending tuples to the same reverified executable. It uses
  180 seconds plus the native Remote restart bound when needed, and accepts
  a bounded result only when every pending product, result version and
  failure exit are correlated. Private and injected fixtures pin target
  drift, partial failure, no replay and exact worker path. The pure parent
  progress decoder matches native version-1 shapes, accepts arbitrary
  chunks within the 1 MiB stream and 1 KiB line bounds, and stops delivery
  permanently on invalid data. Native sender vectors and chunk fuzzing pin
  it. Observed parent apply feeds bounded stderr chunks synchronously
  into that decoder and requires a complete stream and correlated result.
  stdout remains bounded at 64 KiB and stderr at 1 MiB. Legacy calls retain
  their previous caps. A slow observer cannot delay the runner's deadline
  or child cleanup, and uncertain or refused applies never replay.
  The legacy installed-only protocol remains a fallback for a clean v2
  negotiation refusal; it never applies missing products or provider scopes.
  Installed prefetch follows `upgrade_all.rs::prefetch_pending`
  and `native_install/online.rs::prefetch_releases`. Two eligible frozen
  products are required. Up to four downloads share a transport, with a
  60-second deadline per product. Acquisition buffers bounded bytes only
  in memory. Ordered apply rechecks the exact predecessor, verifies and
  consumes each payload once, and never retries a refused download.
  Private fixtures pin plan order, receipt drift, the one-eligible fallback,
  and cancellation with no buffered result or filesystem change.
  The v2 complete-plan decoder follows `upgrade_all/complete.rs::Plan::parse`
  and reuses the installed decoder. Scope equality follows `Plan::same_scope`
  and `setup_command/guided/upgrade.rs::same_scope`. The pure tests pin the
  64 KiB input bound, product/provider row caps, exact versions, and the
  native comparison of ordered rows, nested JSON, and arbitrary-precision
  numbers. The probe compiles those Rust methods with the workspace serde_json
  features to confirm the boundary and scope vectors. Product preparation
  follows `Plan::read`, `read_from_approved`, and `offline` from one exact
  prefix inventory. Only fresh planning discovers missing alpha versions.
  For a verified unchanged release, the existing bounded no-follow readers
  prove the owned bundle digest and required target links before omitting a
  skill offer. Private tests pin prefix drift, frozen and pinned paths,
  linked-path refusal, and equality with the native frozen product plan.
  Read-only provider offers follow `setup_command/guided/upgrade.rs::plans_with`.
  They reuse native setup detection paths, the bounded settings reader and
  the core guide generation digest. Offers include only missing unrecorded
  guide targets and unrecorded file hooks with exact before/after SHA-256.
  Occupied or unreadable targets need manual approval. A linked Agy input
  is inspected only when its destination is another `hooks.json`; other
  leaves need manual review before any input is read. DIVERGENCE, Go only,
  for the gap review: that refusal is "The linked settings target is
  outside the upgrade preview scope; review setup manually."; native's
  plan follows any regular target the user owns. When a provider's skills
  plan and its hook plan both fail, the one message told is native's
  choice: the skills plan's I/O error first, in std's text
  (`guided.rs` `plan_for` :122; `setup_plan.rs` `core_state` :115), then
  the settings or hook error (`upgrade.rs` :76-78), then an occupied
  target (:88-96); Go told the hook's first and printed Go's own text for
  the I/O error ("open <path>: not a directory").
  `TestProviderOfferTellsNativeErrorWhenSkillsAndHooksBothFail` holds four
  rows on Go; native's half is its lines and std's documented error
  format, not a run. Labels: `setup/mod.rs` `PlanError::UnresolvedLink`
  ("Provider settings is a link that does not resolve to a regular file
  you own; setup will not replace it.") has no holder on Go; native
  reaches it only if an Agy settings link stops resolving between the
  caller's read and the plan. The setup record's entry for a settings
  file is found by components on both since the record ports (see
  "Ported (go-4; the reader is in `adapters/runtime/usage`"), the upgrade
  offer's own `saved` lookup included.
  Between the skills and the hooks native's plan reads
  the owned-skill record (`guided.rs` `plan_for` :126, `plan_owned`): its
  result is no part of an upgrade offer, but when the record cannot be
  read, or a recorded skill's place in the provider's root cannot be
  looked at, the provider's row needs approval with that error. Go read no
  record there and OFFERED ON; `upgradeOwnedScopeError` is that read
  through `skills.ReadOwners`.
  `TestProviderOfferNeedsApprovalWhenTheOwnerRecordCannotBeRead` holds two
  rows, red first; native's half is its lines. The OS cause inside "Could
  not publish skill at <target>: <cause>" and "Could not write skill file
  <path>: <cause>" is std's text as native's `{error}`
  (`skill_installation/files.rs` `link`, `atomic_write`), "Permission
  denied (os error 13)", not Go's wrapped call ("symlinkat /nowhere tmt:
  permission denied"): seven places through `skillCause`, which still
  unwraps to the OS error and leaves a sentence as it is; an eighth, the
  bare cause in "Skill refresh failed: <cause>" (`refresh.rs` :33), goes
  the same way. Label: a home that cannot be resolved ends native's plan
  per provider with std's text (`plan_owned` :195); Go resolves the home
  once and answers the single "providers" row. Unit
  `TestSkillPublicationCauseIsStdText` holds the form on the call
  `owned_skills.go` makes; the whole publications are hosted rows, unrun
  here. Open line: six sentences of `files.rs` have no holder on Go; five
  need a path without a parent or a name ("Cannot resolve installation
  path.", "Skill target has no parent.", "Skill target has no name.",
  "Skill backup location has no parent.", "Publication path has no
  parent."), which TMT's own targets never are; "Could not release skill
  installation lock" is the flock family above. Private fake homes
  pin scope order, shared roots, recorded targets, and matching native
  hook digests. Bounded v2 encoding follows `complete.rs::Plan::document`.
  Private frozen product and provider fixtures compare the whole document
  bytes with native. The pure chooser follows `Plan::defaults` and
  `Plan::select`, leaving all provider scopes unselected under `--yes` and
  preserving the Remote dependency for Colab. `Plan::without_consent`
  projects pending offers without changing the approved plan.
  Product offers follow `complete.rs::apply_with` and `setup.rs::apply_at`.
  They preserve declined and failed rows, verify Remote before Colab, and
  recheck the exact fresh slot or unpinned release before effects. The
  shared publisher installs a frozen alpha without pinning it and fences
  against a concurrent install. Skill-only offers reuse exact owned-skill
  settlement with no acquisition. Private injected archives pin those
  boundaries, interruption, and trial refusal.
  Provider apply follows `guided/upgrade.rs::apply`. It freezes all provider
  plans before the first write, keeps shared guide paths deduplicated, and
  compares the selected scope with the frozen hooks and guide targets.
  New guides use absent-only linking under the existing skill lock, and
  hooks use the setup file and record writers with a before-byte check.
  Private fake homes pin decline, drift, interruption, shared roots and
  native outcome rows. Provider commands, mods and per-launch choices are
  outside this scope. The hidden `--complete` worker follows
  `complete.rs::execute`: scoped plan v2 on stdout, its exact planning
  capability on stderr, then provider, installed and missing apply order
  with native refusal and interruption exits. Guarded private CLI
  fixtures cover both v1 and v2, exact input bounds, and no effects in
  trial. The read-only parent revalidates through the exact activated
  executable, checks the v2 capability and `Plan::same_scope`, and keeps
  the original approved selections. Only clean exit 2 allows v1 planning
  with the installed portion of the approved plan. The parent sends
  one revalidated v2 apply and follows `complete.rs::parse_results` for
  exact row coverage, approved changed versions, and exits 0/1/130.
  Bounded progress and report errors, timeout, and uncertain cleanup
  never trigger replay or fallback. Public noninteractive upgrade now
  follows the complete flow: freeze offers before Core acquisition,
  default new provider scopes off even with `--yes`, and apply only
  after Core success and exact activated-child revalidation. Native
  no-consent and uncertain rows keep their original selections, and
  an unselected failed offer does not change the exit status. Clean
  exit 2 runs only the installed v1 portion. Private injected Core
  fixtures pin successful and refused phases, both protocols, provider
  drift and pinned offline behavior. Prompt eligibility follows
  `preview.rs::can_prompt_upgrade` and `Registry::caller_is_human`:
  require all three terminal streams outside JSON and rule out
  `TMT_AGENT`, native session markers and exact executable ancestors.
  Incomplete process evidence follows the noninteractive path. Tests
  inject the environment and bounded process table. The interactive
  preview uses the native authenticated manifest schema, the existing
  read-only local schema observation, and the shared CLI table.
  `TestUpgradePreviewTextMatchesNative` pins the plain Rust renderer bytes
  for `preview.rs`'s Core, Colab, Ops and Remote fixture. The chooser uses
  `Plan::select`'s raw keys and toggles, restores terminal mode before
  one native default-yes confirmation, and passes only the reviewed
  scope to the same activated-child path. Injected terminals and private
  installations pin cancellation and decline before acquisition, exact
  scoped apply, and that `--yes` never selects a provider scope.
  The installed worker shares explicit upgrade's owned-skill
  settlement, following `list_upgrade.rs` and `skills.rs::settle_publication`.
  It pins the elected executable and receipt and holds the product lock
  through bounded bundle reads and the existing no-force publication and
  removal writers. A skill failure stays advisory and sets the settled
  warning bit. `TestExtensionUpgradeWorkerRefreshesExactOwnedSkills` pins
  refresh and retirement, preserves foreign ownership, and proves that
  pointer drift after activation leaves the private skill home unchanged. The human parent renders bounded worker events
  through the existing progress blocks in one ordered region, and closes
  it before the report. JSON still emits only its final document. The
  success and failure text in `TestApplyExtensionUpgradeChildPlanUsesExactPrivateWorker`
  comes from native `native_progress.rs::InstallProgress` on a plain stream
  with `NO_COLOR=1 TERM=dumb`, using the same event sequences as the Go
  fixture. The live test pins repaint, cursor restoration and late-output
  suppression when an interrupted worker leaves a product running.
  The PR handoff's local-schema observer maps `Storage::application_schema`.
  It uses the existing non-provisioning snapshot with a 100 ms busy timeout,
  checks the recorded table and known migration names, and can observe a
  contiguous future schema without admitting it for runtime use.
  The nativecompat non-trial `__native-schema` exporter uses the v1 CLI wire
  and hashes the embedded Go migration owners and SQL copies. It needs an
  exact lowercase source SHA and opens no Core root.
  `TestCompiledSchemaCoversGoMigrationSources` checks digests and coverage
  of schema SQL and embeds. `TestNativeSchemaExport` pairs the native wire
  and usage errors on private roots and pins the trial refusal.
  Go schema preparation in `native-application-schema.mjs` still needs Release
  and tmt-lead review before CLI-48c opens PR admission.
  Explicit provider setup is covered by CLI-36, compaction by CLI-46,
  and release generation pruning by CLI-41c.
- [x] `CLI-48a`. The frozen installed-upgrade worker verifies the exact
  unpinned predecessor even when its command leaf is absent. It rechecks
  the predecessor and leaf under the product lock, then inserts only the
  managed relative symlink and syncs the bin directory in activation
  finalization. Native `publication.rs::check_links` and `ensure_links` supply
  the model. `TestFrozenExtensionUpgradeRestoresOnlyExactMissingCommand`
  pins equal and newer versions, a foreign leaf, and lock-time drift.
  A private Rust `install_product` probe with the same synthetic Ops
  versions checked link target, generation count, and retained bytes.
  The ordinary inventory still identifies partial installs as such.
- [x] `CLI-48b`. Inbound published installer protocol 1 in merged builds.
  Native `handoff.rs` and `mod.rs::legacy_target` map to the 16 KiB
  decoder, local artifact verification and same-layout installer.
  Any current pointer entry selects the current layout, including a dangling
  link. An absent pointer and a verified former directory layout select the
  former namespace. The writer confirms the expected receipt under the
  installation locks, keeps that namespace, repairs only owned command links
  on replay and prunes only after changed activation (CLI-41c). Legacy callers
  never retire the former namespace. The merged Go executable admission
  fence from CLI-48d also applies here. The current-layout path also uses
  the existing Go active-executable check, so it refuses a Rust predecessor
  under lib/tmt. Protocol 1 can still replace an intact former Rust receipt
  under lib/tmux-team. Outgoing Go transfers remain v3.
  `TestLegacyNativeHandoffSameLayoutMatchesNative` pairs the probe, former
  publication and retention, replay, foreign-link refusal, and exact current
  receipt checks after a move on private prefixes. Handoff: implemented on
  go-1/cli48b-wip, pending hosted native-pair verification. The current-layout
  predecessor check goes to the final gap review with the CLI-48d archive fence.
  Run 47699948402 passes the TS frozen-protocol and versioned-handoff
  cases in `native-installation.test.ts` on both executables, and
  `TestLegacyNativeHandoffSameLayoutMatchesNative` ran and passed in
  47705773579 (nativecompat && !trial, oracle set), and again with its
  native subtest logged as pair evidence in run 47898996649 on
  1de6038097. go-1/cli48b-wip (5864ab5e0e) is an ancestor of poc/go.
  - [ ] For the final gap review, with the CLI-48d archive fence: the
    current-layout path refuses a Rust predecessor under lib/tmt.
- [ ] Deferred after merge (Ben 12-11, #6938): `CLI-48c`. PR acquisition, receipt and installer handoffs 2 and 4.
  Complete the preparation proof, authenticated target and latest-alpha
  evidence, compiled/manifest schema agreement, local schema fencing and
  published transition from a PR receipt. This also unblocks CLI-41a.
  Slice 1 maps `native_install/pr.rs::admit_schema` and
  `pr_receipt.rs::admit_databases` to `release.AdmitNativeCLISchemas`.
  Pure tests pin the exact Core domain and version bounds, unknown evidence
  before downgrade, downgrade before schema-ahead consent, and the admitted
  coordinates. Slice 2a adds dormant 64 KiB framing for outer protocol 2
  with transfer 1 and outer 4 with transfer 3, following `handoff.rs` and
  the `pr_json.rs` structural limits. Slice 2b decodes the complete Release
  and Actions evidence, binds the manifest digest and release ID, and checks
  absolute paths, target, channel and pin in native order. Pure tests cover
  both wrappers, exact integers and booleans, nested malformed fields and
  refusal precedence. Slice 3a validates the bounded manifest schema
  against supplied compiled closure and Actions evidence in native order.
  Slice 3b reads staged manifest and archive once with bounded no-follow
  reads, checks the native archive row, inventory, version and digest, and
  passes the same manifest bytes into that comparison. Private fixtures
  check Release and Actions, linked and oversized inputs and refusal order.
  Slice 3c builds the compiled snapshot from the existing embedded schema
  evidence. Only a published return observes the supplied Core root at
  this boundary. Published return and upgrade preview share
  `storage.ReadApplicationSchema`, following native
  `local_application_schema`. An indexed WAL can advance without invalidating
  the existing read-only transaction snapshot.
  Private snapshots pin missing roots, current lineage, future indexed and
  unindexed WAL, downgrade refusal, and compiled mismatch before local
  observation. Only content changes to a pre-existing SHM inode are allowed
  on the indexed WAL, because SQLite may update read marks. The namespace
  and all other bytes, including DB, WAL and journal, remain exact.
  Slice 4a checks the historical Actions identity, eligibility, producer,
  exact CLI release coordinates, candidate artifact and preparation evidence.
  Slice 4b validates the captured availability window, manifest digests,
  latest alpha and schema-ahead consent using the recorded observation time.
  Pure tests cover historic expiry, the exact three-day cap, and refusal
  order through missing evidence and data downgrade. Slice 5a shares the
  bounded HTTPS transport without changing published downloads. It picks
  a token from supplied invocation environment, sends Bearer only to the
  GitHub API, and admits blob redirects only for authenticated Actions ZIPs.
  Fake transport tests pin token selection, redirect and byte bounds, and
  credential redaction. `TestPublishedNativeHTTPRefusalContract` and
  `TestPublishedNativeHTTPProgressAfterRedirect` pin the published wrapper.
  Slice 5b-1 bounds metadata requests and bytes, preserves the raw
  responses, and validates the initial official PR head and eligibility
  epoch. Fake GET tests pin refusal order, complete inventory and time
  bounds. Slice 5b-2a validates the complete named inventory, selects
  the newest reviewed producer, and rechecks the exact workflow and catalog
  metadata. It refuses trusted failures without falling back.
  Slice 5b-2b authenticates the fixed-member catalog ZIP against its
  observed size and digest, validates every declared product group, and
  freezes the exact CLI candidate and payload metadata. This slice only
  downloads the catalog ZIP. Slice 5b-3a verifies the two fixed payload ZIP
  members only for apply, then reads the pull, epoch, inventory and artifact
  evidence once for either apply or preview. Drift refuses before schema
  reads. Slice 5b-3b binds latest alpha and local schema after the fresh
  observation, validates the captured admission and seals the native tuple
  fingerprint. The dormant credential composer requires invocation auth before
  discovery, uses distinct metadata and Actions ZIP transport operations, keeps
  public alpha asset hops credential-free, and reads the supplied Core root via
  ReadApplicationSchema after fresh admission and alpha evidence. The fixture
  pins header confinement, pagination and redaction, and unchanged private
  database bytes and namespace. Slice 6a adds the native PR successor policy
  and typed historical Actions receipt source, with the native CLI receipt
  read bound. Slice 6b binds the dormant merged-only child transfer to the
  existing CLI publisher, with the expected receipt, typed successor and
  fresh local schema checked under the installation locks before staging.
  Protocol 2 preserves the former layout when active there; protocol 4 can
  move it. Existing Go executable and inode fences apply. The private native
  fixture uses each binary's own compiled schema closure, and hosted parity
  remains pending. Slice 6c adds pure protocol 4 parent framing (protocol 3
  transfer, bound provenance and verified digests) and report validation,
  including activated partial failures. Slice 7a adds dormant candidate
  staging and bounded protocol 4 execution. The Go executable fence runs
  before staging, the parent rechecks the active receipt before staging
  and transfer, and both invocations use nativeHandoffEnv. Slice 7c public
  wiring is deferred to the merge and is a final gap-review item. The
  current PR RC producer packages Rust CLI archives, which the Go executable
  fence refuses; Ben decides a compatible Go PR artifact producer or a
  reviewed cross-runtime policy. Slice 7b admits hidden protocols 2 and 4
  only in merged builds. The JSON probe precedes stdin and any root lookup.
  Transfer uses the 5-second, 64 KiB stdin bound. Trial refuses first and the
  default flavor retains its existing refusal. The private publication pair
  uses the actual hidden route in both runtimes. Handoff: go-1/cli48c-wip.
  Await the hosted native pairs; public upgrade remains dormant.
- [x] `CLI-48d`. Native offline `__native-install` arguments and dispatch.
  The merged entry handles archive/manifest/prefix/channel/product and
  pin/unpin over the verified offline adapters. Trial refuses before opening
  inputs. PR admission and legacy handoff protocols remain separate slices.
  The read-only CLI verifier follows `native_install/artifact.rs::acquire_product`
  and shares the bounded local manifest reader and CLI archive inventory.
  `TestOfflineCLIArchiveAdmissionMatchesNative` uses private synthetic files.
  Build the optional `testdata/offline_cli_native.rs` peer with the Rust
  compiler that built the native target, using `rustc --edition=2024`,
  `-L dependency=<native-deps>` and the matching `--extern tmt_adapters`
  and `--extern tmt_core` rlibs. Set `TMT_GO_OFFLINE_CLI_ORACLE` to the
  resulting binary. The peer aborts at native's first post-acquisition
  checkpoint and verifies that no installation prefix was created.
  The current-layout writer deliberately checks Go executable identity before
  opening the prefix. This is stricter than native: an offline archive whose
  executable is a Rust build cannot be installed by tmt-go's
  `__native-install`. The final gap review includes this check and the
  CLI-48b current-layout protocol 1 refusal of a Rust predecessor under
  lib/tmt. The first former-only move uses new-then-former install locks and
  publishes even at the same version. It preserves the former namespace
  except for creating an absent mode-0600 lock, as native does.
  The merged direct extension command verifies the local archive and CLI
  minimum before opening the prefix. It uses the existing extension release
  stage and the local stable/alpha pin plan. The private
  `TestOfflineOpsActivationMatchesNative` pair checks new and replay reports,
  pin/unpin and receipts, missing-link repair, and refusals.
  `TestOfflineExtensionProductsMatchNative` pairs first install, missing-link
  replay, and reports for Remote, Colab and Digest, including Colab's hosted
  tree. Direct installation does not invoke the normal extension verifiers
  or publish skills into the user's home.
  An already-moved CLI replay preserves the former tree and repairs only
  exact owned command links. Changed publication with a current-layout
  predecessor reuses the CLI-48j retirement helper after releasing the
  former lock. The private pair checks retirement when unreferenced,
  retention on a fake provider settings reference, and refusal of a
  malformed former pointer before publication.
- [x] `CLI-48e`. Guided setup without a provider operand. Ported from native
  `setup_command/guided.rs`: provider and official extension selection and
  the single consented application. Explicit setup and `--status` are shipped.
  All 8 `setup-guided.test.ts` cases are selected (`go.yml`) and pass on
  both arms in run 47883895107, on 1de6038097, the bare-root `Start here:`
  guidance and the symlinked agy hooks case included (run 47699948402 had
  6 of 8).
  Filesystem-only provider detection shares the built-in guidance locations
  and first regular PATH entry with native `Registry::detect`. The guarded
  `TestGuidedSetupProviderDetectionMatchesNative` pair pins the four states
  and order without launching providers. Build the optional
  `testdata/guided_detection_native.rs` peer with the native target's Rust
  compiler and matching `tmt_adapters` rlib using `rustc --edition=2024`,
  `-L dependency=<native-deps>` and `--extern tmt_adapters=<rlib>`. Set
  `TMT_GO_GUIDED_DETECTION_ORACLE` to the peer binary.
  The read-only guided hook subplan reuses explicit file and Pi planning
  for detected executable providers. `TestGuidedSetupHookPreviewMatchesNative`
  pairs the native pre-consent preview for remembered and explicit usage,
  absent Pi consent, kept settings diagnostics and invalid-record refusal.
  Guided Agy planning follows an owned regular symlink target by its resolved
  path regardless of basename, matching native `guided.rs:153–176` and
  `setup/publication.rs:54–99`. The bounded no-follow read, consent and
  exact target/bytes recheck still apply. Upgrade preview keeps its filename
  fence. The Claude allowance
  step follows native `provider_mod::pending` after a valid Claude hook
  plan, using only the bounded module state. The private
  `TestGuidedSetupClaudeAllowanceMatchesNative` pair checks the native
  preview row or blocked notice across consent and module states, and
  asserts exact Go steps and unchanged fixture bytes. Bundled Core skill
  planning admits present and config-only providers, deduplicates exact
  skill roots in detection order, and inspects the catalog's leaf links
  without reading their targets. `TestGuidedSetupCoreSkillsMatchNative`
  pairs missing, current, prior-installation and occupied entries across
  shared and provider-specific roots. The owned extension skill preview
  reuses those roots and the bounded owner ledger, in native name and
  root order, and only plans absent leaves.
  `TestGuidedSetupOwnedSkillsMatchNative` pins ordered rows, occupied
  entries and corrupt ledger refusal. Go retains the existing ledger
  digest path check. The official extension plan uses the fixed prefix,
  the verified receipt and bundled skill readers, and the native default
  selection with Remote and Colab dependency toggles. Its non-creating
  product lock is stricter than native: a verified installation without
  an existing lock is shown as needing attention instead of creating one
  during preview. Keep this difference for the final gap review.
  `TestGuidedExtensionPreviewMatchesNative` pairs the private missing,
  ready, skills-pending, partially removed and invalid preview rows.
  The standalone human preview uses the same frozen plan and matches
  native section and notice order before consent.
  `TestGuidedSetupFullPreviewMatchesNative` pairs complete stdout on
  private homes, accounting for the isolated flavor's launcher spelling
  in usage hints. The read-only JSON completion projection preserves
  native plan and extension field order, optional diagnostics and backup
  advisories. `TestGuidedSetupCurrentJSONMatchesNative` pairs the current
  report on private ready releases with no file-hook adoption. The pure
  applied projection preserves ordered product outcomes, skipped paths,
  diagnostics and native exit precedence, with selection, interruption
  and the Remote dependency mirrored in the JSON fixtures. The
  agent writer follows native Core, owned links, file hooks, per-launch
  usage, allowance and current hook adoption order. Core publication
  keeps Go's existing regular-file refusal and rechecks the resolved
  target. Owned links use atomic absent-leaf creation. The agent writer
  and its private fixtures do not acquire extensions. The
  extension writer re-observes after consent, preserves installed
  releases and repairs their skills under the selected receipt lock.
  Missing releases use the ordinary Alpha installer with no exact
  version. Operandless non-status setup uses one frozen plan, presents
  the native-order preview and selector for human use, and restores
  the terminal before the single consent. JSON stays quiet before the
  report. The current path adopts exactly unchanged file hooks into
  TMT's setup record. After consent, the agent writer runs before the
  selected products. The guarded public-command fixtures pair refusal,
  installed skill repair and current replay with native while preserving
  the private prefix. The selector test pins dependency toggling,
  cancellation and restoration before consent. Guided setup streams
  per-product `Set up` progress from the ordinary installer in human mode,
  then settles it before the product row, matching
  `guided/extensions.rs::apply_with`. Existing current and withheld rows
  produce no progress; JSON remains quiet. Standalone extension install
  retains its silent acquisition path. `TestGuidedSetupProgressSettlesBeforeProductRows`
  pins event order, warning and failure settlement, dependency skips,
  interruption, and quiet JSON. The handoff branch go-1/cli41b-wip
  (3a277d634e) is an ancestor of poc/go 1de6038097: nothing of it is
  unmerged.
  - [x] Accepted (Ben 12-09, final gap review, #6938): For the final gap review, stricter than native: the preview's
    non-creating product lock shows a verified installation without an
    existing lock as needing attention instead of creating one.
  - [x] Accepted (Ben 12-09, final gap review, #6938): For the final gap review: Core publication keeps Go's existing
    regular-file refusal and rechecks the resolved target.
- [x] `CLI-48e late occupancy`. Matches native (12-07): nothing to port.
  Native guided setup passes
  `selected=None` in `extension_install_command/setup.rs::apply_at`.
  An installation appearing before the ordinary installer's own
  observation may be upgraded. The Go guided writer uses ordinary
  installation as well. Keep this native behavior for final gap review.
- [x] `CLI-48f`. Managed Pi and Herdr refresh. Port skill_refresh_command's
  existing-owned-only Pi bridge and Herdr managed back-key refreshes into
  the worker report. Use the existing explicit installation owners and fake
  homes. The lead granted `adapters/install/pi_extension.go` for this
  worker slice. Herdr's read-only classifier shares the explicit install
  block parser and native precedence for an exact block, stale block,
  edited markers and a user binding outside the block. Managed config
  discovery preserves the original path for a dotfiles symlink and
  quietly skips missing and malformed blocks. Ported by Ben's decision
  12-08 (as native, no execute-bit check): a `config.toml` with an execute
  bit, ordinary on a mounted exFAT or Windows volume, made `install herdr`
  fail, the upgrade's refresh skip the path and `uninstall` fail at
  planning, where native does all three: its `read` is `fs::read` alone
  (`setup/herdr_keys.rs` :161-167) and the candidate keeps the file's mode
  (:201). `readHerdrConfig` no longer asks about the execute bits. Unit
  `TestHerdrConfigWithAnExecuteBitIsHandledAsNative` holds each path's
  gate on a private file (install's read and publication, the managed
  configuration the refresh and uninstall's plan find, uninstall's
  removal); the commands themselves are hosted. The existing
  `TestInstallHerdrCannotReplaceExecutableOrNativeName` held that refusal
  and is now `TestInstallHerdrCannotReplaceNativeName`. Labelled for the
  final gap review, no port: Go still refuses a Herdr configuration that
  is not a regular file ("The Herdr configuration is not a regular file:
  <path>"), which native has no line for (a directory there is
  `fs::read`'s own error). What the removed check also stood for
  (core-opus's read): with HERDR_CONFIG_PATH naming an executable regular
  file that is not called `tmt`, a launcher or a script, install now adds
  the key block to it and keeps it executable, as native; the guard that
  is left is by name only. Go refuses a
  Herdr target named `tmt` or the flavor's binary; on refresh and
  uninstall of a non-UTF-8 configuration native rewrites the file lossily
  (invalid bytes become U+FFFD) while Go skips the refresh and keeps every
  other byte on uninstall; for an empty second line from `herdr config
  check` native's reason is empty and Go says "herdr config check found
  issues". The block's bytes are equal for a launcher path with `& < >`
  (unit row in `TestInstallHerdrBlockUsesNativeShellQuoting`). Private tests cover precedence
  and preserve the namespace and bytes. After successful Core refresh
  and release of the managed installation lock, the worker refreshes the
  owned Pi bridge, then an existing Herdr block, following
  `skill_refresh_command.rs::execute`. Neither step creates an integration.
  A Pi error preserves earlier report rows and stops Herdr. Failure
  after Herdr selection leaves its bytes alone and records the path
  as skipped. Go keeps its verified running-binary launcher fence, so
  an unrelated executable on PATH cannot become the hook launcher.
  Go refuses invalid UTF-8 and an executable-named Herdr destination.
  Pi pins the existing parent identity and refuses a replacement during
  opening, where native observes the path by name. The guarded
  `TestGuidanceRefreshWorkerKeepsOnlyManagedPiAndHerdr` pair pins empty and
  foreign no-ops, stale publication, current replay, linked config and
  validator refusal, and Pi failure before Herdr. Hosted go.yml run 47285572980 on
  `9b1e6e5a2d` passed all jobs, including native-pairs.
- [x] `CLI-48g`. Retired tmux-team skill conversion during managed refresh.
  The managed worker follows native `skill_installation/refresh.rs` and
  `retired::replace` under the existing skill-install lock. It considers
  only a present, recorded former link, proves its retained source and
  the successor's ownership, records and publishes the successor, then
  rechecks and unlinks only the old link and forgets its exact intent.
  Go retains the no-follow directory fence and additionally compares
  parent and old-link inode identity before unlink. The successor
  publication uses absent-only creation or the existing exact-link CAS.
  The guarded `TestGuidanceRefreshWorkerConvertsRecordedFormerSkill` pair
  checks conversion/replay, missing, edited and occupied rows, registry
  bytes and the retained source. The private settlement test pins
  publication failure and an edit during publication. Hosted go.yml run 47285572980 on
  `9b1e6e5a2d` passed all jobs, including native-pairs.
- [x] `CLI-48h`. Post-upgrade compatibility reporting. The retired Squad
  notice uses native `native_upgrade_command.rs::finish` and
  `extension_install_command/skills.rs::retired_squad_note`. The pinned
  private Go/Rust upgrade pair verifies omission and exact JSON and Next
  text for a dangling leftover and command. An unpinned completion without
  failure or interruption reuses the local, five-second, 256 KiB Claude
  picker probe from install, as in native `drivers/claude/picker.rs`.
  The report orders picker, former prefix, retired Squad, then compaction.
  `TestInstallClaudePickerHintUsesOnlyBoundedLocalList` pairs the detector,
  including oversized output. `TestCompletedUpgradeChecksPrivateClaudePicker`
  pins one probe on successful completion and zero on failure, and
  `TestPinnedUpgradeRetiredSquadHintMatchesNative` pins zero on both pinned
  binaries. All picker cases use only a verified private fake on PATH.
  The read-only tmux `PrepareOptionRename` mirrors
  `tmux/rename.rs::prepare_option_rename`: quiet absence, 8192-byte limit,
  matching retired marker and exact endpoint, both process starts, then old
  local badge and border. It uses one three-second pane budget and rejects
  malformed UTF-8 rather than retaining lossy proof bytes.
  `TestPrepareOptionRenameOnlyReadsPrivateRetiredPane` pins the native
  admission/refusals and unchanged options. Build the optional
  `testdata/option_rename_native.rs` peer with the Rust compiler that built
  the native target and its matching `tmt_adapters` and `tmt_core` rlibs
  (`rustc --edition=2024 -L dependency=<native-deps>` with both `--extern`
  paths). Set `TMT_GO_OPTION_RENAME_ORACLE` to the peer binary; unset skips
  the native comparison only.
  The merged-only tmux `CommitOptionRename` rechecks both processes and
  publishes through one exact guarded tmux command. It preserves the old
  server ID, refuses a foreign replacement or edited local border, and
  verifies the marker after publication. The private Go/native writer pair
  pins exact bytes, refusal on changed current/retired evidence, user border
  and pane PID, and untouched unrelated panes. Go build selection checks
  exclude the writer in default and trial on macOS and Linux.
  The merged upgrade caller uses the existing exact-schema hook opener,
  and checks the full native identity/binding projection and both reservation
  indexes in IMMEDIATE reads before and after tmux. It uses only the
  explicitly selected socket and applies native's 3 s storage, 3 s pane
  and 180 s overall budgets. Missing and newer-schema databases skip.
  `paneRenameHints` precedes the picker in JSON and database advice
  under Next. Default and trial have no cutover caller.
  `TestUpgradePaneCutoverMatchesNative` pairs eight guarded private cases,
  preserving the database bytes and refused pane options. The Go upgrade
  path and the before/after storage drift fences have separate tests.
  Build `internal/cli/testdata/pane_cutover_native.rs` with the same
  `rustc` and matching rlibs above, and set
  `TMT_GO_PANE_CUTOVER_ORACLE` for the native comparison.
- [x] `CLI-48i`. Managed global-root cutover from `ConfigPaths` (go-2/cli48i f69a201e68, run 47744117572, core-codex OK).
  A dormant read-only classifier follows native `config/rename.rs`
  for explicit/default selection, legacy precedence and competing database
  refusal. Go retains its own OS error detail inside `Cannot inspect` and
  `Cannot move`, where Rust uses `io::Error` text. The merged-only dormant
  mover verifies the active managed installation before creating the
  destination parent, then uses the native atomic no-replace syscall
  and quiet replay fence. Go additionally rechecks the former directory
  inode immediately before the rename. Private fixtures pin whole-root
  movement with open-file identity, namespace preservation on refusal
  and destination races, and quiet peer completion. Existing SQLite
  filename rename is covered by CLI-48. The four activated upgrade workers
  use the captured invocation environment in merged builds and perform
  silent admission before any Core operation. Default and trial retain
  their guarded behavior and companion environment. Fake runners pin
  worker order, bounds and absent, empty and explicit home overrides.
  Private in-process fixtures pin the unmanaged refusal and skill intent
  carried in the moved directory. The subprocess guard requires explicit
  roots, so default-root native pairing still needs a sanctioned fixture.
  Ordinary discovery and former-basename fallback remain separate.
  Every ordinary command runs the managed discovery at the CLI entry
  (f8b6a2f937, core-codex). A refusal renders as each native family's own
  discover() site does (`rootDiscoveryFailure`, the families' existing
  helpers): identity, exchange and listen, exchange flow, inbox and answer,
  reply and result, notes, role and preamble, tick, orch, room (dispatch
  passes it through), storage and mcp. Every other command passes through
  native's INTERNAL_ERROR text. `__allowance` (status 0) and
  `__consumption-sample` discover at native's points: allowance after the
  provider lookup (usage_consented, setup/mod.rs:179-182), the sample after
  its request validates (:112-122, aborting its group); both silent. go-3's
  `clitest.NewDefaultRootWorld` (archtest-limited) runs
  `TestDefaultRootCutoverMatchesNative` over five default-root worlds and
  one refused world per family.
  - `tmt api` and `api --session` discover lazily like native
    api_command.rs:59-89 (`Server.Discover`): an invalid envelope keeps its
    fault and the constant capabilities answer without discovery; each
    request that needs paths discovers until one succeeds, and a failure
    (plain resolution included) answers API_UNAVAILABLE. Like native
    main.rs:173 register_approved, one discovery runs before serving and
    its failure is ignored, so a managed move happens at startup. `TestLazyDiscoveryFollowsNativeOrder` pins the resolver calls;
    the pair has the three refused-world rows.
  - Families that check before discovery receive a `commandRoot` that holds
    only the refusal (`runRefusedRoot`): x, inbox, answer, reply and result
    (identity, receipt and body first), notes (identity first), role and
    preamble (set's input, then a role's identity). Every other family is
    refused in execute. `TestRefusedRootReachesEachFamilysDiscoveryPoint`
    pins each order; the pair adds the --identity and role set rows.
- [x] `CLI-48j`. Former-prefix retirement. Ben authorized on 12-02
  (Colab 4a0ea428 questions), in the merged build only. Native
  `native_install/mod.rs::activate` and `former_prefix.rs::retire` map to the
  later changed current-layout activation. Hold the current then former
  locks through publication, drop and reacquire the former lock for removal,
  check known entries and bounded command and settings references, remove
  the former namespace and sync `lib`. Retirement failure keeps the upgrade
  result. First move, repair, unchanged, trial and the default namespace never
  retire it. Go refuses linked or nonregular settings, and compares the pinned
  former directory again before removal. The paired Rust peer checks
  `formerPrefixHint` text and omission. Native gates the named hint on
  `after_upgrade && ran_from_moved_prefix` and orders it after `pickerHint`
  and before `retiredSquadHint`. Go also gates on a completed upgrade from
  the moved layout. The CLI-48h report places it after the picker hint and
  before the retired Squad hint and compaction.
  `TestNativeManagedInstallationRequiresActiveVerifiedGoBytes/former_layout_retirement`
  pairs protocol 3 on private fake homes and prefixes. For hint parity,
  compile a Rust peer linked to the native build’s `tmt_adapters` rlib
  that prints `native_install::retained_former_hint` for argv[1] when present.
  Supply its binary as `TMT_GO_FORMER_HINT_ORACLE`; the optional Rust hint
  check explicitly skips without it.
- [x] `CLI-49` Compose internal allowance, consumption, flush and the
  delivered Digest callback paths. Remaining provider and launch-proof
  extensions are tracked in CLI-49f through CLI-49h.
  Claude `__allowance` follows native `allowance_command.rs` and
  `drivers/claude/allowance.rs::push`. The owned Stop and setup opt-out
  precede bounded stdin. The selected account UUID and existing pushed store
  are the only intake reads after consent. Publication uses the native
  owner-only temporary file, file sync, rename and directory sync under Core.
  The worker is silent and never opens SQLite.
  `TestReceiveAllowanceOpensOnlyNativeFiles` traces the four exact file opens,
  early stops and refused links with fake Claude homes.
  `TestAllowanceIntakePublishesNativeBytes` compares private native bytes
  with Go at the same observation time.
  The live `__consumption-sample` maps `consumption_sample_command.rs`'s
  bounded input, exact owner and admitted runtime, and fenced commit.
  `TestUsageSampleWorkerAdmitsExactPrivateCodexSource` passed for Go and
  Rust with private tmux and provider sources. The finite `__flush` reuses
  GO1-42/43/44; focused tests passed for pre-SQLite readiness, durable
  receipt replay, supported usage and learning, and leaving unsupported
  follow-ups queued. The Claude/Codex Digest worker shares a 600 ms
  publication reserve and an exact claim/supervisor handoff. The private
  Claude continuation, publication classification and budget tests passed.
- [x] `CLI-49a`. Antigravity Digest Stop delivery on verified tmux. Native
  `drivers/agy.rs::decode_digest_turn` and `encode_digest_turn` support an
  eligible, idle main Stop. Go now matches the exact empty response for
  `__digest-hook` and `__focus-hook`. `TestAgyDigestEmptyResponseMatchesNative`
  pins `{}` on the provider stream, no private worker output and no root
  provisioning on either binary. The pure Agy codec recognizes native's
  bounded eligible main Stop and produces the exact continue payload.
  The read-only adapter proof checks the exact endpoint, main-in-pane
  ancestry, admitted runtime and live original owner without a PID
  environment override. The read-only CLI proof joins the exact endpoint
  binding and remembered Agy conversation in one snapshot before observing
  the actual callback process. The pure Stop capture decoder retains
  interruption and continuation, bounded final text and the transcript
  coordinate. Read-only preparation reuses the existing capture snapshot
  with the exact proved binding, owner, runtime and session, without
  transcript follow-up. The BeforeDigest capture helper requires the
  setup-owned Stop observer and uses the existing prepared-event queue.
  Only an unavailable queue permits direct capture. With capture-only
  replies (#7128), Agy stops after capture. `TestPrivateAgyStopLeavesDigestPending`
  pins exact `{}` on mismatched, valid and repeated Stops, with the pending
  item retained and no checklist claim.
  Ordinary managed and independent tmux Stop dispatch is covered under
  CLI-29. PTY evidence and consented follow-up are tracked below.
- [x] `CLI-49b`. Decode private Digest worker reports. Native
  `digest_hook_command.rs::empty_report` and `worker_refusal` map to one
  typed supervisor result. Only the 44 exact native failed-worker tokens
  and three empty-boundary names are recognized. Clean stderr, the existing
  bound and exact launch coordinates still gate a handoff. The report test
  pins strict decoding, native failure classes and a single worker call.
- [x] `CLI-49c`. Flusher settlement on a supported follow-up failure.
  Native `flush_capture_follow_up` treats supported usage and learning as
  independent best-effort observations after capture commit. The flusher
  acknowledges the retained capture even if a supported observation fails.
  `TestHookFlusherDispatchesQueuedUsageAgainstExactPrivateSource` forces
  each writer to fail on a private root and verifies the exact final,
  receipt, other observation and acknowledgement. Unsupported follow-ups
  still stay queued and unacknowledged per GO1-42.
- [x] `CLI-49d`. Digest outcome evidence and exact launch-learning
  persistence. Claude and Codex workers emit fixed tokens for observed
  capture, open, ingest, fitting, claim, render and handoff failures, and
  native `digest.rs::empty_boundary` evidence after the existing claim path.
  `TestDigestWorkerReportsProvedEmptyBoundary` pins exact stdout and claim
  counts. Empty and freshly rendered handoffs both close storage before
  encoding, as in `digest_hook_command.rs`.
  `TestDigestWorkerClosesBeforeEncodingFreshHandoff` pins the success bytes,
  close-before-output and fixed failure tokens. `TestIsBusyRecognizesRawSQLiteAndWrappedErrors`
  pins native BUSY and LOCKED classification. The storage-only
  `DigestLearningStore.RecordDigestOutcome` now records fixed evidence on
  the exact admitted launch row. `TestDigestOutcomeMatchesNativeDiagnosticBytes`
  pins the native diagnostic mappings and precedence. The parent now
  records typed reports, checked attempt drift and complete delivery using
  the managed launch and the existing deadline, following
  `digest_hook_command.rs::record_outcome`. The private Claude Stop test
  pins clearing a stored refusal after delivery. Claude names checked
  unbound endpoints, exhausted caller probes and mismatched launch bindings
  in the worker and parent recheck. The atomic claim now distinguishes
  binding and remembered-session drift, following native
  `storage/digest_hook.rs::LaunchClaim`. The original request failure and
  one-shot claim behavior are preserved. After Codex process proof,
  the Digest worker and parent recheck distinguish binding ownership and
  admitted session-key drift. Remaining exact launch refusal reasons
  are tracked in CLI-49g.
- [x] `CLI-49e`. Claude and Codex legacy `__focus-hook` restart notices. They
  preserve the exact legacy spelling through dispatch and claim one
  native-format private marker after a clean empty worker and exact launch
  proof. The private Claude Stop fixture pins current-hook silence and
  one legacy advisory per session. After publication proof and the exact
  attempt recheck, a successful legacy Digest can include the notice in
  the single provider write, settling against the chosen payload length.
  A winning marker claim also sweeps only private, owned, empty native
  markers strictly older than 30 days within the same deadline.
- [x] Closed with its children (Ben 12-09, final gap review, #6938): `CLI-49f`. Antigravity off-tmux and remaining launch-scoped Digest
  admission. BeforeDigest capture now reuses the verified built-in PTY
  member and recorded marker for an already-running exact Agy binding.
  Capture leaves the pending checklist unclaimed. The legacy parent uses
  that verified PTY caller for its one-shot notice and exact awaiting
  continuation. BeforeDigest also uses the approved external caller and
  recorded pane, reusing the unscoped Stop capture with the exact runtime,
  session and retained owner fenced in the binding. External legacy parent
  launch admission remains open, including the legacy external binding
  with a NULL pane start. Native uses the optional-start endpoint proof
  before the continuation write and after rereading the binding
  (`provider_hook_command.rs:2277-2325`, `:1313-1347`). In Go the Claude
  Digest continuation route, embedded Codex Digest admission, managed
  prompt continuation and Claude/Codex continuation writer are tmux-only,
  so a legacy external row never reaches the shared Digest reread's
  recorded-start check.
  - [x] Known gap, not ported before the switch (Ben 12-09, final gap review, #6938): For the final gap review (Ben decides whether the plan is made):
    not ported: an external legacy parent's launch admission, the NULL
    pane start included. What it needs: four routes that are tmux-only
    opened to an external host: the Claude Digest continuation route, the
    embedded Codex Digest admission, the managed prompt continuation and
    the Claude/Codex continuation writer (storage); across cli and
    storage, with hosted proofs. Not one seat's head.
- [x] `CLI-49g`. Exact Digest launch refusal diagnostics. The Claude,
  Codex and Agy worker and parent probes report proved failures through
  the existing typed report and launch row, keeping claim authority.
  Off-tmux Agy launch admission is tracked in CLI-49f. Pi uses per-launch
  lifecycle hooks, so both runtimes reject it for `__digest-hook` and
  `__focus-hook`, including worker mode (native `grammar.rs:63-77,165-170`,
  `descriptor.rs:41-49,149-156`, and `drivers/pi.rs:707-720`;
  `TestDigestHookGrammarRejectsInvalidSourcesAndBudgets`). Its idle
  delivery is paired under CLI-20.
  Agy's post-continuation snapshot now names definite binding, session,
  remembered selection and endpoint refusals in native order
  (`provider_hook_command.rs:1244-1278`); unrelated or ambiguous drift
  remains quiet. `TestAgyDigestPostContinuationRefusalPrecedence` maps
  injected snapshots to worker tokens and pins refusal without handoff
  evidence. This slice is source-mapped with fake snapshots; hosted paired
  Agy regressions are pending. An exact refreshed snapshot is followed
  by one owner observation within the same callback deadline, matching
  native `owner_check` after continuation. The pure
  `TestAgyDigestOwnerRefusals` pins live reuse, non-live and
  unavailable probes, and deadline precedence. The snapshot fixture
  confirms the probe runs after the read closes and only on exact evidence.
  Already-running Agy Digest uses the same typed owner gate after the
  existing callback-process proof, with one total owner probe. The
  capture-only path retains its conservative owner result.
  `TestAgyDigestAdmissionUsesOneExactReadBeforeProcessProof` pins the two
  paths and exact worker refusals. Before an awaiting Agy continuation,
  errors observing the recorded launcher emit
  `launch:continuation:owner_probe` with native deadline precedence
  (`provider_hook_command.rs:2215-2228,2273-2290`); inconclusive and
  non-live observations stay quiet. The same fixture pins both tokens,
  the separate ancestry failure, and one owner observation before the
  write. Initial Agy Digest caller snapshot errors emit
  `launch:caller:storage_busy` for SQLite contention or
  `launch:caller:storage` for other errors, with deadline precedence
  (`provider_hook_command.rs:1133-1141,1336-1351`). The fake snapshot fixture
  pins no process proof or continuation write, plus definitely-unsent
  settlement after a failed claimed recheck. Failed observations of the
  Agy caller process emit `launch:caller:process` with deadline precedence
  on running and awaiting Digest admission
  (`provider_hook_command.rs:969-984,1336-1351`). The fake runner pins the
  tokens with no launcher observation, continuation write or handoff.
  Capture-only retains the original error. A different valid live caller
  incarnation in an already-running Agy Digest session now emits
  `launch:session` before checking the launcher or final deadline
  (`provider_hook_command.rs:1250-1285`). Missing or invalid observations
  stay quiet, as do mismatches during capture.
  The same fixture pins reused and different PIDs and a definitely-unsent
  claimed recheck. An exact running Digest proof now emits
  `launch:remembered` when the frozen selection is missing or has a different
  driver or session (`provider_hook_command.rs:1257-1271`). This runs the
  existing caller process proof before the refusal and skips the launcher
  probe. Capture-only still checks selection first. The fixture pins
  session precedence, quiet unproved callers and definitely-unsent
  settlement on a refused recheck. A missing or different stored provider
  session ID also emits `launch:session` after exact live caller proof
  and before remembered selection (`provider_hook_command.rs:1257-1271`).
  Capture-only checks the session ID before probing. The same fixture pins
  probe-error precedence, quiet unproved callers and an unsent claimed
  recheck. Different supplied identity, binding or owner coordinates on
  running Agy Digest emit `launch:binding` after live caller proof and
  before the session comparison (`provider_hook_command.rs:1172-1194,1250-1260`).
  Capture-only refuses a different scope before probing. The fake
  fixture pins scope precedence, failed or absent proof,
  and a definitely-unsent claimed recheck. Explicit non-command errors
  from the one-shot Agy caller snapshot now emit `launch:caller_probe`
  with deadline precedence (`provider_hook_command.rs:1303-1351`).
  Agy Digest reuses the lifecycle hook's 10 ms retries for a missing
  pane or command failure within the original deadline, with one caller
  resolution. `TestAgyDigestCallerSnapshotRefusals` pins recovery and
  deadline exhaustion, immediate refusal on other errors, quiet drift
  and one-shot capture-only. A changed PID on the exact caller pane and
  server, with valid discovered and observed process starts, now emits
  `launch:caller:pane` with deadline precedence
  (`provider_hook_command.rs:1122-1128,1336-1351`).
  `TestAgyDigestPinnedCallerPaneRefusals` pins definite drift and the
  quiet same-PID, wrong-server, unpinned and incomplete cases.
  When discovery proves there is no caller pane on the selected tmux
  server, Agy Digest emits `launch:caller` with deadline precedence
  (`provider_hook_command.rs:949-955,1102-1109,1364-1371`).
  `TestAgyDigestUnobservedCallerRefusals` pins one discovery with no
  pane, storage or process probe. Inconclusive discovery and
  capture-only stay quiet. A definitely unbound pane with exact live
  Agy caller proof also emits `launch:caller`, whether marked or unmarked
  (`provider_hook_command.rs:969-984,1004-1012,1364-1371`).
  The existing fixture pins one endpoint read and no owner probe or
  binding attempt. Capture-only and inconclusive proof stay quiet.
  Discover-launch on an exact running Agy binding reports
  `launch:binding` if the stored owner is absent and live caller proof
  succeeds (`provider_hook_command.rs:1178-1208`). The fixture pins
  binding precedence over session and remembered selection, with no
  launcher observation. Supplied/claimed, capture-only, non-running,
  plain and endpoint-drift cases stay quiet. A declined continuation
  compare-and-set emits `launch:binding` from the original awaiting
  snapshot (`provider_hook_command.rs:2231-2253,1227-1255`). The fixture
  pins no reread or mutation, definitely-unsent claimed settlement, and
  preservation of write-error diagnostics. An awaiting continuation
  also emits `launch:binding` when the launcher observation returns
  without confirming the exact live owner
  (`provider_hook_command.rs:2215-2228,1244-1255`). The fake runner pins
  unknown, non-live and reused owners before any write, separate from
  owner errors and missing caller proof. A proved different live runtime
  on an awaiting binding also emits `launch:binding`, before observing
  the owner (`binding/session.rs:582-589`,
  `provider_hook_command.rs:2205-2214,1244-1255`). The same fixture pins
  reused and different PIDs, with definitely-unsent settlement after a
  refused recheck. Awaiting Digest with mismatched supplied identity,
  binding or owner also reports `launch:binding` after exact bound caller
  proof (`provider_hook_command.rs:2197-2203,1244-1255`). Fake cases pin
  no owner probe/write, and quiet drifted endpoints, malformed scope
  and unproved callers. Owned Agy bindings recorded as unknown or ended
  outside awaiting continuation report `launch:binding` after exact
  caller proof (`binding/session.rs:565-575`,
  `provider_hook_command.rs:2197-2203,1250-1255`). Plain, incomplete,
  capture-only and drifted cases stay quiet. The fixture pins a
  definitely-unsent claimed recheck. With a well-formed competing marker
  on the exact running pane and a proved live caller runtime, Digest
  reports `launch:binding` for valid mismatched launch coordinates, then
  checks `launch:session` (including runtime drift), `launch:remembered` and
  `launch:endpoint` in native
  order (`provider_hook_command.rs:1172-1174,1250-1279`). The fixture pins
  caller probe error precedence, no launcher probe, writes or handoff,
  definitely-unsent settlement, and quiet malformed scopes or ambiguous
  evidence. A valid supplied launch with a missing stored owner reports
  `launch:binding` after caller runtime proof, ahead of session and selection
  checks (`provider_hook_command.rs:1201-1225,1250-1260`). The fixture pins
  caller probe errors and deadline, quiet incomplete or conflicting evidence,
  and a definitely-unsent claimed recheck without a handoff. Awaiting
  Digest with an exact competing marker and a proved caller reports
  `launch:binding` before the owner probe for valid scope or runtime drift.
  Matching callers keep the one owner probe before the same refusal
  (`provider_hook_command.rs:2197-2228,1244-1255`). The fixture pins
  probe-error and deadline precedence, no write or handoff, and quiet
  incomplete evidence. A stable tmux probe with an explicitly empty
  marker field follows the same running and awaiting refusal order
  (`binding/observation.rs:71-73`). Unobserved or malformed markers stay
  quiet. The pure parser and fake Digest cases pin the distinction and a
  definitely-unsent claimed recheck. Agy Digest admission and recheck
  distinguish a failed ancestry inventory or a proved stopped or gone
  caller from a successful inventory with no caller
  (`runtime/evidence.rs:117-136`). The fake cases pin
  `launch:caller:process`, deadline precedence, quiet unknown state and
  definitely-unsent settlement. Capture-only, Agy lifecycle, Claude
  readiness, hook context, stop and resume-move observers still treat
  these cases like an inventory with no caller. Claude Digest classifies
  exact caller storage errors with the same Busy, storage and deadline
  order as Agy (`provider_hook_command.rs:1133-1141,1336-1351`). Fake
  checks pin quiet ordinary Stop, no process probe after a read failure
  and definitely-unsent claimed settlement. Claude Digest also shares
  Agy's tmux snapshot refusal order and deadline-bounded retries
  (`provider_hook_command.rs:1115-1128,1303-1351`). Fake checks pin
  one caller resolution, recovery and expiry, and no storage or process
  observation on refusal. Proved caller absence on the selected tmux
  server now reports `launch:caller` for Agy and Claude, with deadline
  precedence (`provider_hook_command.rs:1102-1110,1364-1371`). The
  shared fixture pins no pane, storage or process proof and a
  definitely-unsent Claude recheck. Claude Digest rejects malformed
  present `CLAUDE_PID` as `launch:host` before caller resolution
  (`drivers/claude.rs:31-43,839-847`, `claude/caller_session.rs:18-20`,
  `provider_hook_command.rs:1172-1178`). Fake checks pin native PID text
  bounds, quiet absence and unchanged ordinary Stop. Claude Digest names
  explicit caller process observation errors, including a failed ancestry
  command or a stopped or gone caller
  (`provider_hook_command.rs:969-984,1336-1351`). The existing admission
  checks and launcher observation stay in place. Fake checks pin deadline
  precedence, launcher errors kept separate, and no handoff on a refused
  claimed recheck. A valid `CLAUDE_PID` is read once and compared to the
  proved live caller before the launcher probe
  (`provider_hook_command.rs:985-1002`). The same fake fixture pins a
  mismatch, matching plus-prefixed PID, and absent locator. A proved live
  caller with a different recorded runtime now reports `launch:session`
  before the launcher probe or final deadline
  (`provider_hook_command.rs:1257-1260,1279-1285`). The fake fixture pins
  PID reuse, a different live PID, reported-PID precedence, and a
  definitely-unsent recheck. An absent or different stored provider
  session follows the same order after caller verification. Ordinary
  Stop and Prompt still refuse a session mismatch before probing.
  Claude Digest parent verification reads the remembered selection in
  the same caller snapshot and reports `launch:remembered` after session
  proof and before the owner probe (`provider_hook_command.rs:1262-1283`).
  Worker and ordinary Stop reads stay unchanged. The fixture pins exact
  remembered selection, no retained-driver fallback and definitely-unsent
  settlement after drift. Claude parent classifies its one existing
  launcher observation with Agy's owner refusal rules and final deadline
  (`provider_hook_command.rs:1279-1285,1377-1392`). The fixture pins live
  reuse, non-live and unknown owners, and no launcher observation before
  earlier proofs pass. An exact tmux pane with a confirmed empty or
  competing marker can report `launch:endpoint` in the Claude parent
  after caller, session and remembered checks
  (`provider_hook_command.rs:1250-1283`). No launcher probe or handoff
  follows. Ordinary Stop and built-in PTY retain the active endpoint
  requirement. A Claude launch-only worker uses this full proof before
  ingest and claim when the setup-owned Stop observer is absent
  (`digest_hook_command.rs:70-98`, `provider_hook_command.rs:737-747`).
  A setup-owned worker first runs the existing exact managed capture
  unscoped, then runs a fresh full proof with the supplied or discovered
  launch. A missed proof or preparation falls through; a prepared
  publication failure stops the worker
  (`digest_hook_command.rs:70-98`, `provider_hook_command.rs:535-542,759-774`).
  Ordinary Stop keeps its capture preparation result. Fake cases pin
  stage ordering and the exact claim fence. On an exact unbound tmux
  endpoint, full Claude Digest verification now proves the live in-pane
  caller and checks the reported PID before emitting `launch:caller`
  (`provider_hook_command.rs:969-1012,1364-1371`). Source-mapped fakes pin
  probe failures, deadline precedence, quiet incomplete evidence and the
  existing ordinary Stop and unscoped capture paths. Discover-launch on
  an exact running Claude tmux binding now proves the caller before
  reporting a missing launch owner as `launch:binding`
  (`provider_hook_command.rs:969-1002,1178-1208`). Fake checks pin
  process and deadline precedence, quiet drift, and refusal before the
  remembered lookup, launcher probe or claim. A conflicting supplied
  identity or binding ID uses that same exact tmux caller proof before
  `launch:binding` (`provider_hook_command.rs:1172-1194,1250-1260,2197-2203`).
  Fakes pin both coordinates and the setup-owned worker's fresh proof
  after capture, with no continuation or claim. A different supplied
  launcher incarnation or absent recorded owner with matching supplied
  IDs follows the same proof and `launch:binding` ordering. Fakes cover
  owner PID/start, process and deadline precedence, drift, and
  definitely-unsent settlement without a launcher probe or claim.
  Exact owned Claude tmux bindings recorded as ended or unknown outside
  awaiting-next-session also prove the caller before `launch:binding`
  (`binding/session.rs:565-575`, `provider_hook_command.rs:2197-2203,1250-1260`).
  Fakes cover all three awaiting transitions, process/deadline precedence,
  and definitely-unsent settlement after a refused recheck. An awaiting
  Claude binding reports `launch:binding` for a different proved live
  runtime before any launcher probe (`binding/session.rs:582-589`,
  `provider_hook_command.rs:2205-2214,1250-1260`). Fake cases pin PID
  reuse, process/deadline precedence and definitely-unsent claimed
  recheck. Matching runtime proceeds to the continuation proof below.
  For an exact awaiting tmux binding with a conflicting valid supplied
  launch, the same caller proof precedes `launch:binding`
  (`provider_hook_command.rs:969-1002,1250-1260,2197-2203`). Fakes pin
  each coordinate, process/deadline precedence, quiet incomplete
  evidence and refusal without owner observation, write or claim.
  A proved empty or competing marker on the same awaiting pane also
  reports `launch:binding`. Scope or runtime drift stops after caller
  proof; exact scope and runtime first allow one bounded owner probe
  (`provider_hook_command.rs:2197-2229,1250-1260`). Neither path can
  open the writer or claim. Fakes pin marker and probe precedence.
  Running Claude Digest also uses the exact inactive marker for
  refusal-only proof on conflicting supplied scope
  (`provider_hook_command.rs:969-1002,1250-1283`). Matching scopes keep
  session, remembered and endpoint refusal order. Fakes pin all three
  conflicts and definitely-unsent claimed recheck.
  Codex full Digest also requires the current remembered Codex thread
  before applying embedded or shared proof, including parent rechecks
  (`provider_hook_command.rs:1250-1283`). Active running embedded
  Codex reads the remembered thread once after caller/session proof and
  before the owner probe, then keeps the final placement recheck before
  claim. Fakes pin storage/deadline precedence and definitely-unsent
  settlement after selection drift. Active embedded Codex shares the
  native owner, not-live and owner-probe refusal mapping, with deadline
  precedence (`provider_hook_command.rs:1279-1285,1375-1393`). Fakes pin
  that a refusal prevents the placement recheck and claim. Full shared
  Codex Digest re-observes the exact owner once after the remembered
  session check and before claim (`provider_hook_command.rs:1262-1285`).
  Fakes pin owner refusals, deadline and definitely-unsent parent
  settlement. Only the initial shared Digest binding snapshot maps
  storage errors to caller storage, busy, or deadline refusals
  (`provider_hook_command.rs:877-890,1324-1351`). Private-input tests
  pin one read, quiet misses and unchanged ordinary and lease errors.
  A shared Digest host probe error or non-live endpoint reports the
  native pane refusal with deadline precedence
  (`provider_hook_command.rs:925-940,1336-1351`). Live snapshots still
  pass through the same lease proof. After exact shared app-server proof,
  a failed owner or foreground liveness observation reports
  `launch:process` in full Digest (`codex/channel_hooks.rs:229-258`,
  `provider_hook_command.rs:1222-1225`). The owner is observed first,
  and either failure stops before the lease reread or claim. Ordinary
  hooks stay quiet. After the existing shared app-server ancestry fence,
  a failed first incarnation observation reports `launch:caller:process`
  with deadline precedence (`provider_hook_command.rs:938-948,1336-1351`).
  Live PID reuse, argv and the final incarnation recheck keep their
  existing outcomes. The Codex host observer classifies one bounded caller
  chain, preserves full comm for argv matching and reads at most 16 KiB
  of argv per Codex ancestor (`codex/caller.rs:52-124`). Full Digest
  uses that result before caller storage. Shared callbacks require an
  exact channel lease and the observed ready-server PID. Independent and
  unsupported observations use the embedded proof. The live pane
  caller is compared with the independently attributed host PID before
  argv and launch/session checks, including refusal-only paths
  (`provider_hook_command.rs:969-1002`). The provider-session
  reader returns only the sole bound identity with the same observed
  and currently remembered driver session
  (`storage/context.rs:245-265`). Full shared Digest with a missing
  locator or ready lease uses that reader only for refusal diagnostics,
  in caller storage, stored tmux pane, attributed process and launch
  order. The fallback cannot claim or continue a session
  (`provider_hook_command.rs:875-948,1201-1225`). The Codex Stop worker
  shares attribution across BeforeDigest capture and full launch proof
  (`provider_hook_command.rs:402-408,739-783,1224-1229`). An attributed
  runtime is reused only when one native link read agrees on the precise
  start and live/stopped state. A missing first link triggers fresh
  attribution. A failed recheck refuses `launch:host` after the worker
  store opens. The capture phase still uses the existing caller and
  channel-lease proof.
  Full embedded Codex Digest refuses `launch:process` if either inherited
  channel locator is present after bound caller proof
  (`codex.rs:705-720`, `codex/channel_hooks.rs:44-95`).
  `TestEmbeddedCodexDigestPreservesCallerSnapshotRefusals` pins partial,
  empty and malformed locators and precedence before session, remembered,
  owner and continuation work, with earlier caller refusals preserved.
  Setup-owned Codex Stop capture runs unscoped before the fresh scoped
  worker proof. An unavailable proof or preparation falls through, and
  only prepared publication failure stops the worker
  (`digest_hook_command.rs:70-98`, `provider_hook_command.rs:535-542,737-774`).
  The same terminal preparer retains ordinary Stop and Interrupt results.
  Fake cases pin both modes, fresh scope/selection and publication order.
  Full embedded Codex Digest now preserves exact tmux caller snapshot
  refusals using the bounded retry and the same successful observation
  (`provider_hook_command.rs:1102-1128,1303-1351,1364-1371`).
  Fakes pin missing/replaced panes, explicit errors and definitely-unsent
  recheck. The shared lease, ordinary hooks and BeforeDigest are unchanged.
  Embedded Codex Digest names explicit initial process inventory or
  caller incarnation observation failures as `launch:caller:process`.
  The opt-in keeps argv, launcher and later placement checks separate
  (`runtime/evidence.rs:117-136`, `provider_hook_command.rs:969-984,1336-1351`).
  Fakes pin deadline precedence and definitely-unsent parent settlement.
  A different live embedded Codex runtime reports `launch:session`
  after the independent argv and incarnation proof and before the
  launcher probe (`provider_hook_command.rs:1250-1283`). Fakes pin a
  different PID, PID reuse, shared argv refusal and unsent settlement.
  The initial embedded Codex Digest binding read maps busy and storage
  failures with deadline precedence (`provider_hook_command.rs:1133-1141,1336-1351`).
  Fakes pin no process or claim on read failure, definitely-unsent parent
  settlement and matching successful evidence from `prepareCodexHook`.
  An exact no-binding read checks the main Codex caller on the same pane
  before returning `launch:caller`, with or without a pane marker. Explicit
  process failures use the caller-process detail with deadline precedence.
  Fakes pin one read and the unsent recheck. Full Claude, Agy and embedded
  Codex Digest proofs map absent, nested and unknown main callers to the same
  process refusal (`runtime/evidence.rs:117-136,175-188`, `provider_hook_command.rs:969-984`).
  Codex keeps the later foreground/owner-placement filter separate. Ordinary
  hooks, BeforeDigest and shared Codex retain their existing proof modes.
  Embedded Codex discovery on an active exact ownerless binding now
  proves the caller before `launch:binding`
  (`provider_hook_command.rs:969-1017,1178-1208`). Fakes pin quiet pane
  drift, one read without remembered selection, and caller/deadline precedence.
  A valid supplied identity or binding conflict on the same active running
  embedded Codex pane uses the same refusal-only proof before `launch:binding`
  (`provider_hook_command.rs:1178-1194,1250-1260`, `codex/channel_hooks.rs:44-55`).
  Fakes pin both conflicts, caller precedence and the unsent scoped recheck.
  With matching UUIDs, a missing recorded launcher or conflicting supplied
  launcher PID or start uses that same proof before `launch:binding`
  (`provider_hook_command.rs:1201-1225,1250-1260`). Fakes pin caller and
  deadline precedence, quiet pane drift and refusal before any launcher probe.
  Ended and unknown owned bindings outside awaiting-next-session also use
  the same caller proof on an exact active pane before `launch:binding`
  (`binding/session.rs:565-575`, `provider_hook_command.rs:2197-2203,1250-1256`).
  Fakes pin both states, caller/deadline ordering and the unsent scoped recheck.
  Awaiting bindings with a valid conflicting supplied launch now prove the
  exact active pane caller before `launch:binding`
  (`provider_hook_command.rs:2197-2203,1250-1256`). Fakes pin the three
  transitions, caller/deadline precedence, and no continuation or claim.
  Matching awaiting launches also refuse a different proved embedded
  runtime before launcher observation or continuation
  (`binding/session.rs:582-589`, `provider_hook_command.rs:2205-2229,1250-1256`).
  Fakes pin different and reused PIDs, shared argv, a matching runtime
  reaching the launcher, and definitely-unsent scoped recheck.
  Supplied launch conflicts also admit refusal-only caller proof on that
  exact pane when its marker is observed empty or competing
  (`provider_hook_command.rs:969-1017,2197-2203,1250-1283`). Fakes cover
  running and awaiting rows and keep unknown, foreign and drifted markers quiet.
  On the same inactive marker, matching awaiting launches refuse runtime
  drift before probing the owner. With the same runtime, one owner observation
  precedes refusal, with native continuation-owner error and deadline precedence
  (`provider_hook_command.rs:2205-2229,2273-2290`). No writer or claim is reached.
  Matching running launches on the same inactive marker prove the caller,
  check the session key and reread the remembered thread before
  `launch:endpoint` (`provider_hook_command.rs:969-1017,1250-1283`).
  Fakes pin storage, session and remembered precedence without owner proof or claim.
  Matching active awaiting Codex launches use the native continuation
  owner-probe diagnostic with deadline precedence. A completed observation
  that cannot confirm the owner reports `launch:binding`
  (`provider_hook_command.rs:2205-2229,2273-2290`).
  - [x] Codex awaiting-session continuation storage (74a). The dormant
    writer compares the exact owned tmux binding and full resume fence
    in one transaction, then remembers the session in embedded mode
    (`provider_hook_command.rs:2197-2250`).
  - [x] Codex awaiting-session continuation composition (74b). Full
    embedded tmux Digest freezes the preference fence with the binding,
    proves the same runtime and owner, closes its distinct writer, then
    rereads the binding and checks the owner before claim
    (`provider_hook_command.rs:1157-1285,2197-2260`). Fakes pin phase order
    and refusal, with a private Go/Rust pair for continued rows and claim
    (`TestCodexAwaitingDigestContinuationMatchesNative`, hosted gate).
  - [x] Claude tmux awaiting-session continuation writer and fresh recheck.
    Full Digest verifies the same runtime and exact owner, opens and
    closes the bounded writer, then checks the freshly committed binding,
    remembered session, endpoint and owner before claim
    (`provider_hook_command.rs:2197-2260,1250-1285`). The storage writer
    shares the native state and remember mutation with Agy. Fakes pin
    phase order, rollback, refusal and the fresh fence. The guarded
    native pair covers same/new sessions and reused-runtime refusal.
    PTY and unscoped capture paths retain their existing behavior.
- [x] `CLI-49h`. Antigravity legacy `__focus-hook` restart notice.
  `runAgyDigest` uses the native `AgyLifecycle::encode_hook_notice` shape
  after exact launch proof. A winning marker suppresses the empty fallback
  even if the notice write fails. The private
  `TestManagedAgyLegacyDigestNoticeMatchesNative` pairs the exact notice bytes,
  marker name/mode and claimant state with or without pending work. Current
  spelling, wrong session and a changed launch owner leave no marker.

- [x] `CLI-50` Fix intermittent parallel private-tmux deadlines via GO2-01 (8d7b740d72). `TestPrivateDiscoveryAndMarkedPaneWithoutMetadata` expired its 1 s process read in the old pane's exact Discover after re-marking. `TestDiscoverAndMarkedOnPrivateTmux` returned an empty, truncated initial inventory under load. `TestPrivateFocusAndSwapExactInvokingClient` reached the 12 s fixture limit in its last focus action. A separate adapter trace pinned the 4 s swap deadline in a post-swap batched `ps` read with 368 ms left, following reads up to 944 ms. `TestFocusSwapGeometryMatchesNative` reported generic reconciliation in left and right without identifying a stage. Native start observations and one ancestry snapshot per proof replace the repeated subprocess work. All original deadlines and exact pre/post checks remain, and all four fixtures passed uncached with package parallelism in both flavors. The separate `TestMarkedKeepsFrozenPaneAcrossMarkMoveAndRefusesVanishedPane` cleanup race was fixed in `3f7e4f7d09` by waiting for the exact private pane processes before temporary HOME cleanup, with ten race runs per flavor.

- [x] `CLI-51` `rm` follows native `verified_stop.rs::agent_ended`. An
  unadmitted hand-bound pane keeps its foreground process and retires the
  identity. An observed binding with a recorded runtime requires exact
  process-end proof, even after endpoint loss. Unobserved hosts still refuse.
  The unchanged `binding-reconciliation.e2e.test.ts` case “resolves pane
  selectors, preserves movement, retires dead temporary names, and never
  kills on rm” passed on main-derived Rust and nativecompat Go in the
  private harness and is in the parity manifest.
- [x] `CLI-52` Preserve built-in launch readiness in Ops relaunch and workspace
  revival. Both depend on the authenticated readiness marker, following native
  `pty/launch.rs::start_member`. The launcher confirms the committed binding
  against the exact member peer before publishing the marker.
  `TestRelaunchTerminalRequiresExactKeptMemberAndKeepsKnownExit` pins that an
  early status-zero resume returns an exit without a marker and preserves the
  kept binding. `TestRelaunchTerminalWaitsForSuccessorBinding` pins the exact
  marker for an admitted successor. `TestWorkspaceBuiltinRevivesPrivateSavedMember`
  verifies the saved/fresh revival path against native on private roots.

- [x] `CLI-53` Match Claude replacement delivery in the unchanged
  `claude-channel.e2e.test.ts` case “a launch that never published its foreground
  is unknown and blocks only its own pane, at both paste sites, until its named
  recovery is run.” Fresh plain Claude now follows native
  `runtime/lifecycle.rs::observe_foreground` and keeps the exact owned child
  across exec, with the existing pane and binding fences. The private
  `TestFreshPlainClaudeAdmitsOwnedInterpreterChild` pins its runtime PID.
  The two paste sites now preserve the typed pane enrollment refusal and
  its exact record/generation recovery command, per native
  `talk_command.rs::nothing_pasted`. `TestTalkPreservesBothPaneRecoveryRefusals`
  pins the named readiness refusal and direct final fence.
  Baseline input for a verified plain Claude interpreter follows native
  `host/driver.rs::send`. It checks the exact current binding and preference,
  direct foreground child, owner and visible approval state before the channel
  paste fence. Reused PIDs, background or unrelated children, changed bindings,
  enrolled and passthrough paths cannot use this fallback. The unchanged
  replacement and recovery case passed on both main-derived Rust and
  nativecompat Go in private fixtures and is in the parity manifest.

- [x] `CLI-54` #7316 global provider launch overrides (go-2, Phase 2). Native
  `runtime/provider_config.rs` and `provider_config_command.rs` (main
  8d5217e5ff).
  - Done: `adapters/runtime/providerconfig` reads `providers.toml` (64 KiB,
    no-follow, UTF-8) and validates it in native order. Its document model
    follows toml_edit 0.25 assembly: a `[table]` moves to the end of its parent
    when its section ends, an array of tables spans from its first header, and
    implicit or dotted tables have no span (1:1). go-toml/v2 decodes; errors
    use one-based character columns. `tmt providers show [--json]` runs before
    every optional effect and opens no database; help pages follow native
    `grammar/settings.rs`. Native unit table →
    `TestInvalidDocumentsNameTheSourceWithoutEchoingValues`; pair
    `TestProvidersShowMatchesNative` (35 files × human/JSON, root unchanged).
    Help pages are hand-built from the native spec until Step 0 lets
    `TestHelpMatchesNative` check them.
    help_native.json hand-edited from clap source, verified byte-exact by the
    native arm in run 47657265044 at native e8723928eb.
  - Launch: `run` and `resume` read the file once at entry (after resume
    --show/--forget) and an invalid file refuses before anything is created
    or launched (pair `TestInvalidProviderFileRefusesLaunchMatchesNative`).
    A new launch of a known provider (run, fresh resume, driver switch)
    takes the file command when typed bare and its arguments when none are
    typed (`ApplyCommand`); the child gets the file environment, after a
    replayed preset's; no launch preset is captured; a required channel
    refuses a file environment that changes the child (CHANNEL_UNSUPPORTED).
    An exact resume takes only the session driver's file environment.
    `TestRunTakesProviderLaunchDefaultsFromTheFile`,
    `TestExactResumeTakesOnlyTheProviderFileEnvironment`.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): the "invalid
    TOML" location comes from go-toml's decoder position, native's from
    toml_edit's error span; any malformed row that differs in the pair is
    listed here.
  - Refusal order: run and resume follow native run_observed's prelude,
    the configuration load (its ConfigError), then CHANNEL_DISABLED, then
    providers.toml (`requireLaunchSettings`); pair
    `TestLaunchRefusalOrderMatchesNative`. The built-in host refuses an
    invalid file before its supervisor or storage exists (native
    `tests/pty_host.rs:1794`), a row of
    `TestInvalidProviderFileRefusesLaunchMatchesNative`. Both pass on run
    47721112069. The resume session probe reads the provider trees the child
    would see (native `with_child_overrides`: HOME when nonempty, PATH, the
    provider directory variables; `providerProbeLookup`,
    `TestResumeProbeSeesTheProviderFileTrees`). Claude's session-only Digest
    hooks already read the child environment (`AddDigestLaunchHooks` uses
    `command.Env`), so they see the file's variables.
  - [x] The reason in "session-only Digest hooks unavailable for this
    launch: <reason>; continuing with the original command." is native's
    sentence at each refusal (go-2, 12-08; no behaviour change: the launch
    goes on with the original command as before). Claude
    (`drivers/claude/digest.rs` prepare :18-136, `setup/mod.rs` PlanError
    :112-121, `setup/publication.rs` :117-119): "Invalid hook launcher.",
    "Invalid hook launch coordinates.", "The provider launch explicitly
    disables hooks.", "--setting-sources requires a UTF-8 value.",
    "Ambiguous or unknown --setting-sources selection.", "--settings
    requires UTF-8 settings.", "Multiple --settings values cannot be
    composed safely.", "The explicit settings file does not exist.",
    "Provider settings must be UTF-8 JSON.", "Launch settings exceed 1
    MiB.", and composition's "Provider settings must be valid JSON with
    unambiguous hook objects and arrays.", "A TMT hook was edited or
    duplicated; …", "Provider settings exceed the 1 MiB setup limit.",
    "This provider does not support lifecycle setup." (a switch that is on;
    one that is not a boolean is invalid settings). Go said "Claude launch
    settings cannot be composed safely" for nearly all. The order of the
    checks is native's too: an option's value is the next argument whatever
    it is, the user's settings are read before anything is validated, both
    documents' switches before the hooks, every handler and entry read
    before owned ones are counted (`TestDigestLaunchRefusalsSayNativesReason`).
    Codex (`drivers/codex/digest.rs` :52, :56): an owned-hook check that
    fails says setup's invalid-settings or edited-hook sentence; every other
    Codex refusal already was native's one sentence. Open: (a) a settings
    file that cannot be opened or read, is a symlink ("Provider settings
    <path> is a symlink to <target>; TMT will not follow or replace i…",
    `publication.rs` :104-110) or is over the limit still says Go's
    sentence; native prints the OS error or its bounded reader's text,
    not read; (b) Go only, own words: a callback that is not this build's
    executable, a credential file name as the settings path, a HOME that is
    not absolute; (c) a Codex source whose root is not an object says the Codex
    sentence (native's `sources` not read).
  - [x] Corrected 12-08 (this line used to be a divergence saying Go
    refuses with RUN_LAUNCH_FAILED): when session-only Digest hook
    preparation fails, Go does what native `run.rs` :643-655 does
    (`run_foreground.go` :94-101): it prints the one diagnostic (reason
    masked as "provider launch preparation failed" when providers.toml
    supplied the command or environment) and launches the original command
    without the hooks. The reason text is the line above.
- [x] `CLI-55` #7185 `tmt terminal ls|read` and the API's `terminal.read`
  (go-2, Phase 2; native afc79fafb1).
  - Done: `pty.ReadTerminalScreen` follows native pty/terminal.rs read: an
    id whose socket path exceeds 100 bytes is not found; Hello, one Snapshot,
    Detach and nothing else; a 1 s budget; a 1 MiB snapshot cap that fails
    whole; the snapshot applied to an empty vt100 of its size
    (`vt100.Screen.Rows` is native `rows(0, cols)`), each row sanitized and
    trimmed. `terminal.read` keeps native's faults and resource order.
    `tmt terminal ls|read` resolves a member from storage and calls the API
    in process (`api.Server.Execute`, native `api::execute`); help pages and
    the `terminal ls` completion follow native. Pairs:
    `TestAPITerminalReadMatchesNativeBytes` (live screen, refused inputs,
    unknown and closed terminals), `TestTerminalCommandRefusalsMatchNative`;
    native unit tests → `TestReadTerminalScreenOnlyHelloSnapshotDetach`
    (frames sent, oversize, exit), `TestTerminalListShowsWhatRunsAndTheReference`.
  - Named terminals: `terminal.list` rows carry `name` and `ls` prints it
    ("-" only when unnamed), with `terminal.rename`; pair
    `TestAPITerminalRenameMatchesNativeBytes` (run 47685111771).
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): Go's dial
    requires a private socket entry (0600), which native does not check.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): an Unavailable
    text from a Go network error may differ from Rust's io::Error text.

- [x] `CLI-56` #7302 an agent asks to type a line into another member's
  extra terminal (go-2, Phase 2; native cc5c6ef01b; storage is go-1's
  `ports.TerminalSendStore`).
  - Done: `tmt terminal send` checks the reference and native's line rule
    (`api.TerminalSendLine`), takes the sender only from the caller's bound
    pane (CALLER_IDENTITY_AMBIGUOUS otherwise) and calls Core in process
    (`api.Server.TerminalSend`; no wire op, as native). The owning member
    and the configured person type through the one terminal.run admission
    (`runOpsAuxiliary`); anyone else's line is an ordinary request to the
    person (`CreateTerminalSend`, native request_text). `terminalSends.list`
    and `terminalSends.answer` follow native: list settles expiry first and
    labels a terminal still under its member; Allow rechecks the owner
    (`pty.TerminalOwner`, own file; the terminal's name, else "Terminal N") and settles TERMINAL_STALE, TERMINAL_NOT_FOUND or the run refusal
    as failed. `requests.list|show` carry `terminalSend` (a pending line past
    expiry reads expired). Reply/answer refusal is go-1's storage guard.
    Tests: `TestTerminalSendLineIsOneNonblankLineOfScriptText` (native),
    `TestTerminalSendsListAndAnswerWithNothingOpen`, live pair
    `TestTerminalSendRefusalsAndAnswersMatchNativeBytes`.
    Live pair `TestTerminalSendTypedAndPendingMatchNativeBytes`: the member
    types from its own pane (human and JSON, screen shows the line); a
    second agent pane's line waits for the configured person, list and
    requests.show carry it, Allow types it (screen) and a second answer is
    not open, Deny settles another; list and show after each answer.
  - Rate and queue limits: the live pair also sends at once after a stored
    line (`TERMINAL_SEND_RATE`) and a fourth waiting line
    (`TERMINAL_SEND_QUEUE_FULL`), each stored line retried outside the window
    as native `tests/pty_host/terminal_send.rs` does. Passes on run
    47721112069. Closed.

- [ ] Go-only command for the final gap review (Ben decides; Ben 12-10, #6938): `tmt-go import-native [SOURCE] [--replace] [--json]`, in the isolated build only (`cli/import_native.go`, `storage/import_native.go`); the nativecompat build has no such command, as native has none. It copies the native store (`tmt.db`, or `tmux-team.db` when only it exists) and `hook-writes.db` from SOURCE (default: native's root rule) into the tmt-go root. No native file is ever opened with SQLite (lead decision 12-11 after go-1's review of Ben's first run, which failed with "kept changing during 5 reads" and `disk I/O error (522)` against a live 451 MB store whose hooks commit every second or two): even a `mode=ro` connection opens the WAL read-write with create, and a read without locks can be torn by a native that starts and checkpoints. Before any write, it refuses a tmt-go root that is, holds or sits inside the native root (both resolved through their deepest existing ancestors), and before `--replace` fences or checkpoints a Go file it refuses one whose file, WAL or index is a native file under another name (same device and inode: a hard link). Each database and its `-wal` are copied into a private staging directory in the tmt-go root, each from one descriptor opened `O_RDONLY|O_NOFOLLOW|O_NONBLOCK` and fstat-verified as a regular file on the inode first observed, by `fclonefileat` on Darwin or `FICLONE` on Linux from that descriptor (copy-on-write, near-instant, nothing written to the source) or else, where the volume cannot clone (such as ext4), a byte copy from it; the staged leaf must Lstat as a regular file before it is made private. A copy is kept only when every file keeps its device, inode, size, modification and change time (or stays absent), both by name and through its descriptor, from before the copy to after it, and the WAL's 32-byte header (magic, page size, checkpoint sequence, salts) is unchanged: coarse timestamps can miss a rewrite, but a WAL reset or reuse rewrites its salts and sequence, while a checkpoint without a reset leaves every frame in place, so an older database copied with the same WAL still recovers in full. A copy of one quiet instant is what a crash leaves, so SQLite opens the staged copy read-write and recovers its WAL there; `-shm` is never copied. Native keeps its stores in WAL mode, so a `-journal` beside one means native is mid-transaction outside it or the file is not native's: it is never copied and the attempt counts as moved, as does a main file that vanishes. A moved copy is discarded and repeated, up to 5 copies with a growing pause, then refuses with `the native <file> changed during each of 5 copies, as native commits; retry when native is quieter (a volume that cannot clone files copies them slowly)` or names the rollback journal; this covers a live native, an exited one, and one with no WAL alike. The store and the hook queue are copied at separate instants. Known limit: on a volume that cannot clone, a byte copy of a store of hundreds of MB outlasts the gap between native's commits (Ben's native truncate-checkpoints after nearly every commit, so the database changes as often as its WAL), and the import may not settle until native is quieter. Known residuals for the final gap review (go-1's re-review, 12-11): a Go file swapped for a hard link to a native file between the alias check and the fence, and a staged leaf replaced by a hard link inside the private 0700 staging directory, both need a racing process of the same user; a zero-length WAL plus a full commit, checkpoint and TRUNCATE inside one coarse timestamp tick goes unseen on Linux coarse-timestamp volumes only (APFS stamps are ns). The staged copy passes the schema checks, goes through the SQLite online backup API into the final file, and that file passes integrity_check and the schema checks again before it is renamed in; the staging directory is removed. Copy and SQLite I/O failures read as plain text with their cause (`could not copy the native <file>: ...`, `reading the copy of the native <file> failed with a disk I/O error (SQLite <code>): ...`). Both schemas must equal Go's exactly. `--replace` keeps the former files as `<name>.before-import-<UTC>.sqlite` and refuses a store another process holds. Its help page is its own: native's root help, which tmt-go prints verbatim, does not list it. After the copy it adopts each imported tmux binding whose pane still runs the recorded pane process and recorded agent runtime (`cli/import_native_adopt.go`, Ben 12-10 "把import native修好"): it keeps or creates the server's `@tmt-go.server-id`, moves the imported rows recorded on that server incarnation to it (`storage.RekeyImportedTmuxServer`), and publishes the `@tmt-go.agent` binding tmt-go add writes; native's `@tmt.` options are never read or written. A member whose pane is gone, whose pane or agent process changed, that runs on another host, or that has a native channel record (`channels/`, `channels/codex/`, `channels/pi/`, only Lstat'ed) is listed with its reason in `members` and stays with native. Known limit: an adopted agent's hooks still call native tmt, so its turn end, idle and Digest state update only in native; talk and reply work through tmt-go. Tests: storage `TestImportNative*` (the native root unchanged in bytes, mode and modification time with no new file, with no WAL, with a live and an exited native's WAL; a linked store or WAL, a staged copy turned into a link, overlapping roots and a hard-linked Go file refused; a rollback journal never copied; a WAL a starting native creates, a store swapped and restored, and a WAL header reset under equal stamps each repeat the copy; and `TestImportNativeCopiesAStoreItsLiveWriterKeepsCommitting` holds the first copy at the source-copy boundary until another process commits twice, so it must repeat, while that process commits and truncate-checkpoints after every commit, each checkpoint unblocked; the copy is at one generation from the accepted copy's window: a 64 MB store with a commit every few milliseconds where the volume clones, the small fixture store at native's pace of one commit a second where it cannot), cli `TestImportNativeCommandCopiesTheDefaultNativeRootAndRefusesToOverwrite` and `TestImportNativeAdoptionBindsOnlyTheLiveRecordedAgent` on private roots; the pairs `test/parity` `TestImportNativeReadsARootNativeWrote` imports a root the native binary wrote, and `TestImportNativeAdoptsTheLiveAgentsNativeLaunched` adopts a fake Codex native ran on a private tmux server, skips a closed and a respawned pane, repeats with `--replace`, and completes a tmt-go talk round trip, the native root unchanged in bytes and modification time across both imports.

### Native test mappings from merged main

- `typescript/test/native/room.test.ts` scopes direct Talk to one member and rejects outsiders without fan-out. Its historical leave/retire cases verify scoped listening, reply, result and acknowledgement without consuming another room. All run unchanged in the parity manifest. `TestRoomTalkRefusesAnUnidentifiedPaneWithoutPreparing` checks the private tmux fallback leaves no request or server marker.

- Rust `exchange_command/listen.rs` newer revisions, trailing debounce, acknowledgement and hard deadline → `TestListenTimingMatchesNativeTrailingEdgeAndDeadline`. `TestRoomDispatchRetainsReceiptAndRoomScope` pins dispatch replay, conflict, announcement, room ID and historical room listening without acknowledgements. The manifest runs the unchanged Room retirement and frozen dispatch cases in both runtimes.

- Rust `run_command/run.rs` waits on the original launcher and confirms a distinct foreground is gone before settling → `TestReapedLauncherSettlesOnlyAGoneForeground`. The Codex npm admission proof is mapped in GO2-16.

- `typescript/test/native/room.test.ts` membership, listing, ambiguity and malformed command cases run unchanged in the parity manifest. The retired UUID, idempotent retirement and still-retained membership assertions → `TestRoomRetainsRetiredUUIDWithoutResolvingItsName`. Rust `parser/tests/room.rs` dispatch argv and malformed commands → `TestRoomGrammarMatchesNative`. The Rust renderer oracle `room_command.rs::rooms_list_in_state_sections_by_name_with_short_ids` → `TestRoomListMatchesNativeStateSections`.

- `typescript/test/native/binding.test.ts` lifetime filtering, outside-tmux `ls --here` refusal and Unicode list alignment run unchanged in the parity manifest. `TestListHerePinsCallerSessionAndServerBeforeOpeningStorage` verifies the exact caller session and refuses a conflicting server claim before opening storage.

- `rust/crates/tmt-cli/src/parser/tests/messaging.rs` listener timing bounds → `TestExchangeListenValidatesNativeTimingOptions`. The manifest runs five unchanged native `exchange.test.ts` and `inbox.test.ts` cases for retired or foreign selectors, explicit offline identity, legacy flag refusal, recipient pull and acknowledgement boundaries.

- `rust/crates/tmt-cli/src/parser/tests/messaging.rs` Remote UUID pin and passthrough-option constraints → `TestTalkAdmissionMatchesNativeRemoteAndPassthroughOptions`. The manifest runs two unchanged `test/native/talk.test.ts` preflight cases for timing/config and missing recipients against both executables.
- `typescript/test/e2e/check-routing.e2e.test.ts` capture-only UUID pin, remapped name and retired UUID refusals → `TestCheckPinsCaptureToActiveUUIDBeforeHostAccess`; explicit line-count and capture-only pane routing → `TestCheckCapturesExplicitPrivatePaneWithPositionalLinePrecedence` and `TestCheckExplicitLinesStillValidatesConfigBeforeStorage`. The manifest runs three unchanged `test/native/check.test.ts` cases covering missing/inactive names, invalid config and read-only lookup misses. The explicit percent-ID C-locale case selects the default socket by one read-only pane lookup when no caller socket is supplied, then keeps capture pinned to the reported socket. `TestDirectCheckOutsideTmuxPreservesCLocaleCaptureMatchesNative` pairs the exact UTF-8 bytes and missing-pane response.

- `rust/crates/tmt-cli/src/parser/tests/setup.rs` hidden Digest callback, legacy baked argv, discover-launch and bounded worker budget assertions → `TestDigestHookGrammarMatchesNative`, `TestDigestHookGrammarRejectsInvalidSourcesAndBudgets` and `TestHiddenNamesAreReservedButAbsentFromHelp`.

- `rust/crates/tmt-cli/src/resume_command.rs::named_preset_inspection_and_clear_bypass_failed_caller_selection` and the forget assertions in `typescript/test/e2e/run-harness.e2e.test.ts` → `TestResumeNamedPresetAndForgetWithoutAHost`. The native storage-denial case `preserves human launch-state refusal and resumes normal forgotten-session lookup` → `TestResumeForgetStorageDenialLeavesDatabaseBytes`. The private tmux fixture also pins implicit preset clearing and native's nameless `--forget` dispatch.
- `rust/crates/tmt-adapters/src/runtime/launch_preset.rs` model, explicit environment and same-basename fallback assertions, plus the exec-wrapper assertions in `typescript/test/e2e/run-harness.e2e.test.ts` → `TestResumePreparationReplaysSavedSettingsWithoutChangingParent` and `TestResumeForegroundUsesSavedCodexSession/saved_exec_wrapper`. The private fixture verifies replayed argv, the exact admitted provider session, receipt-bound delivery and ended runtime state.
- `rust/crates/tmt-adapters/src/request_frame.rs` frame guidance, byte stability and sender escaping → `go/internal/output/output_test.go` coverage in `TestRequestFrameOneClosingGuidance` and `TestRequestFrameNativeSenderEscaping`.
- `rust/crates/tmt-cli/src/exchange_command/presentation.rs` incoming reply command in JSON and human presentation → `TestExchangeListAndShowProtectContentBoundaries` in `go/internal/cli/exchange_test.go`.
- `exchange_command/presentation.rs:89-94,128-137` and
  `answer_command.rs:232-248` → `TestStoredThreadAndInboxRoomJSONMatchesNative`.
  Exchange JSON reads the stored root ID as `parentRequestId`; `x show`
  formats the same bounded thread line used for delivery and keeps the ID
  when the preview expires. Inbox JSON projects the request's stored
  `roomId`. Unthreaded and roomless requests omit the optional members.
- `typescript/test/e2e/talk-completion.e2e.test.ts` receipt line and request correlation → `TestLiveTalkGetsDurableReplyFromPrivateFakeProvider` in `go/internal/cli/talk_private_test.go`, with the exact line pinned by the output frame tests.

## go-4 (install, extensions, api, mcp, digest, tick)

Retirement handoff to go-1. Digest consumption and built-in workspace revival are shipped. The handoff lines below identify the remaining work. The older Pi publication draft is backed up on `origin/go-4/pi-publication-wip` at `e2429404b55fbc82c6bd695f92f4b46f93b7e777`. Its bridge source matches the shared installer byte for byte. Continue from `poc/go`.

API help is compared byte-for-byte (after the executable-name substitution) by
`go/test/parity` → `TestHelpMatchesNative/{80,120}/api`, against the native
binary built from the same branch. Existing TypeScript assertions reused unchanged
in the initial dual-runtime native slice (3 passed on each runtime):

- `typescript/test/native/api.test.ts` checks incomplete session frames and
  incomplete/oversized one-shot input before opening storage.
- `typescript/test/native/extension-command.test.ts` checks exact external argv,
  stdin, stdout, stderr, exit status, and the callback executable.

The same three TypeScript assertions also passed with `nativecompat` and the
unmodified TypeScript harness. Dispatch-only CI run `46152837311` passed
3 native and 9 E2E cases each against Go and Rust. The unchanged Digest discovery
case in `typescript/test/native/digest-delivery.test.ts` passed separately against
both runtimes after receiving sync was added.

- [x] `CLI-31` composes MCP with the pinned saved UUID, existing exchange
  resources and the shared exact direct-dispatch writer. Private stdio oracles
  compare main Rust schemas, protocol and resource errors, and receipt
  acceptance, replay, conflict and restart recovery. The incoming resource
  and identity-race assertions map to native `tests/mcp.rs` read, answer, ack,
  rename and retirement coverage. `dispatch.show` shares the receipt projection.
- [x] Finish local API v1 operation admission, response parity,
  and remaining CLI composition.
  Closed 2026-12-07 (core-opus, tmt-go-lead agreed): native
  tmt-adapters/src/api.rs:45 OPS has 81 operations; Go dispatches all. 79
  are called by a Go test with a native arm; skills.install and
  skills.remove are paired through TS. Admission bytes for every operation:
  TestAPIAdmissionAnswersMatchNativeBytesForEveryOperation.
  typescript/test/native/api.test.ts: 25 of 25 cases on the go.yml
  allowlist. CLI composition: native main.rs:243-249 Invocation::Api and
  ApiSession (api_command.rs:106 execute, :158 execute_session) are Go
  runAPI (cli/api_entry.go) with --session, --help and --json. CLI-30's
  #7163 divergence stays open there (Ben). Operation to one pairing test
  (more exist; a full sweep can start here): `capabilities`
  TestDefaultRootCutoverMatchesNative; `changes.cursor`
  TestAPIReportsOneChangeCursorThatWritesAdvanceAndReadsLeaveAlone;
  `consumption.changes` TestAPIConsumptionChangesMatchNativeBytes;
  `consumption.history` TestAPIConsumptionRollupMatchesNativeBytes;
  `consumption.limits`
  TestConsumptionLimitsMatchesNativeWithoutOpeningStorage;
  `consumption.retired` TestAPIValidInputAnswersMatchNativeBytes;
  `digest.checklist.claim` TestAPIChecklistClaimMatchesNativeBytes;
  `digest.checklist.dueNow` TestAPIChecklistClaimMatchesNativeBytes;
  `digest.checklist.flush` TestAPIChecklistFlushLiveMatchesNativeBytes;
  `digest.checklist.history`
  TestAPICollectsContentFreeSettledChecklistEvidenceWithAnImmutableMonotonicCursor;
  `digest.checklist.read` TestAPIValidInputAnswersMatchNativeBytes;
  `digest.checklist.settle`
  TestAPICollectsContentFreeSettledChecklistEvidenceWithAnImmutableMonotonicCursor;
  `digest.policy.clear` TestAPIValidInputAnswersMatchNativeBytes;
  `digest.policy.set` TestAPIChecklistClaimMatchesNativeBytes;
  `digest.policy.show` TestAPIValidInputAnswersMatchNativeBytes;
  `digest.receiving.sync` TestAPIWakeStepLiveMatchesNativeBytes;
  `digest.stats.show` TestAPIValidInputAnswersMatchNativeBytes;
  `digest.wake.step` TestAPIWakeStepLiveMatchesNativeBytes;
  `digest.wakeTurns` TestAPIWakeTurnsMatchNativeBytes; `dispatch.create`
  TestAPIRequestAnswersMatchNativeBytes; `dispatch.show`
  TestMCPCLIDirectDispatchMatchesMainRustAndRecoversOneAcceptance;
  `drivers.models` TestAPIValidInputAnswersMatchNativeBytes;
  `extensions.uses` TestAPIValidInputAnswersMatchNativeBytes; `forms.answer`
  TestAPIValidInputAnswersMatchNativeBytes; `forms.list`
  TestPrivateAgyStartupMatchesNative; `identities.status`
  TestAPIIdentitiesStatusMatchesNativeBytes; `identity.meta.apply`
  TestAPIValidInputAnswersMatchNativeBytes; `identity.remove`
  TestAPIRemoveKeptBuiltinMemberMatchesNative; `identity.rename`
  TestAPIValidInputAnswersMatchNativeBytes; `identity.stop`
  TestAPIMemberShellAndStopMatchNativeBytes; `identityHooks.ack`
  TestAPIValidInputAnswersMatchNativeBytes; `identityHooks.attempt`
  TestAPIValidInputAnswersMatchNativeBytes; `identityHooks.pending`
  TestAPIValidInputAnswersMatchNativeBytes; `identityHooks.register`
  TestAPIValidInputAnswersMatchNativeBytes; `keptReplies.add`
  TestAPIKeptReplyAddMatchesNativeBytes; `keptReplies.list`
  TestAPIKeptRepliesMatchNativeBytes; `keptReplies.remove`
  TestAPIKeptRepliesMatchNativeBytes; `keptReplies.show`
  TestAPIKeptRepliesMatchNativeBytes; `notes.read`
  TestAPIReadsOnlySavedIdentityNotebooksWithoutCreatingMissingFiles;
  `orchestration.job.run` TestAPIJobRunMatchesNativeBytes;
  `orchestration.read` TestAPIOrchestrationConfigWritesMatchNativeBytes;
  `orchestration.write` TestTalkResumePreviewApplyMatchesNative;
  `pane.screen`
  TestAPINamesAMissingIdentityOrPaneForPaneScreenAndChangesNothing;
  `references.resolve` TestArrayInputIsRefusedForEveryOperation;
  `requests.ack` TestAPIValidInputAnswersMatchNativeBytes; `requests.list`
  TestAPIRequestAnswersMatchNativeBytes; `requests.sendNow`
  TestAPIValidInputAnswersMatchNativeBytes; `requests.show`
  TestAPIRequestAnswersMatchNativeBytes; `responses.recent`
  TestAPIRepliedRequestAnswersMatchNativeBytes; `responses.timeline`
  TestAPITimelineEntriesMatchNativeBytes; `rooms.retire`
  TestAPIRetainedRoomAnswersMatchNativeBytes; `rooms.roster`
  TestAPIRetainedRoomAnswersMatchNativeBytes; `rooms.write`
  TestAPIRetainedRoomAnswersMatchNativeBytes; `shell.run`
  TestCommandDirectoryWireMatchesNative; `skills.install` TS api.test.ts
  :637-638; `skills.list` TestAPIValidInputAnswersMatchNativeBytes;
  `skills.remove` TS api.test.ts :639; `storage.root`
  TestAdapterCommandEntry; `terminal.close`
  TestAPITerminalReadMatchesNativeBytes; `terminal.command.keep`
  TestAPISavedTerminalCommandsMatchNativeBytes; `terminal.command.run`
  TestAPISavedTerminalCommandsMatchNativeBytes; `terminal.command.target`
  TestCommandDirectoryWireMatchesNative; `terminal.list`
  TestAPIMemberTerminalsMatchNativeBytes; `terminal.open`
  TestAPITerminalReadMatchesNativeBytes; `terminal.read`
  TestAPITerminalReadMatchesNativeBytes; `terminal.relaunch`
  TestAPIOfflineRelaunchMatchesNativeBytes; `terminal.rename`
  TestAPITerminalRenameMatchesNativeBytes; `terminal.resume`
  TestAPIMemberTerminalCommandsMatchNativeBytes; `terminal.run`
  TestAPITerminalReadMatchesNativeBytes; `terminal.saved.get`
  TestAPISavedTerminalCommandsMatchNativeBytes; `terminal.saved.list`
  TestArrayInputIsRefusedForEveryOperation; `terminal.saved.move`
  TestAPISavedTerminalCommandsMatchNativeBytes; `terminal.saved.openShell`
  TestAPISavedTerminalCommandsMatchNativeBytes; `terminal.saved.remove`
  TestAPISavedTerminalCommandsMatchNativeBytes; `terminal.stream`
  TestAPIMemberTerminalsMatchNativeBytes; `terminalSends.answer`
  TestTerminalSendTypedAndPendingMatchNativeBytes; `terminalSends.list`
  TestTerminalSendTypedAndPendingMatchNativeBytes; `tick.status`
  TestNonObjectInputAnswersMatchNativeBytes; `user.identity`
  TestAPIKeptRepliesMatchNativeBytes; `user.person`
  TestAPIValidInputAnswersMatchNativeBytes; `workspace.capture`
  TestWorkspaceCodecRoundTripsMainRustPublication.
  Native-pair audit (go-3, 2026-12-05). Method: native api.rs lists 75
  operations. An operation counts as paired when a Go test with a native
  arm (TMT_GO_PARITY_NATIVE, forEachAPIRuntime or forEachLiveAPIRuntime)
  calls it, excluding capability-list membership checks, or when a
  typescript-parity allowlist case calls it. Being paired means some
  input is compared, not every branch. 71 are paired: skills.install and
  skills.remove through three TS cases, and orchestration.job.run through
  `TestAPIJobRunMatchesNativeBytes` (an unbound owner: refusals, a manual
  run and its replay, a routine slot and its repeat, a paused job). Not
  paired yet (Digest, go-1's area: a divergence found here goes to go-1):
  digest.checklist.claim is paired by `TestAPIChecklistClaimMatchesNativeBytes`,
    seeded only through the API (digest.policy.set, dispatch.create,
    digest.checklist.dueNow): an invalid opportunity, a turn_boundary claim,
    the due mark, then turn_boundary again, its repeat, and idle.
    Done, for go-1 (Digest), under tmt-go-lead's mandate: a Digest paste
    now closes like native. Items render with output.RequestWithReply,
    one SharedClosingGuidance follows the last replyable item after a
    blank line, and the fitting budget counts that line. A single live
    delivery keeps output.ClosingGuidance.
  - [x] digest.checklist.flush. Storage-only rows are paired by
    `TestAPIChecklistFlushOfflineMatchesNativeBytes`: a null and an omitted
    whenBusy, an unknown identity, and false and true before and after the
    due mark on an unbound member. The live row is
    `TestAPIChecklistFlushLiveMatchesNativeBytes` (whenBusy false then true
    for the live member Peer, whose pane runs cat; it compares each answer
    and what reached the pane). Green on both arms in hosted CI
    (native-pairs, runs 47730705439 and 47736578170). Flush loads delivery
    settings before storage opens like native api.rs:816-834
    (`TestAPIChecklistFlushBrokenConfigMatchesNativeBytes`: CONFIG_ERROR, no
    database) and waits the uncapped configured paste-enter delay before
    each submit (`TestAPIChecklistFlushLivePasteDelayMatchesNative`). The unmanaged tmux branch takes one guarded full checklist for
    an exact current binding with no runtime or provider evidence, following
    native `api/digest.rs:375–395` and `digest.rs:969–987`. The live pair pins
    first delivery and no repeat; the offline and recorded-runtime controls
    keep the claim gate closed.
  - [x] digest.wake.step. Storage-only rows are paired by
    `TestAPIWakeStepOfflineMatchesNativeBytes`: the budget and limit
    bounds, a fractional budget and an unknown field, an empty world, and a
    due held request for an unbound member. The live row is
    `TestAPIWakeStepLiveMatchesNativeBytes` (two steps with a held, due
    request for the live member Peer, whose pane runs cat; it compares each
    answer and what reached the pane). Green on both arms in hosted CI
    (native-pairs, runs 47730705439 and 47736578170). Like claim, it runs
    with no paste-enter delay, as native loads no settings for it.
  TypeScript parity audit (go-3, 2026-12-05). typescript-parity runs 132
  allowlisted cases on both runtimes. Matching the allowlist against the
  it()/test() titles of typescript/test/native and test/e2e (772 titles;
  dynamic titles may not match) leaves 655 cases not run on Go. Grouped by
  area, with owner and size; a reason per case still needs triage, so treat
  each group's reason as the area's, not the case's:
  - Ops board and focus (the tmt-ops product; confirm whether Go Core owns
    these before porting): 111 cases; owner TUI/ops owner, to confirm; size
    L. Files: ops 82, ops(e2e) 21, focus(e2e) 5, focus 2, ops-reminder(e2e)
    1.
  - Channels: Claude and Codex enrollment, inspect, recover (CLI-23,
    CLI-24): 53 cases; owner channel owner, to confirm; size L. Files:
    claude-channel(e2e) 31, codex-channel(e2e) 22.
  - Install, setup, uninstall, extensions, Herdr, skill refresh (CLI-36..41,
    CLI-48): 108 cases; owner go-3; size M-L; Go-native pairs cover much of
    it since 12-05. Files: extension-install 18, setup 15, installation 14,
    native-installation 11, setup-guided 8, uninstall 7,
    executable-selection(e2e) 7, extension-command 5, extension-hooks 5,
    herdr 3, database-rename 2, extension-upgrade-proof 2,
    legacy-extension-skills 2, skill-refresh 2, driver-consent(e2e) 2,
    extension-context(e2e) 2, extension-upgrade-notice(e2e) 2,
    extension-api(e2e) 1.
    Install-area gaps (go-3/install-gaps): ported with their TS cases as
    acceptance tests: install --dir usage errors, hidden subcommand
    suggestions, the skill refresh worker's operand refusal, and the
    former-name Core database (#2292). skill-refresh.test.ts's 'refreshes
    bundled names over occupied entries' is on the Go allowlist since 12-07
    (CLI-37: the merged build republishes like native).
    setup.test.ts's stalled probe is caller-host discovery (native runs PATH
    tmux by ancestry when TMUX is unset), routed to go-2.
    First pass (go-3/ts-allow-install, run 47422460658): 60 of the 73
    candidates run on Go; 13 stay out. Seven fail on native too because
    the parity image lacks a fixture: extension-upgrade-proof's argv case
    needs examples/recording-cli-fixture, and six uninstall cases need the
    tmt-driver-herdr binary beside tmt. Six are Go gaps, each to port: the
    database-rename case (Go creates an empty database beside the former
    basename, #2292), extension-command's hidden-suggestion hint, the
    installation case's USAGE_ERROR for unknown providers and --dir
    conflicts (Go answers ERROR), setup's stalled probe and its descendant
    (CLI-36's consented hook boundary), and skill-refresh's two cases
    (managed skill refresh). extension-command's exec failure was a gap
    too and is fixed: Go now reports native's "Could not execute
    extension '<path>': <io error>" line. Second pass: 35 expanded it.each
    names and 9 Core candidates. Four it.each templates stay out, known
    blocked: setup's stderr TTY consent rows (a terminal), driver-consent's
    declining rows (driver approval, CLI-42, go-1), and installation's
    explicit install for each of 8 providers (held back in triage; its
    blocker is not yet confirmed, so run it alone before adding it).
    extension-install.test.ts and setup-guided.test.ts are off the Go
    allowlist for now (run 47436719459 failed both suites identically on
    native and Go): their beforeAll builds release fixtures from
    rust/target/debug/tmt-colab, which the parity image
    (typescript/test/e2e/Dockerfile) never builds; earlier runs loaded only
    because the cached target dir happened to hold it. They return once the
    e2e image builds tmt-colab (reported to the e2e squad).
    Third pass (run 47439951661): 8 more leave the allowlist. setup's
    'guided setup publishes beyond 32 backups' fails on native too (the
    image lacks rust/target/debug/tmt-digest). setup's three 'refuses <kind>
    Claude settings symlinks' rows are fixed and back: a Claude settings
    file that is itself a link is now refused with native read_settings's
    text before the linked-path checks. legacy-extension-skills' two
    dangling rows are back too: run 47439951661 ran on f0f76e12d2, before
    cli39's uninstall port (e81fe49247), where Go's uninstall removed and
    kept nothing. Still out, a Go gap: extension-context's two e2e rows (the
    fixture never records a ctxfix call on Go).
  - Digest, reply batching, talk completion and attention (CLI-20, CLI-49):
    49 cases; owner go-1; size M. Files: digest-delivery 16, reply-batching
    12, talk-completion(e2e) 10, exchange-attention(e2e) 7,
    talk-interruption 2, completion(e2e) 1, reply-child-lifecycle(e2e) 1.
  - Bindings, hosts, tmux adapter, callers, sessions, run harness: 111
    cases; owner go-2; size L. Files: pane-badge(e2e) 15,
    binding-reconciliation(e2e) 10, run-harness(e2e) 9, tmux-adapter(e2e) 8,
    binding 6, multi-server(e2e) 6, session-routing(e2e) 6,
    caller-context(e2e) 5, hand-resume(e2e) 5, smoke(e2e) 5,
    direct-session(e2e) 4, publication-race(e2e) 4, transport-safety(e2e) 4,
    capture-limits(e2e) 3, runtime-caller(e2e) 3, tmux-trace(e2e) 3,
    transport-adapter(e2e) 3, caller-pane-budget 2, grouped-session(e2e) 2,
    nested-host-hooks(e2e) 2, preamble-lifecycle(e2e) 2, caller-isolation 1,
    driver-switch(e2e) 1, large-session(e2e) 1, performance-baseline(e2e) 1.
  - Provider hooks: activity, usage, Claude, Codex: 12 cases; owner go-1
    (hooks); size M. Files: codex-hooks(e2e) 4, activity-hooks(e2e) 3,
    usage-hooks(e2e) 3, claude-hooks(e2e) 2.
  - Core: identity, profile, notes, config, storage, responses, CLI errors,
    check, discovery, exchange, inbox, rooms, talk, remote, workspace: 211
    cases; owner per area; triage first; size M-L. Files: config 28,
    identity 16, response 15, cli 14, storage 14, identity-lifecycle(e2e) 9,
    profile 8, check-routing(e2e) 8, durable-talk(e2e) 8, notes 7,
    remote-operations(e2e) 7, discovery(e2e) 6, workspace-snapshot(e2e) 6,
    storage-denial 4, profile-binding(e2e) 4, role-lifecycle(e2e) 4,
    discovery 3, exchange 3, inbox 3, cli-errors(e2e) 3,
    request-context(e2e) 3, request-state(e2e) 3, retired-commands(e2e) 3,
    routing(e2e) 3, identity-context 2, identity-status 2, storage-fixture
    2, command-options(e2e) 2, identity-rename(e2e) 2, notes-path(e2e) 2,
    rooms(e2e) 2, answer 1, check 1, room 1, change-cursor(e2e) 1,
    durable-identity(e2e) 1, exchange-retention(e2e) 1,
    exchange-watermarks(e2e) 1, identity-context-requests(e2e) 1,
    identity-context(e2e) 1, identity-retention(e2e) 1, identity-status(e2e)
    1, recent-responses(e2e) 1, remote-recovery(e2e) 1,
    response-integrity(e2e) 1, skill-reminder(e2e) 1.
  - go-2 area triage, case by case (bindings, hosts, tmux
    adapter, callers, sessions, run harness; go-2, 2026-12-05, read-only).
    Matching the go.yml typescript-parity allowlist against the it()/test()
    titles of the area's 25 files leaves 96 cases (the audit's 111 counted
    before later allowlist additions). Lines are each case's it() title line. Each case was read for what it drives
    and which seams it needs; a candidate still has to pass an allowlist trial
    run on both runtimes before it is listed.
    - Covered by a Go-native pair (1): binding:383 (malformed guarded
      selectors refused in the parser) is
      `TestGuardedAddValidatesSelectorsBeforeAdmission`.
    - Blocked (12):
      - tmux-adapter:28, :73, :105, :182, :271, :359 and
        transport-adapter:132 run the Docker-built native adapter probe
        (TMT_TEST_TMUX_PROBE) as TMT_TEST_CLI: they test the Rust tmux adapter
        crate, not the CLI. Go's counterpart is `internal/adapters/tmux`'s own
        tests; never allowlistable.
      - run-harness:935 and :1112 gate SQLite's close checkpoint lock with an
        LD_PRELOAD fcntl interposer (fixtures/sqlite-close-gate.c); Go is
        CGO-free and calls fcntl directly, so the gate never holds. These
        need a Go-native pair with its own seam.
      - (unblocked) binding-reconciliation:409 and :143 assert native
        abandon_creation and the create-before-observe order; ported as
        settleCreation (GO1-03) and allowlisted.
      - performance-baseline:270 and large-session:113 assert native timing
        and tmux fan-out budgets. Decided (Ben, 2026-12-06): Go must match
        native call counts, so both become required allowlist cases
        (performance-baseline also needs TMT_PERFORMANCE_BASELINE=1 in the
        typescript-parity job). Area: Core.
    - Test technique for final gap review: exchange-attention.e2e.test.ts
      :507, :692 and :757 probe the process leader's native poll wait
      (exchange_command/listen.rs:212, interrupt.rs:137). Go parks a goroutine,
      so the leader cannot be required to sit in poll without OS-thread
      pinning. `TestExchangeListenerLifecycleMatchesNative` checks late queue
      wake, interrupt without mutation and exact identity retirement on both
      arms using the owned listener's open private database as readiness.
      That readiness comes before the listener resolves its name, and the
      window cannot be closed from outside: between its open and its
      answer the listener only reads on both arms (it writes no row,
      prints nothing and has no trace switch), so a retirement written in
      the window binds it to the same-named replacement. The retire case
      detects it instead: a listener silent for 2 s is sent one request
      for the replacement, and only a page that names the replacement is
      the race, logged as `readiness race, attempt n of 3` and run again
      in a fresh world; three in a row fail with the pages printed, as a
      listener that follows the name would on every attempt.
      The sender-interrupt row (:545) has the same test-technique limit:
      :568-574 also requires the process leader to sleep in poll after the
      durable attempt is queued. Native talk_command/observation.rs:77
      reaches interrupt.rs:137, while Go talk.go:678-731 uses a timer and
      context cancellation. The row passed on native and timed out before
      SIGINT on Go in 47784903310 and 47786165675. It remains unselected;
      the other three exchange-attention selections passed on both arms.
    - [x] Startup SIGINT for Go `talk` and `send-now`.
      Foreground Talk lets Open and preparation finish before honoring a
      pending interrupt at the existing pre-send wait. Detached Talk leaves
      SIGINT at its default disposition (`talk_command.rs`:665–676,797–814
      and `talk_command/preparation.rs`:189–208). Send Now leaves SIGINT
      at its default disposition through Open (`main.rs`:685–689 and
      `send_now_command.rs`:80–104). The private SQLite barrier pairs
      exercise startup on both arms.
    - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): Send Now SIGINT after Open differs deliberately in this slice.
      Native still uses default termination through release, claim, capture,
      delivery, settlement and close (`send_now_command.rs`:105–121,
      adapter `send_now.rs`:29–49, `delivery.rs`:206–260). Go retains
      cancellable delivery and independent, bounded wake settlement
      (`request_dispatch.go`, `send_now.go`:52–103,149–226).
      Owner: core-codex. Review post-Open effect boundaries before changing
      that policy.
    - Harness self-tests, binary-neutral (6): smoke:143,
      multi-server:81, publication-race:390, binding-reconciliation:123,
      tmux-trace:7 and tmux-trace:58 exercise the E2E fixture (cleanup after a
      throw, barrier failure, foreign-socket refusal). They are cheap to list
      and give no Go signal.
    - Allowlist candidates, Go has the behavior (47): binding:76, :105,
      :287, :366, :401; smoke:13, :76, :100, :125; caller-context:180, :268,
      :325, :370; caller-pane-budget:76, :91; caller-isolation:8 (it borrows the
      native runtime-caller example only as a process shape);
      multi-server:91, :320, :349, :430; binding-reconciliation:143, :173,
      :229, :269, :546, :566; publication-race:164, :286, :350 (barriers sit in
      the tmux wrapper, binary-neutral); capture-limits:7, :25, :46;
      session-routing:254, :301, :364, :412; transport-safety:62, :122, :225,
      :263; preamble-lifecycle:108, :258; grouped-session:302, :339;
      nested-host-hooks:101, :119; direct-session:146.
    - Pane-badge parity selects 13 unchanged rows. The denial cases remain
      recorded under CLI-06. The ownerless Claude startup and named tmux
      recovery row (`:184`) requires the initial session key, a proved new
      runtime, and the quiet post-commit badge refresh. Other hosts, providers,
      direct/passthrough talk and ended-without-replacement settlement remain
      outside the Go talk recovery slice.
    - Hand-resume selects the 32 unchanged tmux and external rows parked in
      `6e4f159701`. The ownerless tmux Claude and Codex fresh starts share
      initial-key admission before their existing startup observations.
      The hosted matrix also checks the distinct resumed and external paths.
    - Other allowlist candidates that need a check first: run-harness:144,
      :300, :416, :620, :658, :841, :1201 (job control, wrapper resume and
      preset; :658's collision message is paired by
      `TestRunCommandSelectionMatchesNative`, not its launch),
      runtime-caller:41, :122 and driver-switch:16.
    Trial (go-2/ts-allow-binding, typescript-parity run 47424134459): 37 of
    the 53 passed on Go, native clean. Of the 16 Go failures:
    - Ported and green on the rerun (run 47432837783): smoke:13 (bare
      --version), transport-safety:62 (native set-buffer staging and literal
      fallback), publication-race:350 (native marker-clear wording). With the
      first run's 37, 40 cases stay in the allowlist.
    - binding-reconciliation:143 (native keeps the offline temporary Bob
      its creation left after observe_for_binding refused) is ported with
      the abandon_creation item above and allowlisted again.
    - Removed from the allowlist after the rerun, still failing on Go; each
      is a port item, not a skip (failure, then tentative cause):
      - binding-reconciliation:229: `ls` makes 2 list-panes calls, native 1;
        Go's listPaneDetails reads all panes again, native takes details from
        its one scoped query.
      - caller-context:268 and :325: ported 12-10. `role` with a stale,
        aliased or foreign caller answered PANE_NOT_FOUND where native's
        `identity_context::required` answers IDENTITY_REQUIRED; it now
        selects through `selectRequiredIdentity`
        (`TestRoleWithAnUnresolvedCallerRequiresAnIdentity`). Both selected.
      - transport-safety:122 and :263: the uncertain paste or submit error
        object differs from native's (`{code: 1, json: {error}}` shape).
      - direct-session:146: times out waiting for the output-first provider
        exit; Go does not flush the user result before its optional probe.
      - grouped-session:302 and :339: no caller row; grouped-session and
        linked-window caller evidence is not deduplicated like native.
      - nested-host-hooks:101 (the hook prints no JSON for tmux inside an
        external pane) and :119 (an unanswering external driver is not
        refused).
      - preamble-lifecycle:258: the mock agent never sees the expected
        request; causal preambles for named and bound targets differ.
      - session-routing:301: TIMEOUT recovering a fresh plain runtime after
        an ended shell.
    - Removed by the lead after run 47440331209 (the 8 test/native cases
      ran for the first time once moved to the native list; 5 still fail on
      Go only, native arms clean):
      - binding:94 'runs pane preflight before malformed config or invalid
        names': 'add %99 bad --json' exits 1, native 3 (pane preflight
        before config/name validation).
      - binding:112 'reports the legacy add order before probing or opening
        storage': the error document differs.
      - caller-isolation 'isolates inherited shared-runtime ancestry while a
        direct CLI remains fenced': Go IDENTITY_REQUIRED, native
        CALLER_IDENTITY_AMBIGUOUS.
      - caller-pane-budget x2: a slow tmux gives Go RECONCILIATION_FAILED
        'Could not verify the identity binding', native waits, then reports
        'did not answer within 5 s'.
      **Handoff (go-2 park, 12-05 08:30 JST):** land b187509e56 (run
      47440331209). Next: the 12 removed cases above, transport-safety:122
      and :263 first (delivery safety), each re-added once green; then the
      hook caller with no TMUX (native Host::for_verified_caller runs PATH
      tmux for the caller pane by ancestry, then fails open; Go starts no
      probe); watch macOS TestCodexSessionStartContextMatchesNative (first
      start hook empty: wait on the committed binding, never a sleep).
  Native `api_command.rs::call` fences an open session even on invalid envelopes, and `api.rs::Session::run` fences immediately after opening storage. `TestOpenAPISessionFencesObservedSchemaAdvance` pins stale precedence for malformed, unsupported-version and invalid model input. `TestAPISessionStopsOnMalformedFrameAfterSchemaAdvance` pairs Go and native through framed stdio on private databases, requiring one stale response and session closure before the pipelined frame.
  **Handoff — API v1:** Stdio, typed operations, schema fencing and lifecycle delivery are wired. Continue the operation-specific admission and response audit against native Rust.
- [x] Port `consumption.limits` and `consumption.changes`.
  Storage-free `consumption.limits` mirrors `claude/allowance.rs::accounts` and `api/consumption.rs::limits`: 8 KiB push and 1 MiB selected-cache no-follow reads, only account UUID metadata (never credentials), opaque key, cache ties and expired/known reasons. `TestConsumptionLimitsMatchesNativeWithoutOpeningStorage` pairs both sources and proves no SQLite open; the selected-file fixture covers links, oversize and no fallback.
  `consumption.changes` uses `UsageChangesReader` (native sampler stamp,
  cursor reset, 32/33 and retirement fixture), reuses the same display and
  history evidence, and preserves cursor order. `TestConsumptionChangesMatchesNativeCursorAndResumeProjection`
  pairs main Rust on deltas, display values and resets. The admission fixture
  pins the 0–3 window, max bucket and worst-case 32-identity response bounds.
- [x] Complete live Digest claim, flush and wake parity, and pass the
  configured paste-enter delay through CLI composition.
  **Handoff — Digest delivery:** Claims, receiving and wake exist under `api/digest*.go`. Live flush and wake.step are paired green; the configured paste-enter delay reaches API flush (only flush, as native).
  The shared thread-root frame is measured before sealing, with
  the native whole-first-item Stop bound. The retained and ID-only lines and
  one-receipt assertion map to `storage/digest_hook.rs` in the Rust adapter.
  Receiving publication and unchanged-cursor CAS map to
  `storage/orchestration/receiving.rs`.
  The job scan maps the six native cases in
  `rust/crates/tmt-adapters/src/tick/schedule/tests.rs`: subminute and finite
  windows, five-minute gap cap, uncertainty suppression, held-slot spacing,
  accepted versus recovered counts, and shared minute admission. The clock
  owns the lease and schema fences before each page and child call. The finite
  and foreground CLI share that lease, heartbeat and minute gate. Clock tests
  inject time to check rollback, joined child lifetimes, and no new child
  after unconfirmed cleanup. The read-only lease and durable slot assertions in
  `rust/crates/tmt-cli/tests/orchestration/tick.rs` map to
  `TestTickStatusReadsClockWithoutOpeningCoreDatabase`,
  `TestTickCompetingClockLeavesHolderAndCoreDatabaseUntouched` and
  `TestClockAdmitsScheduledSlotAndReleasesOnCancellation`. Digest uses the
  scoped companion invocation.
  Evidence (core-opus, 12-07): live flush and wake.step pairs green on both
  arms (runs 47730705439, 47736578170, 47742486722); live claim is the
  provider-hook pairs (Claude, Codex and Agy Digest continuation,
  TestDigestWakePromptExpandsVerifiedChecklistMatchesNative,
  TestDigestClosingAndQueuedWakeBoundaryMatchesNative, the held built-in
  check) plus TestAPIChecklistClaimMatchesNativeBytes; every native
  paste_enter_delay_ms read is matched (uncapped: check, talk, CLI
  send-now, API flush; 500 ms cap: dispatch wake, API send-now, MCP direct,
  job send).
- [x] Port the native finite user timer preview, status, install and remove.
  `TestTickTimerPreviewMatchesNative` compares generated manifests and units
  against the guarded native preview. Private managers pin the exact launchd
  and systemd call order, consent refusal, no-follow ownership, lock contention,
  and preservation after manager failure or an edit during stop.
  The isolated Go flavor sets `TMT_GO_HOME` in generated units.
- [x] Port lifecycle-hook enable, disable and delivery with executable verification
  and bounded context contributions.
  - Enable and settings refusals are paired in
    `TestExtensionHooksConsentMatchesNativeWithPrivateExecutable` (native
    `adapters/src/extension_hooks.rs`): a group-writable executable and a
    world-writable directory (`:292`), a wrong protocol line and an unknown
    capability set (`:314-348`), a probe past its one-second deadline (`:80`,
    #2352: retryable, never incompatible), a disable that changes nothing
    (`:200`), a consent file others can read (`:176`) and invalid settings
    (`:142`). Run 47787825359 passed these rows on both arms; its only reds
    were the `TestIndependentClaudeStopMatchesNative` baseline and a trace
    mask in an unrelated history test (fixed, 93ca82fd99). Staying Go-only
    units: lock contention and concurrent enable/disable
    (`TestConsentUpdateUsesNativeLockAndWithdrawsOnlyTheNamedHook`), unsafe
    lock or staging entries
    (`TestConsentUpdateRefusesWrongModeAndForeignStaging`), the capability
    grammar (`TestCapabilitiesAreAVersionedTokenSet`) and summary bounds
    (`TestExtensionContextSummaryStrictShapeAndScalarLimit`).
  - Go storage mirrors native `extension_hooks.rs::CAPTURE_SQL`
    and `collect` on the pinned write connection. The opted-in sink runs
    after commit and connection release. `TestLifecycleCaptureEmitsOnlyCommittedTypedEvidence`
    maps `capture_records_only_committed_typed_evidence` and pins rollback,
    reentrant reads and suppression for nested opens.
    `TestLifecycleCaptureTrialBackupGatesCommit` pins trial admission order.
  - `TestExtensionHookDeliveryFollowsFramedRoomResponse` exercises
    `api --session` with one `rooms.write`. The observer must see the complete
    response, read the committed room, and receive one typed `room.created`
    event. Its output must not leak into the API streams. The native-pair
    check is hosted.
  **Handoff — lifecycle hooks:** `adapters/exthooks/consent.go` reads bounded native consent without creating state and checks owned executable fingerprints. `adapters/exthooks/probe.go` negotiates the bounded native `extension_hooks::probe` protocol and pins observed executable bytes. `TestCapabilitiesAreAVersionedTokenSet` mirrors Rust `capabilities_are_a_versioned_token_set` 1:1. Enable/disable use native `Document::update` directory-identity lock under `document-locks`, reserved staging and 0600 consent. CLI `extension hooks enable/disable/ls` matches main Rust with private fake hooks (`TestExtensionHooksConsentMatchesNativeWithPrivateExecutable` compares replies and consent bytes, excluding the real-time timestamp). Observer transport in `adapters/exthooks/observers.go` re-verifies the executable and skips inherited markers. Native `process::communicate` applies independent 1024-byte probe caps per stream; `deliver_pending` caps each stream by the remaining 4096-byte batch budget, then charges completed bytes from both streams. CLI `main::run` and API `api_command::serve_session` order now deliver committed batches after output. `TestExtensionHookDeliverySeesCommittedWriteAndSuppressesNestedWrite` pairs Go and main Rust on a private hook, verifying committed visibility, nested write suppression, and unchanged stdout, stderr, and status. Bounded context contributions now reach verified `whoami --context` through the same consent and executable owners. Provider startup and prompt context landed under CLI-13 (fd95a51ee9).
- [x] Port `orch talks resume` and the `talks.resume` orchestration write.
  Native `orchestration/write.rs::resume_preview` and `request/service/lifecycle.rs::resume_pair` map to
  `TestTalkResumePreviewApplyMatchesNative` and `TestTalkResumeMatchesNativeHeldSetAndRollsBack`.
  The native API oracle uses the Go preview's exact digest on a private copy of the fixture.
  Both writers preserve expired holds and reset the pair window even on an empty release.
- [x] Port `orch route allow` and the `route.allow` orchestration write.
  `OrchConfigWriter` mirrors native `storage/orchestration/write.rs::update_orchestration`.
  Core applies the ordered grant candidate, and the adapter recomputes the native
  preview digest and expiry under that writer. `TestRouteAllowPreviewApplyMatchesNative`
  covers the hidden base-setting fence, changed and no-op publication, and native rows.
- [x] Qualify scheduled execution through the tick with the unchanged Ops companion scenarios.
  [Run 47695338445](https://github.com/tmt-ninja/tmt/actions/runs/47695338445)
  passed the scheduled-slot replay and cron ownership/retirement cases on both
  arms. The Ops slot case submits `orchestration.job.run` directly and checks one
  durable request and one peer wake across replays.
  `TestPrivateTickForegroundReceiptAndCancellationMatchNative` covers the real
  clock in the nativecompat suite with the Rust oracle enabled
  ([run 47700204309](https://github.com/tmt-ninja/tmt/actions/runs/47700204309)).
  It checks the non-manual slot and canonical receipt, competing-clock refusal,
  and clean cancellation with lease release on both runtimes.
  **Handoff — talk and orchestration:** Reads, talk resume, route grants, and canonical manual job acceptance are wired.
  Apply remaining configuration mutations through the same writer as their CLI and API surfaces are ported.
  The manual CLI and job-run API share canonical admission and an advisory
  wake after a fresh queued acceptance. Receipt recovery never wakes again.
  Sticky pause, held-slot retention, exact automation and unchanged recipient
  attention map to `manual_send_is_one_canonical_automated_request_without_resuming_or_consuming_hold`
  in `rust/crates/tmt-cli/tests/orchestration/jobs.rs` and the native dispatch
  wake tests. The live fixture uses a private socket and fake-only PATH.
  Frozen job adoption uses an explicit bounded file, exact source digest and an
  immutable receipt. Preview opens no database. The large exact message,
  receipt recovery and linked-source refusal map to
  `frozen_file_preview_is_read_only_and_adoption_receipt_recovers_exact_large_source`
  and `adoption_refuses_linked_or_oversized_sources_before_opening_storage` in
  `rust/crates/tmt-cli/tests/orchestration/jobs.rs`.
  Job configuration writes use one preview digest and exact-row CAS fence in
  the API and CLI. The preview-only cursor, exact message, sticky pause,
  no-follow file and nonreused display-number assertions map to
  `job_help_preview_exact_message_and_cli_api_reads_are_causal` and
  `cli_pause_reassign_resume_remove_preserves_sticky_pause_and_non_reused_ids`
  in `rust/crates/tmt-cli/tests/orchestration/jobs.rs`. The unchanged Ops
  manual-send scenarios still need execution.
  The talks and routes reads share the policy snapshot and sending rules between
  API and CLI. The present-count and timed-rule assertions map to
  `the_limit_holds_both_directions_and_resume_restarts_the_window` and
  `routes_at_a_chosen_time_follow_that_time_s_rule_and_grants` in
  `rust/crates/tmt-adapters/src/storage/requests/service_tests/talk_limits.rs`.
  API and CLI job reads share the cursor, schedule and recorded run projection.
  Exact definition bytes, CLI/API list equality and unchanged cursors map to
  `job_help_preview_exact_message_and_cli_api_reads_are_causal` in
  `rust/crates/tmt-cli/tests/orchestration/jobs.rs`. The TypeScript Ops
  scenarios that read jobs also require job writes and companion integration.
  Plan list/show share the API projection and port exact selector and
  UUID-shaped name assertions from `plan_filters_keep_competing_effects_and_uuid_selection_never_falls_back_to_names`
  in `rust/crates/tmt-cli/tests/orchestration.rs`. Overview uses one effective
  resolver and preserves member selection and plan sources. Gap, fold, and
  half-hour range assertions map to the native `orchestration/calendar.rs`
  tests. Digest storage uses the same resolver. Preview and its unchanged
  cursor and malformed candidate cases map to
  `preview_is_in_memory_and_bad_candidate_or_future_schema_preserves_state`
  in the native CLI tests.
  Why shares its JSON projection between the API and CLI. Its paging,
  uncertainty and unchanged change-cursor assertions map to `why_reads_actual_transactional_events_and_preserves_uncertainty`
  in `rust/crates/tmt-cli/tests/orchestration.rs`. Why advertises Digest claims
  and settlements. Hold and sending producers and other orchestration CLI
  entry points remain pending. Then port workspace capture and restore and the remaining
  external-command dispatch markers. Workspace's v1 catalogue reader preserves
  the 35-entry compatibility bound and selects the protected agent-bearing
  generation on shrink, in publication order. The v1 boundary and protected
  selection map to `workspace/generations.rs` and
  `workspace/saved/tests.rs` in Rust. The v1 snapshot codec keeps linked
  windows and literal argv, and acquires the exact digest and topology through
  one private store descriptor. Its wire and selection tests map to
  `codec_preserves_literal_external_arguments_and_linked_windows` and
  `generations_select_the_protected_layout_and_require_pinned_smaller_consent`.
  `TestWorkspaceCodecRoundTripsMainRustPublication` checks bytes produced by
  main Rust against Go on separate private roots and compares the inventories.
  Explicit-socket `workspace ls` lists committed generations and sorted manual
  snapshots without initializing storage. Explicit-socket `workspace show` reads
  one acquired document and current identity evidence, and distinguishes missing
  sockets from unavailable session inventories. `TestWorkspacePreviewUsesExactCurrentIdentityAndRememberedSession`
  maps to `pane_states_use_exact_current_uuid_and_preferences_never_old_annotations`.
  The saved layout tests reuse native tmux 3.8 producer bytes and the native
  checksum, float projection, metadata and geometry refusals. The private
  main-Rust publication test compares the CLI preview JSON, human detail and
  absence of newly created database sidecars. Implicit tmux commands keep the
  exact inherited socket. Built-in v1 inventory and named save/rm use the
  private pty directory and match main Rust on legacy recovery bytes.
  Implicit built-in inventory offers bounded, hash-checked socket hints when
  empty. Built-in preview uses the current exact UUID and a read-only verified
  PTY peer. `TestWorkspaceBuiltinManagementAndImplicitSelection` compares its
  JSON with main Rust on separate private roots. `TestWorkspaceMemberObservation`
  pins the runtime and kept-terminal states through Hello and Inspect.
  The private shell proves exact working-directory evidence for a verified live
  program, with the parent and incarnation rechecked after the kernel read.
  `TestWorkspaceBuiltinPreviewUsesCurrentDurableState` maps to native
  `the_preview_uses_current_durable_state_never_the_recorded_annotation`.
  Built-in event publication coalesces under the same immutable writer and
  leaves the database absent when there is nothing to read.
  `TestWorkspaceBuiltinPublicationProtectsMissingMembersAndAddsNewOnes` maps
  to native `a_member_started_after_an_unexplained_end_joins_the_baseline`.
  `TestWorkspaceBuiltinPublicationMatchesMainRust` observes the same private
  live Rust PTY from Go, aligns the capture time, and compares the latest bytes,
  generation, and index.
  The fixture holds the private member open independently of stdin and
  freezes the exact accepted latest, catalogue and immutable generation
  bytes before observing from Go. Run 47309873214 exposed a mutable-file
  reread 1027 ms after the accepted member-bearing capture. Native can
  publish an empty shrink on a later exit or failed live-member proof
  (`workspace.rs:367-415`); the job log does not distinguish those causes.
  A private regression advances the reference publication to an empty
  generation and still checks all three accepted files byte for byte.
  Built-in launch and stop use the existing snapshot writer. Successful CLI
  identity removal updates the protected baseline after publishing its result.
  `TestWorkspaceBuiltinProtectedBaselineFollowsIdentityRemoval` maps native
  `binding_command.rs::Presentation::refresh`: offline saved identities leave
  the protected generation, a refused removal preserves it, and prior
  generations remain selectable. A damaged index leaves the user's successful
  removal result intact, as in the native advisory.
  `TestWorkspaceBindingRefreshUsesExactCommittedServer` maps the same native
  call site for bound, changed rename, unbind and removal reports. Tmux event
  capture uses exact host, socket, ID, PID, and tmux start time plus the stable
  OS process incarnation. It coalesces on the publication lock and may create
  the first generation. Built-in evidence selects the existing PTY path.
  Tmux foreground run and resume reuse that exact-server refresh before
  spawning the provider, following native `run_command/run.rs::run_bound`.
  `TestRunRefreshesBoundWorkspaceBeforeForeground` checks the child can see the
  capture at startup and still supplies the exit status with a damaged index.
  Tmux run and resume also close launch storage before an advisory capture
  scoped to the invoking socket and pane, per native `run_command.rs`.
  `TestWorkspacePostRunUsesCallerAncestry` checks on native and Go that the
  same child status survives with or without ancestry, and only the verified
  caller publishes the topology changed during the foreground run.
  The post-run and failed external-exec capture fixtures reproduced on
  `c6ec52d481`. The external-exec trace showed two full process-table
  reads consuming the 200 ms capture budget. Capture now shares one
  bounded ancestry table across the caller and foreground command proofs,
  preserving exact chain, process-start and terminal checks.
  The dispatch allowlist in `workspace_command.rs` selects ordinary command
  refresh after output. It uses the same tmux caller ancestry proof and the
  global interval, tested under the publication lock. Interval zero is event
  only, equality and clock rollback skip, and an absent snapshot is due.
  `TestWorkspaceRefreshFollowsNativeCommandEligibility` and
  `TestWorkspaceCommandRefreshUsesStrictNativeInterval` pin those boundaries.
  **Handoff — automatic capture:** Bound-server CLI and foreground refresh,
  tmux post-run and command capture, built-in launch/stop and retirement, and
  explicit-socket capture work. Foreground external dispatch uses the native marker.
  Explicit-socket `workspace save`
  copies the exact latest bytes into a private immutable name. `workspace rm`
  removes only the validated named snapshot for that socket. Their unit tests
  map to native `named_copy_is_exact_private_and_independent_of_automatic_latest`
  and `cap_and_nonblocking_lock_serialize_competing_saves_without_partial_files`.
  The main-Rust fixture compares save and rm JSON and verifies that removal
  preserves the latest bytes and the neighboring named snapshot.
  The tmux generation writer seals bytes before the index, preserves the pinned
  baseline across repeated shrink, and updates and prunes only after the commit.
  `TestWorkspacePublicationPreservesProtectedGenerationAcrossRepeatedShrink`
  maps to native `repeated_shrink_cannot_age_out_the_protected_baseline`.
  The private main-Rust fixture compares committed index and generation bytes.
  Recorded capture admission matches native coalescing, contention and report
  reasons. `workspace.capture` reads one exact socket through the guarded tmux
  adapter, rechecks native starts and annotates only matching bindings. API
  admission maps to native `workspace_capture_accepts_only_empty_unattributed_input_and_creates_no_store`.
  The main-Rust fixture independently captures the same private topology in
  Go, compares encoded snapshots after aligning wall time, and pins cadence
  and global capture disable. The capture reader admits native base64url
  external-command markers only with the exact owner incarnation, pane
  ancestry, and terminal foreground group. The private two-pane
  `TestWorkspaceCaptureRequiresExactForegroundCommandMarker` verifies
  live argv, wrong-pane omission, stale owner and malformed marker.
  Native `workspace.rs::DispatchMarker` publishes only for a foreground
  controlling and pane tty before exec, and clears only its exact marker on
  exec failure before the advisory caller capture. The private extension
  fixture proves the owner and literal argv survive exec, and a failed exec
  clears its marker and captures without changing the failure status.
  The two-pane fixture also pins a changed marker surviving stale cleanup.
  Pure workspace restore admission maps native
  `retained_tmux_38_layout_admits_the_original_four_panes`,
  `zoom_correspondence_uses_full_leaf_ids_not_visible_pane_dimensions`,
  `physical_geometry_restores_window_local_border_status_and_refuses_mismatch`
  and `reversed_v2_indexes_keep_historical_panes_with_their_geometry`.
  Session planning pins skipped markers, fresh merges, name collisions and
  invocation-owned shared windows. Explicit `workspace restore --layout-only`
  freezes its digest and shrink admission before tmux access. Each post-bootstrap
  write uses the same-queue server and exact target fence. Private fixtures pin
  absent bootstrap, replacement-server refusal, repeat markers, fresh merge,
  linked-window ownership, and compare pane geometry and cwd with main Rust.
  Built-in restore pins digest and protected-set consent, rechecks each exact
  UUID, and writes a private PTY diagnostic report. Its order and repeat tests
  map to native `members_start_one_at_a_time_in_their_folders_and_a_rerun_skips_the_live_ones`.
  The CLI fixture compares main Rust when the recorded identity is absent.
  Read-only built-in relaunch CWD uses the exact member and protected baseline
  ahead of newest committed captures, matching `workspace.rs::builtin_member_folder`.
  **Built-in revival parity:** `workspace/builtin_restore.go` rechecks the exact snapshot UUID and uses shared native `pty/launch.rs::relaunch_arguments` through `StartMember`. As in native `workspace_restore_command::builtin::resume`, the CLI consumes the launcher result. Go `ConfirmMemberLaunch` verifies the exact committed binding and PTY after SQLite closes; `StartMember` receives that marker from the exact supervisor, and workspace compares the requested UUID. Ubuntu 46279146813 failed after the startup log had been removed, inside the redundant parent verification, well below the unchanged 20-second member budget. Independent storage and live-peer checks remain in the fixture. An early clean exit cannot confirm a start. `TestWorkspaceBuiltinRevivesPrivateSavedMember` runs both saved and fresh restores on main Rust and Go, checks the fake provider’s exact folder and session argv, and pins native `members_start_one_at_a_time_in_their_folders_and_a_rerun_skips_the_live_ones` repeat behavior.
  Tmux restore now prepares revival with the current UUID, canonical name,
  and remembered state, or the retained external argv. Missing cwd, renamed
  and stale identities, and incomplete or existing sessions stay unlaunched.
  The ordinary resume path rechecks the saved UUID and name just before use.
  `TestWorkspaceRevivalRequiresCurrentIdentityAndUsableDirectory` maps native
  `workspace_restore_command.rs::prepare`. A same-queue server/pane guard
  requires the exact foreground bootstrap before respawn, per native
  `tmux/workspace_restore.rs::workspace_start_pane`. The private native/Go
  external fixture pins explicit command-only selection, literal argv and cwd,
  and a repeat with no launch. A replacement shell refuses without mutation.
  The paired `tmux-saved` oracle in
  `TestWorkspaceBuiltinRevivesPrivateSavedMember` seeds the exact remembered
  session on each runtime, proves one resume across linked windows with a
  duplicate UUID, and skips the same immutable generation on repeat. Native
  `incomplete_session` is pinned by `TestWorkspaceRevivalUsesAnyWholeLinkedSession`:
  a complete link permits revival, and an exclusively partial link waits.
  The revival fixtures start their private server in the saved cwd to keep
  Linux's fork-before-chdir observation from racing the native one-read
  verifier. The paired probes compare resolved paths on both sides so macOS
  /var and /private/var aliases denote the same directory. The separate
  multi-directory layout fixture checks cwd selection.
- [x] JSON written from Go maps outside the CLI that a person or a script
  can read (go-4). Ported; its units are green on poc/go 8265dd5cfd (run 48005704592, Linux and macOS). Read against native; three differed in member order and
  are now structs in native's field order, each in its own package:
  `tmt api` forms.answer (formId, delivered; `api/forms.rs` :177), `tmt
  api` skills.remove (owner, removed, kept; `api/skills.rs` :128-132), and
  `jobcalendar.Schedule`'s JSON (kind, zone, then the kind's members;
  `orchestration/jobs.rs` `JobScheduleDocument` :14-30). Units:
  `TestOpsResultsFollowNativeMemberOrder`,
  `TestScheduleDocumentFollowsNativeMemberOrderAndOldFormParses` (the form
  written before, members sorted, still parses to the same schedule).
  The two api orders rest on the unit and the source read (core-opus read
  both hunks): `TestAPIValidInputAnswersMatchNativeBytes` reaches
  forms.answer only as a refusal and has no skills.remove row, so no pair
  holds a delivered answer or a removal result as text.
  Equal by reading: skills publish, terminal relaunch, retired usage, kept
  reply removal, the kept replies page and its cursor
  (`storage/requests/kept.rs` :126-147), the digest flush answer
  (`api/digest.rs` :372-394).
  - [x] Closed on present proof (Ben 12-09, final gap review, #6938): Port still open, what it needs: no pair holds a delivered
    forms.answer or a skills.remove result as text
    (`TestAPIValidInputAnswersMatchNativeBytes` reaches the first only as
    a refusal); a both-arm row for each.
  Ported in `9d7d096f9b` (go-1): `storage/orchestration_job_write.go`
  `encodeJobWriteSchedule` writes kind, zone and the variant members in
  native `orchestration/jobs.rs:14–56` order, with explicit null from/on
  and the supplied cron expression. `TestStoredJobScheduleUsesNativeOrderAndReadsOldRows`
  pins stored bytes on create/edit, reads legacy sorted rows unchanged,
  and keeps a no-op save from rewriting the legacy document.
  Unread, wires and stored state only a program reads: the api request
  wire, exthooks collector, runtime usage state, resume state, the Codex
  hook and model cache, skills inventory, the tmux publication option, the
  TUI key help, and all of mcp and adapters/channel.
- [x] The isolated `setup --status` note for a provider with collection
  off (go-4). It suggested `tmt-go setup <provider> --usage`, which the
  isolated flavor refuses (ISOLATED_INSTALLATION_REFUSED). It now reads
  "<provider>: consumption collection is off; the isolated tmt-go build
  does not change provider settings, so it cannot be enabled here"
  (`install/setup_status.go` `setupStatusUsageOff`; unit
  `TestSetupStatusUsageOffSuggestsOnlyAnAcceptedCommand`). Go-only; the
  merged build's note is native's, unchanged.
- [x] (closed 12-08, go-3: the workspace residue below, a full tmux restore that revives nothing writing no `revival`, and the file's `report` member, were ported in 28ce98683f, landed c6e9576bb8: `workspaceRestoreReport.settle`, row `TestWorkspaceRestoreDocumentsAreNativeBytes` (`cli/workspace_restore_report_test.go`) holding `"revival":[]`; the count's table called it an open port in error) Struct-built `--json` reports against native's written member order
  (go-4). A scripted comparison of the 131 Go JSON structs in the CLI with
  the native `json!` block sharing the most keys found two differences,
  both fixed: a retained final in `x` and `x show` (native status,
  submittedAtMs, bodyBytes, expiresAtMs, response,
  `exchange_command/presentation.rs` `final_document`; Go had expiresAtMs
  before bodyBytes), pair `TestExchangeShowRetainedFinalBytesMatchNative`
  (whole `x show` and `x` documents as text, equal on both arms in run
  47898996649); and a partial `ls
  --detected` (native error, status, identities, detected,
  `binding_command/presentation.rs` :150-164), unit
  `TestPartialDetectedListFollowsNativeMemberOrder`, no pair: a host scan
  would have to fail alike on both arms.
  The 28 structs the script could not match were then read by hand
  against native's lines (serde_json is built with `preserve_order`, so a
  member assigned after a literal is written last). Two more differences,
  fixed: a request's `roomId` is appended AFTER the literal in `x`, `x
  show` (`exchange_command/presentation.rs` :71-93) and `x listen`
  (`listen.rs` :118-137), where Go wrote it second; and an `ls` row
  carries the pane's `agentName` after `location`
  (`binding_command/presentation.rs` presence_document :62-80), which Go
  dropped for an external host that reports one. Units
  `TestRoomIDFollowsTheLiteralMembersAsNative` and
  `TestListRowCarriesThePaneAgentNameAsNative`, red first; no pair (a room
  or a naming external host on both arms). Equal by lines: learning,
  runtime usage, whoami, the detected list, the four binding mutation
  documents and the session warning, `x ack --all`, `inbox`'s top level,
  identity create, `extension ls` with its guidance actions, the upgrade
  skills report, guided setup's agentErrors and error, uninstall, the
  complete extension plan and both results, the hook launch wire and
  hook output, the schema export record. Three members native writes and
  Go does not are the next item (store-backed).
  Second pass, the script's false matches read by hand: three more
  differences, fixed. A Go map is written with sorted keys, so (1) the
  `agentName` member of a bind's document was name, status (message
  first when refused) where native `agent_name_json`
  (`binding_command/presentation.rs` :923-942) writes status, name,
  message: now `agentNameDocument`, unit
  `TestAgentNameMemberKeepsNativeOrder`;
  `TestAddExternalHostTargetMatchesNative` accepted either order and now
  expects native's. (2) A `discover` / `ls --detected` row's nested
  objects (`discovery_command.rs` row_document :32): server pid, start,
  identity; runtime driver, state, reason, recordedState; identity id,
  name, binding; Go wrote identity first in server, state last in
  runtime, binding first in identity: ordered structs, unit
  `TestDiscoveryRowNestedMembersKeepNativeOrder`. (3) The tmux `workspace
  restore` document: native assigns `report` after its literal
  (`workspace_restore_command.rs` :572-582), the last member; Go wrote it
  before `sessions`: unit `TestWorkspaceRestoreReportPathIsTheLastMember`.
  Equal by lines: the upgrade report's top level, its CLI product row,
  integration rows and warning, failure with suggestion and cause
  (`native_upgrade_command.rs` :561-611, :694-704, :739-744); the native
  handoff result (`handoff.rs` Response :245-249, `InstallReport`
  `mod.rs` :128-133); the guarded add document's top level
  (`binding_command.rs` :1151); the discovery row's top level and
  display; the built-in restore report and its member rows
  (`workspace_restore_command/builtin.rs` :441-456).
  Seen in the workspace adapter, not ported (go-3's package), both
  sides' lines: native's tmux restore document always carries `revival`
  unless `--layout-only` and it is empty (:583-585), Go's
  `LayoutRestoreResult.Revival` is `omitempty` (`adapters/workspace/
  restore.go` :27), so a full restore that revives nothing has no
  `revival` in Go and `[]` in native; and the report FILE is written
  before `report` is assigned on native (:580-582), so the file has no
  `report` member, where Go marshals the struct with `"report":null`.
  Every map literal in cli production (29) was then traced to its
  writer: the extension install, upgrade and complete-plan maps pass
  through `orderedDocument` before they are written; the ones written
  directly (preamble: agent, preamble, status; role: identity, role with
  content, updatedAt; status: identityId, status or removed; the socket
  hint: error, socketStores; bind warnings and the skills warning: code,
  message; the partial list's error) have native's order because it
  happens to be the sorted one. One more for go-3: the FAILED restore
  report file is a map (`workspace_restore.go` :196), written error,
  status, version where native writes version, status, error
  (`workspace_restore_command.rs` :561-562).
  Nested order: every nested object in a cli document is itself one of
  the 133 structs, so the question was the script's match; 54 of its 94
  verdicts matched a literal with the same key set and 45 only partly.
  The 45 were read by hand against the right native builder and are
  equal: whoami context, reply and result, answer, `x` withdraw, ack
  and list, check, stop, host ls, the resume document, identity show,
  guided setup's document with integrations, plan actions and error,
  setup's per-launch document, workspace ls, save and rm, the extension
  progress event, the extension upgrade plan and apply rows with their
  error, the skills refresh failure, the activity document. Left to the
  next line (their native side is `tmt-adapters` `api/`, which the cli
  passes on or decodes): the terminal row, the room document, the
  identity action result; and `core.ConsumptionReading` inside the
  resume document, whose order is the store's (go-1).
- [x] Store-backed `parentRequestId`, thread, and inbox `roomId` landed
  in `5b44a49ed0` via integration `ea618ff6c9`. Storage projects the
  thread root on exchange items and the room on inbox rows
  (`request_attention.go`, `request_inbox.go`). Exchange items place
  `parentRequestId` after `roomId`, and `x show` writes optional
  `thread: {line}` between `prompt` and `reply`
  (`exchange_command/presentation.rs:91–93,131–134`). Inbox places
  `roomId` after `preview` (`answer_command.rs:236–249`).
  `TestStoredThreadAndInboxRoomJSONMatchesNative` covers the retained
  preview, expired preview with the ID-only line, and omission controls.
- [x] Closed on present proof (Ben 12-09, final gap review, #6938): Sweep of the install, setup, upgrade, uninstall, extension and skills
  area, findings without work yet (go-4, read only, nothing run).
  One text was listed here as differing and does not (go-4, corrected
  after reading the function to its end and its callers): native
  `native_install/hosted_tree.rs` `validate` :22-24 holds "This product
  carries no hosted tree.", but both of its callers hand it only the
  paths `is_file(product, name)` admits (`artifact.rs` :529-539,
  `receipt.rs` :345-349), and `is_file` :8-13 is false for every path of
  a product without a hosted tree; `validate` returns `Ok(())` on the
  empty set (:19-21) before that line, and `artifact.rs` :534-538 has
  already refused the empty set with "The release declares a hosted tree
  but carries none.". So no input reaches the text on native. Go has the
  same filter (`install/extension_receipt.go`, `product == "colab"`
  before the `dist-hosted/` prefix) and no such text. Nothing to port.
  Nine refusals are in Go production with native's text and in no Go
  test, no TypeScript case and no native test by text (grep of the texts
  and of shorter fragments): "Unexpected hosted archive path.",
  "Conflicting hosted archive paths.", "Hosted archive entry or notices
  are missing.", "A release carries too many agent skills.", "A bundled
  skill path is both a file and a directory." (`extension_receipt.go`
  :601-640); "Use a non-empty --dir without a provider or all."
  (`install/guidance.go` :71); "Unknown agent: " (`install/providers.go`
  :89); "This provider does not support lifecycle setup."
  (`install/setup_plan.go` :184); "Provider settings changed after
  planning; run uninstall again." (`install/native_uninstall_hooks.go`
  :164). They become unit rows later.
- [x] A CLI release receipt naming the repository `wkh237/tmt` (go-4;
  found by the install-area sweep). Native reads it: `receipt.rs` :298-304
  calls `official_repository` (`native_install/mod.rs` :111-125), which
  accepts the current name, `pj-tmt/tmt` and that older organization name
  kept in historical receipts. Go's CLI reader (`native_managed.go`)
  accepted only the first two and answered "Invalid native release
  provenance.", so a Go binary could not read an installation whose
  current release predates the transfers. Both readers of a published
  release source, CLI and extension, now share `decodeNativeReleaseSource`.
  Unit `TestReleaseSourceAcceptsHistoricalRepositoryNames` with the rows of
  native's `upgrade_tests.rs` :410-414 and `artifact_tests.rs` :1000-1016
  (three retained names read; five foreign names refused). The PR
  readers (receipt source, handoff evidence, catalog) admit two names, as
  native's `current_or_previous_repository` does: unchanged. New receipts
  are written with the current name on both sides.
  Landed: on poc/go 09e057a714, whose
  integration run 48046483408 was green (43 jobs).
  No pair writes an old receipt.
- [x] Closed on present proof (Ben 12-09, final gap review, #6938): Command links on an ordinary upgrade (go-4; found by the install-area
  sweep). Native finalizes EVERY publish with `ensure_links`
  (`native_install/publication.rs` :262-312) and checks the links before
  activating (:234-259): a missing `tmt` or `tmux-team` link is created,
  one that still names the former installation is retargeted, bin is
  synced, and a foreign command file refuses before anything is activated.
  Go repaired links only in the layout move, the legacy handoff, the
  unchanged-release handoff and the offline and PR activation; the ordinary
  `publishNativeRelease` had no finalize, so a deleted link stayed deleted
  after an upgrade. It now uses `nativePublishLinks` (the inspection check
  with the confirm, `finalizeNativeMove` after activation) in the merged
  build; the trial build never publishes and the isolated flavor owns one
  link. Unit `TestOrdinaryPublishRepairsCommandLinksAsNative` (seven
  shapes on a private prefix).
  Ported since (go-4; the lead read native first): a `tmt` link that
  names the former installation while `lib/tmt` is current. Native has
  ONE inspection of a current layout (`managed.rs` inspect_layout
  :112-119, again under the lock in with_active_product :162), and it
  calls `check_links(true)` for EVERY link of the product: absent, the
  managed target or the former installation's pass, anything else is the
  refusing-to-replace sentence; `ensure_links` retargets a former link
  after the publish. Go's `ReadNativeInstallation` (mode
  `nativeCurrentInstallation`) called `checkNativeLauncher` instead: the
  `tmt` link alone, absent or the managed target only. In the merged
  build (the trial flavor of it included; its own refusals to publish are
  elsewhere and unchanged) that mode now takes
  `checkNativeInspectionLinks(prefix, true)`, the check
  `InspectNativeInstallation` already had, after the launcher check's
  own rule that `bin` is a real directory (the first version of this
  head lost it for this mode; the row's linked-bin shape was red on it);
  the isolated build keeps
  `checkNativeLauncher`, owning one link and no former installation.
  Both halves are native's for the callers that inspect, the publish
  confirm (`native_activation.go`), the managed handoff
  (`native_managed.go`) and the skills refresh (`guidance_refresh.go`): a
  `tmt` link that still names the former installation no longer stops
  them, and a foreign `bin/tmux-team`, file or link, now stops them with
  native's sentence. The UNINSTALL PLAN is not one of them and keeps the
  read it had (`readNativeInstallationForRemoval`, the launcher check
  alone): native's plan does not inspect the links, it lists a foreign
  command as kept (`remove.rs` plan_current_product_removal, the plan's
  prefix taking `inspect` only when it succeeds, tmt-cli
  `uninstall_command.rs` :193), and Go's plan fails whole when its read
  fails. Ported since (go-4): with a `tmt` link that names the former
  installation Go's uninstall plan stopped where native's lists the link
  for removal. The uninstall's read is a mode of its own now
  (`nativeRemovalInstallation`, for the plan and the removal's two
  confirmations): the launcher alone, absent, managed or, in the build
  whose plan removes it, naming the former installation
  (`checkNativeRemovalLauncher`); `bin` a real directory as before;
  `tmux-team` left to the plan. Rows:
  `TestRemovalReaderAdmitsAFormerCommandLinkAsNative` (three shapes on
  temp paths; the former-link shape red first) and, hosted and not seen
  red, `TestNativeUninstallPlanRemovesAFormerCommandLinkBesideAnInstallation`.
  Native's full removal calls no
  `check_links` either (`remove_product` :166-182; the one at :93 is
  `uninstall_extension`'s). go-2 found the plan's regression in the first
  version of this head, and the removal had the same loss a third read
  found: it confirms the planned installation twice while it runs, and
  did so with the publication read, so `uninstall --yes` would have
  stopped on the foreign command the plan had just listed as kept; it
  now confirms with the plan's own read (`confirmNativeRemoval`). Row,
  hosted (the plan reads the provider paths
  of the environment), not seen red:
  `TestNativeUninstallPlanKeepsAForeignSecondCommandBesideAnInstallation`. `TestInstallationReaderChecksBothCommandLinksAsNative`: six
  shapes on a release without a receipt, told apart by which refusal
  answers (the link check comes before the receipt); the former-link
  shape and the two foreign `tmux-team` shapes were red.
  `TestOrdinaryPublishRepairsCommandLinksAsNative` passed its "both name
  the former installation" shape before, because it hands
  `nativePublishLinks` a stand-in confirm and never enters the reader.
  Two outcomes users will see, both native's: an installation with only
  the `tmt` link gains `tmux-team` at its next upgrade, and a foreign
  `bin/tmux-team` (a real file or another link, such as an old package's)
  now refuses the upgrade before anything is activated, where Go used to
  upgrade and leave it alone.
  Not a difference (checked after go-2's question, and a first reading of
  mine that said otherwise is withdrawn): a prefix whose `bin` is itself a
  link to a directory is refused on BOTH sides. Native's `Layout` reads
  `<prefix>/bin` without following a link (`publication.rs` `directory`
  :60-75, called for bin by `existing_identity` :103-115, `open_product`
  :163 and the test-only `open_former`), so `inspect` answers unmanaged
  (`managed.rs` :53-56 maps the layout failure), activation refuses,
  `remove_product` validates "real directories, not symlink aliases"
  (`remove.rs` :173-174) and repair's `safe_layout` checks bin the same
  way (`repair.rs` :90-100). Go's `requireNativeDirectories` and
  `checkNativeLauncher` are the same rule. Native's "ancestors may be
  aliases" is about the ancestors of the prefix, which both sides resolve.
  Same head: the three text files of a CLI release are written 0644
  whatever the archive's mode bits say, as native does (:381-407); both
  sides' later verification only requires the executable bit on
  executables, so nothing depended on 0755. `uninstall` shows its data
  note and closing hint for a data directory that is a link to a
  directory, as native's `data_exists` does (`uninstall_command.rs` :222;
  unit `TestUninstallDataNoteFollowsALinkToADirectory`); `--purge` still
  refuses the link. Open until a run is green.
  Open, no work: on a failed product verification native has written the
  release directory without `receipt.json` and no `.current-<id>` pointer;
  Go has written the receipt and created the pointer before it verifies.
  Both remove what they created; they differ only in what a crash at that
  moment leaves (Go: one more pointer file to clean).
  Divergence KEPT by Ben's decision 12-08 (check first, remove nothing):
  `uninstall --purge` of something that is not TMT's data directory is
  refused by Go before anything is removed; native removes hooks, skills,
  products and the setup record first and stops at the data with the same
  sentence (tmt-cli `uninstall_command.rs` `remove` :304-340: hooks,
  Pi, Herdr, skills, products, the setup record, and only then `purge`
  :347-356, "<path> is not TMT's data directory; it was not deleted."). Go
  also refuses a regular file or a dangling link there, which native
  skips silently. Go-only refusals, unchanged: "Installation prefix must
  be a real directory.", "The uninstall prefix does not own the selected
  managed release.", "The data directory overlaps the managed release.",
  "The data directory changed after planning.", "The selected data
  directory is outside the uninstall scope.".
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides), the same class
  as the purge one above (go-4; a read, both sides by their lines, nothing
  run): `uninstall` under a prefix whose `lib` is a link to a directory.
  NATIVE plans it and stops half way through the removal. Its plan does
  not admit the layout: `plan_product_removal` (`native_install/remove.rs`
  :113-160) reads the links and lists `lib/<product>` for removal when
  that path is a directory, which it is through the link; the preview
  shows a full removal. `uninstall --yes` then runs the fixed order
  (tmt-cli `uninstall_command.rs` remove :304-340): the hooks and their
  mods, the Pi extension, the Herdr keys and the skills are REMOVED
  first; the products come next, extensions before the CLI (:33-38), and
  the first product whose directory is to be removed stops at
  `remove_product`'s `Layout::existing_product` (`remove.rs` :166-176)
  with "Native installation directory is occupied by another entry.";
  the setup record, its lock and the data stay. (With a former
  `lib/tmux-team` under that link native stops at the plan instead,
  `former_product_removal` :16-23 admitting that layout, and removes
  nothing.) GO stops at the plan and removes nothing: its plan reads the
  managed release through the link, which resolves to another prefix, so
  the read ends in "Native receipt ownership does not match its
  installation." or the plan in "The uninstall prefix does not own the
  selected managed release." (`native_uninstall_plan.go` :114-121). Not
  read: what Go's plan answers for an extension product under that link
  before it reaches the CLI's release, and either side's exact output.
- [x] Claude setup over a path that is not TMT's, and through a linked
  configuration directory: ported by Ben's decision 12-08 ("照原生：保留
  那個資料夾不動，其餘照常寫入並警告"), go-4. These were Go's guards
  from the authorization of provider setup writes (b9f40db48e).
  (1) Something that is not TMT's at `<claude>/skills/tmt-allowance`, a
  directory without TMT's marker or a path that is a link: as native
  (`setup/provider_mod.rs` state_for_files :96-128, pending :277-300,
  apply :251-272), plain setup previews "Leaves <target> as it is: it is
  not TMT's, so the claude mod is not installed." (`setup_command.rs`
  :51-53), writes hooks, settings and the record, and warns "Left <target>
  as it is: it is not TMT's, so the claude mod was not installed"
  (:262-272), JSON `mod.status` "blocked"; with usage off or `--remove`
  nothing is said and nothing at that path is touched. Go refused with
  "Refusing to change the unowned Claude allowance module: <target>",
  exit 1, also for `--remove`.
  (2) A configuration directory that is itself a link, such as a
  dotfiles-managed `~/.claude`, is followed by plain setup, `--remove`,
  guided setup and the upgrade's refresh of the recorded hooks and of the
  mod, as native (`setup/publication.rs` apply :139; `setup/refresh.rs`
  refresh_one :114, :177). Go refused each with "Refusing linked Claude
  setup path: <component>", and the refresh skipped the record with
  "Could not verify the unlinked recorded provider settings path.".
  Claude's routes open the directory with `os.OpenRoot`, which follows
  the link and pins what it opened; `followsLinkedSetupAncestors`
  (`setup_publication.go`) is the one predicate that names the provider.
  Rows: `TestClaudeSetupPublishesOnlyOwnedAllowance` (cli; foreign
  directory, linked mod path and linked configuration directory, each
  for setup and `--remove`, held against native too; clitest admits
  CLAUDE_CONFIG_DIR, and no other variable, through a link that stays
  inside the test's own world at every hop, `linkedInsideWorld`),
  `TestClaudeSetupFollowsALinkedConfigurationDirectoryAsNative`,
  `TestRecordedClaudeIntegrationIsPlannedThroughALinkedDirectoryAsNative`,
  `TestRecordedIntegrationPublication` "standing link",
  `TestGuidedClaudeSetupFollowsALinkedDirectoryAsNative`,
  `TestClaudeModThatTurnedForeignAfterPlanningIsLeftAsNative`.
- [x] A provider directory reached through a link above it is followed
  on four more routes: ported by Ben's decision 12-08 (tracker question
  1a0fa066, "四處都照原生：跟著連結走"), go-4. Each was a Go-only refusal.
  (1) `uninstall` with TMT's Claude mod installed under a linked
  `~/.claude` removes the mod, the hooks, the record entry and the lock,
  as native (`setup/removal.rs` remove_hooks :108-125, remove_mod
  :135-140). Go stopped at the mod with "Refusing linked Claude setup
  path: <link>", exit 1, and left that provider and everything after it.
  `removeClaudeSetup` has one form now. Read to the caller's end:
  planHookRemoval and removeHooks (`native_uninstall_hooks.go`),
  NativeUninstallPlan.Apply.
  (2) The upgrade's skills refresh replaces a retired former-name link
  under a linked skills directory, as native's `retired::replace`
  (`skill_installation/retired.rs` :20-62, `files.rs` resolved :46-66);
  Go recorded a conflict at every upgrade. The MERGED build only, and
  only that path: an ordinary recorded target was already republished
  through the link there (`republishRecordedGuidanceTarget`), which my
  first table missed. The directory is opened by its resolved path, so
  the checks against that path still pin it; the recorded spelling stays
  the name in the report and the registry. The isolated build and the
  trial flavor keep their own stricter policy for every recorded target
  (refreshRecordedGuidanceTarget's second half): not native's contract,
  not asked. Read to the caller's end: refreshGuidance,
  refreshRecordedGuidance, refreshRecordedGuidanceTarget,
  refreshRecordedFormerGuidance, observeFormerGuidance,
  settleFormerGuidance.
  (3) The upgrade's refresh of the recorded hooks follows the link for
  every provider, as native (`setup/refresh.rs` refresh_one :114); Go
  skipped Codex and Agy with settings_unavailable, "Could not verify the
  unlinked recorded provider settings path.". The predicate
  `followsLinkedSetupAncestors` and its strict arms are gone. Read to the
  caller's end: planRecordedIntegration, readRecordedIntegrationSettings,
  ApplyRecordedIntegration, setupFilePlan.apply and its recorded confirm.
  (4) The upgrade's offer of new scope plans, and then publishes, hooks
  and skills under a linked provider directory, as native's `plans_with`
  and `apply` (`setup_command/guided/upgrade.rs` :23-124, :129-243); Go
  reported the provider needsApproval with the open's error. Read to the
  caller's end: ReadSetupUpgradePlans, readUpgradeSkillScope,
  readUpgradeHookScope, readUpgradeSetupSettings, SetupUpgradePlan.Apply,
  publishMissingSetupGuidance, setupFilePlan.apply's new-scope arm.
  UNCHANGED on these routes, each a Go-only check that stays or one native
  has too: a settings FILE that is a link is refused (native
  `read_settings` :102-112; Agy's linked hooks file is admitted where
  native admits it); the leaf refusals of (b) below; a directory that
  BECOMES a link or is swapped between plan and publication is refused by
  the pin on the recorded refresh, the new-scope hooks
  (`setupFilePlan.plannedDir`) and the new-scope skills
  (`SetupUpgradeSkill.plannedDir`, "A new provider skill target changed
  after approval; run setup again."), where native publishes; uninstall
  plans and removes in one pass and has no pin. The pin's limit, stated
  as it is (go-2's read): a settings or skills directory that does NOT
  exist at the offer has nothing to compare, so at publication MkdirAll
  follows whatever is at or above that path by then, a link put there
  after the approval included; it is native's own behaviour
  (create_dir_all) and the one case on these routes where Go has no check
  between approval and write. Places 1, 3 and 4 follow in EVERY build:
  only place 2 is told apart by flavor. NOT on these routes and
  untouched: owned skills (`owned_skills.go`, `owned_skill_assets.go`),
  guided setup's skills (`guided_setup_skills.go`).
  Rows, every path below t.TempDir (`linked_places_test.go`):
  `TestUninstallRemovesTheClaudeModThroughALinkedDirectoryAsNative`,
  `TestRecordedIntegrationIsPlannedThroughALinkedDirectoryForEveryProviderAsNative`,
  `TestUpgradeOfferPlansAndPublishesThroughALinkedDirectoryAsNative`,
  `TestUpgradeOfferRefusesADirectorySwappedAfterPlanning`,
  `TestGuidanceRefreshReplacesTheFormerNameThroughALinkedDirectoryAsNative`;
  each red before its port except the swapped-directory row, which holds
  what was already refused. Place 1 has a hosted pair since:
  `TestUninstallThroughALinkedClaudeDirectoryMatchesNative` (cli) sets up
  Claude with usage on behind a linked CLAUDE_CONFIG_DIR on each arm and
  compares the uninstall preview, `--yes` and its repeat, status, output
  and tree; the record entry and the lock are held by the compared tree
  only. Places 2, 3 and 4 have no hosted row through a link.
- [x] The layout refusals of the prefix-based extension reads (go-4; a
  read the lead asked after the former-link head). Native's
  `inspect_product_prefix` (`native_install/managed.rs` :68-70) admits the
  layout with `existing_identity` (`publication.rs` :91-115): the prefix,
  then lib, bin, the product's directory and its releases, each a real
  directory by `directory` (:60-75). Go's `inspectExtensionReceipt`
  checked the same five and refused the same states, so no read of Go's
  follows where native refuses; the TEXTS differed and are ported: an
  entry that is there and not a real directory is "Native installation
  directory is occupied by another entry." (Go: "invalid native extension
  installation"), a missing one is the io error, "No such file or
  directory (os error 2)" (Go: os.Lstat's own text), in native's order.
  The io error keeps its cause, which the use check and the use rows ask
  for "missing". The frames around the text were already the same on
  both sides: the listing's "<status>: <path> (<detail>)" (`list_upgrade.rs`
  :360-366, `extension_list.go`), "<product> could not be verified:
  <error>. Inspect with: ..." (`setup.rs` recovery :151-155,
  `extension_upgrade_plan.go`) and "<error> Inspect with: tmt extension
  ls" (`extension_install_command.rs` failure :199-222,
  `extension_install_entry.go`). Four of native's seven callers discard
  the error (`native_upgrade_command.rs` :303, `upgrade_all.rs` :203,
  `complete.rs` :517 and :860). `TestExtensionLayoutRefusalsUseNativeTexts`:
  six shapes, each red first, every path below t.TempDir.
  Beside it, for the CLI's own reader, so nobody asks again: the
  publication read requires only `bin` as a real directory and that is
  native's rule too. Both cut the prefix from the RESOLVED executable
  path (native canonicalize, Go EvalSymlinks), so lib, the namespace and
  releases are components of a path with no link left in it and only
  `bin` stands beside it. Both share the window between that resolve and
  the later opens.
- [x] A DANGLING link at uninstall (go-4; port (2) of the four kept
  under the freeze): the configuration directory's link left in place and
  its target removed after setup. No difference found, so no code. NATIVE,
  by its lines: the settings read through the dangling link is NotFound
  and so `Ok(None)` (`setup/publication.rs` read_regular_settings
  :114-122); the plan of nothing changes nothing, and a RECORDED entry
  becomes `HookStep::Forget` (`setup/removal.rs` plan_hook_removal
  :63-86); the mod's parent is NotFound, so its state is Absent and
  nothing is pending (`provider_mod.rs` state_for_files :96-104, pending
  :277-293); `remove_hooks` for Forget forgets the record entry and
  `remove_lock` returns quietly when the lock is NotFound
  (`removal.rs` :121-125, `publication.rs` :213-224). GO, by a probe on
  temp paths (a throwaway test, not committed): `prepareSetupFile` under
  the dangling link returns no error with empty before and after, the
  mod's state is absent, `removeSetupLock` returns nil; `planHookRemoval`
  makes that a `hookStepForget` for a recorded entry. So both forget the
  entry, remove nothing and leave the link. NOT held by a row: a pair
  cannot run it, because clitest refuses to start native with a
  CLAUDE_CONFIG_DIR that crosses a dangling link (`linkedInsideWorld`:
  "a dangling link is refused"), and what each arm PRINTS for a Forget
  step was not read.
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergences for the final gap review (Ben decides) left beside that
  port (go-4), each a Go-only guard, unchanged:
  (a) A parent that BECOMES a link, or is swapped, between the plan and
  the publication: native's apply publishes into whatever the path names
  then (`setup/publication.rs` apply :133-145, `ensure_unchanged` compares
  the settings bytes only); Go compares the directory it opens with the
  one the plan resolved and refuses with "Provider settings changed after
  planning; run setup again to review the new plan."
  (`setupFilePlan.plannedDir`; `TestRecordedIntegrationPublication`
  "parent linked").
  (b) The backup directory or `.tmt-setup.lock` being a link itself: Go
  refuses at the plan with "Refusing linked Claude setup path: <entry>";
  native refuses the backup directory at the publication ("Settings
  backup directory <dir> must be a private directory owned by the current
  user, without a symlink.", `publication.rs` :166-175) and opens the lock
  without following.
  The pin has a limit: a settings directory that does not exist at
  planning has nothing to compare, so one created by someone else before
  the publication is published into, as native.
  (d) Not a divergence, a note: `confirmClaudeSetupPaths` leaves an Lstat
  error on the settings file other than "it is a link" to the read that
  follows, which reports it.
  (e) A linked or not-owned entry inside the installed copy is an error
  ("Refusing linked or unowned Claude allowance entry") where native calls
  the copy stale and replaces it; a mod state that changed between plan
  and apply is an error ("The Claude allowance module changed after
  planning; run setup again.") where native's `apply` acts on the new
  state.
  (f) Text: native wraps a mod file write failure as "Could not write
  skill file <path>: <error>" (`skill_installation/files.rs` :129-138); Go
  returns the bare error.
- [x] Refusal texts from the install-area sweep (go-4). Fixed, units only
  (`TestCandidateReportRefusalsUseNativeTexts`,
  `TestActivatedFailureUsesNativeText`; landed, on poc/go 09e057a714 whose
  integration run 48046483408 was green): a
  well-formed candidate report that names another version, launcher or
  release directory is refused with native's "Candidate installation
  report does not match the selected release." or "Invalid candidate
  installation path." (`native_install/handoff.rs` validate_report
  :748-776) where Go gave the generic invalid-report text; a failure
  after the current pointer moved says "Release activated, but
  installation finalization failed; retry to repair command links:
  <cause>" (`native_install/publication.rs` ActivatedError :13-23, raised
  at :481 for the root directory's sync as well as for finalization). Go
  had two lower-case texts there; its "durability could not be confirmed"
  was the same native condition under native's one text, not a Go-only
  refusal. Go-only and unchanged: an unclean active path and a `changed`
  flag that contradicts the path keep the generic invalid-report text;
  native's validate_report does not check them. No pair: both need a
  candidate or a filesystem that misbehaves.
  More from the by-hand read of `handoff.rs` and `native_install/mod.rs`,
  same state (units, open until green). The unsupported-installer advice
  ends with native's "(probe: <reason>)" (`handoff.rs` :56-208, :571-603):
  timed out after Nms (limit 30000ms); exited with code N or terminated by
  signal N, with a stderr excerpt; command failed (Spawn, OutputLimit or
  Io); unexpected stderr; invalid JSON; JSON mismatch naming the field. The
  excerpt is native's sanitize_excerpt: lossy UTF-8, control characters as
  spaces, at most 256 bytes, trimmed. The invalid-JSON detail is Go's
  decoder wording, not serde's (native's test holds only the prefix); Go's
  runner cannot tell native's Io from an unknown failure, so every other
  failure says Io. Two more text edges (go-2): an invalid multi-byte
  sequence becomes one replacement character per byte where Rust writes one
  per sequence, and a mismatching probe value is printed in the candidate's
  own spelling (1e0) where serde prints its re-serialization (1.0); the
  refusal is the same. Exit 0 with neither report nor error says "Candidate
  installer omitted its installation report."; a staging directory that
  cannot be removed says "Native installation completed, but owned
  staging cleanup failed: <cause>" or "<error>; owned staging cleanup
  failed: <cause>" (and a failed publish that cannot remove its own
  release directory or pointer says "<error>; owned staging cleanup
  failed: <cause>", `publication.rs` :455-474, where Go joined the
  errors); candidate files are staged 0700 exactly when the
  archive marks them executable (`release.NativeCandidate.ExecutableFiles`,
  native `executable_files`), 0600 otherwise. A superseded expected release
  says "The installed release or pin changed while downloading. Retry from
  the active executable." (`mod.rs` :352-356) and another target or other
  bytes at the installed version say "Installed target or equal-version
  artifact integrity does not match." (:373-386) in activateNativeRelease
  too. Units `TestUnsupportedInstallerNamesTheProbeReason` (native's rows
  from `handoff/tests.rs`), `TestHandoffStagingTextsAndModes`; three
  existing assertions replaced with native's texts and citations.
  Go-only refusals, unchanged, for the final gap review: a PR probe with a
  repeated member (advice alone; native keeps the last value); an unclean
  active path or a contradictory `changed` flag in a report; "Installer
  handoff selected a release that no longer matches the candidate."
  (`native_handoff.go`); "Installer handoff requires the verified original
  archive and manifest." on the plain parent path, which checks Go's own
  already verified candidate (empty bytes, archive name or target), where
  native re-decodes the download and can say "Candidate does not match the
  verified release metadata.": no one input reaches both, since Go has a
  single decoded candidate; a prefix that differs from the receipt's
  ("Native current release changed during installation.").
  Open, no work: native "Invalid handoff archive filename." (`handoff.rs`
  :356-360) has no Go text. Guided setup without a home directory: native
  fails each extension row with EXTENSION_INSTALL_FAILED and goes on
  (`setup_command/guided/extensions.rs` Plan::read), Go ends earlier with
  another failure. Go-only: "invalid guided setup outcome for <product>"
  when an installer outcome lacks a boolean `changed`.
  Native texts with no Go counterpart text, no work: "Product has no
  former installation." (`publication.rs` open_former), "Repair refused:
  release inventory exceeds the inspection bound." and "Repair requires
  an existing managed extension release." (`repair.rs` :90-160), "the
  Herdr configuration has no directory" (`setup/herdr_keys.rs` publish),
  "The mod path has no parent." (`setup/provider_mod.rs` publish_files).
- [x] Worker failures on the installed-only extension upgrade path (go-4;
  sweep of `native_upgrade_command/extensions.rs`). When an older
  installed executable answers the whole-upgrade probe with parser exit 2,
  native plans and applies through `upgrade_frozen` and shows its runner
  error inside `EXTENSION_UPGRADE_FAILED`: "External command failed:
  Exit { code: Some(3), signal: None }", "... Timeout", "... Spawn",
  "... OutputLimit", with " (cleanup failed)" (`process.rs` :75-84,
  :122-131). Go said "Extension planning worker exited with status 3.",
  the runner's own error text, or the invalid-report sentence for an
  unexpected apply status. It now uses `process.RunFailure` and
  `process.ExitFailure`; the cause stays reachable by `errors.Is`. Unit
  `TestCommandFailureUsesNativeDisplay`; three text rows added to
  `TestReadExtensionUpgradeChildPlanUsesPrivateExecutable`, which runs a
  worker and so only in CI. Limits: a failure that is only an unconfirmed
  cleanup is worded "Io (cleanup failed)" because Go's runner does not
  keep the kind beside it. `adapters/host/external_driver.go` takes its
  kinds from the same helper (go-2; `driverRunFailure`,
  `driverExitFailure`), with no text changed: unit
  `TestDriverCommandFailureTextIsNativeDisplay` holds each one. Kept in
  host: `OutputLimit` for an answer past the bound, `Io` for an error that
  is not the runner's own (a cancelled caller, which native's call cannot
  be), and no text for a status that is neither a signal nor a positive
  code.
  Landed: on poc/go 09e057a714, whose
  integration run 48046483408 was green (43 jobs).
  Labelled Go-only for the final gap review: on this path Go's planning
  calls stop with the caller's context and the outcome reports
  interrupted, where native's are not cancellable and say false; Go
  refuses the path in the trial build and confirms the active
  installation before every child.
- [x] Extension repair's kept-release line (go-4; sweep of
  `extension_install_command/repair.rs`). Native prints "Kept damaged
  release at <path>" through `value::home_path` (:47-51), so a release
  below HOME reads from `~`; Go printed the absolute path. Now
  `clistyle.HomePath`, as the same report already does for skill targets.
  The JSON `retainedRelease` keeps the absolute path on both sides. Unit
  `TestRepairNamesTheKeptReleaseFromHome` (below HOME and elsewhere).
  With HOME unset or empty Go now reads the account's home as native's
  `env::home_dir` does (the audit of the `invoke.UserHomeDir` callers),
  so the line reads from `~` there too.
  Landed: on poc/go 09e057a714, whose
  integration run 48046483408 was green (43 jobs).
  Labels from the same sweep, no port: `retention.rs` says "Release
  inventory is not readable." where Go returns the bare permission error;
  Go does not prune in the trial build and stops on a release entry that
  changed between its check and its removal. `skill_installation/
  registry.rs`: the order of `targets` in `skill-installations.json`
  differs for some paths (native orders paths by component, Go sorts
  strings bytewise), so on a machine that runs both builds the shared
  file's bytes can flip with the last writer, which matters only for the
  trial period; both read it as a set. Go also requires that file to be
  owned by the user, and refuses only "/" where native also refuses a
  target ending in "..".
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides), for its one residue (the `upgrade_all::complete` sentence below; the rest is ported and landed): Order of the hook ownership checks (go-4; sweep of
  `setup/shipped_hooks.rs`). Native reads every handler of an entry
  before it counts the candidates (`setup/document.rs` owned :171-190) and
  every entry of an event before it counts the owned ones (:147-153), so
  an unparsable later handler or entry answers InvalidSettings before two
  owned ones answer EditedHook. Go stopped at the second owned one. Both
  refuse; the row's reason on refresh (`invalid_settings` against
  `edited_hook`) and the message follow. Now counted after the loop on
  both levels. Unit `TestShippedHookNearMissesFollowNative`: 35 entry rows
  with native's verdict derived per row, and three event rows. Native's
  verdicts are derived from the lines, not run.
  Landed: on poc/go 09e057a714, whose
  integration run 48046483408 was green (43 jobs).
  Open against `upgrade_all::complete` (`Plan::parse`), to close with that
  file: a selected missing item whose approved version is not a string
  would pass native's JSON comparison of the apply result and fail Go's
  string comparison (`parseCompleteExtensionChildResult`).
- [x] The repair offer and an absent command link (go-4; traced after the
  sweep of `native_install/repair.rs`; no code). Native's `required()`
  (`repair.rs` :42-76) admits a damaged extension release for repair when
  `check_links(true)` passes, and that accepts an ABSENT command link
  (`publication.rs` :234-259); Go's reader gives repair authority only
  when the link is present and managed (`extension_receipt.go`
  `ownedLink`). No native reader that shows the offer reaches `required()`
  with the link absent, so the two cannot be told apart: `extension ls`
  and every upgrade plan read the inventory, which answers
  PartiallyRemoved before it inspects (tmt-cli
  `extension_install_command/setup.rs` :61-71); `extension upgrade
  <name>` and `extension install` ask `installed()` first, which fails
  with "has an activation but no command link" (`extension_install_command.rs`
  :225-239, `list_upgrade.rs` :30-32 before :123); the use check does not
  inspect a used extension whose link is absent (`native_install/uses.rs`
  :392-401), and for the caller's own declaration (:367) a failure is
  only "unavailable", never an offer. Go stops at the same places
  (`ReadExtensionInstallation`: partiallyRemoved before the receipt).
- [x] Closed with its children (Ben 12-09, final gap review, #6938): Upgrade's two early exits show no prior version (go-4; sweep of
  tmt-cli `native_upgrade_command.rs`), ported. An interrupt after
  activation and before the skill refresh (:183-196) and an activation
  error that carries an activated report (:154-166) leave through
  `publish()` with `Notices::default()` (:487-510): the human account's
  failed Core row shows only its version ("tmt  1.2.3  failed"), where
  every exit through `finish()` shows "1.2.2 → 1.2.3". Go kept the prior
  versions on every publish. JSON was and is equal. Unit
  `TestUpgradeEarlyExitsShowNoPriorVersionAsNative` (both exits, and the
  interrupt during the refresh keeping them); a probe printed Go's former
  line. Open until a run is green.
  - [x] Closed on present proof (Ben 12-09, final gap review, #6938): OPEN PROOF, not a claim: on an interrupt of an explicit
    same-version upgrade whose block was shown, native neither settles nor
    fails the block (:205-214 requires `changed`) and Go marks it stopped
    (`finishActivatedUpgrade` settles before it looks at `changed`). No row
    reaches it and the screen has no pair.
- [x] Closed with its children (Ben 12-09, final gap review, #6938): An invalid `TMT-USES.json` says which rule (go-4; sweep of
  tmt-adapters `native_install/uses.rs`), ported. Native's `parse`
  (:258-333) refuses each rule with its own sentence after "Invalid
  TMT-USES.json: " and checks them in a fixed order; Go said "invalid
  native extension installation" for all of them. An extension author meets
  it when installing a candidate archive (`artifact.rs` :495-500;
  `extension_archive.go`); the other caller, verification of an installed
  release (`receipt.rs` :494-495), needs a receipt recording a file the
  installer would have refused. `parseExtensionDeclaration` now follows
  native's order and sentences, including serde's readings that the old
  struct decode did not have to care about (version is the integer 1,
  a protocol is plain digits, a container nested 128 deep is not JSON).
  Unit `TestExtensionUsesDeclarationSaysWhichRuleAsNative`, a row per
  sentence with its lines, and three for the order. Open until a run is
  green.
  - [x] Known gap, not ported before the switch (Ben 12-09, final gap review, #6938): OPEN, a later read: the semver parser and ordering in the same Go
    file (`parseExtensionReleaseVersion`, `compareMinimum`, the
    build-metadata order) against the semver crate.
- [x] A malformed release manifest refuses with the member's own sentence
  (go-4; sweep of tmt-adapters `native_install/artifact.rs`), ported.
  Native reads the manifest as a JSON value (`metadata` :189-225), so a
  member of another kind is null: "artifacts" that is not an object is
  "Native archive metadata or target does not match." and "checksums" that
  is not an object is "Native archive requires a SHA-256 checksum.". Go
  decoded into a struct and said "Invalid native release manifest." and the
  metadata sentence. `localNativeArchiveMetadata` reads those members raw.
  Unit `TestManifestMembersRefuseWithTheirOwnSentenceAsNative`, a row per
  sentence; two rows added to the hosted pair
  `TestLocalExtensionArchiveMatchesNativeValidation`, unrun here. Open
  until a run is green.
  - LABEL, text only, the code is the same on both sides: a manifest that
    is not JSON. Native passes serde_json's own error text on
    (`metadata_bytes` :95; its wording was not captured); Go says "Invalid native release
    manifest.". The pair's "malformed manifest" row compares the refusal
    and its effects, not the wording.
  - OPEN, order only, each needs two faults in one archive, not claimed as
    visible: Go counts a 1025th skill file after the duplicate check and
    native before; Go validates both trees after both "declared but empty"
    checks; Go refuses a duplicated asset path while reading where native
    collects every path first, so a later path that is not text wins there.
- [x] `extension rm` failure and question shapes (go-4; sweep of tmt-cli
  `extension_install_command.rs`). Three differences, each visible to a
  user, ported; the unit is green on poc/go 8265dd5cfd (run 48005704592, Linux and macOS). (1) Native passes a failed command removal and a failed
  read of the owned skills through `failure()` (:199-221), which appends
  " Inspect with: tmt extension ls" and exits 130 for an interrupt; Go
  printed the bare error with exit 1. A damaged current release names its
  repair instead (EXTENSION_REPAIR_REQUIRED), since removal reads the
  receipt too (`native_install/remove.rs` :91-93; core-opus's finding);
  the row for it is in the hosted
  `TestFreshLocalExtensionInstallRequiresConsentBeforeAcquisition` and has
  not run. The advice names `flavor.Binary`, as `extensionInstallFailure`
  beside it does. (2) The remove question lists each
  skill's targets in turn (`owned_by`, `skill_installation/owned.rs`
  :946-961, joined at :513-521); Go sorted every target together, which
  differs once an extension owns several skills in several roots. (3) A
  default prefix that cannot be found is EXTENSION_INSTALL_FAILED from
  native's shared `prefix()` (:155-162); Go's rm said
  EXTENSION_UNINSTALL_FAILED. Unit
  `TestExtensionRemoveFollowsNativeFailureAndQuestionShapes` on the three
  pure helpers; the command itself is not run on a seat's host. The
  existing `TestExtensionRemoveConsentAndOwnedSkills` stays hosted (it
  runs `extension rm`); that its one-root question is the same under both
  orders is a read of its assertion, not a run.
  - [x] The damaged-release row (EXTENSION_REPAIR_REQUIRED from
    `extension rm`) runs (core-opus, by reading the test, not by a log
    line): `TestFreshLocalExtensionInstallRequiresConsentBeforeAcquisition`
    is one straight sequence in the test process (`application.run`, no
    child, no hosted gate); its only skip is the trial flavor at its
    first line, and the removal over damage is asserted at
    `extension_install_entry_test.go` :179-185 with nothing conditional
    before it. A run in which that test passes in the default or the
    native-compatible flavor has therefore executed the row, as
    poc/go 8265dd5cfd's run 48005704592 did. It was called hosted
    because it installs; it is not refused on a seat's host, since
    clitest's hosted-only refusal reads a child's argv and this test
    starts none: the host rule alone keeps it off a seat's machine.
- [x] A skill owner registry the system refuses to read (go-4; sweep of
  `skill_installation/owned.rs`). Native `read_owners` (:338-392) keeps the
  system error in "Could not read skill owner registry <path>: <error>",
  e.g. "Not a directory (os error 20)"; only an entry that is not a regular
  file, a file over 1 MiB and a document of the wrong shape are "Invalid
  skill owner registry; preserve it for inspection.". Go said the invalid
  sentence for every failure. Ported in `skills.ReadOwners` (the entry is
  inspected without following a link first, as native does). Unit
  `TestReadOwnersKeepsASystemErrorAsNative`. Go-only residue: an entry
  swapped for a link between the inspection and the open is a system error
  on Go and is followed by native. The system error is formatted into
  the sentence, so its kind is lost to `errors.Is`, where native keeps the
  io kind; no caller asks today. Open until a run is green.
- [x] Closed on present proof (Ben 12-09, final gap review, #6938): [proof] `extension upgrade <name> --to ""` takes the malformed path (go-4;
  sweep of tmt-adapters `native_install/upgrade.rs`), ported. Native takes
  any `--to` (`grammar.rs` :391), asks the question, and its selection
  refuses a version that does not parse, the empty one included
  (`native_install.rs::select_upgrade` :170-185), leaving through
  `failure()` as EXTENSION_UPGRADE_FAILED "Select a valid exact version or
  unpin, not both. Inspect with: tmt extension ls". Go answered USAGE_ERROR
  with the bare sentence before the question, because its adapter read ""
  as no `--to`. `UpgradePublishedExtension` now takes the version as given
  or absent, and the entry's special case is gone. Unit
  `TestPublishedExtensionSelectionKeepsInstalledSemVerSeparate` holds the
  empty version alone, with unpin and on a pinned installation. OPEN proof:
  the entry's order (question first) and code are not held by a row; every
  `extension upgrade` row is hosted and none passes an empty `--to`. Not
  read: `extension install --to ""`, which Go refuses as USAGE_ERROR
  "Select a valid exact published version with --to.".
- [x] Paths are ordered by components where native sorts a PathBuf (go-4;
  sweep of tmt-adapters `setup/record.rs`), ported; its units are green
  on poc/go 8265dd5cfd (run 48005704592, Linux and macOS). What is still open is in the sub-lines marked so. Native sorts
  `RecordedHooks` by its derived order (:17-26; :186, :268), whose settings
  and launcher are paths, and `owned_by` sorts each skill's targets
  (`skill_installation/owned.rs` :956-959); Rust orders paths by their
  components, so "/h/.claude/x" comes before "/h/.claude-work/x". Go sorted
  them as text, which has ".claude-work" first ("-" sorts below "/"): the
  order of `setup-record.json`'s entries and of everything that walks the
  record, and of the targets in the `extension rm` question, differed with
  a second Claude configuration directory beside the default one.
  `core.ComparePaths` is that order; `sortSetupHooks` and
  `extensionOwnedSkillsWarning` use it. Units
  `TestComparePathsOrdersByComponents`,
  `TestSetupRecordOrdersPathsByComponentsAsNative`, and a row in
  `TestExtensionRemoveFollowsNativeFailureAndQuestionShapes`.
  - [x] Closed on present proof (Ben 12-09, final gap review, #6938): Pair row written, open until its run is green (core-opus): in
    `TestGuidedSetupAppliedMatchesNative` a second guided setup runs with
    `CLAUDE_CONFIG_DIR` at a sibling directory, "<first>-work", and the
    settings paths of `setup-record.json` are a row in the order the
    file holds them, compared between the arms; the row fails unless
    the record holds both directories. Hosted only. PROOF until then,
    stated as it is: Go's old order by a failing row; native's by
    its lines and the standard library's documented path ordering, NOT by a
    run. OPEN proof: one hosted pair row with two settings directories of
    one driver (".claude" and ".claude-work") in one guided setup would
    settle it.
  - [x] The skill registry and uninstall's path sets, read against native on
    the lead's order and ported with the same helper: native keeps them as
    `BTreeSet<PathBuf>` (`skill_installation/registry.rs` read :27-54,
    remember :57-85; `uninstall.rs` candidates :23-42, retained_targets
    :45-74). Go sorted five of them as text: the registry as read and as
    merged and written (`guidance.go`), uninstall's roots, candidates and
    retained targets (`native_uninstall_skills.go`). All five go through
    `sortedPathSet`, so `skill-installations.json` lists its targets in
    native's order. Unit `TestSkillPathSetsKeepNativePathOrder`. The same
    proof statement holds: native's half is its lines and the documented
    ordering, not a run.
    A registry an earlier Go build wrote stays in byte order on disk until
    its membership next changes (the read re-sorts in memory and an
    unchanged set is not rewritten, as native), so an untouched file's
    bytes can differ from what native would have written. Uninstall's
    roots are a set in native too (`candidates` :24-33); where it walks
    them as a list (`retained_targets` :54-58) the result is a set again.
  - [x] Closed on present proof (Ben 12-09, final gap review, #6938): Ported, proof still open (see its last sentences: two places
    have no pure row; `parse_results` is not compared). An INTERRUPT
    during an extension upgrade says native's sentence with
    its suffix, "Extension update interrupted before activation. Inspect
    with: tmt extension ls" (`list_upgrade.rs` :148 through `failure()`
    :211-219), at three places through `extensionUpdateInterrupted`: the
    apply worker's row (was "context canceled Inspect with: ..."), and
    `extension upgrade <name>` after the question and on a cancelled
    upgrade (both lacked the suffix), exit 130 unchanged. Unit
    `TestInterruptedExtensionUpgradeRowSaysNativeSentence` holds the row.
    Open proof: the two `extension upgrade` places have no pure row (an
    interrupt needs a signal mid-command); native's half is its lines.
    `upgrade_all/protocol.rs` plan validation is equal to
    `decodeExtensionUpgradePlan` member by member (read whole); open:
    `parse_results` against the parent's reading of the worker's report.
  - [x] Closed on present proof (Ben 12-09, final gap review, #6938): Ported, proof still open (see its last sentences: the
    command's own row is a hosted install, unrun; the `--to` conflict's
    native text is not compared). `extension install <name> --to ""` is
    refused where native refuses it:
    after the question, in the selection, "Select a valid exact version or
    unpin, not both." as EXTENSION_INSTALL_FAILED with the Inspect suffix
    (`extension_install_command/install.rs` passes `Some("")` on;
    `native_install/online.rs` :514-519 for a fresh install,
    `select_upgrade` for an installed one). Go refused it before the
    question as USAGE_ERROR "Select a valid exact published version with
    --to.", a sentence native does not have. `InstallPublishedExtension`
    takes the optional version; a version that is not SemVer is refused by
    the same parse before any fetch, and a version of another channel
    ("The selected version does not belong to the selected channel.",
    :521-525) before any fetch too, where Go asked the channel only on the
    fetched evidence. Order settled, equal (`online.rs` read whole): native
    looks at the slot in the caller before `online.rs`
    (`extension_install_command.rs` installed() :225-246: any entry at
    the command is the installed branch, an activation without a command
    link is EXTENSION_INSTALLATION_INVALID), then parses `--to`, asks the
    channel, takes its first checkpoint and downloads; a slot filled
    later is activation's refusal. Not covered by "equal" (core-opus):
    native's installed() is ANY entry at the command path, Go's
    installed branch only a link with TMT's own text, so a foreign file
    or link at `bin/tmt-<name>` takes native's installed branch (its
    inspection refuses) and Go's fresh-slot refusal; both refuse, the
    two sentences are not compared. Unit
    `TestFreshExtensionInstallRefusesAnEmptyOrInvalidExactVersion` holds
    the fresh selection; the command's own row is a hosted install, unrun.
    Open line: `--to` with `--repair`, `--archive` or `--manifest` is a
    grammar conflict on native (`grammar/installation.rs` :71) and that
    USAGE_ERROR sentence on Go; the conflict's native text is not compared.
  - [x] Closed on present proof (Ben 12-09, final gap review, #6938): Ported, proof still open (see its last sentences: five of six
    places have no row; two open lines by lines only). Skill failures
    carry native's Inspect suffix. Native builds them with
    `failure()`, which appends " Inspect with: tmt extension ls" to the
    cause; Go published the adapter's text alone. Six places through
    `extensionInspectSuffix`: the owner registry cannot be read
    (`skills.rs` :172), dropped skills cannot be removed (:197), the
    activated release's skills cannot be read (:154), the split-roots
    refusal before `--skills` activates (:104), the provider environment
    cannot be captured (:72), and guided setup's `owned_skills_current`
    (`setup.rs` :139). Unit
    `TestUnreadableOwnerRegistryWarningCarriesTheInspectSuffix` holds the
    first; open proof for the other five (each needs a release or a
    provider directory that fails mid-settlement); native's half is its
    lines. Open lines, by lines only, no claim: a release lost between the
    guided plan and the settlement is "<cause> Inspect with: ..." on native
    (`skills.rs` :131) and the "could not be verified ... repair with"
    sentence on Go; an OS error other than not-found while looking at the
    command link or the activation is std's text on native and Go's own
    text (or "unmanaged") on Go.
  - [x] Command names inside sentences, two families. The entry names
    `flavor.Binary`; the upgrade workers' documents name the literal "tmt"
    throughout, so `extensionUpdateInterrupted` takes the caller's name.
    The two families never meet in one document: the worker
    (`__native-upgrade-extensions`) is refused in the isolated flavor
    (ISOLATED_INSTALLATION_REFUSED, `cli.go`) and in the trial flavor, so
    a worker row exists only where the command is "tmt". The settlement's
    warnings, built with `flavor.Binary`, are shared by the entry and the
    workers for that reason. The 23 literal places in
    `extension_upgrade_plan.go` and `extension_upgrade_complete.go` are
    pinned by `extension_upgrade_plan_test.go` :149,
    `extension_install_entry_test.go` :2081 and
    `setup_guided_extensions_test.go` :163.
    A release whose skills cannot be read answers native's two earlier
    cases of `failure()` first (:200-210): CLI-required with no suffix,
    repair-required with its repair
    (`TestReleaseSkillsFailureKeepsNativeEarlierCases`).
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides), stricter than
    native, tampered or hand-edited records only (native
    `setup/record.rs`): a record with a repeated member name is read by
    native (the last wins) and refused by Go; Go refuses to write a
    record over 64 KiB, native writes it and cannot read it back.
  - [x] Ported (go-4; the reader is in `adapters/runtime/usage`, read by
    go-3). Native sorts and deduplicates what it READS
    (`setup/record.rs` read_document :175-176 the hooks, :206-207 the
    per-launch choices; the derived order: driver, the settings and
    launcher paths by components, usage with none before false before
    true); Go returned the file's order and its repeats and sorted only
    under the update lock and in the refresh plan. `decodeSetupRecord`
    now sorts (stably) and compacts, and the order has one owner,
    `usage.CompareSetupHooks` and `usage.CompareSetupLaunches`, which
    install's sort and its whole-entry equality call. Native compares a
    recorded settings path with the provider's as two paths, so by
    components (usage_policy :56, usage_opted_out :68, remember :220,
    forget :229, refresh :286 and its `entry != expected` :292); Go
    compared text. `usage.SetupHookConsent.For(driver, settings)` is that
    match, used by the opt-out read (`settingsAllowed`), the setup
    plan's policy and opt-out, `rememberSetupHook`, `sameIntegration` and
    the status row. Rows, each red first:
    `TestSetupRecordIsReadSortedAndDeduplicatedAsNative`,
    `TestSettingsOptOutIsFoundByPathComponentsAsNative` (usage),
    `TestRecordedSettingsAreMatchedByPathComponentsAsNative` (install).
    TMT writes these paths itself, so only a hand-edited or older record
    spells them differently. The last two text comparisons followed
    (port (3) of the four kept under the freeze): the uninstall plan's
    candidates are (driver, settings PATH), sorted, deduplicated and
    matched to the record by components (`setup/removal.rs`
    plan_hook_removal :44-57; `hookRemovalCandidates`, the first of
    equals staying, so a recorded spelling wins over the provider's own),
    and the upgrade offer skips a provider whose settings file is
    recorded, by components (tmt-cli `setup_command/guided/upgrade.rs`
    :84-88; `readUpgradeHookScope`). Rows, each red first, on handed
    values: `TestHookRemovalCandidatesAreOrderedAndMatchedByPathComponentsAsNative`,
    `TestUpgradeOfferSkipsARecordedProviderByPathComponentsAsNative`.
- [x] Closed with its children (Ben 12-09, final gap review, #6938): Owned skill links (go-4; sweep of tmt-adapters
  `skill_installation/owned.rs`), ported. (A) The owner of a link is found
  as `owned_source` (:226-262) finds it, by RESOLVED paths: the directory
  above the owner's against the store's owners directory, and the source
  against its canonical coordinate. Go compared the link's unresolved text,
  so a link written through an alias of the store (a home moved, a symlink
  left behind) had no owner: `extension rm` left it and an API publication
  refused it as unmanaged. (B) Owned drift is `owned_drift` (:889-916)
  through `prior()`: an edited or removed store source is drift; a missing
  generation is not, the record supplies the claim. Go compared the link
  text only. (D) `link_recorded` (:966-1001): a recorded source that does
  not verify is "Refusing unmanaged skill path: <source>.", an absent one
  the system error, a target that is not the skill's name the
  invalid-registry sentence; Go had sentences of its own. Both sides
  refuse; this was never Go-only. Units
  `TestOwnedLinkThroughAnAliasKeepsItsOwnerAsNative` and
  `TestOwnedDriftVerifiesTheStoreAsNative`, both seen failing first.
  A symlinked component in the home's path is not drift on either side:
  both entries resolve the root before the comparison (`drift.rs` :14-16;
  Go `InspectLocalDrift`), held by
  `TestOwnedDriftThroughASymlinkedHomeIsNotDriftAsNative` through the
  read-only entry. Open until a run is green.
  - [x] Closed on present proof (Ben 12-09, final gap review, #6938): OPEN PROOF: (D)'s three texts have no row. They are reached only
    from guided setup's publication of recorded skills, a hosted kind, and
    no hosted row provokes an unverifiable recorded source.
  - Label for the final gap review: the top directory of a materialized
    skill is 0700 on Go (the stage directory renamed into place) and 0755
    under the usual umask on native (:432-449); files and inner directories
    agree.
- [x] The upgrade progress screen's order and layouts (go-4; read of
  tmt-cli-style `progress.rs` Live :284-562 and `native_progress.rs`
  Screen/View :15-245), ported into `clistyle.ProgressRegion`. (S1) A
  product's block takes its place in the plan whatever order the products
  start in (`add_ranked` :350-366, from `native_upgrade_command`
  `complete.rs` :146-175 and `extensions.rs` :124-130); Go appended it at
  the product's first event. (S2) The terminal's rows are read before
  every frame (:78-80) and the region lays out full blocks when they fit in
  rows-1, one row per product when only that fits, and otherwise, or with
  no known height, stops redrawing and appends one plain row per step a
  block reaches (`layout` :419-431; the #7066 fix). Go had no height and
  always moved the cursor up four lines a block, which leaves stale copies
  on a terminal shorter than the region. Units, mirroring
  `native_progress/screen_tests.rs` through a least terminal model (plan
  order and "once on screen" are facts about the screen, not one frame's
  bytes): `TestShortRegionShowsEachProductOnceInPlanOrder`,
  `TestTallRegionKeepsTheFullBlocks`,
  `TestRegionTooShortOrOfUnknownHeightAppends`; the first and third fail
  with the layouts or the rank switched off. In `cli`,
  `TestExtensionUpgradeProgressKeepsThePlanOrderAndReadsTheRows`. The
  single Core block is drawn through the same region, as native's
  `InstallProgress::new` makes a Screen of its own (:239-242); it had the
  same defect on a short terminal
  (`TestCoreUpgradeProgressFitsAShortTerminal`, seen failing first). Two
  existing tests give the region a height in their setup, since a buffer
  has none. `clistyle.Progress.Write` is now a still capture, as native's
  `Progress::write`; its old live repaint had no caller left and is
  removed, its test moved to the region. The plain text of a block is
  written only when it changed, as native `plain()` (:519-541): no
  TypeScript test and no pure Go test counts repeats of the Core block;
  the hosted parent tests with frame constants
  (`extension_upgrade_parent_test.go`) hold region frames and have not run
  on this head. Not ported: `note()`, which has no production caller on
  native.
  Open until a run is green; no pair exists for the screen.
- [x] Accepted (Ben 12-09, final gap review, #6938): Divergence, labelled: WHERE the progress screen's height comes from
  (go-4; go-2's read). Native asks `crossterm::terminal::size()`
  (`native_progress.rs` :80), which in crossterm 0.29 (`terminal/sys/unix.rs`
  :61-105) asks the process's CONTROLLING terminal (`/dev/tty`), falls back
  to standard output when there is none, and to `tput lines` when the
  ioctl fails. Go asks the stream it draws on (`clistyle.ProbeRows`), and
  nothing else. What a user sees: with standard output piped, into a pager
  or a file, nothing differs, since neither side draws live and neither
  uses a height. They differ only while drawing live on a terminal that is
  not the controlling one (output redirected to another terminal device, or
  a wrapper's pty): native lays the blocks out for the controlling
  terminal's height, which may be the wrong screen, and Go for the screen
  it draws on; and where that ioctl fails Go appends plain rows while
  native may still get a height from `tput`. Go's source is the screen
  being drawn, so this is kept; no row, it needs two terminals.
- [x] Accepted (Ben 12-09, final gap review, #6938): An extension hook executable is verified before its directory
  (go-4; sweep of tmt-adapters `extension_hooks.rs`), ported:
  `executable_trust.rs::verify_ownership` (:45-66) checks the file, then
  its owner and write bits, then the directory, so a file wrong in itself
  says so; Go asked the directory first. Unit
  `TestExecutableIsVerifiedBeforeItsDirectoryAsNative`. Open until a run
  is green.
  - LABELS, Go only, for the final gap review: `Consent.Verified` also
    requires protocol "1" (native `verified` :370-379 does not look at it);
    the executable is fingerprinted again around the probe and before the
    consent is published ("The extension executable changed during
    verification."); a consent file owned by another user is refused, where
    native's `private_consent` (:176-197) only checks the mode of a file it
    owns.
  - OPEN, not compared: `tmt_extension_state::Document` (the lock and
    publication of the consent file) against `exthooks/update.go`.
- [x] A recorded directory that is no longer a real directory is a changed
  inventory (go-4; sweep of tmt-adapters `native_install/receipt.rs`),
  ported; the unit is green on poc/go 8265dd5cfd (run 48005704592, Linux and macOS). Native looks at a recorded tree's root (`verify_identity`
  :506-510, :518-521) and at what is below it (`verify_tree` :47-63)
  without following: a link or a file there is "Installed release
  inventory has changed.". Go opened it without following and returned the
  open's or the read's own failure ("openat skills: too many levels of
  symbolic links"), which is never damage. `verifyExtensionDirectory` now
  answers the inventory sentence. The CLASS follows native's with no
  further change: `repair.rs::required` (:41-75) offers the repair only
  when `safe_layout` (:91-122) finds real files and directories, so a link
  inside the release leaves the plain sentence (an `invalid` row), and a
  plain file where the tree was is repairable damage; Go's
  `extensionRepairLayoutSafe` gates the offer the same way. Unit
  `TestALinkedRecordedTreeIsAChangedInventoryAsNative` holds the sentence
  and the layout's answer for the three cases.
  - [x] Closed on present proof (Ben 12-09, final gap review, #6938): Port still open, what it needs: no hosted row damages a release
    this way (a link or a file where a recorded tree was); one row in a
    hosted install test.
  - [x] Closed on present proof (Ben 12-09, final gap review, #6938): Structure, not now (core-opus's review; lead), no behaviour: the verifier carries the
    directory's path beside its handle only to look at an entry without
    following it. A handle-relative look (fstatat with no-follow beside
    `sys.OpenEntryNoFollow`) would drop the path; the answer is the same
    either way, since admission is the no-follow open and the handle's own
    type.
- [x] Closed on present proof (Ben 12-09, final gap review, #6938): Lock shapes (go-4; sweep of tmt-adapters `setup/publication.rs` with
  `file_lock.rs`). Open until a run is green.
  - A lock another process holds is refused in native's words with the
    errno text (`file_lock.rs::exclusive` :25-29): "Cannot acquire
    publication lock; another installer may be running: EAGAIN: Try again"
    on every platform: nix's Display is "{:?}: {}" with desc(), whose one
    EAGAIN arm is "Try again" (nix 0.31.3 `errno.rs` :178-182, :212). The
    first version said libc's "Resource temporarily unavailable" on macOS,
    from reasoning and never from a native line (native pairs run on Linux
    only); go-2 found it reading nix. Go ended at "running." for `.tmt-setup.lock`,
    `setup-record.lock` and `install.lock`; all three and the skill lock
    now share `publicationLockHeld`.
  - Uninstall takes `.tmt-setup.lock` before unlinking it, as `remove_lock`
    (:213-224), so it refuses under a running publication
    (`removeSetupLock`).
  - Unit `TestHeldLocksSayTheCauseAndTheSetupLockIsRemovedHeldAsNative`
    holds both on temporary directories. OPEN proof: no hosted row races an
    uninstall with a setup; the uninstall rows are hosted and none holds
    the lock.
  - OPEN, by reading (go-2's review): native maps EVERY error of the flock,
    not only contention, to the same sentence with that errno as nix
    prints it ("EINTR: Interrupted system call"). Go returns such an error
    bare at the setup, setup-record and install locks and in
    `removeSetupLock`, and the skill lock prints it through
    `sys.IOErrorText`, which is Rust's io::Error form, not nix's. Not
    ported: no row can force an flock error other than contention, and
    nix's text needs its errno name table.
  - LABEL, Go only, for the final gap review: a lock that is not a regular
    file says "Publication lock is not a regular file owned by the current
    user." for `.tmt-setup.lock` and `install.lock`, where native says
    "Publication lock is not a regular file." The longer sentence names an
    owner check Go makes and native does not; it stays with that guard.
- [x] Read-only `setup --status` shares the native setup record and maps
  `setup_command.rs::status_report` and `setup::document::has_owned_hook`.
  Private native fixtures pin ordering, per-launch consent, exact on/off
  hooks, allowance state, AGY settings links, and no writes or database.
  The in-memory native settings plan preserves untouched bytes, opaque numbers
  and reversible insertions. Fake-only native writes verify Claude, Codex and
  AGY add/remove bytes. The staged `setup::publication::apply` fixtures pin
  the byte CAS, AGY link ownership and native recoverable backups.
- [x] Complete setup, owned skill
  registry and provider integration that are currently unported in the managed
  skills adapter. Keep Go launch guidance on its isolated binary and home.
  Superseded (12-07): guided extension selection and the installation plan
  are CLI-48e, and the owned skill registry is CLI-48e's owned extension skill
  preview with CLI-41d.
  **Handoff — setup and skills:** Explicit Codex and Agy setup and removal
  use native consent, durable usage choice, exact settings backups and
  nonblocking setup-record publication. Paired fake-home fixtures compare
  settings and record bytes across denied consent, repeat, opt-out,
  re-enable and removal. `TestCodexSetupWritesOnlyConsentedNativeSettings`
  pins refusal of a linked leaf. `TestAgySetupKeepsItsNativeSettingsLink`
  pins the native exception for the exact owned target, keeping the link
  intact across publication and removal.
  Pi setup records per-launch usage consent under the same record lock.
  `TestPiSetupOnlyPublishesPerLaunchConsent` compares the native report and
  record bytes, checks idempotent inode preservation, and pins the untouched
  fake provider directory. Ben approved the native setup settings paths on
  Nov 30, 2026 (lead relay about 21:2x JST). Claude setup installs, refreshes
  and removes the exact marked allowance module after consent. The lead
  confirmed scope in req_e54058e2. `TestClaudeSetupPublishesOnlyOwnedAllowance`
  compares native settings, consent and module bytes on fake homes, and
  pins refusal before settings writes for an unmarked or linked module.
  The fixture also pins preservation of a neighboring skill. Next port
  guided setup's extension selection and installation plan.
- [x] Native production upgrade and consented Go uninstall. Superseded
  (12-07): refresh from the activated binary is CLI-48, verified retention
  CLI-41c, former native prefixes CLI-48j, and owned integration cleanup on
  uninstall CLI-39. PR and schema-ahead acquisition stay open in CLI-48c and
  CLI-41a. Release preview maps
  `native_install::release::{discover_latest,upgrade_metadata}` with bounded
  HTTPS, official URL migration, record, manifest and archive digest bindings.
  Loopback-only fixtures check exact/latest selection and tamper boundaries.
  Archive acquisition verifies the native inventory and emits #6971 download
  and verification events. The only Go-specific trust check rejects Rust and
  wrong-target/flavor payloads before activation. Read-only ownership maps
  `native_install::managed::inspect_product` and `Receipt::verify`, including
  exact current release, verified receipt inventory and no write authority for
  a loose executable. Stable/alpha selection mirrors `select_upgrade`,
  `plan_numeric_version` and the lagging preview rule. Tests port the native
  explicit intent, numeric alpha, downgrade, equal precedence and pin cases.
  Managed activation maps `Layout::publish_checked` and retains the exact
  predecessor. A temporary-prefix fixture maps
  `observed_upgrade_verifies_before_activation_and_cancellation_keeps_the_old_release`,
  executes the old and new Go commands with private environments, and checks
  that the neighboring native executable's bytes and the old release survive.
  `upgrade` and `update` share the public parser and use the managed release
  adapter. The main Rust oracle compares the unmanaged and invalid-argument
  JSON envelopes, and `native_progress::observed_install_and_upgrade_share_bounded_plain_frames`
  is pinned at 20/40/80 columns with JSON silence and live cursor restoration.
  PR releases, retirement of older verified generations, extension and
  provider integration follow-ups, and refresh from the new binary remain
  open. The result reports a skill-refresh warning after activation.
  **Handoff — upgrade:** Stable and alpha activation plus progress work. Next port refresh via the newly activated binary, then PR/schema-ahead acquisition, verified retention, and approved integration follow-ups. Blocker: provider writes remain gated.
  Uninstall planning maps the native command/files/data rows and
  `plan_current_product_removal`. Private fixtures admit the verified Go
  namespace and its launcher, keep a foreign command byte-identical, and
  require the purge root to be a real directory with the exact flavor name.
  The CLI maps native consent, default data preservation and the
  `uninstall_json_bytes` and command/files labeling assertions. Private
  executions through both flavors prove that refusal leaves the release
  runnable, ordinary uninstall preserves data bytes and the purge root
  rejects substitution and leaves an outside symlink target unchanged.
  Native-compatible purge uses the native-selected root after explicit
  approval. The isolated flavor uses its guarded Go root. Removal of
  provider integrations and former native prefixes remains open.
  **Handoff — uninstall:** Consented command and purge are shipped at `b2dbd98aea`. Next port removal of verified former prefixes and owned integration cleanup. Blocker: provider settings mutation approval is pending.
  Explicit
  `install --dir` publishes the bundled guidance leaves and native
  `skill-installations.json` intent under a shared lock. Its private
  oracle maps to native `custom_install_uses_exact_target_and_does_not_invent_provider`
  and the repeated no-op assertion. The native-compatible build publishes both
  exact main Rust entry bodies. Provider guidance selection matches native
  `all_install_deduplicates_shared_targets_but_reports_stable_provider_order`
  and keeps shared directory detection neutral. Former-name retirement ports
  `skill_installation::retired::replace` and `SkillAssets::owns_retired`.
  It maps to native `install_replaces_verified_old_names_in_selected_and_registered_custom_roots`
  and `prior_framed_bundles_require_the_complete_unchanged_inventory`.
  The Claude `commands/team.md` keep-or-recoverable-backup flow matches
  native `install_with_publisher` and `files::backup` in private fixture homes.
  Claude picker hint matches `drivers::claude::picker::missing_hint_after_install`
  with bounded fake-only queries. Herdr back-key install maps native
  `herdr_install_command::run` and `setup::herdr_keys::publish`, including
  no-consent rendering, private candidate validation, a byte CAS, and the
  original dotfiles symlink and permissions. Pi publication maps
  `drivers::pi::user_extension` and `setup::provider_mod`, with the exact
  marker and rendered bytes checked against main Rust after normalizing the
  launcher path. Pi installation uses native consent, including explicit
  `--extension --yes` for a non-interactive publication. The public Go and
  native command fixture checks consent, foreign-file preservation, install,
  replay and refresh. The private built-in callback test under CLI-25 also
  exercised the exact rendered bridge before activation.
  Installer refuses a target that resolves to a file.
  Its experiment scope is the Go executable and Go home.

## gui-7 (GUI area: Remote and Colab through tmt-go)

- [x] `GUI-01` Remote owner-device suites on both parity arms: remote-operations (7) and remote-recovery (both phases) run the native tmt-remote the e2e image ships; it reaches Core through TMT_EXECUTABLE, the selected CLI (`.github/workflows/go.yml` typescript-parity allowlist).
- [x] `GUI-02` Colab real-binary acceptance on both arms (`colab-parity` job): Core-heavy subset first, then all specs. Closed (tmt-go-lead, 12-09): every acceptance spec file (`listAcceptanceFiles` in `go/scripts/colab-parity-identities.mjs`) runs in six shards on each arm, with one declared skip on both arms (the Ask held-grant case); all twelve legs and the `colab-parity` gate green in integration 48262121936 (poc/go 3cc3dd2ac8).
  - Claimed for this item, by tmt-go-lead's assignment (2026-12-06): `internal/adapters/drivers/codex` (`driver.go` launchCommand, `hooks.go` hook table writer) together with `hook_launch.go`'s call to PrepareManagedLaunch.
  - Fixed: a fresh managed Codex launch put `--add-dir <root>` before `--no-daemon`. launchCommand added `--no-daemon` for a fresh launch, so PrepareManagedLaunch only inserted the root. Now only an exact resume carries `--no-daemon` from the driver (native `CodexRuntime::resume`), and native `prepare_managed_launch` order is kept. The invocation hook table writes Core's entries in native insertion order (`hook_protocol::flat_command_entry`: type, command, timeout; added events after the caller's, in the order Core adds them). `TestFreshManagedCodexArgvMatchesNative` pairs the full fresh managed argv; `TestPlainDriverLaunchArguments` checks the driver and managed steps.
  - A caller's own `-c hooks` tables keep their source event and key order, like native's toml_edit decode with serde_json preserve_order (`digest/settings.rs::launch_settings`): `toml_order.go` reads the key order from the TOML source and orders the decoded values. `TestCallerHookTablesKeepSourceOrder` checks native's override bytes, and the pair's "caller hooks out of sorted order" row compares the whole argv against native.

## Sweep findings (2026-12-07)

From the full-sweep inventory on #6938 (go-5, static read of base `dea4487b03`;
comments 7475268989, 7475269447 and 7475270071). Each row is open until a
paired row or a port closes it.

- [x] Herdr-driver hint cadence (go-2). Ported and paired before this
  inventory's base was read again: see "Herdr driver hint" above
  (`runtime.HintDueToday`, `cli/driver_hint.go`,
  `TestHerdrDriverHintCadenceIsSharedWithNative`).
- [x] JavaScript number rules for editable JSON, read side (go-4, from go-5). Native
  `adapters/src/json_document.rs:6` `parse` normalises every number the way
  `JSON.parse` and `JSON.stringify` do (whole values become integers,
  non-finite values become null). The config half is already ported:
  `adapters/config/document.go:113-160` `writeEditableValue`, pinned by
  `adapters/config/files_test.go:180` and the unchanged
  `config.test.ts:505` case. Open is the read side, where native runs it
  before the typed decode of the workspace generations index
  (`workspace/generations.rs:62`), snapshot and built-in snapshot
  (`workspace/wire.rs:137`, `:243`), external command marker (`wire.rs:99`),
  capture stamps (`workspace/capture.rs:67` and the built-in store's
  periodic one, `:118`) and tmux pane metadata
  (`tmux/binding.rs:85`, `:163`, `:370`, `discovery.rs:145`,
  `metadata.rs:5`), so a field written `1.0` or `1e3` reads as an integer;
  Go decodes those fields straight into unsigned integers and refuses the
  document. Decided (lead, 12-07): port it with one shared owner of the
  number rule (`adapters/jsondocument`) and paired rows. The workspace
  documents have the pair
  `TestWorkspaceDocumentsReadNumbersAsJavaScriptDoesLikeNative`; pane
  metadata has the decoder unit
  `TestBindingMarkerReadsNumbersAsJavaScriptDoesLikeNative` and no pair of
  its own, because it uses the same reader the workspace pair proves on
  both arms.
  The built-in store's periodic stamp (`hook_capture.go` `admitPeriod`,
  native `capture.rs:118`) decoded the bytes directly and refused 1.0 or
  1e5; it now reads through the same normaliser, unit
  `TestBuiltinHookCaptureStampReadsNumbersAsJavaScriptDoes`. Thin: no pair
  possible, the stamp is read only by the hook worker of a live built-in
  host member and its result is not reported. The config read side has the
  pair `TestConfigReadNumberFormsOnBothArms`: 7, 7.0, 7e0 and 0.7e1 resolve
  to 7 and 1e400 and 7.5 are refused with the same document on both arms
  (run 47857485170).
- [x] `config --json` bytes (go-4). Native writes the document in source
  order (`cli/src/config_command.rs` `show_json` :185-236, serde_json
  preserve_order; `themeError` appended at :143) and prints every f64
  setting with a fraction (timeout 180.0, pollInterval 1.0,
  pasteEnterDelayMs 500.0). Go printed a sorted map and bare numbers: equal
  for a JSON parser, different as text. `cli/config.go` now writes native's
  order and takes each number's form from the setting's declared kind in
  `settingFields`. Pair: `TestConfigShowJSONBytesMatchNative` compares the
  whole document in three worlds (defaults, a global file, a local
  override), byte-equal in run 47867394252. A theme keeps the order the
  global file wrote it and reports the first problem in that order, as
  native (`config/document.rs` theme :194-213): two more worlds in the pair.
- [x] `--json` documents in native's member order (go-4). Go printed these
  from maps, so their keys came out sorted where native writes its source
  order (serde_json preserve_order): the same document to a parser, a
  different text. There is one helper, `orderedDocument`
  (`cli/ordered_document.go`); the upgrade and setup documents and the
  `talk` document, which had their own, use it too. Built in native's
  order: `channel inspect` (`channel_command.rs` :330-356, :424), `storage`
  (`storage_command.rs` :40-90), the compaction report
  (`database_compaction_command.rs` :16-28), `identity meta`
  (`identity_command.rs` :555-580), `driver ls` and `driver install`
  (`driver_command.rs` :36-63, :258-263), `host ls` with an ambiguous
  caller (`host_command.rs` :39-41) and the guarded add refusal
  (`binding_command.rs` :1168-1172). Byte-equal on both arms in run
  47879101205: `TestJSONDocumentsKeepNativeMemberOrder` (identity meta
  set; storage with sizes masked). The existing `driver ls` pair
  (`TestFixedPathDriverInstallUsesPrivateConsentAndNativeProbe`) also
  compares the text.
  Read and equal by the alphabet, unchanged: preamble show and set, the
  workspace socket hint, role show, identity status, error objects.
  `talk --json` wrote '<', '>' and '&' in a member (a reply body) as
  \u003c, \u003e and \u0026; with the one helper it writes them as they
  are, as serde_json does. By reading; no pair.
- [x] `name` on an external host pane (go-4): when the agent-name step gave
  a member and only the session added a warning, Go wrote agentName,
  warnings, session; native writes agentName, session, warnings, because
  the session's warning starts the array after session
  (`binding_command.rs` :953-972, `presentation.rs` `add_agent_name`
  :907-915). `externalBoundDocument` now orders by where the first warning
  came from. Unit rows in `TestOrderedDocumentsFollowNativeSource`; no
  pair: no external fixture gives a pane that cannot record a session.
- [x] The upgrade result documents as text (go-4). What the existing
  both-arm pairs compare: the complete PLAN document is compared with
  native's stdout as text (`extension_upgrade_complete_test.go`, the frozen
  plan and the provider plan pairs); the apply RESULT pair
  (`TestApplyCompleteProviderOffersPrivate`, native selected shared roots)
  parsed the document and compared only the providers rows as text; the
  pinned upgrade pair (`TestPinnedUpgradeRetiredSquadHintMatchesNative`)
  compared the parsed report. Added in those pairs, no new fixture: the
  apply result must be products, then exactly the expected providers rows,
  then interrupted, on native and on Go's own result type; the pinned
  upgrade report is compared as text after the parsed comparison. Open
  until green. Thin: no pair holds an apply result with product rows, and
  the child outcome is only seen inside the pinned upgrade report.
- [x] `extension ls --json` rows (go-4). Go's row had no `onPath` member
  (it was computed, in an unexported field, and only when an update was
  checked) and stood in struct order. It is now written as native builds
  it (`setup.rs` `Entry::facts`, `list_upgrade.rs` :272-343): the facts,
  channel, pinned, commands, onPath, shadowedBy, update when checked, a
  partial removal's status and hint, then cli and uses, and last an
  issue's status, path, detail and hint; onPath is computed for every row
  and then REMOVED before the rows are published (:399-401), which under
  serde_json's preserve_order is a swap remove: the row's last member
  stands where onPath stood (`orderedDocument.swapRemove`). The first
  version of this port published onPath and kept the build order; run
  47967013376 showed native's bytes (commands, then hint or uses, then
  shadowedBy) and three TypeScript rows of extension-install.test.ts
  refused the extra member.
  Native's `frozen` member is not written: no listed product is frozen
  (`INSTALLABLE_EXTENSIONS` is the whole product list). Unit
  `TestExtensionListRowFollowsNativeMemberOrder`; pair
  `TestExtensionListJSONBytesMatchNative` (whole document as text on a
  private prefix: nothing installed, ops installed, its link removed, a
  foreign command), open until green. Thin: an issue row with cli and uses,
  and `--check`, are in the unit only.
- [x] Closed on present proof (Ben 12-09, final gap review, #6938): Ordered documents pinned to native's source by a Go unit only
  (`TestOrderedDocumentsFollowNativeSource`), no both-arm row: `channel
  inspect` with an enrollment, a compacted or refused compaction, `host ls`
  with an ambiguous caller, the guarded add refusal. Each needs a live
  channel, a database with free pages, two caller hosts or a pane.
- [x] `driver ls` and `driver install` for a record with neither host nor
  runtime capabilities (go-2, read 2026-12-08): no such record reaches the
  document on either side, so there is nothing to port. Native's
  `Declaration` is Host or Runtime and nothing else
  (`tmt-adapters/src/driver_protocol.rs` :11–26; a missing `kind` is tried
  as Host and then fails, `kind` being a required member of
  `Capabilities`, `tmt-driver-protocol/src/wire.rs` :16–20), and Go's
  `driverDeclaration` answers one of the two or `ErrDriverRegistryInvalid`
  (`adapters/host/external_driver.go`), which every inventory reader
  returns before a row is built. The install approval path, traced to its
  end: `describeDriver` (`adapters/host/driver_approval.go`) decodes the
  driver's own answer as runtime capabilities when it says
  `kind: runtime` and as host capabilities otherwise, and refuses
  (`ErrDriverRefused`) when that decode fails, so a `DriverApproval`
  carries exactly one of the two; the first-party renewal reads the
  stored record through `driverDeclaration`. The third arm of
  `driverDocument` (`cli/host_list.go`) is therefore not reached on any
  path; it is left in place, unread by any row.
- [x] The default-root move's notice and the owner skill directory's mode
  (go-4), both shown by `TestManagedExtensionInstallMovesTheDefaultRootFirst`
  in run 47970902515. (1) Native tells the user on stderr when a command
  moved the former default data directory: `tmt: moved Core data directory
  "<former>" to "<current>"` (`config/paths.rs` :119-123, paths in Rust's
  Debug); Go printed nothing in any command. Ported in
  `activatedWorkerRoot` through `writeRootMoveNotice`; silent for the four
  commands whose native side passes an empty report
  (`discover_with_move_report(|_, _| {})`: database rename, database
  compaction, the skill refresh, the setup refresh), which use
  `quietCutover`. (2) Native creates an owner's skill directory with the
  process default mode (`skill_installation/owned.rs` :431-445, the
  function that writes `owners/<owner>/<digest>/<skill>`; an earlier
  version of this line cited the bundled store's `assets.rs`); Go's
  stage was 0700 and became the skill's directory. Now 0755. Units
  `TestRootMoveNoticeIsNativeSentence`,
  `TestOwnedSkillSnapshotDirectoryIsWorldReadableAsNative`. The TypeScript
  case that reads the notice (`native-installation.test.ts` :158) is not
  checked against the Go arm here. Open until the pair is green.
- [x] JSON written with `json.Marshal` (go-4): `encoding/json` escapes the
  angle brackets, the ampersand, U+2028 and U+2029, six bytes for one;
  serde_json writes them raw. 75 non-test calls used it (123 more are
  `encoding/json/v2`, which writes serde's escapes). None was hashed or
  compared as text in a way an escape could split (the upgrade fingerprint
  holds a number and two hex digests; the pane's opened option is compared
  with Go's own writing; the driver state compare-and-set and the pane's
  agent option bind the text as read). What differed: text a person reads
  (`config set user.name` with an ampersand wrote `\u0026` into the config
  file, native `config/document.rs` :366-368 `to_vec_pretty`; the nested
  source of `ls --detected --json`; a failed row of `upgrade --json`; the
  pane's agent option) and every byte bound measured on the encoding
  (1024 progress line, 2048 pty marker, 4096 driver and usage state, the
  operation's answer bound, 32 KiB pane option, 64 KiB Codex control,
  1 MiB driver request and discovery truncation), where Go refused or
  trimmed a text native kept. One definition now, `output.Marshal`
  (`jsonv2.Marshal` with `DefaultOptionsV1`, `EscapeForHTML(false)`,
  `EscapeForJS(false)`: `encoding/json`'s document, serde's escapes), and
  `output.EncodeJSON` is its text indented. `internal/jobcalendar` and
  `internal/driverprotocol` are pure leaves and keep a private copy of the
  expression; `TestMarshalWritesSerdeEscapes` in the three packages holds
  one text. No bound's value changed: the pi frame (7 MiB) and the Claude
  frame (6 x content + 4096) stay sized for six bytes a character, now with
  slack. Red-first rows: config file, discovery source, failed upgrade
  row, progress line (1024), driver state and usage state (4096), driver
  answer (4 KiB). Bounds with no pure row (they need a pty, tmux or a
  process): pty marker, pane option, Codex control, driver request,
  channel record, discovery truncation. A pane opened by a Go build
  older than this whose socket path holds one of the five characters
  carries the old encoding in its opened option, so closing it keeps the
  pane (never closes a wrong one); accepted before launch, no reader of
  the old form is kept. If tmt-go is ever installed before this
  lands in a release, revisit. Line-delimited frames now carry U+2028 and
  U+2029 raw, as native's do: the Pi extension's reader waits for byte 10
  and parses the whole line (`channel-extension.mjs` :50-61, embedded
  byte for byte) and Go's socket reader splits on `\n`
  (`channel/wire.go` :128-138), so neither cuts a frame there; Claude's
  own MCP stdio reader is outside this tree and is not read. No pair
  holds such text; open until a run is green.
- [x] Closed on present proof (Ben 12-09, final gap review, #6938): `ls --detected` human line (go-4): native prints the socket with a
  serde_json Value's Debug, `"tmux" on String("/path"): ok` and `Null` for
  none (`discovery_command.rs` :331-338; serde_json `value/mod.rs`
  :178-184). Go printed the JSON string. Ported;
  `TestDiscoveryHumanLinePrintsTheSocketAsNative`. Open until a pair or a
  run holds the line.
- [x] JSON string escapes (go-4): `encoding/json` writes U+2028 and U+2029
  as escapes even with HTML escaping off; native's serde_json escapes only
  the quote, the backslash and bytes below 0x20 and writes every other
  character raw (serde_json 1.0.151 `ser.rs` ESCAPE table :2147-2165). So
  every `--json` document and JSON file carrying text a user or an agent
  wrote (a reply body, a prompt, `check`'s output, a role, metadata)
  differed in bytes for those two characters. One writer now,
  `output.EncodeJSON` (`internal/output/json_text.go`), used by all twelve
  encoders that had `SetEscapeHTML(false)`: `output.Publish`; cli
  `resume.go`, `native_offline_install_merged.go`,
  `setup_guided_command.go`, `whoami_context.go`,
  `native_handoff_entry.go`, `extension_upgrade_plan.go`,
  `tick_status.go`, `integration_refresh_entry.go`; and three files
  written to disk, `adapters/install/setup_apply.go` (the setup record),
  `adapters/config/files.go` (config) and `adapters/runtime/
  hint_cadence.go`. It rewrites the two escapes only, escape by escape,
  so the text of an escaped backslash followed by "u2028" stays as it is.
  Unit `TestEncodeJSONWritesStringsAsSerdeDoes` (red first on the two
  separators): both raw, the six-character texts unchanged, the quote,
  the backslash and every byte below 0x20 in serde's forms, `<`, `>`, `&`
  and DEL raw, a byte that is not UTF-8 written as U+FFFD raw (this
  toolchain's `encoding/json` already does; a Rust String cannot hold
  one, native decodes lossily before it writes). Not covered: documents
  written by `encoding/json/v2` (`orderedDocument`, mcp), not probed for
  these two characters; and JSON built with `json.Marshal` outside these
  encoders. No pair holds such text; open until a run is green.
- [x] The child's TMT_HOME in the native-compatible build (go-4, by the
  lead's mandate in `internal/home`). `home.CompanionEnv` gave every child
  `TMT_HOME=<root>`; native gives an extension command only TMT_EXECUTABLE
  (`extension_command.rs` :69-78), a hook TMT_HOOK_DELIVERY and
  TMT_EXECUTABLE (`extension_hooks.rs` :299-303) and tick's `api` child and
  Digest the caller's environment unchanged (`tick/port.rs` :86-97,
  `clock.rs` :25-32). `home.ChildEnv` now hands those three the caller's
  environment in the native-compatible build, so TMT_HOME is the caller's
  or absent; the isolated build still pins its own root. Units
  `TestChildEnvIsTheCallersAsNative`, `TestChildEnvPinsTheIsolatedRoot`,
  `TestChildKeepsTheCallersHomeAsNative` (extcmd, exthooks, tick). A
  fourth child follows through `extcmd.Environment`: the release's status
  and restart child (`install/extension_remote_status.go` :190), which
  native runs as `/usr/bin/env -u GH_TOKEN -u GITHUB_TOKEN
  TMT_EXECUTABLE=<core> <release>` on the caller's environment
  (`native_install/post_upgrade.rs` invoke :193-220); the strip of
  TMT_HOME that stood there is removed (it could only take away an EMPTY
  value the caller set, which native hands on; an empty TMT_HOME is no
  root on either side), so only the two tokens go, as native's `-u`
  operands; `TestRemoteUpgradeEnvironmentKeepsTheCallersRoot` holds the
  exact entries the child receives. Three existing assertions on the pin are
  stated by flavor, the isolated text unchanged:
  `TestCompleteForwardsLiteralWordsAndIsolatesCompanion` (extcmd),
  `TestObserveRemoteUpgradeStatusUsesOnlyVerifiedPrivateRelease` and
  `TestCompleteRemoteUpgradeRunsOnlyExactPrivateReplacement` (install). Not
  traced and still on `CompanionEnv`: a host driver's call
  (`host/external_driver.go` :553) and the trial build's activated
  workers (`cli/upgrade_entry.go` :426). Open until a run is green.
- [x] Native lines outside its report (go-4; the 13 `eprintln!` sites of
  tmt-adapters and tmt-cli). Four are test output. `config/paths.rs` :121,
  the default-root move, is ported on its own line. `tick/lease.rs`
  :191-198: when the clock's storage open fails after the lease is held
  (`tick/clock.rs` :73-79) and releasing the dropped lease fails too,
  native writes "Tick lease cleanup unconfirmed: <code>" to stderr and
  still reports the open's error; Go discarded the release error. Ported
  in `finishClock`; unit `TestFailedOpenTellsAnUnconfirmedLeaseCleanupAsNative`.
  Native's 8 `io::stderr()` uses read too: six lines (the pane border
  hint, the two hook storage failure relays, the session-learning line,
  the hook budget and unavailable-context lines, `observer_pid=`), each
  with the same sentence in Go; one is a descriptor duplicate and one a
  test.
- [x] Closed with its children (Ben 12-09, final gap review, #6938): Codex cleanup lines (go-2; go-1 reads; found by go-4). Native tells
  a failed cleanup on stderr in seven places.
  - Launcher, ported (`drivers/codex/supervisor.rs`): "Codex supervisor:
    <error>" on withdraw (:272) and Drop (:279), and "Codex supervisor
    startup cleanup: <error>" (:187) when an enrollment failed and its
    retirement failed too, where <error> is `stop`'s (:208-232): "Codex
    supervisor failed; enrollment evidence is retained unless cleanup was
    confirmed" (the supervisor ended unsuccessfully), "Codex supervisor
    cleanup unconfirmed; enrollment retained" (it did not end in the wait,
    or the wait failed), or the withdrawal request's own I/O error. Go had
    the same three outcomes in `CodexLaunchLease.stop` and told them as
    one sentence of its own, "could not clean up the Codex message
    channel; inspect before retrying", through `warn`; an enrollment
    failure returned before that warning was registered and told nothing.
    Now `channel.CodexSupervisorError` carries native's text and
    `channel.CodexSupervisorLine` the line, printed bare as native's
    eprintln (`cli/run_foreground.go`, both sites). Unit
    `TestCodexSupervisorTeardownSaysNativeLines` on the mapping. Limits: a
    withdrawal request that timed out is "timed out" where native's is the
    OS's would-block text; no row forces a failing supervisor, so the two
    cli sites are held by the unit on the function they call, not by a
    run.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides), the hidden
    supervisor process: native prints "Codex enrollment cleanup failed: <error>"
    (`lease.rs` :171), "Codex channel cleanup failed: <error>"
    (`server.rs` :197), "Codex process cleanup failed: <error>" (:234) and
    "Codex file cleanup failed: <error>" (:305), each from the Drop of its
    own owner. Go's hidden entry answers a failed teardown with status 1
    and the server's failure document below, without those lines, and its
    teardown is not owner by owner: one `ownedCodexServer.stop` covers the
    process and its files, and `codexLease.withdraw` runs it and then the
    record's retirement and stops at the first error. A native prefix
    with a Go cause would be a line native never prints. The launcher's
    line above is what tells the user. Not read: where native connects
    the hidden process's stderr.
  All seven fire only when a cleanup fails; no pair reaches one. Open
  until a run is green.
- [x] The hidden channel server's failure document (go-2; sweep of the
  adapter areas). Native `channel_server_command.rs` publishes a failure
  with status 1 when `__channel-server` cannot serve: CHANNEL_UNSUPPORTED
  "No message channel is registered for that agent driver." for a harness
  with no registered channel, CHANNEL_SERVER_FAILED "The message channel
  server stopped." when the registered channel's server ends with an error
  (Pi registers a channel with no stdio server, `runtime/channel.rs`
  :585-595, so it is the second). Go answered status 1 and printed nothing
  on every path. Now `runChannelServerCommand`
  (`cli/run_codex_channel.go`). The serve error is the failure's cause,
  which native's human text does not show. Row
  `TestHiddenChannelServerFailureSaysNativeDocument`, red first in its own
  commit. Green in run 47997808481; on poc/go.
- Record, not work (a sweep's notes; no second pass under the 12-08 freeze): Sweep of `adapters/host`, `adapters/runtime` and `adapters/channel`
  for what native does outside its report (go-2). Read to the end:
  `private_file.rs`, `file_lock.rs`, `bounded_file.rs`'s read,
  `driver_protocol/registry.rs` and `process.rs`, `host.rs`
  CallerEnvironment, the Claude and Pi channel's creation sites, the Codex
  supervisor's stop. Only searched, a second pass is owed:
  `host/external/{session,caller,discovery}.rs`, `host/{launch,nested,
  driver}.rs`, `executable_trust.rs`, `runtime/session_presence.rs`,
  `check_command.rs`. Not covered: `host/pty.rs`.
  - Ported: the caller-refusal cache creates its missing directory, as
    native's `private_file::replace` does before it writes
    (`runtime/caller_refusals.go`; Go recorded nothing there). Row
    `TestCallerRefusalIsRecordedWhenItsDirectoryIsMissing`, red first.
  - Equal: publication locks, the staged driver registry and Claude and Pi
    records are 0600; the registry is read with no mode test; the channel
    socket is bound and then set 0600; enrollment makes `channels` and
    `channels/pi` 0700 and refuses an existing one that is not private
    (native's `ensure_private_directory` does not change a mode, so native
    cannot enroll Claude or Pi under a `channels` that Codex made 0755
    either); a runtime driver's locations request carries only the
    declared names that are set; the driver-call guard is presence; the
    Codex app-server is ended with SIGKILL to its group.
  - Labels, Go names a mode where native takes the default (the family of
    the install item "Modes of what ... creates"): a missing data root
    made for the driver registry lock is 0700 (native `create_dir_all`,
    0755), and so are the hints file's directory and now the refusal
    cache's.
  - Labels for the final gap review, Go refuses what native never creates:
    a Claude or Pi record that is not 0600 and the effective user's
    (`channel/record.go` privateRegular; native `read_no_follow` tests
    only a regular file within the bound, so it reads a 0644 record); a
    channel lock that is not 0600 and owned; a channel socket that is not
    0600 and owned before the sender connects; a channel directory that is
    not exactly 0700 on the strict opens (native's test is no group or
    other bit). Each is a safety gate and stays.
  - Ported since (its own item, "A host driver's environment"): what a
    driver child is given is `home.ChildEnv` plus the call guard.
  - Not observable in normal operation: a staged file's name (native
    `.<name>.<pid>.tmp` created new, Go a random suffix).
- [x] Closed with its children (Ben 12-09, final gap review, #6938): Modes of what the install, skills and setup code creates (go-4; 30
  native sites that create or set a mode, against Go's). Equal under umask
  022: every publication lock 0600; published files, provider mod files and
  setup backups 0600; backup, release and install directories 0700; release
  files by kind with the mode set again after creation; a handoff
  candidate's directory 0700 and its files 0600 or 0700; provider-side
  parents and the owner skill store 0755. Go names a mode where native
  takes the process default, so under a looser umask Go is the stricter.
  - [x] A missing ANCESTOR of an installation prefix: native makes it with
    the default mode (`native_install/publication.rs`
    `create_prefix_ancestors` :491-506, called at :157-159) and only the
    prefix, `lib`, `bin` and the root 0700 (:61-72, :160-165); Go made
    every missing ancestor 0700, so a directory above a custom prefix was
    closed to others. Now 0755. Unit
    `TestMissingPrefixAncestorsTakeTheDefaultModeAsNative`. Under umask
    002 or 000 native's ancestors are group or world writable (0775,
    0777) and Go's are not: Go the stricter, and the safer between the
    Mkdir and the open of the prefix. Native syncs each new ancestor and
    its parent (:501-506); Go syncs the parent of each one it makes
    (core-opus's read).
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): the bundled
    guides. Native creates `skill-assets/<generation>/<skill>/SKILL.md`
    and its directories with the default mode (0755, 0644;
    `skill_installation/assets.rs` :243-252); Go keeps them 0700 and 0600
    (`adapters/skills/assets.go` :35-83, asserted by
    `TestInstallPublishesPrivateGuidesAndRefusesChanges`). Go is the
    stricter. The tree sits under the global directory, which is 0700, so
    the difference shows only to a pair that records modes.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): the global
    directory when it does not exist yet. Native's skill lock, setup
    record and hook consent create it with `create_dir_all`, default 0755
    (`skill_installation/files.rs` :14, `setup/record.rs` :257,
    `extension_hooks.rs` :223), and storage sets it 0700 at every open
    (`storage/mod.rs` secure_directory :491-508); Go creates it 0700 in
    all four places (`install/guidance.go` :218, `setup_apply.go` :460,
    `exthooks/update.go` :60, `skills/assets.go` :35). It differs only
    until the first command that opens storage.
  Not matched to a native site: Go's `.tmt-skill-backups` for legacy
  guidance (`legacy_guidance.go` :52, 0755, as native's backups directory),
  the upgrade's staged executable keeping the original's mode
  (`upgrade.go` :77), the hook consent's `document-locks` 0700 and staged
  file 0600 (`exthooks/update.go` :179, :253; native tmt-extension-state
  `lib.rs` :151-158, :214 the same modes).
- [x] Closed with its children (Ben 12-09, final gap review, #6938): Exit status and signals of install, upgrade, extension install and
  tick (go-4). Equal: tick's signals (SIGINT and SIGTERM, no emergency
  exit; `tick/clock.rs` :71-72) and statuses (5 for a running clock, a lost
  lease, a changed schema, else 1; 1 for an incomplete minute); 130 with
  the same sentence for the archive install, the refresh after an upgrade,
  the extension upgrade and its whole plan, guided setup's interrupted row.
  - [x] An upgrade interrupted before activation said the context's text
    ("context canceled") as message and cause; native's checkpoint says
    "Native update interrupted." for both (`native_upgrade_command.rs`
    :86-95, :149-156, :694-703). Unit
    `TestUpgradeInterruptedSaysNativeSentence`.
  - [x] `extension install` subscribed no signal, so Ctrl-C ended the
    process without a report; native installs its interrupt
    (`extension_install_command.rs` :248-256) and says "Extension
    installation interrupted before activation." (repair: "Extension
    repair interrupted before activation.") with the inspection advice
    and 130. Go now subscribes and says the sentence, also for the
    missing-extension offer and guided setup, which use the same
    installer. Unit `TestExtensionInstallInterruptedSaysNativeSentence`
    holds the text; the subscription itself is not run on a seat's host.
    "Before activation" is true wherever Go can say it: the installer
    reads its context for the last time just before the rename that
    activates (`install/native_activation.go` :449, :458), as native's
    last checkpoint precedes its rename (`native_install/publication.rs`
    :447, :450); after it only a finalization error is returned
    (`nativeActivatedError`, never a cancel), and the Remote step returns a
    hint, not an error. Read for the local, the published, the upgrade of
    an installed one and the repair paths.
  - [x] The missing-extension offer and guided setup installed an
    extension without subscribing a signal either. Native subscribes for
    each installation alone: the offer runs the ordinary installer
    (`extension_command/missing.rs` :100, `install.rs` :50) and guided
    setup `install_offered_at` (`extension_install_command.rs` :374,
    from `setup.rs` :176), so an interrupt is told as that product's
    failure and, in setup, as the interrupted row with status 130
    (`guided/extensions.rs` :254, `guided.rs` :490-493). Go now
    subscribes around each of the two installer calls and releases the
    subscription after it, so Ctrl-C outside an installation keeps its
    default action as in native. No row: the subscription is not run on
    a seat's host; the row and status it leads to are held by
    `TestExtensionInstallInterruptedSaysNativeSentence` and the guided
    outcome tests.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): SIGTERM and a
    second SIGINT in an installer. Native's install, handoff worker,
    upgrade, extension install and whole extension upgrade call
    `Interrupt::install()` (`native_install_command.rs` :39, :133,
    `native_upgrade_command.rs` :53, `extension_install_command.rs` :249,
    `upgrade_all/complete.rs` :899), which subscribes SIGINT only and
    keeps a second SIGINT as the default action (`interrupt.rs` :53-58;
    signal-hook 0.4.4 `flag::register_conditional_default`); the upgrade
    removes that for its activation part alone (`complete.rs` :20-22). So
    a `kill` or a second Ctrl-C ends native at once with the signal's
    status and no report. Go's `interrupt.NotifyTermination`
    (`native_offline_install_merged.go` :35, `native_handoff_entry.go`
    :103, `upgrade_entry.go` :96, `extension_install_entry.go`,
    `extension_upgrade_complete.go` :786, `extension_upgrade_plan.go` :90)
    cancels on SIGINT and SIGTERM and swallows later ones: it finishes
    its checkpoint, cleans up, reports and exits 130. Go the more
    careful side.
- [x] Closed with its children (Ben 12-09, final gap review, #6938): The environment native reads in install, release, config, skills and
  tick (go-4; 21 names read at 32 native sites against Go's). Equal: TMT_HOME
  and XDG_CONFIG_HOME for the root (an empty value is no value on both
  sides), HOME (Rust 1.98.1 home_dir takes the account's home for an empty
  HOME, by a probe; `invoke.HomeDir` the same), SHELL, ZDOTDIR and
  XDG_CONFIG_HOME for the completion startup file, HERDR_CONFIG_PATH,
  GH_TOKEN and GITHUB_TOKEN (not UTF-8 or empty is no token; both removed
  from the handoff child), the providers' own directories (empty is unset),
  TMT_HOOK_DELIVERY (set, even empty, is nested), PATH for the setup
  launcher and the Digest command (unset is one empty entry).
  - [x] TMUX_PANE for the tick lease: native records the pane only when it
    is UTF-8, not empty, at most 128 bytes and without a control character,
    and otherwise acquires without one (`tick/lease.rs` :137-139); Go passed
    any non-empty value on and `Acquire` refused it as TICK_INPUT_INVALID.
    Unit `TestLeasePaneDropsAnUnusableValueAsNative`.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): PATH set and
    empty in provider detection. Native has one entry, the working
    directory: `env::var_os("PATH").map(split_paths)`
    (`skill_installation/providers.rs` :39-41; Rust's `split_paths("")`
    is `[""]`, captured from a rustc 1.98.1 probe), which `find_command`
    (:188-193) resolves against the working directory, so a regular file
    named like a provider command there detects that provider. Go's
    `filepath.SplitList("")` has no entry in `detectedOwnedSkillRoots`
    (`owned_skills.go`) and the setup upgrade plan
    (`setup_upgrade_plan.go`): Go is the stricter, and does not find a
    provider binary in whatever directory the user stands in. An unset
    PATH (no entry) and an empty entry inside a list are equal.
    The package is split on it (core-opus's read): the other readers of
    PATH already take the empty value as the working directory, as native
    does: the skill installation's own detection (`providers.go` :79, the
    same `provider.detected`), the launcher for Herdr and Pi
    (`herdr_keys.go` :64, :134, `pi_extension.go` :44), the Claude picker
    (`picker.go` :22) and the setup launcher (`setup_apply.go` :89). Only
    these two sites refuse it, so the review decides one rule for all.
  - [x] OPEN, the lead's package: `home.CompanionEnv` gives every child
    `TMT_HOME=<root>` also in the native-compatible build (extension
    dispatch `extcmd/dispatch.go` :145, the hook probe `exthooks/probe.go`
    :99, tick's jobs and Digest `tick/run.go` :63). Native gives an
    extension only TMT_EXECUTABLE (`extension_command.rs` :69-78,
    `extension_hooks.rs` :299-303) and tick's `api` child the caller's
    environment unchanged (`tick/port.rs` :86-97, `clock.rs` :25-32). The
    child resolves the same root; it differs where an explicit TMT_HOME
    means something (the managed move of the default root, as
    `extension_remote_status.go` :194-200 already says for the release
    child) and for a child that reads TMT_HOME itself.
  Not compared: a PATH that is not UTF-8 at timer installation (native
  refuses with its PATH sentence, `tick/timer.rs` :103).
- [x] A direct config update no longer reports "configuration changed
  since preview" from its read BEFORE the lock (go-4; #7400, seen once in
  the hosted race run 48000793117, `TestDirectConfigUpdatesKeepBothKeysAndRefuseAnOlderPreview`).
  `adapters/config` `readAt` looked at the name twice (Lstat, open, then
  `os.SameFile`) and called a concurrent update's rename between the two
  looks a change, so a direct edit, which is meant to apply to the latest
  document under the lock, could be refused. Native's preflight is one
  no-follow open and the handle's metadata (`config/document.rs` update
  :349-354; tmt-extension-state `document.rs` read :61-63;
  `bounded_file.rs` read_no_follow :40-66) and cannot say "changed".
  `readAt` is now one `sys.OpenEntryNoFollow` and the handle's Stat: the
  kept handle is the thing judged and read, which is stronger than
  judging the name and then comparing (core-opus's read); a
  link or another non-regular entry is refused with the same sentence as
  before; the conflict of a previewed write is still found by comparing
  bytes under the lock. Unit
  `TestDirectConfigUpdateReadBeforeTheLockNeverReportsAChange` (one writer
  renaming 300 times while three readers take that read): red three times
  of three before, green after.
- [x] Closed with its children (Ben 12-09, final gap review, #6938): Documents built from maps outside the CLI (mcp, channel, api,
  about a hundred literals): protocol requests and replies a client
  parses; their member order against native's is unaudited.
  - [x] Accepted (Ben 12-09, final gap review, #6938): Divergence for the final gap review (Ben decides): the protocol
    messages of mcp and of the Claude channel server, and the requests to
    the Codex app-server, are written with sorted keys
    (`adapters/mcp/protocol.go` `json.Deterministic`, `adapters/channel/
    wire.go`, `plan.go`, `codex_*.go` from maps) where native writes its
    literal's order. Member order is not part of JSON-RPC, and no pair or
    TypeScript case compares these bytes. Examples (go, then native):
    initialize `{"id":1,"jsonrpc":"2.0","result":{"capabilities":…,
    "instructions":…,"protocolVersion":…,"serverInfo":…}}` against
    `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":…,
    "capabilities":…,"serverInfo":…,"instructions":…}}` (`mcp.rs` :55,
    :130-132); an error `{"error":{…},"id":2,"jsonrpc":"2.0"}` against
    `{"jsonrpc":"2.0","id":2,"error":{…}}` (:51); a tool result
    content, isError, structuredContent against structuredContent,
    content, isError (:160); a tool definition and its inputSchema
    (`mcp/tools.rs` :189-193); the Claude `--mcp-config` argument
    `{"mcpServers":{name:{"args":[…],"command":…}}}` against command
    then args (`drivers/claude/channel.rs` :274-286).
    The tool result's TEXT needs no port: a tool's resource is the cli
    report's own document (`cli/mcp_entry.go` :50-53, :109-148), written
    in its struct order; the only maps inside those reports are written
    sorted by the cli too, and are sorted on native (a failure's
    `current`). No resource reachable from the eight tools is or holds a
    map whose native order is not the sorted one.
  Equal by lines: the terminal row, the room document, the identity
  action result, the consumption reading's top level with rateLimits,
  account and credits.
- [x] Driver address colour (go-4, from go-5). Native `cli/src/driver_style.rs:7`
  `token` maps a driver descriptor's hue to a style role (magenta review,
  cyan link, amber waiting, green working, neutral or not built in dimmed)
  for the address cell of the human `ls` row
  (`binding_command/presentation.rs:421`). Ported: `core/driver.go`
  `BuiltinDriverHue` (88f3b2ccd2, drift guard f84f0bebd1) and
  `cli/driver_style.go` `driverToken`, used by `binding_list.go`
  `writeListRow` (11c98d2e5d), with the units `core/driver_hue_test.go` and
  `cli/driver_style_test.go`. Pair:
  `TestListPaintsDriverAddressesLikeNative` runs `ls` with CLICOLOR_FORCE
  on both arms for one offline member per hue class (amber, green, neutral,
  not built in) and compares the bytes; Go's four cells are pinned. Green
  and byte-equal in run 47857485170; native colours on a pipe under
  CLICOLOR_FORCE too.
- Thin coverage, found by counting native-paired tests per module (each needs
  pairs, not a port):
  - [x] `tmt answer` (go-2): native `cli/src/answer_command.rs:61`
    `answer_failure` and `core/src/request/inbox.rs:57-58`
    (`ANSWER_NOT_WAITING`, `ANSWER_AMBIGUOUS`) and the `--request`
    selection (`request/service/answers.rs` answer_target :117-160) are
    paired by `TestAnswerSelectionAndRefusalsMatchNative`
    (`adapters/api`, storage only): whole JSON documents with exits, the
    human form of the two rejections that carry lines, and the stored
    attempts and responses after each row. Rows: nobody waiting; two open
    requests (a CRLF first line, an empty first line); `--request`
    choosing one; a request addressed to someone else; a request another
    originator sent; neither originator nor request; an unknown
    originator; answered by name; the originator given as its UUID.
    Run 47847123845: every refusal equal; the success document's key
    order differed (native adds `notification` last) and is now native's.
    Not paired: an expired attempt (the CLI takes no clock) and a prompt
    no longer retained ("(prompt no longer retained)").
  - [x] Digest summary (`adapters/src/digest/summary.rs:5` `wake_step`, the
    body of `digest.wake.step`). The states were already paired by behaviour
    (`TestAPIWakeStepLiveMatchesNativeBytes`: unavailable, delivered with
    the pasted summary line, nothing_due inside the spacing;
    `TestAPIWakeStepOfflineMatchesNativeBytes`); no test cited the file.
    Added: `TestAPIWakeStepScanCursorMatchesNative` for the scan over more
    candidates than the limit and its stored resume point (`:41-86`). Not
    paired: the `uncertain` state (`:68-72`) and the budget deadline
    (`:42-45`), which need a paste failing halfway or timing; their cover is
    the Go-only `adapters/digest/wake_test.go`
    (`TestWakeSpendsOneAdmissionAndSettlesExactClaim`,
    `TestWakeCanceledAfterClaimReleasesWithoutTransport`). An urgent count
    above zero in the answer and the pasted line is not paired either: an
    urgent request is not held under a plain policy, so it needs a
    receiving-hold world the live pair does not seed.
  - Talk-side Digest flush (TS gap group 12): native
    `cli/src/talk_command/preparation.rs:236-259` maps to
    `cli/talk.go` `flushTalkRecipient`, one owner with check
    (`cli/check.go` `flushIdleDigest`). Pair
    `TestTalkWarnsAboutTheRecipientsChecklistAndStillQueuesLikeNative` names
    its sender; the anonymous shape is covered by the TypeScript row only
    (`digest-delivery.test.ts` "diagnoses a target checklist error without
    rejecting a new talk from its sender"). The whole warning line is
    compared, with only the checklist owner's ID masked. The passthrough
    call has no pair of its own.
  - [x] The warning's detail is native's text (go-2). For the fixture's
    refused checklist row (created_at_ms -1) both readers refuse; native
    prints classify's "<operation> failed" for the read
    (`storage/requests/digest.rs` active :317-323, `storage/errors.rs`
    :130-142; Display is the message only) and Go printed the driver's
    `sql: Scan error …`. `adapters/storage/digest.go` activeDigest now
    answers "Read active digest checklist failed" with the driver error
    kept as its cause (`TestActiveDigestReadFailureCarriesNativeText`).
  - [x] Checklist-attempt and stranded-claim reads use native's operation
    labels (`storage/requests/digest.rs:305–315,534–549`). Checklist history
    distinguishes the watermark read, retained evidence read, statement
    preparation and row read (`:713–763`). Each retains its SQLite cause.
    `TestDigestReadsClassifyFailuresByNativeOperation` pins the six
    failure paths without changing the stored evidence.
  - [x] Digest API. The first reading ("no pair found") was wrong: the
    accepted path of `digest.policy.set`, `clear`, `show` and
    `digest.stats.show` is in `TestAPIValidInputAnswersMatchNativeBytes`,
    malformed input in
    `TestAPIAdmissionAnswersMatchNativeBytesForEveryOperation`, and
    `digest.checklist.history` in
    `TestAPICollectsContentFreeSettledChecklistEvidenceWithAnImmutableMonotonicCursor`.
    Added for what those left out: `TestAPIDigestPolicyRefusalsMatchNativeBytes`
    (`core/src/request/service/digest.rs:225-275`: inactive identity, owner
    or setter, `untilMs` not in the future, `maxHoldMs` out of range or on a
    clear, stale revision on set and clear, a list naming an inactive
    identity, a policy read after expiry),
    `TestAPIDigestStatsMomentsMatchNativeBytes` (`:304-350`: held, due,
    claimed and delivered; the branch taking the next orchestration
    receiving change is not paired, the world seeds no schedule), and in the
    history test paging through `nextAfter`, a non-delivered outcome and the
    codes of its three refusals (`:397-440`).
  - [x] Install progress screen: `cli/src/native_progress.rs:182` frames are
    covered by Go-only tests (`cli/upgrade_progress_test.go`,
    `cli/extension_upgrade_progress_test.go`,
    `cli/extension_upgrade_parent_test.go`) with native's snapshots as
    provenance, and stay so: native draws the screen only in `tmt upgrade`
    and guided setup, which fetch from the public release URLs, so no
    both-arm frame pair is possible without the network. That covers
    `observed_install_and_upgrade_share_bounded_plain_frames`, the decoder
    cases and the terminal cases (cursor hidden and restored, ticker, short
    PTY compaction, output above running blocks, closed screen). The plan
    is paired (`TestExtensionUpgradePlanMatchesNativeWithoutDiscovery`), and
    the plain output of a local `extension install`, which draws no
    progress on either arm, by
    `TestLocalExtensionInstallPlainOutputMatchesNative`.
    Not pairable: native's release source is a constant with no test
    seam. No TypeScript row asserts a progress frame either: the real
    upgrades in `test/native/extension-install.test.ts` and
    `native-installation.test.ts` run with `--json`, and the one
    non-terminal text upgrade
    (`keeps independent official product pins and leaves retired Office
    bytes untouched`, selected in go.yml) asserts only the retired Squad
    hint and exit 0.
  - [x] `adapters/src/native_install/artifact.rs:36`: archive validation is
    paired (`TestLocalExtensionArchiveMatchesNativeValidation`, 24 rows): the
    first 11; missing, empty and non-executable required files, set-user-ID,
    executable metadata, duplicate directory and the entry bound; a
    truncated archive after the checksum and a malformed manifest (decoder
    wording differs by runtime, so the refusal and its effects are compared,
    not the text); the compressed (64 MiB) and expanded (128 MiB) bounds;
    another product's release and two releases claiming the archive. Rows
    refused before archive processing also require that native created no
    prefix. Not paired: manifest `select` (:136) without `--archive`, and
    the download path (`acquire_candidate` :319): native's release source
    is the public URLs in `native_install/online.rs` with no private seam,
    so it rests on the install TypeScript rows.
  - [x] `adapters/src/native_install/artifact.rs:136`: manifest `select`
    with its `metadata` is `release.selectNativeManifestArchive`, the one
    reader behind `SelectNativeCLIArchive` and `checkNativeProductManifest`
    (the CLI's upgrade, the alpha manifest, published extensions and the PR
    payload). It reads the manifest raw, as native's JSON value: an artifact
    or a release whose member has another JSON type fails its comparison
    and is skipped, and only the selected entry and the releases naming it
    are checked. Go decoded the whole manifest into structs, so one such
    member anywhere refused it ("Invalid native manifest JSON."): an
    installed build could not have upgraded past a manifest with a later
    artifact shape. The refusals are native's sentences in native's order;
    "releases or artifacts are missing" is now native's two.
    `TestNativeManifestSkipsEntriesOfAnotherShape` holds twelve shapes for
    the CLI and an extension, `TestNativeManifestRefusesWhatNativeRefuses`
    a row per sentence. Units only: the download path has no private seam.
    Go only: a manifest that is not JSON keeps "Invalid native manifest
    JSON." where native passes serde_json's text on; the version is
    returned as written and admitted by each caller's comparison, where
    native parses it in `metadata` ("Native release version is invalid."):
    a manifest version that is not one ends as the caller's disagreement
    sentence, the same refusal with other words.
    `nativeManifestCoreSchema` needed no change: native decodes
    `tmt_application_schema` into a typed value as well.
    `nativeArchiveInventory` (native `inventory_bytes` :236-287, the CLI
    archive's decode) had the same fault over every artifact's `assets` and
    reads only the selected artifact's now; an asset without a text `path`
    is native's "Invalid archive asset path.", and two `skills` entries are
    an unexpected inventory before the CLI's no-skills sentence
    (`TestNativeArchiveInventoryReadsOnlyTheSelectedArtifact`).
  - [x] `core/src/native_install.rs:163`: `select_upgrade` for the CLI's
    own `tmt upgrade --to`. Native parses any SemVer and asks the channel
    (`Channel::accepts`: stable has no pre-release, alpha's first
    pre-release identifier is `alpha`); the index's canonical grammar is
    discovery's check, after the selection (`release.rs:216`). Go parsed
    `--to` and the installed version with the index's grammar, so
    `--to 1.2.4-beta.1` was a bad selection where native says the version
    does not belong to the channel, and `--to 1.2.4-alpha` was a bad
    selection where native's discovery says "Release index requires a
    canonical stable or alpha version.". `release.SelectNativeUpgrade`,
    `Plan` and `NativeInstalledVersion.Validate` use
    `release.SemanticVersion` (the semver crate's grammar, error words,
    precedence and total order) now; the index keeps `parseNativeVersion`.
    Units: `TestNativeUpgradeSelectionTakesAnySemVer` and
    `TestNativeDiscoveryRefusesANonCanonicalExactVersionBeforeAnyFetch`
    (no fetch is made). Not paired: both arms refuse or find nothing, for
    a version nobody published. `release.SemanticVersion` is the one
    SemVer reader: `adapters/install`'s `extensionVersion` is that type
    and its parse, precedence, total order and the channel rule
    (`NativeChannel.Accepts`, native `Channel::accepts`) are release's;
    the reader was install's, moved whole, so no extension answer
    changes. `TestSemanticVersionOrder` and `TestSemanticVersionRefusals`
    hold the order and the crate's refusal words, which no test held.
- Not ports: `adapters/src/repository_remote.rs` and
  `core/src/repository_id.rs` have no caller in `rust/` or `extensions/`
  (native dead code, reported to Core by the lead);
  `tmt-invoke/src/line_channel.rs` serves only the Colab, Ops, Remote and
  Digest companions and stays out of scope.

## Branches kept for the merge-time cleanup

Nobody deletes these before the merge (the lead's decision, 2026-12-08);
each holds a commit that is not on `poc/go` by patch id.

- `go-3/cli48i-wip` (d700dcc2a9, 2026-12-05): the root cutover before
  every ordinary command. Superseded by go-2's landed form (`CLI-48i`);
  not compared file by file.
- `go-3/cli34-891-wip` (bc64c76f03, 2026-12-03): superseded by
  98d328dd34 (case 891); one wip commit, the paired test that stopped at
  the then unported `__hook --worker`, never landed.
- `go-3/enxio-probe` (75526f4b47, 2026-12-05): two CI-only probe commits
  for the macOS `fork failed` (ENXIO) note under `CLI-34`. Never for
  `poc/go`; kept for the next real hit.
## Found after the freeze (final gap review, not ported)

Accepted as they are (Ben 12-09, final gap review, #6938): these four stay as recorded, not ported.

- (go-4) A FOREIGN `tmt` command link beside a real installation at
  uninstall. Native: `remove.rs` plan_current_product_removal :144,
  `Ok(_) => plan.kept.push(link)`, the plan keeps it and goes on. Go:
  `native_managed.go` checkNativeCommandLink, "Refusing to replace %s.
  Remove it using its original package manager or choose another
  prefix.", through the removal read, so the whole plan stops.
- (go-2) Session-refresh diagnostics (from the `CLI-29` #7373 hook storage
  diagnostics entry): session-refresh diagnostics. The entry said native
  distinguishes a storage error from a missing context
  (`provider_hook_command.rs:1885–1900`); Go's `claudeStartContext`
  (`cli/hook_callback.go`) returns the same unavailable result for a failed
  read, no committed binding, another binding and no session. Looked for
  (go-2, 2026-12-08): the Claude session-refresh read that tells the two
  apart; the citation now lands on the usage-locator fallback, and two greps
  by name found no single function. Not compared further.
- (go-4) `skills.available` when the release's skills cannot be read at
  a refresh. Native: tmt-cli `extension_install_command/skills.rs`
  :149-150, `json!({"status": "current", "available": [], "published":
  [], "removed": []})` set before the failing read. Go:
  `extension_install_entry.go` `newExtensionSkillPublication(installed.Skills)`,
  the names of the receipt.

- (go-4) NOT COMPARED: a release of a product without a hosted tree that
  declares one. Native: `native_install/artifact.rs` :534-538,
  `"The release declares a hosted tree but carries none."`, since
  `hosted_tree::is_file` admits no path of such a product. Go:
  `install/extension_receipt.go` collects `dist-hosted/` paths with
  `product == "colab"` first; what it answers for that release was not
  read.
- (go-2) The Claude channel send's identity check. Native:
  `drivers/claude/channel.rs` send_within :569-641 checks the record's
  version and `binding_id` (:593), never its `identity_id`. Go:
  `channel/send.go` SendClaude, `record.IdentityID != string(in.Identity.ID)`
  -> `denied(ChannelMismatch)`, kept when A4 removed the pane comparison
  beside it (#6938).
- (go-2) The process-name requirement in Go's bound-main proof. Native:
  `process/runtime.rs` binding_runtime :253-297 checks only the recorded
  runtime key's liveness (its ancestry for an ended session) and the launch
  owner, and tmux input names no agent (`tmux/binding/actions.rs` :95-102).
  Go: `runtime/bound.go` foregroundProvider admits the recorded runtime
  only when its command is a registered driver name (probe run 48344044503:
  a resumed Codex fixture named `codex-channel-f` was refused there).
- (go-3) NOT COMPARED: the other users of native `identity_context::required`
  (notes, room, identity show, exchange, answer, send-now, terminal) with a
  stale, aliased or foreign caller. Native: `identity_context.rs` :80-89,
  an unresolved caller pane is IDENTITY_REQUIRED. Go: only `role` takes
  `selectRequiredIdentity` (the caller-context port, #6938); the others
  keep `selectIdentity`'s PANE_NOT_FOUND unless they map it themselves.
