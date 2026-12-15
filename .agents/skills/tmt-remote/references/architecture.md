# Remote architecture

The seams with Core, other extensions and Colab are in
[ARCHITECTURE](../../../../ARCHITECTURE.md#remote-extension); behavior is owned by the
[channel contract](../../../../contracts/remote-channel-v1.md) and its
[hard lines](../../../../contracts/remote-channel-v1.md#user-path). This reference owns
Remote's internal structure.

## Boundaries

- `go/internal/remotecmd` owns command dispatch, restart and the
  [lifecycle](../../../../contracts/remote-channel-v1.md#local-cli-discovery).
  `go/internal/remoteprotocol` owns the wire format. Under `go/internal/adapters/remote`,
  `door` serves the embedded [browser SDK](../../../../extensions/tmt-remote/typescript/remote-client/README.md),
  `mount` hosts extensions and `control` serves the local owner.
  `go/internal/adapters/storage/remotestore` owns `<dataRoot>/remote/` on the
  [state leaf](#shared-extension-state).
- Core calls use only public Core JSON. Dispatch pins the UUID and the name; a bare UUID is
  used only for capture.
- Remote owns member and channel authority and local effect fences.
- Related: [door](door-and-discovery.md), [object backends](object-backends.md),
  [release](../../tmt-release/SKILL.md),
  [extension-serve](../../../../contracts/extension-serve-v1.md).

## Module owners

The Go packages own production changes. The module names and Rust paths below
describe the reference implementation at [the cutover revision](https://github.com/tmt-ninja/tmt/tree/1e9574057bc952de5a39f7993209a4660060f6b6/extensions/tmt-remote/rust/tmt-remote).
CI builds the store peer and comparison door there using its original lockfile.

`canonical`, `crypto` and `wire` have no I/O, clock, storage or `CoreClient` access.

| Module                                   | Owns                                                                                                                                                                                                                         |
| ---------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `main`, binary-private `serve`, `core`   | CLI dispatch, foreground/background composition and startup calls; `CoreClient` runs fixed public API, list/identity/check and receipt-bound reply via `TMT_EXECUTABLE`                                                      |
| `http`, `routes`, `site`, `limits`       | Loopback door framing and bounds, `/r/` binding routes, route dispatch; every bound is named in `limits`                                                                                                                     |
| `wire`, `canonical`, `crypto`            | Strict JSON admission with exact payload bytes, framing/fingerprint codecs, signature and HMAC verification                                                                                                                  |
| `session`, `admission`                   | `session.open`, one normal message in flight per session, durable sequence consumption and admitted permits                                                                                                                  |
| `message`                                | Common signed-message receive service: session admission, operation/journal hand-off and signed refusal/audit responses; foreground composition owns the service, not a backend                                              |
| `transport`                              | Pure envelope/result driver port (`append`, finite `subscribe`, explicit `ack`); loopback `routes` forwards to the injected common service, never owns admission/effects                                                     |
| `journal`, `budgets`, `audit`            | Metadata streams and recovery ownership, persisted budgets, audit written in the owning transaction                                                                                                                          |
| `operations`, `approval`                 | Dispatch/read operations over the public core API; local held-operation confirmation on the control socket                                                                                                                   |
| `authority`, `members`, `store`, `state` | Scoped members/machines and typed grants in one Store; schema history, layout/machine key/serve lock                                                                                                                         |
| `pairing`, `control`, `devices`          | One pairing offer per run, owner-only control socket for discovery/stop and shared grant/session cleanup and revision-fenced member/machine effects                                                                          |
| `mount`, `shell`, `pages`                | Allowlisted mounts, bounded display-only describe composition, static pages and embedded assets                                                                                                                              |
| `reads`                                  | Owner browser reads: Digest usage, savings, interval simulation and limits, with serve-local single flight ([contract](../../../../contracts/remote-channel-v1.md#owner-browser-reads)); public CLI only, no state or worker |
| `objects`                                | Object backend trait and `LocalFs`: the `objects.db` ledger and extension-private payload trees under the serve lease; the channel and config belong to `object_service`                                                     |
| `object_service`                         | Lease-bound single-flight setup and recovery, readiness, origins, admitted observation and upload                                                                                                                            |
| `tmt-extension-objects`                  | Shared object protocol DTOs, bounds and Unix carrier; no backend or policy                                                                                                                                                   |

Local object recovery stays in `object_service::activation`'s existing scoped worker.
Failed startup setup seeds its queue; each Local dispatch Hub has a weak sink to the same
queue for its first end event. Backoff and attempt bounds live in `limits`; healthy channels
have no scheduled work.
No control operation, polling thread, second registry or storage opener is added.
Mounted tunnels end with their object generation: removing an origin directly shuts down both
transport sockets outside the origin registry lock, including a late transport binding.

`operations` forwards Core list evidence; the [operations contract](../../../../contracts/remote-channel-v1.md#operations)
owns activity validation, post-read observation time and advisory decoding.

`Operations::read` brackets fallible Core observations with `MessagePermit::revalidate`.
Core runs outside the live-session and Store mutexes, with no SQLite authorization transaction
held. The post-check runs before returning a result, including after a Core error; recovery
settlement and state-changing effects retain their separately owned durable fences.

Local device trust belongs to the [loopback driver](../../../../contracts/remote-channel-v1.md#transport-binding-loopback-http). Colab owns content admission.

Rules that are easy to get wrong:

- **One message receiver.** Foreground `serve` constructs one `message::MessageService`
  over the existing session and operation owners and injects it into the local `routes`
  driver. Ingress direction is driver → message → session/admission/operations, never
  a backend-specific verifier. The pure `transport` port only carries exact bytes and
  untrusted origin metadata; signed refusals and effect uncertainty stay in the common
  owner. A finite subscribe does not acknowledge; only the explicit signed ack does.
- **One opener.** `store::Store` opens only with the `state::Serving` proof of the
  serve lock. Pairing and members commands reach state through serve's control
  socket. Local `members` takes the serve lock when stopped.
  The staged Go adapter in `go/internal/adapters/remote/control` binds under
  the serving lease. Its caller schedules independent sessions and joins the
  accept loop. Control interrupts reads, waits for sessions and removes its
  own socket before the caller closes the store. Restart admission shares one
  deadline across pairing, live sessions, held work and object readiness.
  A connected peer error or lost mutation reply never authorizes offline retry.
- **Authority lives in the transaction.** An effect runs in `Store::effect`: it
  rereads the persisted grant (revision, liveness, scope, recipients, expiry)
  inside an IMMEDIATE transaction and performs the core call under that fence. A
  new check outside the transaction is a race with revocation.
- **Revoke respects the fence.** SQLite authority writers wait at most
  `limits::AUTHORITY_WAIT` (5 s), then refuse contention without a mutation.
  Effects remain inside their IMMEDIATE transaction; a successful revoke follows
  its release. A timeout never means an in-flight effect was undone or may be resent.
- **Uncertainty keeps identity.** The `dispatching` audit row commits after the
  core call; recovery uses the adopted frozen intent and core's idempotent
  operation ID (`dispatch.show` before any `dispatch.create`) and never infers
  "no effect" from a missing row. Fixed read operations bypass journal adoption;
  they retain signed admission, sequence and call budgets. Recovery observation settles only a
  newly learned definitive original outcome. Stable polls never write ownership or entries,
  retry or send. A full stream drops its oldest entries (`make_room_for_entry`), and a full
  ownership table drops read leftovers and the oldest finished records
  (`make_room_for_operation`); held, dispatching and uncertain records are never evicted.
- **Serve lease.** Serving deliberately remains a specialized File-held guard: the shared
  Guard explicitly unlocks on drop and cannot retain invocation descriptors. Holder metadata
  is unavailable and means unknown; never infer authority from a PID. `Serving::retain_for_invocations` clears close-on-exec on the
  lock file so invocation children inherit it; closing never unlocks. A restart
  refuses while an orphaned child lives; unconfirmed cleanup disables writes until
  a fresh lease-owning run. The lease test is a real-process SIGKILL probe in
  `core_tests.rs`.
- **Pre-auth stays generic.** Refusals before a verified signature are one 404
  with no inventory. A verified fresh open may receive the contract's signed
  rejected-open envelope without allocating a Session or sequence row. Fresh-open stored-key
  proof checks retained valid authority before classifying disabled/expired, rechecks identity
  under live -> Store locks, reserves the nonce and charges Call. Ordinary admission still
  requires a live grant; unknown/deleted/corrupt keys remain opaque. The `tmt_door` cookie
  only identifies a device context on mounted paths; `/r/` refuses cookies. `session` retains
  live tokens plus one latest-token alias per device, rebinding that pointer to the deterministic
  current-revision survivor described in the
  [contract](../../../../contracts/remote-channel-v1.md#signed-envelopes).
  A new cookie retires the superseded alias; authority loss or no survivor deletes device mappings.
  A transport-only `tmt-session` identifier must belong to that cookie device; it is stripped before forwarding.
- **Mount trust.** Mounted extensions share one trust domain behind the door.
  The static Remote-owned short-entry table forwards public Colab entries without
  resolving sessions or adding device context; SDK mount lookup uses the same table.
  The device context header is added only for a live owner session and is never
  copied from a client. Session lifetime counts successful upgraded transports;
  last-close touches the session, starting the short inactivity grace for every session
  without a live transport. Reattach resumes that session; detached sessions count against
  the cap until expiry. Live-transport and no-transport idle limits belong to `limits`;
  the door maintenance loop persists expiry cleanup. `session` owns
  per-session replay and device-wide authority loss. Held work belongs to the grant and
  survives session end; only stop/revoke/expiry/revision change cancels it. Rename changes presentation
  without a revision bump or cleanup. Private `session::EndReason` owns wire end codes; revision
  changes and orderly shutdown have distinct bounded notices, never revocation proof. The journal/ack
  remain per device.
- **Session cap.** `session.open` rereads `settings` on each open. Unset settings
  are unlimited by default; explicit positive caps retain the same behavior. `session`
  evicts only that device's most idle session without a live transport. When no
  detached victim can make room, a verified fresh open receives signed
  `REMOTE_SESSION_LIMIT`; attached sessions survive. The transport-count lock
  linearizes detached end with attachment; no new lock order or cap is introduced.
- **Device cleanup.** Store owns durable last-use observations and atomic inventory-checked removal; public lists exclude revoked rows without removing event tombstones.
- **Multi-session migration.** The `multi_session` store migration preserves grants
  and copies existing client/server sequence counters into session-ID-keyed rows.
- **Embedded SDK asset.** The door embeds `assets/remote-v1.js` built from
  `remote-client/src`; rebuild and commit it as described in
  [sdk-operations.md](sdk-operations.md#embedded-client-and-crypto-fixtures).
- **Object backend.** `objects` has one metadata and accounting owner (`objects.db`),
  opened with the `Serving` proof; bodies live under `<dataRoot>/<extension>/objects/`
  and are reached only through no-follow directory handles. Read
  [object-backends.md](object-backends.md) before changing it.
- **Parked add-on.** `typescript/browser-addon` is a demo shell with no crypto,
  pairing or network; it is not a working channel (#1056).
  Its manifest PNG icons derive from the shared generated favicon through
  `scripts/generate-icons.mjs`; the existing browser case checks references,
  decoded sizes and the recorded source hash, without cross-host raster equality.

## Browser remote list

`remote-registry` owns the origin-local public catalog and its pure `registryView` projection.
The list and rail consume that one projection: this machine first, foreign references unprobed,
role and connection only from explicit observations. `remote-registry-page` owns public-reference
CAS/import/rename/forget/undo and guarded navigation; `remote-menu` links to the list and current
machine views without a second catalog. These display observations never enter grant authority
or persistence. My Remotes lives at `/remote/`; one current-door tab frame uses the canonical `remote-routes`
declaration, mirrored by explicit native admission. Old views have no aliases. `remote-app` retains
one set of form models and subscribes to the same registry projection for role/locked presentation;
shared static tab semantics add no authority. Browser-local naming reuses registry CAS, device naming
the existing signed owner. The document-level modal closes on route abort and fences late validation.
People retains one member roster and an explicitly opened machine page. Member decisions
use the existing signed journal and original-ID lookup.
callback, cache age and socket fence. Composition keys extras by `(extension, module)`;
Remote extension-wide lookups select only primaries. `mount` derives extra root-family ownership from the same bounded `shell` snapshot,
cache and socket fence used for composition. `pages` serves only the static shell at
those admitted roots; `shell` resolves their declared navigation at the root while
scripts stay confined to each extension's primary mount. Invalid roots refuse their
description; conflicting roots keep mounted navigation without a root claim. The describe contract owns validation,
ordering and version-skew rules; the shared leaf owns rail rendering.

`shell-app` owns common top-bar bindings and the global-search bridge. `root-search` keeps one
confined Colab import per entry and a disposable route/session registry; Navigation comes from
the same live composition as the rail. Colab's search-session entry owns its transport and dialog,
so the root neither implements Colab admission nor adds a keyboard listener. Existing Remote

## Member storage

`members` keeps the per-Remote person mapping and owner/user policy in the existing
Store, without another database or network owner. Migration preserves grant fields
and creates one member per grant; only the exact existing key-bound browser
designation establishes an owner role. Person and machine names remain separate;
the device facade sends through the common member policy writer. Grant-specific revocation
and cleanup retain their existing device meaning.

`Store::confirm_member_grant` is the small trusted confirmation sink: only a caller
that has already obtained owner confirmation invokes it. It atomically saves a new
user member and its first grant, sending off/direct, without persisting an invite
secret. Its crate-private `members::confirm_member_grant_in(&Transaction, &Grant)`
half is for a concrete confirmation adapter that also saves its original receipt
and admitted policy in the same IMMEDIATE Store transaction, without calling the
convenience method or opening/nesting another transaction. Only a new confirmation
can replace a disabled grant: the sink advances its revision, creates a fresh
member and moves the machine association, keeping old authority fenced. Active
grants still refuse; original receipts remain bound to their captured member and
grant revision. This changes no route row or operation identity. The journal
captures the current member on adoption and applies that incarnation to owned
reads, recovery, effects and final selection. The nullable migration backfills
existing mappings, leaving unmapped rows fenced; ordinary sending revisions do
not change this identity. Old uncertain outcomes remain recorded rather than
rewritten. Association is an
explicit owner operation under the Store writer fence;
its current-member/current-grant revisions and original management receipt identity
are checked there. A matching display/provider name never associates machines.
Member policy reuses grant scope/revocation writers, persists old-session fences,
and returns all changed clients for the existing post-commit session owner.
The contract owns the schema, policy and outcome semantics.

In the staged Go port, `go/internal/adapters/remote/operations` admits signed
management requests through the session permit. The existing `remotestore`
owns member projections, designation, receipt adoption and the effect transaction.
The operations adapter samples session activity outside the store fence and
rechecks disclosure before signing. After commit, `Devices` ends affected
sessions and wakes device snapshot delivery. The serve owner supplies the
bounded mount callback and joins the worker before closing the store.

The staged Go adapter in `go/internal/adapters/remote/mount` owns the Colab
socket check, public reader projection, private callbacks and tunnel lifetime.
The HTTP door owns request framing and acquisition. It must release its edge
slot on hijack. The handler retains the separate tunnel slot through relay and
cleanup. Shutdown interrupts retained sockets and joins their handlers. The
shell owner supplies validated display data, and the object service owns proof
checks and response commitment for object reads.

`members::service` owns bounded person and machine projections over that same
Store. Roster-only `PersonObservation` adds association-bounded durable accepted use;
`Person` remains the immutable mutation/receipt shape. The signed-browser-only `remote.members.summary` aggregate uses the existing person mapping
and durable accepted-use records; unauthorized row facts stay null. It adds no native/provider
read or persistence owner. Like roster disclosure, the adapter rechecks current designation and
grant scope before signing; it bypasses journal adoption and is absent from private control.
Administrator views require the local owner or the exact current designated
owner browser; other admitted browsers see only their current member. Role labels
on another associated machine grant no additional access. SQL limits precede
materialization; view/caller/Remote-bound row-position cursors preserve legacy IDs
without treating a cursor as authority. Machine names and person names are distinct.
`members::policy` shares transaction-local M1 writers for person rename, sending
and member revoke; self-service is limited to renaming the caller's own person.
`PreparedMemberPolicy` validates before any writer runs in the held management
transaction: only preparation can settle a refusal, while an application error
aborts all authority changes and retains the original unknown outcome. Remote-wide
name uses the existing settings writer and its first-touch uncertainty boundary.
All new management outcomes bind their actor member inside the existing receipt
JSON. Historical unbound bytes stay exact and are readable only by the legacy
client/member identity; no journal migration or second ledger is introduced.

`members::reads` adapts signed reads and the private control socket to one Store
projection. Session activity is gathered outside the Store guard, then authority,
association and revision are rechecked before disclosure. Without a Session owner,
activity remains unknown. `members::terminal` and `terminal_machines` own typed local
reads/effects; selectors resolve stable person IDs before unique names and machines by exact
client ID. `members_cli` and its `machines` child compose the same private-control or offline
serve-lease adapter. Each terminal effect rechecks captured member/grant revisions under one
IMMEDIATE writer transaction and uses shared policy/grant/designation SQL, with no journal or
migration. Same-state effects do not widen narrower machine scope. Session cleanup follows Store release; an uncertain answer never causes resend or fallback.
The legacy `devices` CLI and its inventory/effect control aliases are removed; browser device APIs
retain their shared grant/session owner and wire shapes.

## Shared extension state

`rust/crates/tmt-extension-state` is Remote's unpublished leaf; its consumers and
dependency limits are in [ARCHITECTURE](../../../../ARCHITECTURE.md#remote-extension). It
owns SQLite and atomic document updates and fail-fast guards: newer state is refused, and
admission preserves live locks. Guards check reviewed manifest and source edges across
dependency kinds, aliases and targets. The
[crate docs](../../../../rust/crates/tmt-extension-state/src/lib.rs) own admission and
publication mechanics. Schemas, identity derivation and Remote's serve-lock proof stay
extension-owned; the leaf discovers no roots and interprets no Core state or provider
configuration. Its checks:

```bash
(cd rust && CARGO_BUILD_JOBS=2 cargo test --offline --locked -p tmt-extension-state -p tmt-extension-serve)
(cd go && go test -tags nativecompat ./internal/adapters/storage/remotestore)
(cd rust && CARGO_BUILD_JOBS=2 cargo test --offline --locked -p tmt-colab --test state)
(cd rust && CARGO_BUILD_JOBS=2 cargo clippy --offline --locked -p tmt-extension-state -p tmt-extension-serve -p tmt-colab --all-targets -- -D warnings)
(cd rust && CARGO_BUILD_JOBS=2 cargo test --offline --locked -p tmt-test-support --test architecture)
```

Synced publication tests prove filesystem behavior, not power-loss recovery.

The wire leaf `tmt-extension-objects` is library-only, consumed by Remote's
`object_service` and Colab's `object_channel` (policy-guarded; no other Remote file).
Colab consumes neutral wire types, never Remote implementation types. Its Unix-only
`carrier` module (handshake, bounded frame I/O, correlation ledger, `Bus` driver) is the only part that names `httparse` or `nix`
(`cfg(unix)` dependencies, guarded); the protocol modules stay free of OS dependencies. It owns the wire
bounds (`limits`: chunk, policy input, payload); the `tmt-remote` limits of the same value do not
depend on it, so consumer slices must reuse the leaf bounds or equality-test them against the
backend limits. Its tests are in-crate, so run it alone and keep it in the architecture guard:

```bash
(cd rust && CARGO_BUILD_JOBS=2 cargo test --offline --locked -p tmt-extension-objects)
(cd rust && CARGO_BUILD_JOBS=2 cargo test --offline --locked -p tmt-test-support --test architecture)
```
