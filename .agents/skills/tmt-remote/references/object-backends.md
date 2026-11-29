# Object backends

Follow [tmt-dev](../../tmt-dev/SKILL.md) and the
[Remote architecture](architecture.md). The
[storage proposal](../../../../extensions/tmt-colab/contracts/storage-v1-proposal.md)
owns the accepted behavior and bounds; this guide owns how the implemented backend
in `extensions/tmt-remote/rust/tmt-remote/src/objects*` works and how to add an
adapter. Serve owns the lease-bound `object_service` below. Only the production
`colab` declaration is Local; every other declaration remains Disabled, with no
route, SDK setting or user action enabling storage. Starting serve may open an
empty ledger. Without a Colab adapter's current admission, every object operation
is refused before a ledger effect. Colab's shipped-binary upload/read proof remains
a #1852 delivery requirement; a transport-only fixture is not that proof.

## Modules

| Path                                                           | Owns                                                                                                                                   |
| -------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------- |
| `objects.rs`                                                   | Opaque IDs, `BeginSpec`, `OriginalIntent`, `Receipt`, `TransferState`, `IoBudget`, `BackendError`, `Quotas`, the `ObjectBackend` trait |
| `objects/ledger.rs`                                            | The sole metadata and accounting owner: `<dataRoot>/remote/objects.db`, one short IMMEDIATE transaction per transition                 |
| `objects/tree.rs`                                              | Directory-handle, no-follow traversal of one extension's `<dataRoot>/<extension>/objects/{staging,blobs}` tree                         |
| `objects/local.rs`                                             | `LocalFs` (coordinator) and `LocalHandle` (one extension's backend), in-flight guards, the effect order below                          |
| `src/objects/*/tests.rs`, `tests/objects.rs`, `tests/objects/` | Crash windows and races at named milestones; the reusable conformance suite, an independent in-memory adapter, `LocalFs` safety tests  |

`ObjectService` (`src/object_service.rs`, not under `objects/`) is the one installation
owner above these: it opens `LocalFs` only when a static declaration enables an extension
(`ObjectService::open` fails when accounting cannot settle and creates
nothing for an all-Disabled declaration list), keeps at most one active bus and one setup candidate per extension and
eight buses in all. Explicit activation, startup recovery and Local channel-loss events use
one setup worker; none replays object operations. The local HTTP capability offer and its
explicit-absence fallback are in the [carrier contract](../../../../contracts/remote-channel-v1.md#local-http-object-reads-6970).
A full 12 MiB HTTP object needs 48 extension confirmations: one before metadata
and 47 more at the 256 KiB response-window boundaries. Remote also checks its own
standing before each bounded write.
The ordinary carrier offers version 2 and permits one version-1 fallback only before a complete
reply head, within the same setup budget; no downgrade is cached. Link/Bus support gates the new management methods. Version-1 links use the
[contract's provenance-free restart/upgrade hint](../../../../contracts/remote-channel-v1.md#object-channel-frames),
not an installed-version comparison. Its extension names come only from the declaration list and it names no
extension itself. Serve attempts each static Local declaration once after constructing
Site/Mounts and device events, before remembering the port and publishing door readiness.
An absent or refusing listener is silent; unsafe, malformed or storage failures warn
on the existing foreground output. The failed candidate is dropped and the ordinary
door keeps running. Each initial
attempt uses the same absolute 250 ms budget as demand setup, so a bound listener that
is not yet accepting cannot spend the general 15-second service setup bound before ready.
The 35-second whole-startup bound and stop fences are unchanged; setup deadlines do not
preempt underlying filesystem calls, thread spawning or cleanup joins. Door/startup descriptors are
unchanged and promise no object readiness; optional `status --objects --json` observes
only Local declarations from the existing live slots, without activating or opening storage.

After startup, a validated Local websocket upgrade whose channel is absent or ended joins
one single-flight attempt for that extension. Its absolute 250 ms budget includes queue
wait and private setup, clipped by the upgrade's existing deadline; forwarding keeps that
normal deadline. Failure or a late candidate leaves the upgrade on the existing no-origin
path, never an object-caused refusal. A failed attempt sets a one-second monotonic cooldown;
concurrent demands join one flight, and cooldown demands forward immediately without a
new attempt. Startup setup failures and each Local Hub's first channel-end event enqueue
recovery in this same worker. Recovery backs off exponentially from one second to the named
30-second cap; each attempt retains the 250 ms setup budget. A waiting recovery does not
extend the failed-demand cooldown: fresh admissible demands may activate immediately,
and success from either path clears recovery. Status and assets remain observational.
Healthy channels have no timer; the Hub's weak sink wakes recovery without another registry
or thread. Native project channels keep explicit activation. Healthy demand is a no-op. Each channel uses the existing
extension-private `<dataRoot>/<extension>/door.sock`, not a second socket owner.

Static Mounts/HTTP workers cannot retain the lease-borrowed ObjectService. Their hook owns
only a bounded activation queue and a read-only state view; one scoped worker borrows the same
service for setup. Site shutdown closes the hook before joining HTTP/tunnel workers, rejects
late candidates and wakes queued demands. Serve joins the setup worker before explicit
ObjectService shutdown and before releasing the lease; early paths retain Drop cleanup.

The [native sealed-document carrier](../../../../contracts/remote-channel-v1.md#native-sealed-document-carrier)
adds explicit internal activation to this setup owner and v3 bus (v4 when the extension accepts
it, adding object removal and listing; one fresh v3 offer after its typed refusal); ordinary
Local negotiation is unchanged. `register_native` injects `sync::Registration`; [serve's native owner](door-and-discovery.md#native-firestore-sign-in-and-transport)
supplies the production factory and project lifecycle. A failed native candidate preserves the
previous bus, and LocalFs still opens fail-closed. Missing factory/input is typed unavailable.

`object_service/sync` binds generation-scoped client contexts, validates declared paths,
fields and query results, and exposes `query_page_bytes` for one-frame provider paging.
`sync/factory` owns constructor inputs; `sync/bindings` owns eight bound spaces;
`sync/interests` owns bounded awaiters and coalesced wake/terminal state. The existing
`dispatch` queue/workers service object and sync requests, with one native notice announcer.
Neither the carrier nor its announcer polls the provider or holds documents/cursors.
Cancel and service shutdown join awaiters before completion. Auth cancellation, shared minute
checkpoints and finish/writer ordering belong to [serve's project owner](door-and-discovery.md#native-firestore-sign-in-and-transport),
not per-space factories. The carrier contract owns DTOs, byte bounds and activation.

Origins (`object_service/origins.rs`, shared with `Mounts` through the `mount::OriginSink`
trait, so mounts name neither the service nor the protocol) are the only owner of origin
phases: Pending while an upgrade to a declared extension with an active channel is
forwarded (`tmt-origin` is the id), established only after the owner session attached,
the browser has its 101 and `adopt` ran the tunnel, gone at the first close. A close wins
over a later establish, a channel's end removes its origins and a successor inherits none.
`established`/`closed` notices go through a bounded ordered queue to one announcer thread;
the registry never calls sessions or writes a frame, and a ticket drop never blocks.

A request naming a mounted origin stands only while Remote's registry has that origin
established on the channel's generation and, if an owner session was attached, `Sessions::current`
confirms the same live session, device and grant revision (a bounded check that fails closed). It
is checked at each acquire, effect and disclose boundary and before the result leaves;
loss before a mutation is `denied`, and loss after invoking it is `unknown`. The admits carry `owner-session` or `mounted` as Remote established
it, and every mounted origin gets the reduced `Limits::Browser` projection.

Each running channel has one dispatcher thread, the only reader of the bus, two workers and one announcer.
The dispatcher queues requests and hands callback decisions to the worker that waits for
them, so a decision is never stuck behind a request. A worker answers `config` for a
local-extension origin (owner limits) or a standing mounted origin (reduced limits) from a
snapshot of the delivered backend taken at `open` (backend identifier, capabilities and
`Quotas`; no usage, ledger row, path or secret): it asks for `acquire` admission, then for
`disclose` admission naming the projection, and refuses on anything but an allow. No decision is
remembered. `upload.rs` owns begin, part, commit and discard through the existing backend algorithm: fresh acquire,
then effect admission immediately before invoking the mutation, then disclose admission for successful results.
`namespace.rs` owns local-extension-only namespace removal and namespace/extension usage; mounted callers are denied
before callbacks. Removal reuses the committed ledger fence and drain, with acquire/effect/disclose admission and
post-invocation uncertainty. Usage returns the existing conservative ledger projection after acquire/disclose admission;
cleanup-pending bytes remain charged, and deleted originals remain retained. On a version-4 link it also owns per-object
removal (acquire/effect/disclose, `unknown` after invocation) and listing (acquire/disclose; one extra row is read to
know whether `next` is set). `original.rs` derives the shared original identity. Later upload callbacks carry only the scoped original's frozen
namespace, key, policy, digest and length (parts add index/length, never bytes). Staging work clips its budget to that
original's stored expiry, without renewal. Invalid, conflict and capacity errors retain their wire class; no error
proves unchanged storage. Invoked missing, unavailable, cancellation or deadline maps to unknown, without retry,
rollback or charge release. After invocation, any lost authority, budget or disclosure decision is bare unknown
under the normal write bound and the channel lives; an unanswered sent callback or admitted write failure ends it. `observe.rs` owns observational `status` and bounded raw-byte `read`: each asks for acquire and disclose,
compares the exact captured context at every boundary, rechecks the observed backend metadata after disclose, and
clips the result write by the remaining absolute request time. The bus preserves first-prefix time through decoding
and queueing. Config and observations use one expiry rule: no late data; a spent request with no outstanding callback
returns bare `unavailable` under the normal write bound and the channel keeps serving. A sent callback unanswered at
its bound (5 s within the request's remaining time), or a frame write failing after admission, ends the channel.
Status derives a domain-separated, length-framed identity from installed extension, caller transfer UUID and trusted
principal: authenticated owner device (stable across sessions/revisions), installed local extension, or actual
non-owner connection origin (no cross-origin recovery). It compares retained namespace and frozen policy bytes and
never adopts, expires, repairs or reconciles. A read compares stat's raw digest and length against the request, then
reads at most 32,768 bytes; its current reference/history policy need not equal an upload's frozen write policy.
The crate-private read-only `LocalObjectReader` and mutating `LocalObjectWriter` share the one `LocalFs` inner
coordinator with owned workers; public `LocalHandle` stays borrowed. There is no second opener or per-request
reconciliation. `ObjectService` must be dropped or shut down, never forgotten: it joins all view holders before the
lease ends; `serve.rs` owns it by scope. Restart observes the existing request/callback budget,
upload accounting and namespace transfer holders; registered page interests do not defer it.
The state-owned reader is released at shutdown; retained
readiness views cannot retain storage beyond the lease. Connection-scoped uploads are allowed only by the extension's effect
admission. Their durable rows cannot be recovered after reconnect; staging expiry and active-intent/entry quotas
bound them, and closing the connection does not release their charge.
`shutdown`, `Drop` and replacement end the channel: threads are joined and the last one
drops the bus, which closes the socket. Serve explicitly shuts the service down after
`Door::run` has shut down Site and joined its workers, before releasing the lease; Drop
covers every earlier return. Service fixtures prove channel success, recovery and joins,
while binary serve fixtures prove startup ordering, disabled declarations and degraded
failures without importing the wire leaf.

`LocalFs` borrows the `Serving` proof, so the lease cannot be released while it or a
handle exists, and `Store::open` and the ledger share only the private connection setup
(`store::open_connection`). The ledger is not `remote.db`: object transactions never
contend with authority writes and the grant migration history is untouched.
`ExtensionId` validates a name only; the trusted installed-extension registration that
admits it is #1852's.

## Semantics an adapter must keep

- **Original identity.** `IntentId` is service-derived (installed extension, actual
  principal, caller UUID). The caller-frozen `BeginSpec` (key, raw SHA-256/length,
  policy binding) is compared on every repeat; changed input is `Conflict`. Adoption
  time and the 24-hour staging deadline are generated once at first adoption and are
  never compared or renewed. Rows are never deleted, and the immutable columns are
  guarded by triggers.
- **Status** is observational: it never adopts, expires, trims, publishes or reconciles.
  Pending, committed, expired, discarded, not-observed, unavailable and unknown stay
  distinct; absence and a deadline never prove that a possible publication did not
  happen. Possible publication (`committing`, `unknown`) is `Unknown`; a removed
  namespace's originals are `Unavailable` with their binding retained. Only `staging`
  ever expires.
- **Parts** are canonical: every part but the last is exactly the capability's chunk
  size, in order. Non-canonical input is `Invalid` before any effect; an exact repeat of
  an acknowledged part compares the stored bytes.
- **Incomplete objects are never readable**; `stat` and `read` match committed originals
  in an open namespace only.
- **Terminal originals** (expired, discarded, deleted) can never become executable
  again. `remove_object` deletes one committed original of an open namespace, pinned by its
  raw digest and length; staging, committing, unknown or a different body conflict, and an
  absent, terminal or fenced key is a no-op success. `list` observes committed originals of
  an open namespace only, in ascending key order. A key is reusable by a different original only after confirmed cleanup, with no
  uncertain publication and in an unfenced namespace.

## Order of effects (LocalFs)

1. `begin`: one transaction adopts the original, reserves its entry and bytes (limits
   checked in fixed order: active, retained, entries, then bytes at namespace,
   extension, installation) and refuses with `Capacity` and no effect.
2. `append`: payload write, file sync, then the checkpoint transaction, then the
   acknowledgment. An unacknowledged tail is cut back at readiness.
3. `commit`: full reread and SHA-256 verification, transaction `staging -> committing`,
   create-only hard link, directory sync, transaction `committed` (the receipt), then
   staging-name removal. A destination that already exists is accepted only when it is
   the original's own inode (device and inode equal to the staging name's, verified
   again on reconciliation); anything else, including identical bytes in another inode,
   closes the original as `unknown` (charged for every distinct body) and is never
   overwritten.
4. `discard` and expiry: `staging -> discarding|expiring`, remove the staging name, sync,
   then release payload and entry. `committing`, `committed` and `unknown` conflict.
5. `remove_namespace`: commit the fence, drain in-flight holders, mark rows `removing`,
   unlink exactly the files the ledger names, remove the directory, sync, then release
   charges in small batches. A foreign entry keeps the namespace charged and unsettled.
6. `remove_object`: hold the original's intent (and its namespace, so a namespace removal
   drains it), mark the row `removing` in one transaction (still charged), unlink its staging
   and final names, sync both directories, then release payload and entry in one transaction
   (`deleted`). An open namespace may therefore hold `removing` and `deleted` rows; readiness
   finishes an interrupted one by its original ID. A reader that raced it re-checks the row
   and discloses nothing.
7. `LocalFs::open` settles every interrupted original by its original ID before
   readiness. A timeout or cancellation after a durable effect leaves effect, charge and
   state and suppresses the acknowledgment; there is no retry, detached job or timer.

Locks: the ledger mutex and the in-flight mutex are never held together, and neither
is held across file I/O. A namespace fence is committed before it is drained, and a
reader re-checks it after reading and before returning bytes.

## Charge formula

Usage is conservative allocation charge, not “bytes stored”; consumers must preserve that distinction.
Recomputed from rows, never cached. Per scope: payload (rounded up to 4 KiB until its
removal is confirmed) + `OBJECT_RECORD_BYTES` per retained original + `OBJECT_FENCE_BYTES`
per namespace (its directory block, entry and fence row). A removed object keeps its record
charge: only its payload and entry are released. Extension and installation scopes
also count `OBJECT_TREE_BASE_BYTES` once per extension that has any namespace (its fixed
directories), and the installation adds `OBJECT_LEDGER_BASE_BYTES`, which covers the empty
ledger and the largest rollback journal. The two staging/final hard links share one payload
charge. Constants live in `src/limits.rs`. Sums, products and conversions are checked: an
unrepresentable aggregate is unavailable accounting, never a wrapped number.

An `unknown` original is the one state whose charge can exceed its reservation. When
publication finds a destination that is not provably this original's own inode (device and
inode of the two admitted handles; equal bytes alone prove nothing), the original is settled
`unknown` and its charge becomes `max(reservation, measured)`, where measured sums the
rounded allocation of each distinct inode it retains (length and allocated blocks, whichever
is larger). The charge is never lowered, nothing is overwritten, unlinked or released, and
it may exceed a limit because the bytes already exist: the ordinary checks then refuse later
adoption in exactly the namespace, extension or installation limit it exceeds, and no other
scope is full. A destination without its staging name is not a recovery (the staging name is
removed only after the receipt). If an allocation cannot be examined (an unadmittable tree, destination or staged name),
measured, represented or recorded (the budget ended first), the
original stays unsettled, every handle of that `LocalFs` refuses new adoption (observation of
existing originals continues), and a restart refuses readiness while the unsettled original or
an unrepresentable aggregate remains. There is no manual resolution command.

Footprint tests compare distinct-inode allocation, ledger/journal growth and tombstones with
the charge, including foreign-destination corruption. This is a logical model (4 KiB blocks and
directories, 128 bytes per entry), not `st_blocks` or power-loss proof; larger filesystem blocks
may exceed it. Corruption fixtures prove the response to foreign bytes, not their occurrence.

## Adding an adapter

Implement `ObjectBackend` for one extension scope. An adapter claiming the implemented
LocalFs profile shares one accounting across its handles and runs the full shared suite
from `tests/objects/conformance.rs`:
implement `Adapter` and `Session` (backend handle, clock advance, restart, installation
usage) and invoke `conformance!`. `tests/objects/memory.rs` is the minimal example. A
local-profile adapter that needs a different limit changes `Quotas`, not the scenarios.
The proposed cloud profile below retains the every-backend identity/integrity cases and
labels reservations, durable fences and exact accounting local-only; it does not weaken
existing LocalFs scenarios. Consumers use only the trait, without provider branches.

## Verify

From the repository root, with `CARGO_BUILD_JOBS=2`:

```sh
(cd rust && CARGO_BUILD_JOBS=2 cargo test --offline --locked -p tmt-remote objects)
(cd rust && CARGO_BUILD_JOBS=2 cargo test --offline --locked -p tmt-remote --test state)
(cd rust && CARGO_BUILD_JOBS=2 cargo clippy --offline --locked -p tmt-remote --all-targets -- -D warnings)
(cd rust && CARGO_BUILD_JOBS=2 cargo test --offline --locked -p tmt-cli --test architecture)
```

The crash-window tests observe named milestones inside the real algorithms (compiled
only for tests) and the SIGKILL probe re-executes the test binary; none uses a sleep to
infer an effect. After changing a guard, perturb it once and confirm a test fails.

## Proposed Firestore adapter

The [cloud profile](../../../../contracts/remote-channel-v1.md#proposed-cloud-object-profile)
defines the future thin adapter over `sealed_sync::SealedSyncPort`, sharing Auth and
declared resources with the document client. No cloud backend is enabled today.
Original-ID/digest idempotency and complete-or-absent reads apply to every profile.
Create-only chunks and a final manifest are the cloud representation. LocalFs additionally proves its
durable quota reservations, namespace fences and exact accounting; the smaller
cloud profile does not claim these. Split that matrix explicitly when adding the
adapter. Preserve original-only observational status and report cleanup honestly.
The 32 KiB object-channel frame remains unchanged; aggregate frames for a declared
256 KiB cloud chunk without changing identities or resealing encrypted content.
