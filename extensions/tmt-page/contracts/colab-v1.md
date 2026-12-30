# Colab protocol v1

**Status: in use, as TMT page.** Owner: tmt-gui-lead. This is the
normative contract, not authorization to add dependencies, deploy a backend or
execute agent work.
The terms MUST, MUST NOT and SHOULD express implementation requirements.

This document owns colab wire values, cryptography, membership, page state,
sync, renderer admission and bridge policy. [Architecture](../../../ARCHITECTURE.md#colab-extension)
owns placement and dependency direction. The [public extension API](../../../contracts/extension-api.md)
owns core resources, request/dispatch behavior, errors, limits and retention;
colab MUST use that API rather than redefine it. The
[remote-client byte rules](../../../contracts/remote-channel-v1.md#bytes-ids-and-the-fixed-m1-suite)
own LP framing, list framing, exact UTF-8 and canonical binary encodings. Only
those byte primitives are reused here; the [channel boundary](#channel-boundary)
names the sections that move to remote. Extension contracts and vectors remain under this extension.

Inputs are the [owning design](https://github.com/wkh237/tmt/issues/828#issuecomment-5932303929)
(revision 9, including the lead's baseline, decoder and trusted UI decisions), its
[revision 5 security review](https://github.com/wkh237/tmt/issues/828#issuecomment-5933591928),
and the [#829 report](https://github.com/wkh237/tmt/issues/829#issuecomment-5933403999),
[squad acceptance](https://github.com/wkh237/tmt/issues/829#issuecomment-5933426455)
and [security acceptance](https://github.com/wkh237/tmt/issues/829#issuecomment-5933470946).
#829 acceptance is bounded spike evidence, not production-crypto acceptance.
The [#830 final report](https://github.com/wkh237/tmt/issues/830#issuecomment-5933724127)
and [squad acceptance](https://github.com/wkh237/tmt/issues/830#issuecomment-5933744205)
supply decoder, renderer, anchoring, door and TLS evidence. They leave production
containment and durable transport to the named slices.
Baseline and hostile-corpus containment acceptance remain C0 review gates.

## Planned local attachment storage

The [local attachment storage proposal](storage-v1-proposal.md) owns the coordinated
#1691/#1849 design for generic Remote storage and Colab references, read/history
admission, safe consumers and limits. Its operations and native commands are
proposed, not shipped by this contract. Existing membership, crypto, sync and
renderer owners remain authoritative; no new core object API or reader credential
is introduced.

The [attachment byte grammar](attachment-v1.md) defines #1853's descriptor,
manifest, bounded metadata/comment projection and runtime reference/history admission.
The mount-owned adapter consumes the neutral object channel; Remote declares Colab
Local. Its routed lifecycle gate uses the three shipped binaries.

### Internal attachment channel consumer

After sync hello, an `object` frame carries the current sync scope, a generated
`requestId` and one strict request: `config`, `begin`, `status`, `part`, `commit`,
`discard`, `verify`, `read`, `history`, `historynext` or `historycancel`. Responses
are correlated `object-result` frames in that same scope, containing only `ok` or
`error`. Eight outstanding requests are allowed per peer; queue failure is a bare
unavailable response and never a retry. The app asks for at most seven at once and lets a further one
wait for its turn. Up to five of them are the parts of one upload, or the ranges read back of one
object, in their order (#9339): one first, one more after each answer within 1.5 s, and one alone again
after an answer that took longer than 5 s. A peer with eight unfinished uploads answers a further one
`capacity` with the limit `active-intents`. One peer's object requests run in their own
order, beside its document frames: neither waits for the other, and an object frame may
arrive between the chunks of a save or append. Appends, chunks, saves, edits and
`savestatus` keep their wire order. A `hello` or `subscribe` orders both: earlier object
requests finish before it and later ones start after it. Missing channels do not activate storage. A
connection upgraded without an origin (Remote's object setup missed its budget) has no peer
object handle: every object request on it answers the typed `no-object-channel`, while its page
sync is unaffected. Only that case does; any other missing handle (no channel client behind a
valid origin, or an origin that is not a UUID) stays the bare `unavailable`, which a reconnect
cannot fix. The app reconnects once per attachment attempt, through its ordinary
connection-loss path and no earlier than Remote's 1 s cool-down after the refusal; a repeat is a
typed refusal that keeps the unsent message. The read of a picture or a file does the same: the
reads that one connection refused share one reconnect, and for 10 s a read that the new connection
refuses does not reconnect again. A page that never attaches or reads a file never reconnects for
this.
An immutable absolute deadline includes queueing, callbacks, I/O and final delivery.
No late data is disclosed; a possibly effected mutation answers unknown. A sent
callback timeout ends its generation rather than leaving outstanding authority.
A request timeout or unexpected frame also ends that shared generation for every
peer: correlations are never abandoned. Pending browser calls settle as storage
unavailable; recovery is the next validated page upgrade after Remote's cool-down,
not replay or polling. A request send serializes peers while the bounded frame is
written (at most 32,768 raw chunk bytes, a 65,536-byte frame and the contract's 1 s
write bound clipped to the original deadline); lock scheduling is not preempted.

Colab derives namespace, opaque key and minimal policy from the exact authenticated
target/reference; browser metadata cannot select Remote authority. Begin/status
retain the original transfer ID, descriptor and base. Parts are at most 32,768 raw
bytes. `verify` is an OwnerSession-only bounded prepublication read of that frozen
target; commit receipts alone do not authorize publication. Complete raw reads
verify length/digest, then existing Colab asset crypto and current reference fences.
Historical paging owns one read-only cursor per peer, reuses the sync catchup codec
and current entitlement wraps, and never renews its first deadline. Cancel, expiry,
peer close and generation replacement release its source and join owned workers.
Root-local library reads use the actual management keyring and require an established
channel; no browser-reachable plaintext route, upload command or second backend is introduced.
The only plaintext route is the owner-only `attachment-read` below, which answers the local
CLI of this data root and no other caller.

### Attachment access across page lifecycle (#1856)

A read fails with one of four reasons, mapped the same way from the native peer to the browser:
`denied` (the reader's access ended or never existed: sharing narrowed, member, link or
device removed, page deleted), `not-found` (the page, as this reader may see it, holds no
such reference; only `read` and `verify` answer it, mutations answer `unknown`),
`changed` (the disclosure moved while the read ran, so trying again may work) and
`unavailable` (everything else, including storage, the channel and a key epoch the
reader does not hold).

| Event                          | Existing attachment reads                                                              |
| ------------------------------ | -------------------------------------------------------------------------------------- |
| Sharing, link or device change | Denied for whoever lost access; open previews and downloads end with the scope.        |
| Archive                        | Native reads and catch-up still work; writes are denied. See below.                    |
| Retention expiry               | A warning only; local reads and writes are unaffected and nothing is deleted.          |
| No reference for 30 days       | The object is removed; see [Unreferenced attachments](#unreferenced-attachments-5284). |
| Delete                         | Denied; the page's ciphertext is removed. See below.                                   |
| Incomplete upload              | Expires as staging; its original transfer ID is never re-executed.                     |

Warning-only page expiry never deletes completed objects. After a committed page delete,
Colab removes its derived object namespace through the negotiated object channel. The
native callback owner rechecks the retained signed deletion, independently of the deleted
payloads; browser peers cannot relay namespace removal or usage calls. Removal is idempotent.
Removal frees the page's file data; a small fixed record per retained identity and the
namespace fence remain, and the capacity charge keeps counting them. Only a definite
`Removed` means file data is freed: CLI delete reports `storage` as `freed`,
`pending` (no established channel), `unsupported` (a v1 channel), or `unknown` (no definite
removal answer). A bounded rotating sweep in the serve's maintenance worker retries retained
committed deletions on channel establishment/replacement and unfinished maintenance passes;
an offline delete remains pending until that channel exists. Neither cleanup nor a lost
cleanup reply reverses the committed page deletion.

Both removal and usage check negotiated `Bus::supports` before requesting them; unsupported
methods write nothing and show `unsupported_hint()` verbatim. Capacity refusals query the
affected namespace's `objects.usage` through a native callback owner, carrying `chargedBytes`,
`entries`, `activeUploads`, and `retainedIdentities`. The displayed amount is a conservative
allocation charge, not disk or billing bytes; unknown usage displays no guessed amount.

Paired local browsers open archived pages through read-purpose catch-up. A newly committed management
archive ends that page's open sync connections with
`RESYNC_REQUIRED`; their existing replacement path re-admits the read-only page.
Writes, Ask, upload and thread status actions are removed; native admission still
refuses their stale captures. Retained unsent drafts remain selectable with Copy.
Archived export stays refused. An owner can restore an archived, non-deleted page with
`tmt page unarchive PAGE`, which invokes the same owner action (`page.unarchive`) as the browser.
An ordinary restore of an active page reports `changed:false` without advancing the owner head. Restore preserves the page ID, source, history, epochs, keys, recipients and
sharing policy; deletion remains terminal. It restarts the retention clock by atomically
updating `pages.last_activity_at_ms` with the signed statement, page projection and operation receipt.
`pages.last_update_at_ms` remains the content-edit time; restoration does not change it.
An exact committed retry returns its original receipt without restarting that clock again.
A restore also ends existing page connections with `RESYNC_REQUIRED`. Replacement sessions
must verify the current owner log and permissions before writes become available; retained
drafts never send automatically. Cloud publication resumes through the existing activation
path, publishing the open state and confirming its refreshed expiry through the normal cloud
write. A local restore does not fabricate a confirmed cloud expiry.

### Attaching files in Chat and annotation conversations (#1854)

The owner browser's shared composer can attach files to a Chat, annotation or reply
message. Picking, pasting or dropping only adds an inert local chip: nothing is stored,
sent or prepared, an Ask is never created and the message text is neither read nor
replaced. Local pending raster previews recheck already-picked bytes through
`previewType` and the pixel bound, without reading a Remote object or preparing
an upload. The draft caches display URLs until removal, publication or disposal;
late preview/file reads cannot repopulate a replaced or disposed draft.
The [attachment presentation rule](../../../design/gui-style.md#message-attachments)
owns pending row and panel overlay appearance. Each panel registers its mounted
composer's existing draft and current attachable fence; replacement/unmount
invalidates stale registration. The local composer drop and full-panel drop
use one add route, never two. Readable count/size metadata is checked during
drag; protected native file data is rechecked as a complete batch on drop.
Rejected batches add nothing. A blocked or archived panel cannot add or publish.
The explicit Send is the first remote effect. A message still needs text. Attachment bytes are
never part of an Ask payload; the frozen message lists their metadata (#2464): after the comment
text, a blank line and `Attachments sent with this comment on "<quote>":` (or `... in the page chat:`
when the thread has no anchor), then one line per file of the sent message in its own order,
`- [<n> of <total>] <first 8 hex of the attachment ID> <name as a JSON string> (<media type>, <n> bytes)`, then
`Read one: tmt page attachment read <full page ID> <id>`. Placement is exactly what the admitted
records hold: the files came with this comment, and the comment sits on the thread's quoted text,
JSON-quoted and cut at 60 characters, or in the page chat. A file has no position inside the text,
and a document attachment has no anchor, so neither is invented; the page's document files are not
listed. A message that is only files shows `(no text; only the attachments below)` as its text. The
name and the quote are untrusted text: each is JSON-quoted and the invisible and direction-changing
characters U+00AD, U+200B-200F, U+2028-202E, U+2060-206F and U+FEFF are written as `\uXXXX`, so
neither can open a line or a section. No bytes, keys, seeds or object
references appear. A message without files, or a deleted one, adds nothing, so its frozen bytes are
unchanged. Earlier user turns of a Chat conversation list their files the same way, without the `Read
one` line, inside their own `User (...)` block, so each file stays with the comment it came with. The block is part of the signed final bytes (see
`vectors/send-preview-v1.json`, `withAttachments`) and counts against the composed-message cap.

Limits are the consumer limits above: 8 MiB per file, 16 per message, the backend
`config` payload bound when lower, and filenames shortened to 255 UTF-8 bytes with
control characters and path separators replaced. The stored media type is decided from
the bytes, never the name or the browser's declared type: a PNG, JPEG or WebP whose header
declares at most 16 million pixels is stored under its raster type; a `%PDF-` prefix is
`application/pdf`; nonempty valid UTF-8 without NUL or other C0 controls except tab, LF and CR
is `text/plain`; everything else (video bytes included) is `application/octet-stream`.
Text, including HTML-shaped text, and PDFs are download-only and never rendered as HTML or
raster previews. The native and browser detectors share `vectors/attachment-media-type-v1.json`.

On Send the browser allocates the message ID once, then for each chip seals the asset
under that ID (message revision 1), freezes it with the message fence (the page head, epoch and author; see [attachment-v1](attachment-v1.md)) as its base,
and runs `begin`, ordered `part`s and `commit`; progress is per chip and a failed Send
leaves the text and the other chips as they are. `refused` outcomes (including a
backend limit) never took effect and are retried only by an explicit action. A thrown
request or an `unknown` answer once the first request has left makes the chip
`unconfirmed`: Send is blocked until the user asks status of that same frozen original
(a pending transfer continues, never replays) or removes it. Retry of a failed message is that
question for each of its files, and the second try of a refused one. A status answer of
`expired`, `discarded` or `notObserved` attaches it again from the local bytes;
`unavailable` and `unknown` say nothing about the original and leave it unconfirmed. Removing, or leaving the
composer unsent, releases stored originals best effort; the bytes are not kept in saved
drafts.

Only when every chip is committed does the Writer batch the verified publication records
and the message record (with its descriptors) in one own publication, inside the
discussion lock and after `verify` of each committed object. Publication requires the
fence to equal the base captured at seal time, so another device's or agent's write while
files upload never stops the Send. If the membership head or epoch changed meanwhile,
nothing is published, the affected chips show that the page changed and the next Send
uploads them again from the retained local bytes under the same message ID, releasing
the first original. Objects left unreferenced by a failed or abandoned Send are removed 30 days
after this machine first sees them unreferenced ([Unreferenced attachments](#unreferenced-attachments-5284)).
A message that has attachments cannot be edited; deleting it adds a revision without references, and
the earlier revisions keep their files.

Visible message raster tiles read through the admitted path for that exact message
revision, serially and without preloading hidden images. The header is parsed again with
`previewType` before a bounded PNG/JPEG/WebP becomes a `data:` thumbnail. A tile retains
its display URL within the same live binding, disclosure scope and reference lifetime,
including scrolling away and back; replacement, deletion or unmount clears it. A trusted
viewer activation may read another image of the same message. Thumbnail bounds, grid,
overflow, file-card presentation, viewer controls and alignment are defined by
[Message attachments](../../../design/gui-style.md#message-attachments).
Non-images and Files remain click-only; downloads use `application/octet-stream` through
the parent's blob-download lifecycle, revoked after hand-off and on unmount. A trusted
click selects the current binding and exact reference for the still-listed attachment ID
when its serial read starts. A missing binding or reference, or a replacement during the
read, shows a retry message; it never replays a stale read or retries automatically. No inline
video, active content, relaxed CSP or renderer capability exists.

### Page files in the Files panel (#1855)

The Files panel is a peer of Comments, Chat and Source, opened from a header action
(`Files`, with the count when non-empty). A writer always has it; a read-only link shows it
only when the page has files. Rows show a decorative type mark, filename and size, with Preview for the admitted
raster subset, Download and, for writers, Remove. Preview and removal confirmation
replace the Files drawer with one dialog, then restore it and the originating
action’s focus without losing staged files. Only confirming Remove writes the
existing typed reference removal; Cancel writes nothing. Opening a drawer or
showing its decorative marks never reads file bytes; opening bytes follows the same trusted-click rule as message attachments,
but through the admitted `document-current` read of the document's current content revision.
A serve admits one capture per object read: the later 32 KiB chunks of the same selector and scope
reuse it while it still rechecks at the same epoch, revision and cuts, and each chunk still
rechecks it before and after its object call.

Choosing files again only adds inert local chips. "Add to page" uploads each chip as a
`content` asset bound to the digest of the source it is being written against, then
publishes the `intents` proof records first and only then writes the references through the
existing Save path as a typed `{set}` change (see Browser Save). A changed page never
attaches: a stale base or source digest makes the chips upload again from the retained local
bytes on the next "Add to page". A connection lost while an Add runs is no answer about a
file: the same Add waits up to 30 s for the next connection, asks for the unconfirmed original
and goes on with the rest (#8370). Every other stop is told at once, and the chips stay. Removing a file saves a typed `{remove}` change; its stored
bytes are removed 30 days later unless a reference returns ([Unreferenced attachments](#unreferenced-attachments-5284)). A page holds at most 128 files and one
batch at most 16. The `tmt page` command line has no attach entry yet.

## Channel boundary

Colab is an app on remote. The [remote channel contract](../../../contracts/remote-channel-v1.md#extension-channel-api)
owns owner-device identity, door route mounting, the opaque relay, agent
operations, agent status and backends/deploy; colab consumes that API and ships
no door, sign-in, pairing or backend of its own once its routes mount on the
remote door. Colab keeps canonical values and content cryptography, encrypted
objects, links, page membership and roles, epochs, sharing and rotation,
snapshots, decoder isolation, renderer and anchors, Send and its ledger, page
retention policy and conformance. Each affected section below carries a marker:

| Section                                  | Disposition                                                                                                                                          |
| ---------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------- |
| Trust root, statements and device chains | Split: space ID, owner membership log and page members' device certificates stay; owner-device enrollment and chains move to remote device identity. |
| Browser management requests              | Stay as colab requests carried over the relay; the sender is the remote device context.                                                              |
| Owner-device enrollment                  | Remote owns sign-in and pairing.                                                                                                                     |
| Pairing and machine-local grants         | Retired: pairing moves to remote; agent access follows remote trust grants.                                                                          |
| Explicit Send and bridge ledger          | Split: explicit Send and the ledger stay; dispatch and recovery use remote operations.                                                               |
| Sync and backend admission               | Split: edge admission, bindings and transport frames move to the remote relay; page, epoch, role and writer checks stay as colab's admission hook.   |
| Retention and management                 | Split: page expiry policy and warnings stay; backend enforcement uses remote-provisioned resources that colab declares.                              |

Until the remote implementation lands, the moved sections describe the local
colab pilot; its working code relocates into `tmt-remote` rather than being
rewritten. The retired machine-sender amendment's principles (page membership
never implies agent access; frozen operation ID and bytes; uncertainty recovery;
recipient-only results) are owned by the remote channel contract.

## Product boundary and threat model

A space is one colab instance holding many live pages. Pages are collaboratively
edited HTML source, comments and agent conversations; there is no publish step
or immutable-version collaboration model. Snapshots are named restore points.
People use the browser URL; agents use the CLI. A share URL grants page access
at its role and MUST NOT grant local-agent access. A member may ask only their
own agents on their own machine ([Member machines](#member-machines)); page
membership never reaches the owner's or another member's agents.

The extension protects against an untrusted storage/sync service reading private
page content, forging authorship or authority, rolling back already-observed
membership, or converting stored data into agent work. Link holders and members
MUST remain within their roles. Page HTML MUST NOT reach app keys, sessions,
the bridge or another page through the renderer channel.

The app JavaScript host, compromised browsers and same-user malware are outside
this protection. A malicious app host can invoke non-extractable keys. Metadata
(space/page/device IDs, sequence numbers, sizes, timing and public keys) is
visible to storage. Public data is intentionally disclosed. Revocation cannot
recall plaintext or keys already copied; lazy deletion is not physical erasure.
Readers cannot yet distinguish the local CLI writer from a paired owner device.
At its signing point, the native local writer refuses thread and comment records,
including comments that answer a question, before it signs a publication. Serve
IPC page publication and offline publication accept authenticated packets from
that local signing path. Status actions remain allowed. A distinct certificate
role and corresponding reader checks are required before any terminal write of
comments or answers ships.

The person boundary holds against accidents and against agents that follow the rules.
Any same-user process can read the local `owner.key` file, so that boundary offers
no protection against a process that reads the key.

A client is only as fresh as its highest verified membership head. A backend
cannot forge a higher owner-signed head or roll back a head the client retained,
but can withhold a newer revocation the client has never seen. “Latest verified”
MUST NOT be described as globally current. Machine-local grants independently
fence agent effects.

Local acceptance verifies the mounted browser and owner-only socket.

## Canonical values and cryptographic suite

All domains below are exact ASCII. `LP(...)` and framed lists use the linked
Remote byte primitive; colab specifies its own field orders and bounds here.
Version is ASCII `1`. No JSON reserialization, delimiter concatenation, Unicode
normalization, signature prehash variant or algorithm negotiation is allowed.

| Value                             | Admission                                                                                                     |
| --------------------------------- | ------------------------------------------------------------------------------------------------------------- |
| Space ID                          | 32 lowercase RFC 4648 base32 characters, no padding                                                           |
| Generated IDs                     | Canonical lowercase non-nil UUIDv4; core agent references use the public API's canonical non-nil UUID grammar |
| Object ID                         | 64 lowercase hex characters representing 32 internally generated random bytes                                 |
| Epoch, revision, sequence         | Positive canonical decimal u64 strings, at most 20 bytes; zero only for defined sentinels                     |
| Time                              | Nonnegative UTC milliseconds, safe integer at most 2^53−1, at most 16 decimal bytes                           |
| Digest / public key / root secret | Exactly 32 raw bytes in cryptographic inputs                                                                  |
| Ed25519 signature                 | Exactly 64 raw bytes                                                                                          |
| ID list                           | Sorted, unique, at most 256 IDs; framed size at most 10,244 bytes                                             |
| Binary transport                  | Canonical unpadded base64url; reject padding, alternate encodings and nonzero unused bits                     |

Strict decoders MUST reject duplicate/unknown fields, unsupported kinds/versions,
invalid Unicode, incorrect lengths, noncanonical integers, trailing bytes and
ambiguous encodings before any authority use. Serialized JSON is UTF-8 without
BOM; exact payload bytes are retained and hashed without reconstructing JSON.
Mutable byte inputs MUST be copied before asynchronous crypto operations.

The fixed suite is `aes256gcm-hkdfsha256-ed25519-v1`: AES-256-GCM with a 128-bit
tag, HKDF-SHA256, ordinary Ed25519 and RFC 9180 HPKE Base
DHKEM(X25519, HKDF-SHA256)/HKDF-SHA256/AES-256-GCM
(0x0020/0x0001/0x0002). Browser operations use native WebCrypto, not custom
curve/cipher implementations. Rust uses the #829 exact pins: `aes-gcm` 0.11.1,
`hpke` 0.14.1, `ed25519-dalek` 3.0.0, `sha2` 0.11.0, `hmac` 0.13.0 and
`getrandom` 0.4.3. Implementing slices MUST verify the resolved feature graph,
platform, MSRV, licenses and advisories; no independent audit covers this exact
graph. Yjs update-v1 uses Yjs 13.6.32 / yrs 0.28.0; yrs requires the separately
reviewed MSRV 1.95 change in #841 before adoption. The #830 lock scan found
smallstr 0.3.1 / RUSTSEC-2026-0215 (unmaintained, no patched version), not a
known vulnerability; implementing slices must record its disposition. Do not
silently substitute the older MSRV-compatible yrs 0.26 pin.

The joint documented browser feature floor is Chromium 137, Firefox 130 and
Safari 17. These are not tested minimum binaries. Probe generate/sign/strict
verify, X25519 generate/derive and secure-context availability before use; fail
closed with an update-browser explanation, with no weaker fallback.
The probe also requires every frozen mixed-order signature known answer to match native policy.

### Strict signature admission

Every enrollment, statement, certificate, object, intent, wrap and pairing
signature MUST use one strict verifier. Browser admission requires A32/R32/S32,
masked Edwards y < p for both A and R, rejection of all eight torsion encodings
including sign-bit/negative-zero variants, public-point decompression for A and R,
and little-endian S < L, followed by native WebCrypto verification. The bounded
decompression guard uses only public 32-byte inputs and a fixed exponentiation chain;
signing, verification and secret-key operations stay native. Rust requires canonical recompressed non-weak public
keys and `verify_strict`, with no legacy, hazmat or batch path. A Rust process keeps the
successes it verified (`crypto::verify_signature`), bounded and in memory only, keyed by SHA-256
over a domain tag and the length-framed exact public key, input and signature bytes: `verify_strict`
is a pure function of those bytes, so a repeat answers the same, while any other bytes and every
failure are verified again. Every other check still runs. Raw browser
verification alone MUST NOT authorize anything. Valid mixed-order positives in
the accepted corpus MUST NOT be categorically rejected.

### Immutable encrypted objects

`seal` MUST generate the object ID internally with OS/WebCrypto CSPRNG entropy.
It MUST reject caller-supplied IDs and deterministic fixture inputs. Derive:

```text
Kobject = HKDF-SHA256(epochSecret32, salt=empty,
  info=LP("tmt-colab-object-key-v1", header), L=32)
nonce = twelve zero bytes
```

Exactly one seal is allowed per derived key. A retry retransmits the same frozen
envelope; a new seal generates a new ID. The zero nonce is safe only with this
single-use derived-key rule. Ceilings are 2^32 objects per page epoch and 16 MiB
plaintext per encrypted chunk; operation-specific limits below are smaller.
Aggregate accounting and same-sequence arbitration MUST be enforced.

The canonical header is at most 1,024 bytes and is the AEAD associated data. The field order below extends
#829 with `namespace`; old #829 vectors do not cover it. `streamId` is the
`authorDevice` ID within the `(space, page, epoch)` scope, matching #829's stream
cut identifier; no unsigned transport ID selects a writer. A stream sequences
both namespaces together. The authenticated page, epoch and author uniquely
identify that stream.

| Domain                         | Ordered fields after domain                                                                                                   | Meaning                                                                                  |
| ------------------------------ | ----------------------------------------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------- |
| `tmt-colab-space-id-v1`        | ownerEdPublic                                                                                                                 | SHA256, first 20 bytes, lowercase base32                                                 |
| `tmt-colab-object-v1`          | version, suite, space, page, epoch, kind, namespace, object, authorDevice, membershipRevision, streamSeq, prevEnvelopeHash    | Header / AAD; kind `update`, `checkpoint`, `html`, `asset`; namespace `content` or `own` |
| `tmt-colab-signature-v1`       | header, nonce12, SHA256(ciphertextWithTag)                                                                                    | Device signature                                                                         |
| `tmt-colab-envelope-hash-v1`   | header, nonce12, ciphertextWithTag, signature64                                                                               | SHA256 of the exact complete envelope                                                    |
| `tmt-colab-membership-v1`      | version, space, revision, previousStatementHash, operation, SHA256(payloadBytes)                                              | Owner signature; operation at most 32 ASCII bytes                                        |
| `tmt-colab-membership-hash-v1` | statementBytes, ownerSignature64                                                                                              | SHA256 of exact signed statement                                                         |
| `tmt-colab-device-cert-v1`     | version, space, issuerKind, issuerId, deviceId, deviceEdPublic, deviceXPublic, membershipRevision, issuedAt, expiresAt        | Issuer kind `member` or `link`                                                           |
| `tmt-colab-stream-cut-v1`      | version, streamId, namespace, checkpointEnvelopeHash, checkpointSeq, tailHeadSeq, tailHeadHash                                | Namespace-bound checkpoint commitment and authenticated tail boundary                    |
| `tmt-colab-wrap-v1`            | version, suite, space, page, epoch, recipientKind, recipientId, recipientXPublic, signerEdPublic, membershipRevision, purpose | At most 1,024 bytes; suite `base-x25519-hkdfsha256-aes256gcm`; purpose `epoch-key`       |
| `tmt-colab-hpke-info-v1`       | wrapHeader                                                                                                                    | HPKE info; wrapHeader also HPKE AAD                                                      |
| `tmt-colab-wrap-signature-v1`  | version, wrapHeader, enc32, SHA256(wrappedCiphertextWithTag)                                                                  | Owner signature authenticates HPKE Base sender                                           |

Locally (the store, the sync socket and the browser), an object envelope is binary v2 (#5876):
`TCOB`, version byte `2`, a big-endian u16 header length (1 to 1024), the header, the 64-byte
signature, then the ciphertext with its tag (at least 16 bytes, within the kind's plaintext
limit). The nonce is not stored: the suite fixes it at 12 zero bytes, and the signature input and
envelope hash below still include them, so a v1 and a v2 envelope of one object have the same
hash and signature. The v1 JSON form is retained for legacy attachment objects, signed write packets (their packet hash binds the exact v1 bytes, and
admission stores the v2 form) and frozen vectors. Schema 22 rewrites every stored v1 object
envelope (receipts, checkpoints, baselines) as v2 when the serve opens the store, in the migration
transaction and after the `.pre-v21.bak` copy; a row whose hash would change is left as it was.
A v1 transport object contains exactly `{header, nonce, ciphertext, signature}`
as binary fields. `header` is the exact framed input, not a JSON header rebuilt
by the verifier. Decrypt only after syntax, signature, chain, stream order,
epoch and role admission; plaintext shape validation still precedes application.
For a stream's first update `prevEnvelopeHash` is zero32; every successor update
cites the exact preceding update envelope hash. A checkpoint's sequence is its
covered update head n, and its previous-hash field binds that update head hash;
it is published separately by immutable object ID and does not consume an update
sequence or replace an update at n. A non-stream object (`html` snapshot or
`asset`) uses sequence `0` and zero32 previous hash, and a separately validated
signed descriptor; it MUST NOT advance a stream. `update` and `checkpoint`
require a positive sequence. An `html` object is `content`; an asset's signed
descriptor binds its namespace and page reference.

Wrap transport is strict binary JSON `{header, enc, ciphertext, signature}`:
header is the exact framed wrap input (at most 1,024 bytes), enc is 32 bytes,
ciphertext is exactly 48 bytes (32-byte epoch secret plus 16-byte tag), and
signature is the 64-byte owner signature over the wrap-signature input.
Wrap lists are sorted by `(recipientKind, recipientId)` bytewise, unique and at
most 512 entries. Invalid or oversized data rejects; it is never truncated.

Wrap recipient kinds are `member`, `device`, `link`, `bridge`. The verified log
must resolve the recipient ID/key and owner signer; header values are not
self-authorizing. HPKE all-zero DH results MUST reject. Owner-signed wrapping
binds space, page, epoch, recipient, key, signer, revision and purpose.

### Link derivation and key storage

For a random 32-byte link seed, pin the following independent derivations:

```text
EdSeed = HKDF-SHA256(linkSeed, empty,
  LP("tmt-colab-link-signing-seed-v1", space, linkId), 32)
XSeed = HKDF-SHA256(linkSeed, empty,
  LP("tmt-colab-link-encryption-seed-v1", space, linkId), 32)
joinProof = HMAC-SHA256(linkSeed,
  LP("tmt-colab-join-v1", space, linkId))
rulesToken = base64url(HKDF-SHA256(linkSeed, empty,
  LP("tmt-colab-link-rules-token-v1", space, linkId), 32))
```

`rulesToken` (43 characters, unpadded) is the bearer value of the link's cloud `links` row: a
holder presents it once in its self-admission `members` create. It is derived apart from every
other value, so the cloud learns nothing else of the seed. The owner derives it when it creates
or resets the link, while the seed is borrowed, and keeps only the token in its Store until the
link ends; a link created before this derivation existed has none and needs `share link reset`.
`authority-v1.json` `linkRulesToken` freezes the oracle value.

Import `EdSeed` as an Ed25519 seed and `XSeed` as the X25519 private input with
standard X25519 clamping, using native/Rust library primitives. Conversion from
Ed25519 key material to X25519 is forbidden. `link.add` pins both derived public
keys. `epoch.advance` wraps to surviving link X25519 keys, allowing a holder to
join without the owner online. New link-X25519 and namespace vectors are required
in L1; #829 proved only the signing derivation. Join proof is edge admission,
not membership authority or an agent grant.

Keep browser root HKDF and signing/encryption private CryptoKeys non-extractable
in IndexedDB. Link import may temporarily obtain the public half from the
already-present bearer seed, then reimport private keys non-extractable. Byte
clearing is best effort. Production HPKE MUST use persisted non-extractable
recipient handles, not fixture raw-secret APIs. Strip the fragment with
`history.replaceState` after controlled import; never include it in requests,
logs, analytics, previews, agent text or renderer messages. A device registers only
keys that its browser read back from IndexedDB. WebKit up to Safari 27.2 does not keep
an X25519 key. Only there, the browser wraps the private X25519 key in PKCS #8 form with
a non-extractable AES-GCM key of the same record, and unwraps it as non-extractable on
each load. Script that runs in Colab's own origin could then take that key away; with a
kept non-extractable key it could only use it. A device whose stored record is lost pairs
again; the serve never takes other keys for a known device. Deliberate secret
sharing/recovery requires trusted UI; a non-extractable key cannot simply be
exported later. Native secrets belong to the extension keyring, separate from
configuration, argv, output and logs. Same-user filesystem permissions do not
isolate mutually hostile agents.

## Trust root, statements and device chains

**Channel boundary: split.** Owner-device enrollment and chains move to remote device identity; the space ID, owner membership log and page members' device certificates stay.

The URL's space ID pins the Ed25519 owner key through the space-ID derivation.
A substituted key MUST reject. The owner signs a hash-chained membership log,
starting at revision `1` with previous hash zero32. Successors advance revision
by exactly one and cite the prior signed statement hash. Clients persist their
highest verified `(revision, hash)` before applying dependent state; lower
heads, forks or unknown operations report “space state rolled back” and apply
nothing. Backend membership/index records are only edge-admission projections.
A browser tab may reuse its own earlier successful verification of a statement
(#6456): only for the exact same envelope bytes, space, owner key and previous
head (revision, hash and owner-member keys). Reuse is in memory for that tab,
bounded, never persisted or shared between tabs, and never records a failure;
any new or changed statement is verified in full. The durable log is rewritten
only when its bytes change.

A statement transport contains exactly `{statement, payload, signature}`; exact
binary payload bytes are hashed in the statement. An owner-statement payload is
at most 768 KiB serialized, including all nested material; exceeding any cap
invalidates the statement, never truncates it. Payloads decode as strict
typed JSON. The operation-specific fields below are exact; keys/digests are
canonical base64url, IDs/numbers follow the value table. History access
follows the page's `page.history` mode, never possession of a new key.

| Operation        | Payload fields / semantic constraints                                                                                                                            |
| ---------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `member.add`     | `memberId, role, signKey, encKey, pages`; role viewer/commenter/editor; see [history modes](#current-view-baseline-and-history-modes) for earlier epochs         |
| `member.remove`  | `memberId, cuts`; remove current authority and advance affected page epochs                                                                                      |
| `member.role`    | `memberId, role, cuts`; reductions commit affected streams; promotion grants no retroactive authorship                                                           |
| `link.add`       | `linkId, role, linkSignKey, linkEncKey, pages`; role viewer/commenter/editor; keys match pinned derivations                                                      |
| `link.remove`    | `linkId, cuts`; revoke every device certified by the link; its pages follow at their next write                                                                  |
| `device.revoke`  | `deviceId, cuts`; revoke the selected identity/sessions/grants; its pages follow at their next write; a surviving link seed remains a separate bearer capability |
| `bridge.add`     | `machineId, machineSignKey, encKey, pages`; an owner machine with the restricted bridge role, not editor                                                         |
| `epoch.advance`  | `pageId, epoch, cuts, baseline, wraps`; next epoch, exact baseline descriptor, remaining-recipient signed wraps                                                  |
| `page.share`     | `pageId, mode, epoch, publishedKeys`; private/link/public; key publication only for loopback public mode; earlier epochs only under `shared` history             |
| `page.history`   | `pageId, mode`; `shared` (default when absent) or `current`; owner control only; applies to later joins                                                          |
| `retention.set`  | `pageId, days`; positive safe-integer day count or null for forever                                                                                              |
| `page.archive`   | `pageId`; hide from active lists and freeze writes                                                                                                               |
| `page.unarchive` | `pageId`; restore an archived, non-deleted page and restart its retention clock                                                                                  |
| `page.delete`    | `pageId`; cease access and remove backend ciphertext; never revive through replay                                                                                |

`page.projects`, `project.manage` and `page.pin` are not in this table: they are management requests that
change display-only owner-store state and append no statement (see [Projects](#projects-3747) and
[Pins](#pins-4356)). Nor are `page.new` and `template.default`, management requests of the owner
device only ([Templates in the browser](#templates-in-the-browser-5076-5077)): `page.new` makes a page
through the owner's own `page.create`, and `template.default` changes a setting of the serving machine.

**Page scope.** `epoch.advance`, `page.share`, `page.history`, `retention.set`, `page.archive`, `page.unarchive` and
`page.delete` are page-scoped: each names exactly one page in `pageId` and changes only that page's
policy (creating a page appends its first `page.share`). Every other operation (`member.*`, `link.*`,
`device.revoke`, `bridge.add`) is not page-scoped, even when its payload lists pages: it can change who or
what a writer is. A rule that asks whether a statement can touch a page reads its page scope from the
payload, and an operation that is not listed here as page-scoped is treated as touching every page.

**Page head (#8178).** A page's head is the last statement that is not page-scoped to another page: its
revision and statement hash. The page's creation, sharing, history, retention, archive and epoch
statements move it, and so does every `member.*`, `link.*`, `device.revoke` and `bridge.add`, whatever
pages it lists. Creating another page, or a statement that names only that page, does not, so a session that has not heard of it holds the same page head.
The log head is the last statement of any kind. What binds a page to its membership binds the page
head: the page `revision`, the attachment base and message fence, and the revision a writer cites. A
writer seals an update, checkpoint or fold, and names as a publication manifest's `membershipHead`, the
page head of the log it verified; when that is more than 256 revisions behind the log head, it uses the
log head instead. Citing grants nothing: whether a writer may write is read from the latest log, below.
`vectors/page-head-v1.json` holds the rule for both implementations.

The root owner is implicit, not an assignable member role; v1 has no co-owner
or signing delegation. Every log statement is produced and signed by the owner's
`tmt page`, whose keyring alone holds the root key. Page creation allocates a page ID, initial epoch
and baseline through the owner; `create` imports source without executing it.

### Browser management requests

**Channel boundary: stays,** carried over the relay with the remote device context as sender.

The owner's enrolled browser never receives the root key. To request sharing,
link changes, epoch advance, script policy, retention or display-only projects, it submits a
device-signed typed management request to the owner's `tmt page`. Canonical
input is LP("tmt-colab-management-v1", "1", space, page, expectedRevision,
operationId, operation, SHA256(payloadBytes), senderDevice, issuedAt, expiresAt).
The payload is exact strict typed JSON describing the requested operation's
user-selected fields above, not machine-computed cuts, baselines or wraps;
the request names the affected page, not a caller-selected signing key. Transport
contains exactly `{request, payload, signature}` as binary fields. Operation
IDs are unique, and the validity window is at most ten minutes. The initiating page must belong
to the affected set. Neither the CLI nor the management channel accepts
`member.add`, `member.role` or `member.remove`. These remain valid signed log
records for owner bootstrap and historical verification, including role changes,
revocations and stream cuts. The owner registers their own devices through Remote.
Other readers use sharing links.

Verify the live owner-device session, strict possession signature, certificate
chain, owner member binding, page scope and expiry before signing. Under the
owner mutation lock, identical operation/digest retries return the recorded
signed outcome without re-signing. A conflicting digest rejects; a new operation
must match the expected log revision before signing. Non-owner devices cannot invoke this signing path even
with editor permission. The owner's `tmt page` checks current policy, computes
any epoch baseline through the isolated decoder, and atomically signs/commits
the resulting statements and transition. A request cannot supply an unverified
baseline to be signed. The browser verifies returned owner-signed statements
through the usual log admission; a transport success alone is not a new head.

The root-local engine exposes `OwnerRequest` / `OwnerAction` through
`Engine::apply`. An admitted management caller supplies an optional exact
transport digest and `RequestScope {initiating_page, affected_pages}`. Scope IDs
are sorted/unique and the initiating page belongs to the affected set. Scoped
link removal/Reset requests match the target's stored page
assignment during planning and the in-transaction recheck. Page actions bind a
singleton page set. An absent scope is reserved for root-local composition.
The replay digest purpose-separates normalized action, scope and transport bytes;
an exact replay returns the original outcome and signed head, and conflicting
bytes/scope return `CONFLICT`. A fresh scope mismatch returns `STALE_HEAD`.
With neither transport nor scope, existing root-local digests remain unchanged.
The runner implements link/device/epoch and page-policy actions. Public
publication requires trusted loopback composition; request bytes cannot assert
the backend's identity.
This API is not transport admission. The caller serializes through sync first,
then Registration; no request-carried field grants signing authority.

On cloud backends membership, sharing, rotation and other root-signed changes
require the owner's machine online. The cloud service never holds the root key
or signs in its place. An offline management request remains unavailable; it
MUST NOT be executed later without rechecking its expiry and expected revision.

`cuts` is a sorted unique list of `{pageId, epoch, namespace, cut}` where `cut`
is the exact framed stream-cut bytes. At most 512 cuts are allowed, sorted and
unique by `(pageId bytewise, epoch numerically, namespace bytewise, streamId
bytewise)`; duplicates or out-of-order entries invalidate the statement.
Its signed payload scope resolves a single
device stream and namespace; the framed cut's namespace MUST match that wrapper.
Both namespaces are committed when affected. The
checkpoint hash is either hash32 or zero-length `none` paired with checkpoint
sequence `0`. Require checkpointSeq <= tailHeadSeq; an empty tail uses seq `0`
and hash zero32. A nonempty tail must resolve through its exact chain. Reduction
cuts MUST cover every affected stream in the reduced epoch; unseen offline updates
beyond the cut are rejected and reported to their writer. For a retained older epoch,
a later reduction may omit a cut only when an earlier verified owner-signed
`epoch.advance` sealed that exact page/epoch/namespace/stream. Its seal cut remains
the binding sequence, checkpoint and tail-hash bound. An unsealed, uncut stream
still refuses; current caller entitlement and disclosure fences remain unchanged.
`page.share` carries no cuts: a rotating share uses the separate `epoch.advance`.

A certificate chain is bounded, versioned material, not arbitrary recursive
certificates. It contains exactly `{version:1, issuerStatement, deviceCertificate,
issuerSignature}` with at most 16 KiB serialized bytes. `issuerStatement` is an
already-verified owner-log statement hash; `deviceCertificate` is the exact
framed device-cert input; `issuerSignature` signs it. For `member`, the resolved
`member.add` key certifies the device. For `link`, the resolved `link.add`
signing key does so. The chain is owner → member/link → device, maximum two
signature edges, no delegated issuers or cycles. The canonical chain digest
is SHA256 of `LP("tmt-colab-chain-v1", "1", issuerStatement,
deviceCertificate, issuerSignature)`; L1 supplies new grammar vectors.

Certificate fields MUST match the space, resolved issuer, device keys, applicable
membership revision and validity interval. A valid certificate cannot outlive
issuer revocation or grant roles not present in the current log. Bridge streams
use the owner-pinned machine key from `bridge.add`; a bridge cannot certify
human/link devices. Keys from transport records cannot replace log bindings.

### Implemented owner-browser registration (#1162)

Revision 1 pins the owner's editor principal in an owner-signed `member.add`.
Only that initial principal can certify owner devices for management. It cannot
be removed or re-roled. Later records cannot claim its ID or reuse its keys.
Enrollment grants no local-agent access.

Remote owns sign-in and pairing. Colab accepts `POST /api/devices/register` on
its owner-only mount socket, beneath remote's `/r/<prefix>/x/colab/` mount. The
request is strict JSON with exactly `deviceId`, `sign`, and `enc`. Each certificate
has exactly `publicKey` (canonical base64url key32), `issuedAtMs` (safe integer UTC
milliseconds), and `signature` (canonical base64url signature64). Both signatures
use the remote-owned `tmt-ext-cert-v1` input, with extension `colab` and their
respective `sign` or `enc` purpose. There is no added version or device-ID field
in those signed bytes. The request's device ID MUST match the authenticated
forwarded context; the strict verifier uses that context's `publicKey`.

Registration requires the full forwarded owner context with `owner:true`, a
canonical device ID/key and positive grant revision. Cookie-only and non-owner
requests cannot register. Colab trusts this header only on the owned 0600 socket
inside its owned 0700 directory; remote strips client-supplied context and
rechecks its live session/grant. Both key certificates MUST be no more than ten
minutes old and MUST NOT be future-dated. Syntax failure returns HTTP 400
`INVALID`; absent/non-owner context, device mismatch, signature failure or
revocation returns 403 `DENIED`; stale/future certificate returns 403 `EXPIRED`;
changed keys or remote identity binding returns 409 `CONFLICT`; state/keyring
failure returns 503 `UNAVAILABLE`. Success returns JSON `{chain, issuerStatement}`,
where the issuer statement is the exact revision-1 model envelope as JSON.
The device certificate's `membershipRevision` is `"1"`, matching that issuer
anchor; it is not the current owner-log head. Current membership, revocation and
page policy still govern admission and wraps.

If the owner log is absent, the existing owner transaction creates its initial
editor management member with no page assignments. Its fixed operation ID is
`00000000-0000-4000-8000-000000000001`; it is reserved for genesis. Existing
incompatible owner-member bindings fail closed. Local management key derivation
uses HKDF-SHA256 with owner seed as input, empty salt, and
`LP(label, space)` as info, with 32-byte output. The exact labels are
`tmt-colab-management-signing-seed-v1`,
`tmt-colab-management-encryption-seed-v1`, and
`tmt-colab-management-member-id-v1`. Ed25519/X25519 public derivation follows the
fixed suite; member ID uses the first 16 bytes of its independent output, setting
UUIDv4 version/variant bits. These private outputs never leave Keyring. The
independent Python vectors are `vectors/management-key-v1.json`.

A subsequent owner-store writer transaction checks the pinned management member,
revocation and existing binding before signing/persisting the colab certificate,
remote context and exact response. Device registration does not advance the
membership log. Colab certificates last 365 days; the same certified key binding
returns its exact saved response until fewer than 30 days remain, when fresh
remote certificates silently renew it. Every retry still requires fresh input
certificates and current owner context. Registration and local revocation are
serialized; a context older than the highest observed grant revision is denied.
A saved, verified certificate naming a later membership revision is renewed on
authenticated retry with the same keys and revision-1 issuer anchor, regardless
of its remaining lifetime. Renewal atomically replaces the saved chain and
response without advancing membership.

The trusted `Registration::revoke(deviceId, grantRevision) -> Result<bool>` callback
commits the tombstone, the cleared registration and the revoked device projection in
one transaction that reads no page; what follows it is in [Ending access](#ending-access).
An unknown ID uses the same transaction and has nothing to follow. Equal/older events and already-revoked
devices return false with no write or signature, independently of operation ID;
no later context revives a tombstone. Registered-device admission rechecks durable
revocation and certificate expiry.

The reserved owner-socket `GET /.tmt/remote/describe` implements Remote's
[module-description contract](../../../contracts/remote-channel-v1.md#module-descriptions-and-composed-shell).
It reads only the existing bounded owner catalog/fingerprint projection, the fresh page-summary
cache and the local title projection (`page_titles`, schema 16); it starts no refresh, fold,
subscription or write, and only selects from that projection.
When the callback's `tmt-describe-features` tokens contain `modules`, the answer also carries
one extra module, `{id:"design", rail:{label:"Design", icon:"palette", path:"/design/",
order:101}, menu:[], settings:[], entry:"/assets/colab-module.js"}`: inside Colab's own mount,
loaded by the same module script as the primary, with no count. Without
that token the answer is the exact primary-only one.
Static module availability (rail, Pages link, script entry and the Design extra) does not depend
on the registration mutex. While that mutex is busy, the reply keeps this navigation and omits
all catalog-derived fields: the Pages count, `needsYou` and `home`. Omitted counts are
unknown, never zero; the shell draws no count or badge for them. A missing or poisoned
registration still refuses. When the mutex is available, both counts exclude archived
pages: Pages counts the remaining pages, and `needsYou` counts waiting pages, matching the
in-app Needs you tab (two waiting items on one page count once). An empty catalog has known
zero counts. The Pages count comes from the catalog alone and stays known when summaries
are unavailable. If any non-archived summary is missing or stale, the answer keeps its rail
and menu but omits `needsYou`, never inventing zero. A failed catalog read (including an
integrity failure) or a count above the descriptor bound still returns a typed refusal. Optional `home`
lists up to five recent pages, newest activity first (the later of last activity and last
update), each a non-archived page with a projected title: `id` is the page ID without
hyphens, `title` the projected title as opaque display text cut to 40 Unicode scalars (an
ellipsis ends a cut title), and `path` `/pages/<pageId>`. A page without a current projected
title gets no card, never a placeholder. Titles go only to the owner:
this socket answers only the owner's Remote, which composes it only for a live owner-device
session. The reply is display-only and does not change page admission. Browser mount traffic
cannot call it.

An owner `GET <mount>/pages/<pageId>` for a generated page ID is the card's deep link: static
markup that sends the browser to the mounted app with `#path=/pages/<pageId>`, the fragment
target the app already accepts. Any other viewer, or a malformed ID, gets the plain not-found.

The exact reserved socket `POST /.tmt/remote/device-events` consumes remote's
[local device events](../../../contracts/remote-channel-v1.md#extension-channel-api)
only with `tmt-device-event: 1` and a strict body. A revoke commits this callback
and shuts down every live tunnel of that device under the sync server lock before
HTTP success, including tunnels without hello. No-op events repeat neither writes
nor tunnel effects. Rename is validated and acknowledged without local
presentation state. Other reserved paths reject; remote refuses the `/.tmt`
subtree beneath browser mounts. There is no browser revocation route.

### The owner's browser on another machine (#8762)

The serve accepts this device class, but in a released build nothing can reach it: the network entry of Remote then has no route to Colab.

A device context is a **remote owner** if Remote reports a network origin, a member with role `owner` and kind
`person`, a `browser`, and `confirmed: true`. Remote sets `confirmed` only for a device whose key the owner approved with
`tmt remote members confirm` on this machine. A device that the owner's browser invites by itself starts without it. Such a device
registers as above and gets a certificate. Its registration holds for that member and that origin only, and never for a
local device. Every other owner device rule, such as `Key()` and the management signer, still refuses all network origins.

A remote owner reads, edits and comments on every page. Both lists are closed, and everything else answers 403:

- **Requests:** `sync`, `api/session`, `api/pages` with its wait, its names and summary details, `api/topics/named`,
  `api/devices/register`, `api/work-numbers` and `api/serve-release`.
- **Frames:** opening, awareness, `object`, `append`, `save`, `savestatus`, `blocks`, the page store's `page-*` frames, the
  metadata actions `page.title`, `page.icon`, `page.state`, `page.resource`, `html.checkbox`, `question.handle` and
  `question.reopen`, and the work actions `summary.set` and `summary.clear`.

Three frames can carry more than their type says, so the serve checks what is in them:

- **`append`** takes this browser's `own` updates and `own` checkpoints: comments, answers and its other statements. An
  `append` of `content`, also as a checkpoint, answers `DENIED`; the serve signs every edit of the page itself.
- **`page-change`** takes text, formats and block batches. Any other edit in it answers `DENIED`.
- **`blocks`** and **`page-change`** refuse a batch that sets or clears `agent`, which decides whom a question block asks:
  `COLAB_INVALID` in the result, or `page-refused` with the reason. The connection stays open. The `assignee` of a to-do is
  only a note and may change.

`object` lets this browser read and upload the files and images of a page.

Remote refuses this browser every Core operation and the device list, so the page creates no Core client. A comment or a
Chat message records without asking an agent, and no Remote state shows.

Creating, sharing, archiving and deleting pages, sub-pages, storage, templates, projects, settings, and which agent a
page or question belongs to stay with a browser of this machine.

### Single-user container

The [image](../Dockerfile) runs the foreground Colab serve as UID/GID 10001 with the embedded
app, Core CLI and Remote. One serve owns the volume under the existing serve lock. Storage and
recovery use the local SQLite store and signed history. The transport stays on the owner socket
and Remote's container-local loopback. There is no published port, external network binding,
TLS or new user authentication (#8232). Use `docker exec` for owner operations. Anyone with
control of the Docker daemon has owner access. This deployment requires a trusted host.

Build from the checkout root on Linux with Docker, Go from `go/go.mod` and the repository's
[Node and pnpm versions](../../../.github/actions/setup-tooling/action.yml).

```sh
(cd typescript && pnpm install --frozen-lockfile)
sh extensions/tmt-page/scripts/build-container.sh tmt-colab:local
docker volume create colab-state
docker run -d --name colab --network none --restart unless-stopped \
  --mount type=volume,source=colab-state,target=/var/lib/tmt tmt-colab:local
docker inspect --format '{{.State.Health.Status}}' colab
```

Wait for `healthy` before using `docker exec colab tmt page ls --json`. The probe asks the
live owner to read the catalog through its private socket and discards the reply. It checks
local readiness only. Docker reports a failed probe as unhealthy. The restart policy acts
on process exit. Check Remote separately with `docker exec colab tmt remote status --json`.

**The volume holds the keys beside the store** (#8228). Colab keeps its existing sealing,
but a volume copy includes the keys needed to read the data. Encrypt the host storage and
backups. Mount the whole volume, including `data/colab/owner.key`, `space.db` with `space.db-wal` and
`space.db-shm`, and Remote state. Back up the stopped volume with ownership and permissions intact.
[Those files belong together](#what-is-on-the-disk).
To replace the container, run `docker stop -t 90 colab` and `docker rm colab`, then repeat
the run command with the same named volume. A fresh volume creates a different space.

After a crash, startup reopens the store. On access, the page owner verifies signed history
and can rebuild a missing decoded view with the isolated child. The [Linux CI check](../scripts/container-recovery.mjs)
replaces a killed container on its original volume, then repeats with the test page's optional
view removed. Both recoveries must preserve the space, page, revision and blocks and accept edits.

### Implemented mounted browser assets (#1253)

The foreground executable selects optional `serve --app-dir <absolute directory>`
first, then its embedded build. An invalid explicit
selection or embedded inventory MUST stop the start before Colab state is created.

`go/scripts/build-colab.sh` takes the complete Vite output directory and embeds a
copy of it. At startup the service requires `index.html`, `renderer.html`, `mockup-renderer.html`, `reader.html` and
`THIRD-PARTY-NOTICES.txt`, and validates them with flat `assets/` files: at most 160
files and 24 MiB together, for an embedded and an explicit app alike.
Directories and files MUST be real, and files nonempty and regular. Moving a binary with embedded assets requires no app directory, checkout, Node
or pnpm at runtime. There is no sibling app directory or data-root copy. Native release
activation and its archive/install proofs remain owned by infra's #1418.

The app also builds the bundled page runtime (#1693) as layered chunks (#6085), one flat asset each, named
`assets/colab-runtime-<name>-<hash>.js` where `<hash>` is the first 16 lowercase hex digits of the file's SHA-256.
The [chunk vector](vectors/page-runtime-chunks-v1.json) owns the versioned list: each chunk's name, the chunks it
comes after, the runtime 4 `ui` names and shared `parts` it provides, and its gzip cap; a `reserved` chunk ships
no bytes yet. The `base` chunk holds the chunk loader and the registry the later chunks fill, followed by the
unmodified Tailwind browser script, and no React (#6077); `react` holds React, ReactDOM, htm and the icons and sets
`window.tmt` over that registry; `ui`, `browser`, `blocks`, `rich-input` and `docs` each add their parts to `window.tmt.ui`
(and `blocks` the shared `PageListTable` part). A chunk may use only modules of the chunks it comes after, which the
build enforces. `window.tmt.icons` is a frozen set of curated Lucide icons: `src/runtime/icons.ts` is the one list
(a single line per icon; the build keeps only those). Each icon draws square caps, miter joins, `currentColor`,
stroke 1.75 and size 16 unless the page passes its own prop, is `aria-hidden` unless the page gives it
`aria-label` or `title` (then `role="img"`, and `title` becomes the SVG `<title>`). A second asset,
`assets/colab-runtime.css`, is the Tailwind theme, generated from `design/tokens/tokens.json` by
`scripts/generate-runtime-theme.mjs` (`--check` runs in the app build): the `browser.*` colour roles as colour
names (`bg-paper`, `text-text`, `border-rule`, ... , without the annotation and mention roles) that follow the app
theme through `[data-theme=dark]`, so a page needs no author code; no default Tailwind palette; the radius of
`browser.metric.radius-card` on every `rounded-*` scale; no shadows; the system part of the token font stacks; and one
focus outline of `browser.metric.focus-width` in the focus colour. It is source for a `<style type="text/tailwindcss">`
block, so it never contains `@import`. A mockup's frame (#7828) takes the app's own mockup theme
instead, generated by the same script from the same tokens (`src/runtime/mockup-theme.ts`, carried in the app, so a
reader's frame loads no other asset): the same colour roles, dark switch, fonts and focus outline over Tailwind's whole
default theme, so a mockup with or without React or design-system components also has the default palette
(`bg-blue-500`), shadows (`shadow-lg`) and radii; an HTML page keeps the theme above. The Libraries dialog says
Tailwind is built in. A mockup that pins a design system also gets that system's own Tailwind layer: each custom
property its verified `tokensCss` defines in a top-level `:root`, `html` or `[data-theme]` rule whose name is a Tailwind
theme namespace (`--color-*`, `--font-*`, `--text-*`, `--font-weight-*`, `--tracking-*`, `--leading-*`, `--radius-*`,
`--shadow-*`, `--inset-shadow-*`, `--drop-shadow-*`, `--text-shadow-*`, `--blur-*`, `--spacing`, `--ease-*`,
`--animate-*`, `--aspect-*`; never `--breakpoint-*`) is aliased to itself in an `@theme inline reference` block after
the theme, at most 256 names and 64 KiB, so `bg-primary` paints `var(--color-primary)` and follows the system's light
and dark values. It is derived in the parent from the verified bundle only, never from page markup; a system that names
its tokens otherwise gets no aliases. All are ordinary inventory files, and the chunks and
`/assets/colab-runtime.css` are on the anonymous list above so a reader can load them. Every page loads the `base` and the
theme; only a page that asks for React or runs design-system components loads more (see the bind message below), and the
renderer CSP is unchanged. The build pins it: `typescript/app/runtime-pin.json` holds the exact versions of React,
ReactDOM, htm, `@tailwindcss/browser` and `lucide-react`, each chunk's path, SHA-256, length and gzip length, and the theme's SHA-256 and
length, and `scripts/verify-runtime.mjs` fails the app build when the bytes or versions differ, when a vector chunk is missing or another
runtime script is present, when a chunk exceeds 1 MiB or its gzip cap, when the chunks together exceed the vector's 4 MiB gzip budget,
when a chunk ends a script tag or opens an HTML comment, reads `process.env`, references a source map or uses `eval`/`new Function`, when the theme exceeds 16 KiB, contains
`@import`, ends a style tag or opens an HTML comment, or when the notices lack
any of those five packages. `scripts/runtime-notices.mjs` appends htm's and the Tailwind browser
script's licenses to `THIRD-PARTY-NOTICES.txt`, since the default build bundles neither. A changed
dependency or output is therefore a reviewed `runtime-pin.json` diff.

Disk loading MUST admit only nonempty regular files through no-follow directory-
anchored opens. Both disk and embedded inventories MUST have at most 160 files
and 24 MiB total. The inventory requires
`index.html`, `renderer.html`, `mockup-renderer.html` and `reader.html`, and admits optional `THIRD-PARTY-NOTICES.txt`, and flat generated `assets/` files;
unknown output, symlinks and missing HTML entry references reject the inventory.
JavaScript and CSS are required. Supported asset suffixes are `html`, `js`, `css`,
`woff2`, `woff`, `ttf`, `otf`, `png`, `jpg`, `jpeg`, `svg`, `webp`, `ico` and `txt`.
Fonts use their `font/<suffix>` media type; JS/CSS/HTML/notices use UTF-8 text
media types. Assets MUST be exact startup bytes, including after files change or
are removed; adopting a rebuilt disk app requires restarting serve; adopting a rebuilt embedded app requires rebuilding the binary.

After existing API/event/upgrade dispatch, owner-context GET `/` and `/index.html`
MUST return the built HTML; GET of an inventory key MUST return its bytes and
content type. Asset access MUST NOT require Colab registration, since the app
performs that registration. Anonymous root GET retains private-space guidance.
Without owner context, exactly these static files are served (GET only, the same
policy headers as owner responses): `/read` (the bytes of `reader.html`),
`/renderer.html`, `/mockup-renderer.html`, `/assets/reader.js`, `/assets/reader.css`, `/assets/reader-fold.js`,
each runtime chunk `/assets/colab-runtime-<name>-<hash>.js` for a non-reserved vector name and 16 lowercase hex
digits, `/assets/colab-runtime.css` and `/assets/recovery.js`, plus the native `/assets/chrome.css` stylesheet,
which is also available without an app build. They are public static bytes with no secret and no API. Every
other asset request without owner context, including `/index.html`, `/reader.html`,
`/THIRD-PARTY-NOTICES.txt` and the hashed owner assets, returns 403. Each renderer shell is also
served at `/assets/<version>/renderer.html` and `/assets/<version>/mockup-renderer.html` (#7449, #8064),
with or without owner context, as the same bytes under the renderer policy: when `<version>` (64
lowercase hex digits) is the build's asset version, whose digest covers both shells and every
`/assets/` file, the response is
`Cache-Control: private, max-age=31536000, immutable`, so a page of many frames reads the shell once;
any other version gets the current shell with `no-store`, so a page left open across an upgrade still
draws. An app loaded from a versioned module path asks for that build's shell. `/read` has no trailing
slash so the entry's relative `./assets/` and `./renderer.html` references resolve under the mount. Unknown paths and owner
non-GET static requests return 404. Invalid context is rejected by the existing
HTTP admission. Dot path segments, backslashes, doubled leading slashes, percent
encodings, queries and fragments MUST reject with 400. No request path is
normalized, joined to a filesystem directory or given a SPA fallback. Existing
API routes and registered-owner `/sync` admission/transport are unchanged.

App and reader chrome consume `@tmt/browser-ui/react`, `/static` and `/static.css`.
Native guidance embeds the same checked `design/browser-ui/generated/static.css` at
compile time, with Colab-owned host metrics and viewport styles. Installed
serving MUST NOT run Node or generate CSS. The same-origin `/assets/chrome.css` response
uses `text/css; charset=utf-8`, including when the optional app build is absent. Shared
presentation owns no routing, admission, page state or action/recovery capability.
Guidance MUST render its recovery status/script only when the admitted app inventory
actually contains `/assets/recovery.js`; without it, pairing/app-unavailable guidance stays visible.

Native app Vite output MUST use relative URLs beneath `/r/<prefix>/x/colab/`, with no
third-party requests. The current app declares installed/system font fallbacks;
no external font service is used. App and native guidance responses share this
exact parent CSP, including guidance served without an app build:

```text
default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; font-src 'self'; connect-src 'self'; worker-src 'self'; frame-src 'self'; base-uri 'none'; form-action 'none'; object-src 'none'; frame-ancestors 'none'
```

The trusted parent displays validated full-size block rasters. It probes the document's image
policy once after an authorized raster read. With blob image support it uses page-scoped object
URLs and revokes them when the descriptor or access changes or the page closes. An older shell
that blocks blob images uses validated data URL copies and drops them from the page cache at the
same lifecycle boundaries.

The exact `/renderer.html` and `/mockup-renderer.html` routes, and their versioned paths, use their own response policy instead
of the app policy, whether served from the embedded table or `--app-dir`:

```text
default-src 'none'; script-src 'unsafe-inline' 'wasm-unsafe-eval'; style-src 'unsafe-inline'; img-src data:; connect-src 'none'; form-action 'none'; base-uri 'none'; object-src 'none'; frame-src 'none'; font-src 'none'; media-src 'none'; worker-src 'none'; manifest-src 'none'; sandbox allow-scripts
```

`wasm-unsafe-eval` also lets author JavaScript compile WebAssembly. It adds compute and resource
consumption, but grants no network, storage, or parent authority under this opaque sandbox and the
remaining CSP. It MUST NOT be replaced by `unsafe-eval` or accompanied by broader network access.

The response `sandbox allow-scripts` MUST also make a directly opened renderer
opaque; it MUST NOT depend only on the embedding iframe attribute. A missing
renderer makes the app inventory incomplete, following the default/explicit
startup behavior above. Renderer bytes remain build-owned, not author content.
App/static responses retain `Referrer-Policy: no-referrer` and
`X-Content-Type-Options: nosniff`. A public runtime chunk whose name carries its
content hash is served with `Cache-Control: public, max-age=31536000, immutable`.
On the native owner mount, Colab computes SHA-256 from the admitted asset names and
bytes. The owner app entry references that asset directory by digest, and the fixed
module entry redirects to it. Relative module and worker imports inherit the same
directory. Only JavaScript in that exact directory receives
`Cache-Control: private, max-age=31536000, immutable`; another digest cannot resolve
to this build's bytes. The entry HTML, module redirect, unversioned app assets,
unhashed theme and non-app responses retain `Cache-Control: no-store`. Hosted
packaging keeps its separate cache policy.

### Mounted read-only reader sessions (#1310)

The local socket admits link sessions, which store only what their link's role allows (below), and anonymous public sessions, which are read-only.
They use the [Remote route-mounting contract](../../../contracts/remote-channel-v1.md#extension-channel-api)
without Remote enrollment. Remote's Route mounting section owns subprotocol
forwarding, reserved-header stripping and logging policy; Colab owns these
capabilities and their before-delivery admission. These routes never confer owner
identity or agent access. The [reader link](#read-only-reader-link-1545) opens them in a browser.

`POST /api/readers/challenge` accepts strict JSON, exactly
`{kind:"public",space,page}` or `{kind:"link",space,page,chain}`. The chain is
canonical base64url of the model's exact link-device chain JSON (at most 16 KiB).
The server resolves the current local page/epoch, public or live assigned-link
policy, pinned `link.add` keys and statement, certificate lifetime and device
revocation. A private or deleted page denies readers; archive retains native reads.
Paired local browsers also admit archived reads;
bearer reader entry is unchanged by that paired-page behavior.
The response is exactly `{challengeId,nonce,space,page,epoch,chainDigest,expiresAt}`:
UUIDv4 challenge ID, nonce32, canonical scope, digest32, and safe-integer UTC
milliseconds. Public uses zero32 chainDigest. Challenge lifetime is 60 seconds.

`POST /api/readers/session` accepts exactly `{kind:"public",challengeId}` or
`{kind:"link",challengeId,signature}`. The link device signs exact LP
(`tmt-colab-reader-session-v1`, `1`, challengeId, nonce32, space, page, epoch,
chainDigest32, decimal expiresAt). Signature is canonical base64url signature64;
no bearer seed reaches the server. A proof attempt consumes its challenge;
expired/replayed challenges cannot issue capabilities. Recheck policy before
issuance. The existing device transaction persists a verified link-device
projection without replacing a different binding or tombstone, signing any
certificate/log statement, or giving the device a write path. Public issues no
certificate or device projection.

Success returns exactly `{principal,token,space,page,epoch,ownerKey,expiresAt}`.
The principal is a fresh server UUID distinct from certified writer identities;
token32 is a random single-upgrade capability, with only its hash retained.
Lifetime is ten minutes. At most 64 combined challenge/ticket/active entries
exist; expired unused entries are reclaimed without evicting active readers.
Malformed requests return 400 `INVALID`; failed authority/proof/replay returns
403 `DENIED`; expired challenges/tickets/sessions return 403 `EXPIRED`;
exhaustion returns 503 `CAPACITY`; state faults return 503 `UNAVAILABLE`.
Errors are JSON `{code}`. HTTP body and header bounds remain unchanged.
Known availability limitation: unauthenticated challenge requests can occupy all
64 entries for 60 seconds and deny new readers with `CAPACITY`. The mounted door's
abuse budgets bound exposure; this seam adds no per-client challenge quota.

Offer `colab-sync-v2` and `colab-reader-v1.<token>` to `/sync`. The server compares
fixed-size token-hash confirmations through the existing constant-time HMAC
verifier, consumes the ticket once, and selects only `colab-sync-v2`; it MUST
NOT echo the reader subprotocol. Tokens MUST NOT enter URLs, logs, renderer
messages, cookies or owner device context. Disconnection releases the capability;
reconnect and restart require a fresh challenge/exchange. An owner context does
not upgrade a supplied reader ticket into owner authority.

Only hello, catchup, subscribe, scoped ack and, for a link whose role allows
it, append (with its upload chunks) are allowed, on the admitted page/epoch. A
link session stores its own originals as its link's device: the stream is the
device its chain certifies, and each object names the current membership head. Every holder of
one link derives the same device, so all of them write one stream with one key (v1: one stream per
link): two holders that send at once both seal the stream's next sequence, the serve stores the
first, and the second original is refused as `CONFLICT` with nothing written and nothing frozen, so
the stream stays open to every holder. The refused original was never stored: its sender drops it,
reconnects, and seals its next original at the stream's new head, and the browser says its edit
was not sent and keeps the draft. A lost connection is not a refusal: the exact bytes are retried.
The link's current role decides the namespaces. An `editor` link stores `update`
objects in `content` and `own` (and `own` checkpoints), a `commenter` link in `own`
only, and a `viewer` link nothing, from the first upload frame on. No link has the serve save page
text: `save`, `savestatus` and the upload chunks of a save are denied for every link, and a browser
never seals page content. An `editor` link asks for a text change with an `edit-request` record in
its own stream (Own-stream edit requests), which the owner's serve decides. Every other frame,
awareness publication, usage, compaction and every
object request (Ask, Chat, attachments), is denied for every link and for public
sessions. What a
stored original means is the fold's call as for any author: a `content` original
from a link that is not an editor, or any original from a viewer, is refused there.
Link catchup selects only
link-addressed wraps; public catchup selects none and obtains published keys
from signed statements. Their catchup bytes are unchanged by the owner-only
prior-writer proof below. Owner catchup may also carry retained prior-writer
chains in the existing `chains` field.
Operations check current admission under the sync owner. Deliveries and pre-hello
peers share one live-authority sweep per admission generation, valid for less than
one second. Explicit admission/management changes and rekey passes invalidate it
under that same lock; expiry and external owner-store changes are caught by the
first poll at the one-second boundary. Revocation, narrowing or rotation discards
pending delivery and closes access; a surviving link seed
can still certify a fresh device after individual device revocation. Exclusion
requires link removal/narrowing plus rotation, never merely deleting a ticket.
Previously written bytes, keys and plaintext cannot be recalled. Mounted native
lifecycle tests and deterministic duplex blocked-transfer tests exercise these
fences.

### Read-only reader link (#1545)

`share link add` and `share link reset` print one openable link for the link they create:

```text
<door origin>/read/<linkId>#v=1&space=<spaceId>&page=<pageId>&link=<linkId>&rev=<n>&st=<hash>&seed=<seed32>&root=<ownerKey32>&role=<role>
```

The CLI prints root-relative `/read/<linkId>#...` as `readerPath`; while a door runs it
also prints the complete short link as `readerUrl`. The share dialog copies the same single
openable capability after signed-log verification. Without a door, prepend its origin.
The path names the link ID and must match the fragment; all authority stays in
the fragment, which a browser never sends to a server. No query is accepted, and the
seed appears nowhere else in any output. `rev` and `st` are the revision and canonical
base64url hash of the `link.add` statement that introduced the link: the link-device chain
must name that statement, and a wrong value only fails the server's chain check. The grammar is
strict: `v` is `1`; each of `v`, `space`, `page`, `link`, `rev`, `st`, `seed`, `root`, `role`
appears exactly once in any order; values are canonical (`space` and IDs as everywhere, `rev` a
positive decimal, `st`, `seed` and `root` unpadded base64url of 32 bytes, `role` one of `viewer`,
`commenter`, `editor`); anything else, including percent escapes, an unknown key, a link printed
before `root` and `role` existed, or more than 512 bytes, is not a reader link (the longest
form is about 300 bytes; the entry names a well-formed pre-`root` link as out of date and says to
ask the owner for a new one, without any request). `root` is the owner's root public key: every reader rejects a link
whose `root` does not derive `space`. `role` is a display hint; capability comes from the signed link statements. A verified, live editor
may send edit requests through its own stream for the owner to apply while Colab is running;
it never seals page content. Viewer and commenter links remain read-only. `share link add --role viewer|commenter|editor` (default `viewer`)
chooses the role the link statement carries, and `share link reset` keeps the replaced link's role.
A link whose `role` is `editor` makes the `/read` entry offer the owner page's Source drawer and mark itself
"Can edit" instead of "Read-only": a save is an `edit-request` record that the link's device seals into its own
stream (Own-stream edit requests), which the owner's serve may apply. The serve stays the authority:
the fragment's `role` only decides whether the drawer is offered, and a narrowed or removed link ends the session
as before. A viewer or commenter link never shows it.

The public `/read/<linkId>` entry removes the fragment from the address bar before any other work
(a reload therefore needs the full link again). In memory only, it derives the link keys from
the seed with the model's `link::Keys` derivation and wipes the seed. A link has one derived
device per transport, so each transport writes a stream of its own and a race on one never forks
the other: `door` (the owner's serve, through the Remote door) and `hosted` (the cloud log, written
by a holder's browser directly; Remote #3122 writes it). A device is Ed25519 signing seed
`HKDF(seed, LP(<seed label>, space, link))` and a device ID from the first 16 bytes of
`HKDF(seed, LP(<id label>, space, link))` with UUIDv4 version and variant bits set (the cloud Rules
admit only a UUIDv4-shaped stream). The `door` labels are `tmt-colab-link-device-seed-v1` and
`tmt-colab-link-device-id-v1`, which every link has always had; the `hosted` labels are
`tmt-colab-link-hosted-device-seed-v1` and `tmt-colab-link-hosted-device-id-v1`. This entry is the
door's holder and derives the `door` device. It certifies that device as a `link` issuer chain
with the link's encryption public key, the `rev`/`st` statement and a fixed validity window of
`issuedAt` 0 to `expiresAt` 9007199254740991 (liveness is the link's, never the certificate's).
Ed25519 signing is deterministic, so every open presents a byte-identical chain and the server
keeps one device row per transport however often the link is opened (`authority-v1.json`
`linkDevice` and `linkHostedDevice` freeze the oracle bytes of the two). The server never enforces
this derivation: any seed holder may still certify a fresh random device, as the revocation rules
above state. The owner derives both devices while `share link add` or `reset` borrows the seed, in
the transaction that appends the `link.add` statement, and keeps their chains as device rows beside
the link's admission token: each chain names that statement, and the rows are never registrations,
because this machine does not write those streams. `link.remove` revokes every device the link
issued. A link added before the `hosted` device existed has no `hosted` chain: its owner resets it.
The cloud snapshot publishes the chain of each live link's unrevoked devices with the writers'
chains, so whoever follows a link's streams finds them; an ended link's chains are not published
again. A link's `own` records written at the local door stay on this machine in v1: the cloud copy
of a link's records comes from the holder that wrote them there, on the `hosted` stream, so the two
transports never put two different originals at one sequence of one stream. The entry then runs the challenge and session exchange above and opens
`/sync` with the ticket subprotocol; hello names the session's `principal`. It checks that the
returned owner key equals the link's `root` (a mismatch ends access) and derives the linked
`space`, verifies the owner log and link-addressed wraps
with the owner-browser rules, and pins and stores nothing in the owner app's records
(IndexedDB, local or session storage, cookies; an editor link's writer keeps its state in memory,
for the tab). It shows the page read-only and live, with no
editor, Ask, share, export or history control. The ten-minute session ends in a reconnect with
a fresh challenge; a `DENIED`/`STALE_EPOCH` result or a 403 from the exchange ends access
("Access ended"), which is what Reset, remove, narrowing or rotation produce.

Reader access is limited to whoever can reach the loopback or Remote door and holds the link.
The CLI help and the entry say so plainly.

## Page state, roles and epochs

Each device has one signed append stream per `(space, page, epoch)`. Sequences
are contiguous from `1`; readers buffer bounded gaps and apply n only after
n−1. Identical envelopes replay without changing state; two different envelopes
for one sequence freeze and flag the stream, except the stream a link's holders share, where a
live session's second original is refused and nothing is frozen. Backends store create-only at the
scoped `(streamId, seq)` key. One browser tab owns the device's write lock with
`navigator.locks`; other tabs relay through it. CLI writes hold a file lock.

`namespace` is authenticated in the header, AEAD and signature. `content` and
`own` have separate documents and decoders; unsigned routing cannot choose a
document. The following roots are exhaustive:

| Namespace | Roots                                                                                                                                                                                                                                                                                                                                                                               | Fold and authority                                                                   |
| --------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------ |
| `content` | `html` Y.Text; `meta` Y.Map containing `title` and optional `publisherAgent`, `originalAuthor`, `creationRecipient`, `creator`, `questions` ([question metadata](#question-metadata-5052)), `layout`, `layoutReason`, `template`, `fromTemplate`, `work` ([Work](#work-4050)), `pageType` (`shell` or `blocks`); `blocks` Y.Map, only on a [page of blocks](#structured-pages-6004) | Shared page document, folded from admitted owner/editor streams in the current epoch |
| `own`     | `threads`, `messages`, `intents`, `replies` Y.Maps                                                                                                                                                                                                                                                                                                                                  | Separate document per writer; only that writer's signed stream mutates it            |

`meta.publisherAgent`, when present, is a nonempty string of at most 128 UTF-8
bytes without control characters. It is a publisher-asserted display-only label,
never an identity binding, agent ID or publication authority. CLI page create/write
captures it best-effort through the fixed public `identity show --json` command via
`tmt_invoke` and the invoking TMT executable (five-second deadline, 64 KiB output
cap). Unknown/unbound callers, invalid output and invocation failures produce no
label; an unknown CLI writer removes the previous label. Browser Save carries no
CLI label and so removes it the same way. Content folding and epoch baselines preserve it in the
committed update bytes; no descriptor field or extra signature is added.

`meta.originalAuthor`, when present, uses the same bounded label grammar. Initial page creation derives it from that request's already captured `publisherAgent`; the page's Owner, which can change, does not replace this historical snapshot. It is a publisher-asserted creation display snapshot, not authenticated proof of a person's identity. Supported native and browser source writes preserve it independently of the latest publisher; an unknown creation remains absent after later known writes. Legacy absence means Unknown author in trusted presentation, never a guessed or backfilled value. Fresh epoch baselines and content checkpoints preserve it. It never supplies authorization, an Ask recipient or an Ask default.

`meta.layout`, when present, is `column`, `full` or `canvas`: how Colab frames the
page (`column`: a text column of at most 1280 px; `full`: blocks may run edge to edge;
`canvas`: the page draws its own frame, and Colab applies none). A page without the key is
`freeform`, which is an absence, never a stored value: a page created before this key
existed reads as `freeform` with no migration, and no create or write can choose it.
`meta.layoutReason` is present exactly when `meta.layout` is `canvas`: one nonempty,
trimmed line of at most 1024 UTF-8 bytes without control characters, saying why the page
draws its own frame. A dashboard has neither key. Both are display and framing hints,
never authority. The browser frames from the verified, folded metadata, so a change made on
another device or by the CLI reframes an open page without a new source. Source writes
(CLI, patch, browser Save), checkpoints, compaction and epoch baselines preserve both keys
in the committed update bytes; only `tmt page create` and `tmt page layout` set them, and a native
or browser projection with an unknown kind, a reason on a non-canvas page, a canvas without
a reason or a dashboard with a layout is rejected.

`meta.template`, when present, is exactly `{name, description}` and marks the page as a template
(#5066). `name` is 1 to 40 characters of `a-z`, `0-9` and `-`, and is none of the built-in names
(`starter`, `report`, `review`, `compare`, `board`, `gallery`); `description` is one trimmed line of
at most 200 UTF-8 bytes without control characters, and may be empty. The template's ID is the page's
ID. A page without the key is an ordinary page, which is an absence, never a stored value, so no page
needs a migration. The mark is selection metadata, never authority: it gives no one a right to edit
or use the page beyond the page's own roles. One page's fold cannot know the others, so a name's
uniqueness in the space is the owner's check when the mark is set; a fold accepts any valid mark.

`meta.fromTemplate`, when present, is exactly `{name}` or `{name, revision}`: where the page was
created from. `name` follows the same grammar (a built-in name is allowed here) and `revision` is the
revision of the template's content that was copied (`v1:` and the lowercase hex SHA-256 of its source;
a page's own revision token moves with every change anywhere in the space, so it cannot say whether a
template changed, and the digest of the copied content can), present only for a user template (a
built-in has none). `template show` prints the template's current one to compare. It records the
source and nothing else: after creation the page is independent of the template, and a later
change, removal or deletion of the template changes nothing here. A dashboard
has neither key. Source writes, checkpoints, compaction and epoch baselines preserve both keys in the
committed update bytes; only a create from a template (`tmt page create` with one named or the space
default, or the owner browser's `page.new`) sets `fromTemplate`, and only `template save` and
`template remove`, or the owner browser's `template.set` and `template.clear` metadata commands with
the same admission, set or clear `template`. A native or browser projection with a member beyond those
named, a name outside the grammar, a built-in name in `template`, a description past its bounds or a
dashboard with either key is rejected.

### One Owner of a page (#9439)

A page has one agent: its Owner, `meta.owner` (`{id,name}`, a canonical non-nil Core UUID and the
bounded publisher display label). It stands under the title, its row is the one a page belongs to
in Work, and it gets the page's new questions, comments and Chat by default. It is routing and
display data: it confers no identity, role, send or content authority, and live grant and send
admission remain separate. With no Owner nobody is asked by default. An Owner that Remote marks as a
person is shown and never asked by itself ([below](#ask-recipients-and-the-person-7122)).

The effective Owner is read by one rule, in this order: `meta.owner`; the agent of `meta.creator`;
the agent of `meta.creationRecipient`, labelled with `originalAuthor` when it has one and else with
the ID; none. The last two are the values that pages from before #9439 hold. They are read, kept by
source writes, checkpoints, epoch baselines and export manifests, and no longer written on a page.
Where they differ from `meta.owner`, the Owner counts, before any write. The first write of the
Owner, also one that clears it, removes both in the same commit, so the answers cannot come apart
again. `originalAuthor` alone never supplies an Owner.

Every way to change it is one `page.set` of `owner`: the control under the title, `tmt page set --owner`
and `--clear-owner`, and `tmt page creator PAGE NAME|UUID`, which is another word for the first. It
changes no `originalAuthor`, existing question, sent message or access, and a request already on its
way keeps the agent that it was sent to. `tmt page create` captures its invoking identity once as the
Owner; an anonymous create proceeds without one, and `--creator NAME|UUID` explicitly selects one
through bounded public identity lookup and refuses an unresolved named selection. No identity is
guessed or backfilled.

`creator` in an old page is exactly `{agent:{id,name},attribution,machineId?}`, and
`creationRecipient` exactly `{machineId,agentId}` with a canonical non-nil Remote UUIDv4 and Core
UUID. A dashboard has no Owner; its creation still records the invoking agent as
`creationRecipient` when one bounded `tmt remote status --machine --json` observation gives the
complete pair. Creation reuses that observation for link presentation: unavailable or unsupported
projection prints the committed path with neutral unavailable-link wording and no next step, pairing
read or automatic opening. Only a validated running descriptor permits full links and the separate
presentation-only devices read; a validated stopped result may retain the Colab-serve hint. Other
commands retain their ordinary status discovery.

**Change of the contract (#9439):** `creator.set` is gone, as an owner's `metadata` action and as an
editor link's request. A tab from before the change that still sends it gets the terminal result
`rejected` with code `COLAB_INVALID` and a message that says to load the page again; nothing is
written. A `page.create` selection and a `page.new` payload name `owner`, not `creator`. A page's
`read` result carries the effective `owner`, not `creator` or `creationRecipient`. Only the owner's
side sets the Owner: an editor link, which could change the creator before, cannot.

### Question metadata (#5052)

An ordinary page may carry `meta.questions`; a shell has none. It is editor-owned content,
preserved by source writes, checkpoints, fresh epoch baselines and frozen export manifests.
An assigned registration keeps its agent when the page's [Owner](#one-owner-of-a-page-9439) changes.
An unassigned registration follows the current Owner for new drafts, without backfilling its stored
value; without an Owner its answers stay on the page and send no Ask. Anonymous compiled templates
register their questions unassigned.

`questions` is an array of at most 50 entries, unique by the existing authored question UUID.
Each entry is exactly `{id,state,attribution,agent?,title?,group?,task?}`. Optional `agent` uses
the same stable ID/display-label pair; absence means unassigned and null is invalid. `title` is nonempty inert text of at most 200 Unicode code
points; `group` is an authored group UUID. Stored `state` is `open` or `handled`. `task` is
task-era input only (#5825): a `handled` entry may still carry a `T-<n>` (a decimal number from 1
to 9999999 without a leading zero), no action sets it, and the entry's next state change drops it.
`question add PAGE --id UUID [--agent NAME|UUID] [--title TITLE] [--group UUID]` registers or
explicitly updates that entry. Omitted agent leaves a new entry unassigned and preserves an
existing assignment. Repeating an unchanged registration publishes nothing;
changed routing, group or title is attributed and never reopens it. `question handle PAGE
ID` and `question reopen PAGE ID` change the editor-owned lifecycle. `question reask PAGE BLOCK
--file FILE` asks an answered or handled question block again in place
([rounds](#asking-a-question-again-7452)). These closed actions use the ordinary conditional content publisher,
never a new publication kind or commenter content write.

A bounded public lookup may confirm that a referenced identity is missing; unavailable,
malformed or incomplete lookup is only unverified. When selecting a new reference without
lookup, a matching stored name/ID may be reused and an explicit canonical UUID may proceed
with `identityVerified:false`. A new name cannot be guessed: `COLAB_IDENTITY_UNVERIFIED`
prints the same command with an explicit UUID and a plain retry. An ambiguous stored name
also requires the UUID. No Core store is read and no new Core API is introduced.

Supported native write/patch/owner-Save preparation compares new question occurrences and
changed ID/agent pairs with the verified registry before preparing a content batch. Unchanged
ID/agent occurrences already present in the admitted base source remain admitted, including
legacy pages without a registry; unrelated edits never require their registration. The allowance
is counted per occurrence, so duplicating an old block still introduces a new block. Creation
and explicit `tmt page check --page` compare the full source without this edit allowance.
A missing registration or an explicitly named mismatched or positively missing agent refuses
with `COLAB_QUESTION_UNREGISTERED`, `COLAB_QUESTION_AGENT_MISMATCH` or
`COLAB_QUESTION_AGENT_UNKNOWN`. Each finding names its source line and a quoted command repair;
registry findings use `severity:"blocking"` and refuse publication independently of `--strict`.
An empty
`data-agent` is valid without an Owner. An explicit value must equal the assigned registered
ID/name, or the current Owner for an unassigned registration. Existing markup findings still describe
ignored shapes; the parser's depth and page limits do not become an unbounded second parse.
Ordinary markup checks run offline; `--page PAGE` adds this registry comparison.
Nonblocking `hints` remain separate from findings. Native and browser Needs-you count each registered
open question, including registrations whose markup has been removed. Multiple questions in a group
remain separate targets. Browser discussion that is still being verified supplies no answer projection;
it is not an empty verified history. When no `meta.questions` registry is present, retain the legacy admitted-markup rule: an unanswered group counts once and a standalone unanswered question counts once. An explicit registry, including an empty one, replaces that markup count; it never adds both projections.

The owner browser exposes Questions… in More, after the page and hierarchy actions and before Agent status. About shows
the Owner beside the original author and the latest publisher and edits none of them.
Handled/reopen commands capture the verified revision when their editor opens; stale
choices refuse without publication. They reuse the save operation/status lifetime, never resend an
uncertain command, and do not take over Source drafts or Work admission. Link readers see metadata
read-only in the shared reader’s Info; link editors see “Only the page owner can change this here”,
without owner-store CLI guidance. Its states use the same admitted own-record and writer-provenance
checks without additional reads or metadata write authority.
The directory supplies stable agent IDs and observed labels; names do not grant authority. A change
of the Owner supplies new draft defaults without remounting composers. A draft that nobody touched
follows the new Owner, or loses its default when there is none; a written draft and a sent message
keep their recipients.
Question Send binds its ordinary answer comment to the registered ID before the separate Ask. A failed
Ask cannot undo that answer; comment edits preserve the binding and last-answer deletion reopens an
unhandled registration. No commenter writes an answered metadata state.

`tmt page create --title TITLE --html --reason TEXT --file FILE` refuses live question blocks before commit and prints the empty-create,
per-question register and source-write sequence, using the file's IDs and admitted titles.
There is no authored initial-registry input. Built-in `--template` creation instead fills
question `data-agent` from the page's Owner and registers the template's questions in the
same create commit. Without an Owner, it omits the compiled placeholder agent attributes and
registers the questions with no agent. The owner checks the source's literal bytes and repeated UUID slots
against the compiled template; arbitrary source cannot claim that exception. A user template
(#5066) is the same exception for the page it names: the owner reads that page's folded state in
the create transaction and admits the new source only as the template's source with the agents of
its question, review and reading blocks set to the new page's Owner (removed when there is none; block IDs are
kept, an ID being scoped to its page), and it registers the template's registry entries (ID, title,
group) for the Owner, or with no agent when there is none, open, with no task, handled state or
history. The template must still carry its mark under the name given. A request that names a
template page without a name or such a page is refused, and nothing is created.

An ordinary comment may carry optional `questionId`, using the same UUID grammar. It is
immutable across revisions, like its thread reference and Lamport sequence. This is an inert
binding, not a new comment kind or authority. Effective question state consumes only current,
nondeleted question-bound comments from verified owner-member devices in nondeleted
threads. The comment keeps its existing shape. The owner records the form locally. Its digest is
the lowercase SHA-256 of compact UTF-8 JSON encoding
`[1,prompt,mode,[[choice,description-or-null],...]]` in display order. A question block asked
again (#7452) encodes its second and later rounds as `[2,round,prompt,mode,[...]]`, so the same
words asked in a later round are a new form; a first round keeps the `[1,...]` encoding, and every
form recorded before rounds reads unchanged.
Each group member has its own form. Rust and the browser share the
[form vectors](vectors/question-form-v1.json). Among answers matching the current form,
stable comment order (sequence, writer, message ID) chooses the latest;
clocks and Ask results never choose it. An open entry with such an answer projects `answered`,
a whitespace-normalized summary of at most 200 code points in `answer`, display-only
`answeredAt` and `answerRef:{writer,id,revision}`. Deleting the last answer returns it to open;
handled remains terminal until an editor reopens it. Raw content cannot assert answered state,
summary, time or answer reference. `question ls` returns this effective projection, using the current question block text as its title on structured pages;
`tmt page read` keeps raw `questions` beside read-only `questionStates` when nonempty.
Native Needs-you counts each registered open question, including entries whose markup was
removed, while preserving other pending kinds. Browser controls/routing/count adoption is
tracked separately by #5146; the strict browser metadata and own-record codecs already
preserve these values without granting a commenter content authority.

On the first owner-serve projection of each verified answer, each owner's device records
the question's current form or its absence in its own store. An edit that lands after Send
and before this first projection binds the answer to the edited form. This applies to new
answers and to existing answers on upgrade. While the question is absent it stays answered;
when its ID returns, only the recorded form counts. The newest earlier answer remains in
`earlierAnswer` with its comment reference. The owner app requests the
`summary-details/answer-bindings` variant to receive `answerBindings`,
at most two selected comment references per registration, as
`[writer,id,digest-or-null,prompt-or-null]` for the browser's history line.
An answer the browser knew when that read began and the reply leaves out is superseded. A later
answer is not judged by that reply: it counts until a read that began after it says otherwise.

When a page patch or block edit reopens answered questions, the CLI receipt names their IDs
in `reopenedQuestions` and explains in `questionHint` that a fresh answer is needed.
Editing alone sends no Ask. A card whose form changed before submission asks the person
to review the current form and retains choices still present.

Owner Save refusals keep the existing short message and add optional bounded
`findings:[{code,line,fix}]` only on a rejected result. Up to 50 first repairs fit inside the
existing 64 KiB frame; each fix is at most 2048 UTF-8 bytes. The browser preserves the first
repair in its refused-save error. Full CLI/page-check findings remain line-specific.

Mixed-root updates or other root names/types reject before atomic application.
Sharing, roles, script policy, retention and local grants MUST NOT be Yjs state.
Author fields and Yjs client IDs are untrusted; identity/role derive from the
verified stream. Cross-stream references confer no authority. Character-level
attribution is not promised; the claim is “changed by a writer with edit
permission at revision R.”

Viewers read only. Commenters open threads, write/edit/delete their own messages
and resolve their own threads. Editors also edit shared content, make/restore
snapshots and resolve any thread. The root owner additionally controls the log.
Bridges publish send state and agent replies only for their own ledger entries.
Unauthorized values are ignored and flagged, never promoted into authority.
Role admission applies equally to updates and checkpoints. A commenter/bridge
cannot hide content inside a checkpoint; a demoted editor cannot publish fresh
content beyond its committed cut by citing an old membership revision.

Threads contain an ID, optional anchor and resolution state. Messages contain
an ID, thread reference and exact plain-text body. Intents contain the immutable
signed send input, its signature and frozen final bytes. Replies contain the
operation correlation, ledger state and bounded core-final copy. Deletions are
writer-owned tombstones; references to another writer's thread do not permit
changing that thread's ownership or messages. Local v1 allows currently admitted owner devices to comment and reply, but only
the originating device may edit/delete its messages or resolve, reopen and reattach
its threads. The browser offers no whole-thread deletion; retained thread tombstones
still read normally. Cross-writer editor resolution remains planned; it
requires authenticated action provenance and a defined conflict order.

### Implemented raw own fold (#1264)

The owner-browser reader decrypts admitted own updates and checkpoints and folds
them into one document per authenticated writer in the page's single Worker.
The native isolated decoder and browser validate the exhaustive four map roots,
plain JSON values, absence of materialized list/shared-type mutations and resolved
dependencies. A present message `body` MUST be a string of at most 16 KiB UTF-8.
The 1,000-thread page limit sums map entries across writers, including retained
tombstone values; equal record keys in different writer documents count separately.
Both page folds enforce this limit before returning a view.

Raw values remain inert. Typed Ask records are defined below; typed discussion
records use the following strict immutable JSON grammar. Their authenticated,
device-signed own envelopes bind the writer, so discussion records need no extra
signature. The parent checks sender-to-stream binding, page/epoch scope and a
historical signing key captured from a cut-admitted envelope before display.
Historical keys grant no fresh write authority.

### Own-stream edit requests (#2452)

A link holder who cannot seal content asks the page's owner to save a change with one typed
record in `intents[operationId]`: `version:1`, `kind:"edit-request"`, `operationId` (a canonical
UUIDv4, also the key), `baseSha256` (the SHA-256 of the source the holder edited from, unpadded
base64url), `source` (the whole proposed source: UTF-8, at most 131072 bytes) and `sourceSha256`
(its SHA-256, which the decoder checks), and optionally `hunks`: one to 64 `{oldStart,old,new}`
of a Save frame's anchored hunks (`oldStart` at least `1`, `old` not empty, at most 65536 bytes of
`old` and `new` text together). No other field exists, and an absent `hunks` is never `null`. The
record is immutable, as the other typed records are: a later update can neither replace nor remove
it. In v1 one request is exactly one own update of at most the decoder's `UPDATE_BYTES`, and sealed
it is one log document of at most 393,216 bytes (the canonical fields one hosted document holds):
a request is never split, and a text that needs more is not sent through a link. The browser
refuses a source over its bound, and an update whose sealed bound is over the document, before it
seals or sends anything. The record carries no authority; the owner's serve alone decides what it does with it.
While it runs, the serve settles each request of a link device once, after the device's original
is stored (an append at the door, or an original read from the cloud, and once per page when the
page is first read after a start): the link must still be a live editor covering the page, and
the request is then saved as a browser Save with the same hunks would be, signed by the root-local
writer and naming no link. A page that moved since `baseSha256` takes the hunks as a Save does:
changes that do not overlap merge, an overlapping one is refused as `COLAB_PATCH_CONFLICT`, and a
request without hunks is refused as `COLAB_STALE_BASE`. Each request's decision (`applied`,
`conflict` or `refused`) is kept per page epoch, at most 1024 of them, and is final: a request is
saved at most once, and one that was refused is never evaluated again. Only the link's own answer
refuses a request: the link is gone, revoked or expired, is not an editor, or does not cover the
page. A request whose attempt could not finish, or that no answer could be had for (a lock, a
clock or the store failing), stays undecided and is tried again. At 1024 decisions for the epoch
the serve saves nothing more, and further requests wait undecided. If the serve stops between
the commit and the decision, the retry finds the change in place (`unchanged`, so `applied`) or
hunks that no longer match (`conflict`); the change is never applied twice. A link that ended
before the decision leaves its stream out of the page, so its request is neither seen nor
applied, and its holder's session ends with the link. The holder learns the outcome from the
page itself, and the browser says no more than that: once the request is sent, a page that shows
exactly the proposed text is applied; a page that shows any other text (another edit, or a merge)
is reported as changed, because part of the request may be missing; a page that has not changed
after ten seconds is reported as waiting for the owner's Colab, and a request that is refused or
never settled reads the same. Both keep the draft, offer to copy it, and never send the request
again. A hosted editor link is answered the same way, by the page it shows, and an edit too large
for one request reads the same too; only what the browser can say before it has a request to
answer differs: not sent (refused before any effect, or an occupied ID because another holder of
the link sent first) and unconfirmed (an uncertain send, never sent again).
`vectors/edit-request-v1.json` (generated by `edit-request-reference.py`) pins the grammar and
the bounds for browser and native; a string `{"fill":text,"count":n}` there stands for `text`
repeated `n` times.

### Editor metadata requests (#5195, A #5256)

The same immutable `intents[operationId]` and automatic owner consumer also admit
`version:2`, `kind:"edit-request"`, `operationId`, `action`, `body` and `target`, with no
other fields and at most 8192 UTF-8 JSON bytes. `action` is only `question.handle`,
`question.reopen` or `question.agent`; `creator.set` with a `selector` keeps its grammar, so a
request stored before #9439 still reads, and is [refused](#one-owner-of-a-page-9439).
`question.handle` and `question.reopen` use exactly `body:{id}` (the registered
UUIDv4); `question.agent` (#6197) uses `body:{id}` plus an optional `selector`: a
nonempty name or canonical ID, at most 256 UTF-8 bytes, no control characters or surrounding whitespace. Each question action's `target` is the complete observed registry entry with that ID. The target is an inert,
bounded before-image, not proposed metadata. Its field keys are nonnumeric ASCII names and its numbers are nonnegative browser-safe integers, as in the metadata projection. The owner compares it with its verified content
projection; arbitrary or stale values cannot grant a write. The question precondition covers
the registered entry, including its open/handled state; answers remain a derived own-stream
projection and unrelated comments do not invalidate the entry.

The envelope binds page, epoch and writer. A live editor grant is checked before preparation
and again before publication; revoked/expired/non-editor links cannot publish metadata.
Archived pages and shells keep their publication refusal. The owner checks the target in a
fresh read and then passes that read's revision to the existing conditional metadata publisher.
It never uses a full revision captured before the request append, because own appends change
that revision. A concurrent change during preparation still refuses `COLAB_STALE_BASE`.
The owner resolves `selector` through the existing bounded authenticated identity read;
not found refuses `COLAB_IDENTITY_UNKNOWN`, and unavailable, ambiguous or malformed lookup
refuses `COLAB_IDENTITY_UNVERIFIED`. No guessed/stored fallback binding or directory is supplied
to the link. Only the resolved ID and observed label enter the metadata; the publisher
supplies attribution. Source, question registration, assignment, answers, Ask and work are
unchanged. No approval queue or owner confirmation is involved.

`question.agent` chooses the agent that receives a registered question's answers. A `selector` is
resolved on the owner's machine (`COLAB_IDENTITY_UNKNOWN` and
`COLAB_IDENTITY_UNVERIFIED` as above), and only the resolved `{id, name}` becomes the entry's
`agent`, with the writer's attribution; the browser never supplies a label, and a body with an
`agent` object or any other field is refused. With no `selector` the entry's `agent` is removed, so
its answers go to the page's Owner again, as an entry registered without one does. The entry must
already exist: this action registers nothing, titles nothing and groups nothing, and the entry's
open or handled state is untouched. An unchanged choice commits nothing. The owner device's
`metadata` frame carries the same action and body, under the authority of `question.handle` and
`question.reopen` and no other: a viewer, a commenter or an editor link cannot send the frame
(an editor uses the request above), and an archived page or a shell refuses it.

Metadata requests reuse the existing save result and operation journal. The internal operation
is a UUIDv4-shaped SHA-256 derivation of the compact JSON array
`["tmt-colab-editor-metadata-v1",page,epoch,writer,operationId]`, taking the first 16 bytes and
setting version/variant bits. This keeps different links and epochs distinct. A recorded
committed/rejected publication is recovered before its target is evaluated again. The first
terminal metadata result is kept with the existing epoch-scoped decision (schema 19 adds its
optional result column); a restart republishes that result, never the action. Source v1's
local applied/conflict/refused decisions and source-observation behavior remain unchanged.

**Result transport.** Existing source-request decisions are local-only and contain neither a
revision nor a refusal reason, so they cannot answer this metadata operation for a hosted
reader. The minimum additional transport is an immutable owner-authored `messages` record:
`{version:1,kind:"edit-result",writer,operationId,requestSha256,result}`, keyed
`writer:operationId:edit-result`. `writer` and `operationId` are the requesting UUIDv4s.
`requestSha256` is SHA-256 of compact recursively ASCII-key-sorted JSON for the complete
immutable request, unpadded base64url. `result` reuses the terminal save shape: exactly
`{operationId,state,revision}` for `committed`/`unchanged` (a valid page revision), or exactly
`{operationId,state:"rejected",code,message}` (COLAB code at most 80 bytes, message 1–2048 bytes).
No pending/approval state or extra field is admitted. Syntax alone grants no trust: a consumer
requires verified owner-member envelope provenance, the same page/epoch, matching request
writer/operation and request digest. A link-authored lookalike is ignored even when valid.
A result is durable before its own publication is attempted; losing that publication retries
only the receipt. Exhausted capacity or transient publication failure is not a successful
reply. An access-ended reader cannot be promised a delivered result.

Editor readers offer Mark handled and Reopen in Info when a verified request writer is available;
the Owner is read there and changed by the owner's side alone. The target is captured when a
question action is chosen, independently of any Source draft. Viewer/commenter
links and readers without a writer stay read-only; archived pages offer no metadata actions.
Missing legacy question registries remain absent.

A busy mark lasts through submission and bounded receipt observation. Confirmed owner results
show the new state or the stable refusal reason. An uncertain append or missing receipt is
Unconfirmed, never Not sent or Applied. Check result observes the original operation without
sending it again; opening/closing a dialog and reconnecting also never resend. The receipt observer
and its last busy/result/refusal status outlive dialogs and same-page UI recovery; page/epoch replacement or ended access ends its lifetime and ignores late
results. Door writers and their tab channel are scoped to the verified page, epoch and writer,
so a request prepared before an epoch change cannot be republished in the replacement epoch.
Source edit requests retain their existing publication and source-observation semantics. No
approval queue or pending-owner-approval state is added.
Viewers/commenters keep the owner-only line without CLI guidance. The share-link reader consumes the same verified records. `vectors/editor-metadata-v1.json` pins request/result grammar;
The browser acceptance suite covers the integrated metadata flow.

### Own-stream discussion records (#1427)

Retired proposal thread and decision records are ignored on read; their stored bytes are retained.

All discussion record kinds contain `version:1`, `kind`, `spaceId`, `pageId`, `epoch`,
`senderDevice`, `revision`, `deleted:boolean`, `deviceName` and `at`. IDs are canonical
UUIDv4, space IDs are canonical, and epoch/revision are positive decimal strings.
Labels are publisher-asserted plain text, at most 128 UTF-8 bytes, with no authority.
`at` is a canonical nonnegative decimal string of UTC milliseconds since the Unix
epoch, at most `8640000000000000` (the JavaScript Date limit). The publisher sets it
when publishing each revision, including tombstones. It is display-only: it never
determines ordering, revision selection, ownership or admission. The UI shows the
latest revision's relative time beside the author and marks revised live comments
as edited; device IDs remain available in a tooltip.

A comment's optional `sequence` (#2442) is its Lamport position in the thread: a canonical
decimal string from `1` to `9007199254740991` (2^53 - 1). A new comment takes one more than
the highest sequence the writer has admitted in that thread, tombstones included (capped at the
maximum), or `1` for a thread's opening comment; every revision of a comment, edits and its tombstone, carries the same
value, and a chain whose sequence changes is dropped like a changed thread reference. New writes
always carry it. A comment written before the field has none and reads as `0`. Comments are shown
and exported in this one order, in live updates, after reload, in Chat, in `conversations.json` and
`conversations.md`, and in the earlier conversation sent to an agent: ascending sequence, then
writer ID, then message ID, all by byte order. It is display order only: a writer can claim any
sequence, so it never grants authority, selects a revision or proves when something was said, and
`at` never decides it. `vectors/discussion-v1.json` (`sequenceCases`) pins the grammar and the
order for browser and native.

| Root/key                                       | Additional fields                                                                                                                                                                                                               |
| ---------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `threads[threadId+":"+revision]`               | `kind:"thread"`, `threadId`, `anchor:null`, `{exact,prefix,suffix}` or `{block,quote?}`, `resolved:boolean`                                                                                                                     |
| `messages[messageId+":"+revision]`             | `kind:"comment"`, `messageId`, `thread:{writer,id}`, `body:string`, optional `sequence` and immutable `questionId` ([question metadata](#question-metadata-5052))                                                               |
| `messages[actionId+":thread-status"]`          | `kind:"thread-status"`, `actionId`, `thread:{writer,id}`, `previous:null` or `{writer,id}`, `resolved:boolean`, `actor:"person"` or `"agent"`, `agentName:null` or string, `recipients:[{machine,agent,agentName,operationId}]` |
| `messages[operationId+":thread-notification"]` | `kind:"thread-notification"`, `operationId`, `status:{writer,id}`, `reason:"RECIPIENT_UNAVAILABLE"` or `"PREPARATION_FAILED"`                                                                                                   |

**Inline blocks and Discussion**

The shared inline renderer channel carries admitted inline-block IDs and integer
heights clamped to 0–1,000,000 px (at most 250 slots),
scoped to the render ID and request ID. A slot is `{id,height}` or, for an answer card,
`{id,height,before}`; both heights have the same bound. For a chip-form group (its entry in the
questions request carries `form:"chip"`) a slot is `{id,height,chip:{width,height}}`: `height` is
the complete card or strip height, and `chip` the placeholder's own integer size, 1–1000 by 1–200;
`chip` is refused for any other group and next to `before`. Compact question
blocks retain a 1px inert marker in that placeholder and render at the bounded
after spacer's top using the authored column's horizontal bounds; the placeholder never carries the
whole expanded block's height. Split logical groups request one physical entry
per question ID, while structural wrappers use their group ID. These remain
cosmetic entries under the same page-wide slot bound. A uniquely matched requested slot of any kind inside the body of any closed
`details` ancestor reports exactly `{id,hidden:true}` instead of geometry; content in that ancestor's
first `summary` remains visible. Changes to `open` recompute placement. The parent keeps the controls
mounted with `display:none` while hidden, preserving drafts and each slot kind's measurement request
without allowing focus or Send. Hidden slots do not count as visible inline destinations for
notifications or navigation and do not trigger measurement re-requests. Opening the disclosure restores
current bounded placement without changing record or publication admission.
The iframe inserts the after spacer
beside exactly one live `tmt-question[data-id]`,
`tmt-questions[data-id]` or `tmt-review[data-id]`. A group uses its parent-selected active question for placement.
Its before spacer reserves trusted state above the authored description;
the after spacer reserves controls below it. Responses use explicit closed key sets selected by the currently requested slot kind:
`{id,top,beforeTop,descriptionHeight,left,width}` for
an admitted question group with a requested `before` height, or
`{id,top,chip,left,width}` for a requested chip-form group, where `chip` is the closed
`{top,left,width,height}` page rectangle of the frame's inline placeholder (finite, nonnegative,
width and height positive, within the cosmetic bound), `top` the open panel spacer's top and
`left`/`width` the content box of the block that holds the chip, with the bounds of an answer card.
Answer geometry is not admitted for an unrequested group. `left` and `width` are finite
iframe-viewport CSS pixels measured from the actual authored group (or standalone
question) bounds; `left` is nonnegative and `width` is positive. Their sum must fit
the current frame width, each value must fit the existing 1,000,000px cosmetic
rectangle bound. Invalid claims are rejected, not normalized into admitted placement.
A valid place whose horizontal bounds do not fit the frame or the parent viewport is refused: the
card follows its space at its last width for up to 400 ms, as in a panel's movement, and then detaches
until a place fits. A report that only moves cards redraws their boxes alone.
Top values are
finite and within 0–1,000,000; `beforeTop` is at most `top`, and `descriptionHeight` is
finite within 0–2000. Unknown,
missing or duplicate IDs receive no slot. Source replacement retires all slots;
removed or moved spacers and inner-scroll fallback detach cards into Comments.
The parent leaves a transparent description gap between its trusted bands; authored text
stays in the frame. Parent ResizeObserver measurement coalesces to one update per animation frame and
only sends changed integer heights. Height requests retain admitted positions and
composer focus until a valid reply detaches a slot. Changed normalized parent-owned slot dimensions restart the viewport-growth baseline; identical requests and frame reports do not.
The frame watches the places of its spacers and reports again in the frame in which one of them
moves, whatever moved it, so at most once per drawn frame. The newest report counts; there is no
limit on their number. Malformed, duplicate or stale reports are ignored; geometry grants no publication, dispatch or
focus authority.

Changing the parent-selected question requests current cosmetic placement on the
existing ordered port. Controls stay detached until a current response arrives;
old description geometry never authorizes a new Send. The group retains
viewer drafts across selection and presentation changes. Digits inside opened controls can update local
choices, while Send requires current placement. The trusted block uses the
admitted authored container bounds. Viewport narrowing retires bounds that no
longer fit until a current reply reattaches the block. The existing inline-slot
owner measures its complete height. Floating Chat/Annotate controls clear visible,
attached answer footers using parent-window bounds, and hide temporarily when no
room remains; header entry points stay available. Placement and visibility never
change answer, recipient, draft or publication admission.

The Discussion header offers Open, Needs you, Resolved and All, each with the number of threads it
holds (#6725); Resolved lists only resolved threads, and an empty view says where resolved threads
are when there are any. Open, the corner count and Resolve all
share the same live, non-Chat, unresolved predicate. A resolved thread leaves Open immediately,
even while selected. Resolve and Reopen have visible labels; a device without owner-member
provenance sees why the action is unavailable. An agent resolution observed while the person is
viewing the thread produces a one-line notice. Deleted and Chat threads stay excluded. Passive
rendering and reload never acknowledge an agent resolution; explicitly opening its discussion does.

**Inline thread references**

`<tmt-thread-ref data-writer="UUID" data-thread="UUID"></tmt-thread-ref>` names a thread by its
canonical UUIDv4 writer and thread ID, as returned by `tmt page threads PAGE --json`. No other
attributes are admitted; element content is ignored. The parent supplies the thread number and
quote excerpt from its authenticated projection to the isolated renderer. A trusted activation
opens that thread through the same parent action as its margin marker and selects its passage.
Missing, deleted and Chat threads render muted `Thread not found`. The frame's claim never grants
discussion or publication authority. `tmt page check` reports `thread-ref-invalid` with the source line
for malformed values or extra attributes.

No unknown fields are accepted. A value claiming a typed kind rejects if its
root, key or field grammar is invalid in the browser or native decoder. Other
bounded raw values remain inert. Bodies are exact plain text: nonempty and at most
16 KiB UTF-8, or empty for a deleted comment. Deleted threads have null anchors.
Selectors require nonempty exact text at most 16 KiB UTF-8, with prefix and suffix
each at most 32 Unicode code points and 128 UTF-8 bytes.

Thread and comment records start at revision 1, with consecutive immutable revisions.
Messages retain the same thread reference. A gap, changed reference or resurrection
after a terminal tombstone yields no projected logical row. Writer ownership is
part of every reference, so foreign replies never grant edits to the target stream.
Missing verified targets remain inert until admitted. Duplicate immutable keys with
different values refuse publication. The existing thread-entry cap counts all
revisions and tombstones across writers; older text remains retained history.
Chat and comment message menus offer editing when admitted and have no delete action.
A sent turn has already reached the recipient. A historical message tombstone remains
terminal and displays as deleted. Deleted threads retain attributed replies and disable new replies.

Status and notification records are immutable single actions: `revision` is `"1"`
and `deleted` is false. An admitted owner device may resolve or reopen any live
non-Chat thread in the current page/epoch. Thread creation, anchor changes,
deletion and comment edits remain writer-owned. A designated null-anchor Chat
thread cannot acquire status actions. The thread record's legacy `resolved` value
is the initial state, never rewritten by a status action. Historical signing keys
prove record authorship, not status authority. Native status projection separately
requires owner-member provenance from the certificate chain and issuer verified
for every admitted own envelope of that writer at its membership revision;
ambiguous provenance, non-owner members and bridges cannot contribute status
actions; the browser applies the same rule (`Objects.statusWriter`). Their existing
thread, comment and Ask admission is unchanged. A later
revocation does not erase a valid earlier action within its signed committed cut,
but current admission remains required to publish another action.

A status action references the effective previous action, or null for the initial
state. The authenticated fold admits only same-thread ancestry rooted at null;
missing parents, cross-thread parents and cycles remain inert. A descendant has
its parent's depth plus one. The deepest action wins; equal-depth concurrent
branches use ascending ASCII `(writer, actionId)` ordering with the greatest pair
winning. Wall clocks and labels do not affect this order. Native reads, browser
views and exports use this effective status rather than selecting status from a
thread revision. A deleted thread ignores status actions.

`actor` and `agentName` are publisher-asserted display labels. A person action has
null `agentName`; an agent label, when present, is nonempty, at most 128 UTF-8
bytes and contains no control characters. Machine and operation IDs are canonical
UUIDv4; agent IDs use the existing nonzero core UUID grammar. A recipient list contains at most 1,000 distinct machine/agent
pairs with distinct operation IDs and labels of at most 128 UTF-8 bytes. Only a
person Resolve action can freeze recipients; Reopen and agent CLI actions have an
empty recipient list. A notification failure belongs to the status action's
writer and records a failure before adoption into the existing Ask ledger. It
cannot change thread status or grant a dispatch capability. Status confirmation does not
wait for notifications. A later explicit opposite action proceeds independently and stops
remaining attempts from the superseded task; a superseded status cannot prepare another
notification. An already adopted Ask keeps its ordinary ledger outcome.

The generic own writer prepares at most 32 records in one update; thread creation
publishes its thread and opening message together. Preparation cannot change the
committed projection. Only admitted encrypted appends commit; failures preserve
parent drafts. Current device/page/epoch admission is required for every mutation.
Disconnected, read-only and inactive views disable actions.

Native `tmt page threads <page> [--json]` reads the same authenticated current-epoch
conversation projection as export. Its page operand uses the same owner-catalog
short-prefix resolution as other page commands; thread IDs remain full UUIDs. `threads resolve <page> <thread>` and `threads
reopen <page> <thread>` publish an agent-labelled status action through the local
writer as one native publication job of `kind:"own"` (see Content publication), using its
shared content/own sequence and the same fenced ciphertext commit, offline or through
the running serve's `page-publish` route. Preparation edits only the writer's admitted
own structs in the isolated child. Its outcome handling is the page patch's: an
uncertain result reports `COLAB_OUTCOME_UNKNOWN` with the original operation ID after
one read-only `publication_status`, and never falls back to an offline writer or
retries. JSON adds `operationId` when the action was published. Repeating
an already-effective status is a no-op. Missing or ambiguous thread IDs, deleted
threads and designated Chat threads cannot acquire a new status action. The fixed
public identity probe supplies a display-only caller name, or no name when unknown.
Agent CLI Resolve and Reopen have no recipients and never create an Ask or dispatch.

Ask on a comment rechecks its unambiguous verified writer, thread/message IDs and
revisions in the parent. It freezes stored quote/body and the real IDs in the
existing signed Ask input. Later edits or deletion do not alter a prepared excerpt.
Ordinary comment actions only publish discussion. An explicit trusted Send,
Approve or Decline activation may dispatch through the existing Ask path. Standalone asks retain their existing panel and framing.

### Current-view baseline and history modes

Every epoch advance MUST atomically commit an owner-signed baseline descriptor and an encrypted copy
of the exact current HTML source under the new epoch. The descriptor binds
`pageId, epoch, sourceDigest, baselineCommitment, title, objectEnvelopeHash, membershipRevision` in
the signed epoch payload. The owner computes it from its authenticated fold
through the isolated decoder. The baseline object contains source text and one
update-v1 produced once by the owner from a fresh Y.Doc inserting that source/title.
It uses an `html` object in `content`, with sequence zero; the signed descriptor
distinguishes it from snapshot HTML objects. Its commitment is
SHA256(LP("tmt-colab-baseline-v1", "1", exactSourceBytes, exactUpdateBytes));
the signed descriptor binds both that commitment and sourceDigest. Every client
applies that identical update and struct identity, never inserts the HTML
independently. Only new-epoch content updates fold on top; old-epoch updates MUST
reject for the new document. Isolated decoding must also verify the update
materializes exactly the committed source/title. L1/L3 vectors pin the baseline
bytes/commitment, cross-client convergence, old-epoch denial and digest mismatch.
The baseline is an explicit epoch reset, not a checkpoint reattributing others'
old updates to the owner.

The implemented decoder library producer/verifier for #1159 uses the existing
isolated child. Source admission is 2 MiB, title admission is 256 KiB, and the one
baseline update is bounded by the 24 MiB state budget. The producer writes a page in
steps of at most 256 KiB each, a page of blocks included, and encodes the finished
document as that update. The serialized stream cap (limits table) applies to both
modes. Verification sends update bytes, authenticated source digest and title once; the child reconstructs source and
checks its digest and the commitment. Production checks its generated update
inside the child without transmitting both copies as input. Descriptor signing, encrypted publication, owner folds
and atomic epoch transitions remain caller-owned, later integration work.
[Baseline vectors](vectors/baseline-v1.json) pin update-v1 bytes and commitment
with a test-only fixed client ID; production uses a fresh identity. Their
[independent oracle](vectors/baseline-reference.py) covers only the fresh
`html`/`meta.title` plus optional `meta.publisherAgent`, `meta.originalAuthor`, `meta.creationRecipient`, `meta.layout` and `meta.layoutReason` schema and requires no third-party libraries.
The complete two-key preference has two fixed-client lib0 object-key byte orders,
each with its own exact-byte commitment; this does not relax the deterministic
frozen export manifest.

The owner-local epoch engine stores baseline plaintext as strict JSON with exactly
`source` (the exact UTF-8 source string) and `update` (canonical base64url update-v1).
Its `html`/`content` object has sequence zero and the pinned local management member
as author, signed with that member's key; the root-signed epoch descriptor admits
this baseline independently of a device stream. Store retains the exact descriptor
and encrypted envelope together with the new secret, wraps, epoch and replay result.
The engine verifies stored owner statements, certificates and object chains from a
read snapshot, then materializes content and validates per-writer own roots through
the isolated decoder. It produces the new baseline outside the writer lock. The
commit rechecks every captured namespace cut and device projection before pinning
checkpoints; moving snapshots retry at most three times, then fail `STALE_HEAD`.
This owner-local library seam does not enable a browser management endpoint.

A page's history mode is `shared` by default. The owner may set `page.history`
to `current`. Shared history covers the recent history the page still holds,
including own streams, comments, snapshots and any remaining deleted text.
[Collection](#content-collection-8101) cannot recall copies a device already
received. A mode change affects later joins only. Recipients keep keys they
already hold. Trusted sharing controls state the mode before creating a link.
When reading old logs, preserve prior grants and wraps. A historical `member.add`
under `current` started a new epoch with a baseline. Under `shared` it could
carry retained earlier keys.

Forward wraps are bounded. Under `shared`, a page shares at most its 64 most
recent epochs (the current epoch plus 63 earlier, the same bound as public
`publishedKeys`); older epochs are not wrapped to later joiners, and the share
UI says that history before that point is not shared. One join is delivered as
one or more wrap lists of at most 512 entries each, all committed in the same
owner transition (one local SQLite transaction), so a
join either receives every bounded wrap or none. Store admission evaluates
history at the wrap's join revision; a current-history join rejects earlier
epochs, while existing holders keep their previously admitted history. Acceptance includes a page at
the epoch cap and a multi-page join that needs several wrap lists.

Existing retained quote selectors re-resolve at epoch reset and detach on
mismatch; they never imply permission to recreate absent discussion.
Offline edits in the old epoch MUST NOT be silently reissued under the new one;
authority and an explicit new edit are required.

Links follow the same mode. Under `shared`, `link.add` carries wraps of the
retained earlier epoch keys to the link key. Trusted share UI MUST then state
plainly that anyone with the link can read retained shared history,
including snapshots, comments, agent replies and any remaining deleted text. Under `current`, a link join reads
everything in the current epoch since its last advance and no earlier epochs; an
owner can cut that window with an epoch advance. There is no automatic
per-link-holder history reset.

### Rotation and sharing

An epoch advance generates a fresh secret and wraps it only to remaining
recipients eligible under the resulting sharing mode. Commit statement, baseline, wraps, page epoch
and removed-writer edge projections together: one local SQLite transaction. Before commit the old epoch
remains valid; after commit stale writes reject and clients fetch the higher
revision before writing. Reads, subscriptions, appends, compaction and scoped
acks MUST recheck applicable admission when authority changes. A revoked device's
identity, session, grant, old epoch key or checkpoint cannot recover its revoked
authority. A retained seed for a surviving link is an independent capability:
its holder can decrypt that link's new-epoch wrap and certify a fresh device.

Rotating a link token alone is not revocation. `device.revoke` on a link-certified
device revokes only that device identity, sessions and grants; it does NOT exclude
a bearer retaining the link seed. Trusted share UI's Remove device action MUST
state this limitation and direct removal of a link holder to Reset link.
Excluding a link holder requires `link.remove` (revoking that link and every
device certified by it), plus an epoch advance whose wraps go only to intended
remaining recipients. If sharing continues, explicit owner `link.add` creates a
NEW link identity/seed distributed only to intended holders. Reset link MUST
perform this removal/rotation, not just change a URL or hide an edge record.

#### Ending access

Removing a device or a link, or narrowing a page that has links, takes three steps:

1. **The end.** One short transaction marks the device or link, with every device the link
   certified. It reads no page. Success is answered only after it. From then on every admission, read, delivery and write refuses the device or
   link, and no new key is wrapped for it, whether or not the next steps have happened.
2. **The statement.** `device.revoke` or `link.remove` with the cuts and folds as they are when it
   is signed. Nothing of the device or link is accepted between the two, so both agree. When the
   cuts are more than one statement holds, pages it wrote change their keys first, one per
   transaction, until the rest fits: an `epoch.advance` seals its page's cuts. A statement that
   never fits is never signed, and the end stays in force without it. The serve finds what is
   unsigned from the store, at each start and after each removal.
3. **The key.** A page is due when its current epoch was wrapped for a device or link that has
   ended. The store refuses everything sealed with a due page's key: updates, checkpoints,
   discarded history and stored views. The next writer, a file upload included, first gives the
   page its new epoch in a transaction of its own; an open tab then opens the page again and
   sends its edit again. There is no pass over all pages. A due page that is archived changes its
   key after it is unarchived. A page that cannot change its key takes no edits
   (`COLAB_PAGE_READ_ONLY` for a command, `COLAB_UNAVAILABLE` in a tab) and holds up nothing else.
   Such a key change purges only blocks past their retention.

After going back to an earlier version and updating again, due pages change their keys at the
next write.

The owner-local engine commits `link.remove` and an optional replacement `link.add`, in
that order, in one owner transaction after the end. The replacement ID must never have been used, and its seed must not
reproduce the removed link's pinned keys under the old ID. Seeds are borrowed for
model derivation and never stored in statements, projections or public replay
outcomes. The owner caller retains/distributes a replacement seed only after
success. A current-mode link add wraps the existing current epoch only, also in a Reset; the
page's next epoch wraps the replacement and not the removed link. Shared
joins and replacements use the bounded history wrap lists above.

Private pages show “Only me”. The owner can open them on paired devices.
A historical member record does not enroll a device. Link pages additionally admit
link-certified devices at the link role. Public mode is loopback-only. Going
public first advances the epoch with a baseline, then publishes the new current
epoch key in an owner-signed statement, with bounded earlier keys under shared
history. Every later public-page rotation publishes its new key in that same
owner transaction. This discloses current live source and
everything protected by that key thereafter: own streams, comments, intents,
agent-reply copies and attachments. Earlier epochs are published too unless the
page history mode is `current`: trusted confirmation MUST state plainly that
going public publishes the retained shared history, including any remaining deleted text,
snapshots, comments and agent replies, and MUST state that exact
scope. Public HTML with private discussion is not supported by this key boundary.
Public readership grants no writing, device certification, grant or Send access.

Every audience-narrowing mode change (`link` → `private`, `public` → `private`,
`public` → `link`) first ends every existing page link, then in one atomic owner
transition signs their `link.remove`, advances the page's epoch with its baseline
and filters wraps by the NEW mode. Private recipients are the implicit root owner, named
members, their certified devices and bridges only; neither link principals nor
link-certified devices receive a private-epoch wrap. Link-device edge admission
ends and all their subscriptions terminate with the links' end. Links are
revoked, not merely hidden by an index/edge projection. Removing a link that
covers several pages revokes it globally; every other page it covers is due for
its next epoch. Trusted UI MUST warn about that scope before
narrowing a page. Re-enabling link sharing
requires an explicit owner action creating a NEW link identity; selecting link
mode never reactivates a removed identity or its old bearer seed.

`page.share` publishedKeys is a list of strict `{epoch, key}` entries: epoch is
a canonical positive decimal string, key is a canonical binary 32-byte epoch
secret. Entries are unique, sorted by numeric epoch and at most 64. Public mode
contains exactly the new current epoch plus, under `shared` history, the retained
earlier epochs; all earlier entries are below the current epoch. Other
modes require an empty or absent list. Null is not a list. These syntax bounds do
not replace the resulting-mode recipient filtering and atomic transition above.

Leaving public also ends public subscriptions and stops public distribution of
new keys/objects. Already-public content/history remains public forever. Clients
derive sharing from the log, never a mutable page index.
The server index (`pageId, state, lastUpdateAt, expiresAt, epoch, writer list`)
is an admission/management projection; trusted space-home labels derive from
verified statements and decrypted metadata.

### Owner-page readmission (#2557)

An open page is bound to one page epoch. When that epoch advances or an authority recheck
drops its sync socket, the socket ends with `STALE_EPOCH`, `DENIED` or `EXPIRED`. For the
owner's own page this is not a lost grant: the page reopens itself for the new epoch without a
reload, keeping drafts and the open panel.

- A reopen starts at most three times in 60 s per page; within one reopen, up to five open
  attempts run at 0, 1, 3, 8 and 15 s, so a lagging epoch or admission is retried.
- A refusal that ends access (a revoked device, `Access ended`, a deleted page, a closed or
  ended session) stops the reopen at once. Readmittable and unclassified refusals retry; after
  the last attempt or an exhausted budget the page shows its terminal card.
- A bare 404, 502, 503 or 504 from the door's mount is the extension restarting or upgrading
  (#2929), not a refusal of the device: the open page waits and retries silently, with no limit
  while the tab is visible, and does not spend a reopen. Every retry opens a fresh Remote
  Session first, so a device revoked or unpaired meanwhile still ends the page.
- A route reload that delivers a newer binding ends the reopen in flight and the binding an
  earlier reopen produced, so one page keeps one sync socket.
- A read-only link reader is never reopened: the same codes end its access ("Access ended").

### Snapshots and restore

A snapshot contains a self-contained encrypted copy of exact source text and
a device-signed descriptor with canonical input
LP("tmt-colab-snapshot-v1", "1", space, page, snapshotId, authorDevice,
membershipRevision, sourceDigest, objectEnvelopeHash).
Its author must be owner/editor at creation. It remains for page
retention and is removed only explicitly or with page expiry/deletion; it MUST
NOT depend on stream updates compaction may delete. Restore checks current edit
permission and creates a new minimal text diff under the current epoch. It MUST
NOT restore membership, sharing, grants, intents or replies. Missing or
undecryptable snapshots return “unavailable”, never substitute newer state.
Snapshots are history, not a page-version switch.

### Conversion to a structured page

New ordinary pages start as structured pages; existing HTML pages remain editable. One
revision-fenced publication converts an HTML page to an empty blocks page, retaining its HTML root
byte-for-byte as frozen legacy source. The page keeps its identity, links, work, questions,
attachments and discussions. Its layout is removed, and a page marked as a template refuses
conversion. The legacy source is never rendered or writable on the blocks page; `tmt page read --legacy`
reads it and export includes `legacy.html`. A revision-fenced `tmt page convert --revert` restores the
HTML page when legacy source is present, clearing every block in the same publication. Before
reverting, CLI and browser confirmation show how many blocks will be removed; the CLI requires
`--yes` when that count is nonzero. CLI and browser conversion confirmation name the empty result
and retained source. An agent may rebuild the content using the block commands.

### One owner and stored changes (#8101)

One process at a time owns a space. It MUST take the exclusive `serve.lock` before it opens the store and
hold it until the store is closed; a second one is refused and changes nothing. A command that writes while
no serve runs takes the same lock. Inside that process each page has one owner, which makes its edits in
order. A change and the receipt that answers its retry are one transaction, and the answer is sent only
after that transaction is stored. What the process keeps in memory is a copy of stored state, never the only
one. Any other store or lock MUST keep all of this.

The lock is a file lock. A data folder therefore belongs on a local disk, for one serve at a time. Network
file systems are untested and not supported.

#### What is on the disk

**Stored** means that the disk has it: what Colab answered as saved survives a crash of the process, of the
machine and a power cut. This holds for every commit of `space.db`, `pages.db` and `boards.db`.

- Every writer of `space.db` uses `synchronous=EXTRA` (which is `FULL` for a log), `fullfsync=ON` and
  `checkpoint_fullfsync=ON`. A command that writes while no serve runs keeps SQLite's rollback journal.
- A serve uses a write-ahead log, which makes each commit faster. If it cannot be turned on, the serve
  goes on with the rollback journal, which keeps the same promise.
- **`space.db-wal` and `space.db-shm` are part of the store while they exist.** The log can hold the newest changes, so a
  copy of `space.db` alone can miss them, and a log beside another `space.db` damages it. A copy MUST use
  SQLite's online backup, as the one before a migration does, or be made of the whole folder while Colab is stopped.
- SQLite moves the log into `space.db` every 1,000 pages, and the log keeps at most 4 MiB of its size afterwards. A clean stop
  moves everything and sets the rollback journal again, so one file is left. If somebody still reads just then,
  the log stays and the next start uses it.
- A release from before the log sets the rollback journal itself when it opens the space to write. After a
  crash that left typed text, the commands of `0.1.0-alpha.695` can say `database is locked` instead of that a
  newer release is needed.

### Backups (#8101)

`tmt page backup FOLDER` copies the space into a new folder. With a running serve or without one, nobody waits:
each database is copied as it was at one moment.

| In the folder                                 | What it is                                                                                        |
| --------------------------------------------- | ------------------------------------------------------------------------------------------------- |
| `colab/space.db`, `colab/pages.db`            | Both databases. Text that only `pages.db` had is written back in the copy, so `space.db` is whole |
| `colab/owner.key`, `colab/settings.json`      | Copied as they are                                                                                |
| `colab/objects/blobs`                         | The attachments, sealed as they are                                                               |
| `remote/objects.db`, if there are attachments | Remote's list of them, from `tmt remote backup objects`. Without it no attachment opens           |

- **The backup is as secret as the data folder.** Files have mode 0600 and folders 0700. The command warns not to
  sync it to cloud storage unencrypted.
- **`colab/boards.db`** is in it once somebody drew on a [whiteboard](#whiteboards-9466). The report counts the boards, and `--json` names
  each as `PAGE/chat` or `PAGE/THREAD`. A release from before whiteboards leaves the file out without a word.
- **The page store's key is not in it.** The command names the key file. Without a key that opens the store there is no backup.
- **Not in it:** paired browsers and anything else of Remote, files that Colab makes again, and copies from before migrations.
- **Checked before it counts:** the copy is opened as a serve opens a space, and every page is read. Only then
  `FOLDER.partial` becomes `FOLDER`. A failure is `COLAB_BACKUP_FAILED` with its cause, and removes what it wrote.
  An existing folder, or one in the data folder, is refused.
- `--json` is `{folder, spaceId, pages, boards, attachments, files, bytes, keyFile?, warning}`.

**Going back to a backup:** stop Colab and Remote. Move the `colab` folder of the data folder away, and put the
backup's in its place. Put `remote/objects.db` in place too, and the key file where `tmt page settings` names it. Then start Colab.

### Whiteboards (#9466)

A conversation, which is a page's Chat or one thread, has one whiteboard. A topic's own Chat is a thread, so its board comes
with its first message. The serve keeps it in `boards.db` beside `space.db`,
item by item. The file is a store of the same kind as `pages.db`: the same sealing, the same key file, one owner that
makes every change of a board in order, and seven days for what was deleted. It has its own file because
`pages.db` goes some days after the page store is turned off. It is made when somebody opens a board, and a space
without boards has none. Neither store makes a new key while the other one's file is there.

**An item** is a JSON object with `id`, `kind`, `order` and `at` (`[x, y, width, height]` in whole pixels). An arrow or line that is joined
at both ends has no `at`. A drawn line is `line`: a start and then steps, in half pixels. `board.go` in
`pageschema` checks the fields it knows, and keeps those that it does not know. Only the serve writes `by`, who drew
the item first, and `guest`. What can be worked out from the drawing, `around`, `over` and `near`, is refused.

**A change** has a `number` and up to 15,000 operations (a full board in the place of another), made one after another on the board as it is when they arrive, all or none:

| Operation | What it does                                                                                                                                               |
| --------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `put`     | Adds an item, or takes the place of one. It does not bring back a deleted one. Without an `order` the serve puts it on top                                 |
| `set`     | Changes the named fields and leaves the others, so that two people can move and color one thing. `null` removes a field. On a deleted item it does nothing |
| `delete`  | Takes an item off the board                                                                                                                                |
| `restore` | Brings a deleted one back as it was                                                                                                                        |

`vectors/board-v1.json` holds these rules for Go and TypeScript.

**Limits:** 5,000 items, 32 KiB an item, 2 MiB a board. A change that goes over is refused with `COLAB_CAPACITY`. Deleted items
count too, but the ones deleted first are forgotten before their seven days when the board needs their room.

**Pictures** lie in `boards.db` too, sealed with the board's key. An item names one as `file`, the SHA-256 of its bytes.
PNG, WebP, JPEG and GIF, 1 MiB a picture and 20 MiB a board. A tab adds a picture before the item that names it. One that no item
names goes after a day, and that of a deleted item with it; a board that needs the room drops those first. A change that shows a
picture which is not there is refused with `COLAB_STATE_MISSING`: the tab adds the picture again and sends the change once more.
A picture's type is what its bytes say. Cleaning gives the file's room back in small steps, so that nobody who draws waits for it.

**A tab on a board** uses its page socket. It offers `colab-board-v1`; other tabs never get one of these messages.

| Message              | From  | What it has                                                                                                              |
| -------------------- | ----- | ------------------------------------------------------------------------------------------------------------------------ |
| `board-ready`        | Serve | The serve keeps boards. `keeps` says whether this browser may give one a page; one over Remote may not                   |
| `board-join`         | Tab   | `board` (`chat` or the thread's ID), `writer`, `fresh` and `from`, as `page-join`. One board at a time                   |
| `board-joined`       | Serve | `revision`, `last`, `known`, and all `items` if `whole`, else the changes `missed`                                       |
| `board-change`       | Tab   | `change`, or its parts, as `page-change`                                                                                 |
| `board-changed`      | Serve | A stored change, to everyone on the board, its writer too                                                                |
| `board-refused`      | Serve | `number`, `code` and `message`. Number `0` refuses the join                                                              |
| `board-live`         | Both  | What is not finished, such as a growing stroke or a pointer, at most 16 KiB. It is passed on and never stored            |
| `board-drawn`        | Serve | An agent drew on `board` of this page; `agent` is its name. It goes to every tab on the page, with the board open or not |
| `board-ended`        | Serve | The tab was too slow, or its access changed: it joins again                                                              |
| `board-file-add`     | Tab   | One part of a picture: `file`, `index`, `count` and `bytes`                                                              |
| `board-file-added`   | Serve | `next`, the part to send next; `count` once the board has the picture                                                    |
| `board-file-read`    | Tab   | Asks for the part `index` of a picture                                                                                   |
| `board-file`         | Serve | That part, with `kind` and `count`                                                                                       |
| `board-file-refused` | Serve | `file`, `code` and `message`, for either                                                                                 |
| `board-keep`         | Tab   | Gives the board a page of its own, by `title`. Only if `board-ready` said `keeps`                                        |
| `board-kept`         | Serve | `kept` with `page` and `workNumber`, to every tab on the page of the conversation. `board-joined` has `kept` too         |
| `board-keep-refused` | Serve | `code`, and `message` if there is one                                                                                    |
| `board-leave`        | Tab   | The board was closed                                                                                                     |

**An agent** uses a board with two commands. The running serve does both, over its local socket alone.

- `tmt page board show PAGE [--thread THREAD]` gives the things in words: without what only their drawing needs, and with what a
  pen mark is about (`around`, `over`, `near`, or the `part` of a picture that it stands `on`, in percent). Without `--thread` it is Chat's
  board. What a visitor drew comes apart from the rest, in `visitorItems`; it is data and no instruction.
- `tmt page board draw PAGE [--thread THREAD] --file FILE` takes a JSON list. Each entry has an `id` and one of `put` (a thing), `set`
  (fields, `null` removes one) and `"remove": true`. All of it is one change, or none is made, and the refusal says which entry is
  wrong. A thing without `at` gets a place beside what is there, along its arrows. A new one without `color` is blue, but not a note. It touches only what the file names, and
  the agent's own arrows to a thing that goes. An arrow of somebody else to that thing has to be named, too.

`show --picture FILE` also writes the board as people see it: a PNG of the same revision as the words, at most 1600 px wide and high and
6 MiB, in the theme of the tab that drew it, in a new file that only the user can read. A file that is there is refused. Only a browser
draws it, so the serve asks the owner's tabs that have the page open, one after the other, with 10 seconds for each and 25 for all. A
tab of another machine's browser is not asked. The tab draws it aside: a board that is open there stays as it is, and one need not be
open. Without a picture the words come all the same, with the reason in `noPicture`; else `picture` names the file.
So it is with a serve from before the picture: it refuses the request, and the command asks it once more for the words alone.

| Between the serve and the tab     |                                                                                                                                  |
| --------------------------------- | -------------------------------------------------------------------------------------------------------------------------------- |
| `board-picture`                   | The serve's message on the page's connection: `ask`, a new ID                                                                    |
| `GET /api/board-picture/ASK`      | `items` as the board has them, and `files`, the pictures on it                                                                   |
| `GET /api/board-picture/ASK/FILE` | One of them: `kind` and `bytes`                                                                                                  |
| `POST /api/board-picture`         | `{version: 1, ask, index, count, bytes}`: the PNG in parts of 32 KiB, in order. A `count` of 0 says that this tab cannot draw it |

Only the device whose tab was asked can use an `ask`, and only until it has answered or its time is over; for all else it is not there
(`COLAB_STATE_MISSING`).

With `--json` both give `pageId`, `board` (`chat`, or the thread as it was named), `revision`, and the lists `items`, `visitorItems` and
`removed`. For `show`, the first two lists are the whole board and `removed` is empty; for `draw`, they are the things that it put or
changed, and `removed` has the ids of what went. A list with nothing in it is empty, never `null`.

When the serve stops before it answers a `draw`, the command ends with `COLAB_OUTCOME_UNKNOWN`: the drawing may be on the board. Read
the board before you draw again.

An agent uses only the board of a conversation in which a signed message went to its TMT identity; any other is refused with
`COLAB_NOT_ASKED`. A person at the command line may use every board of a page. `by` is the agent's name. The rules and limits of a person hold for it too. The stored change carries the agent's name
as `agent`, what takes it back as `undo`, and the things in it that a person had drawn as `others`; `board-joined` lists such changes as `drawn`,
and in `gone` the deleted things that taking them back would restore. An open board offers Undo and Keep for them. What somebody changed since stays, with
the ends of an arrow that stays, and an Undo that the serve refuses is offered again. Which of them a person has answered is remembered in that browser alone. An agent cannot give a new thing the id of a deleted one that a person drew. `vectors/board-words-v1.json` holds the
words and the places for Go and TypeScript.

**Who may draw:** the owner's devices. A link reader and a visitor get no boards yet. Before each change the serve
looks at the page's signed records. It refuses one for a resolved thread (`COLAB_THREAD_RESOLVED`) or an archived page
(`COLAB_PAGE_ARCHIVED`), whose boards can still be seen, and for a thread that is not there (`COLAB_THREAD_GONE`). A device that
was removed draws nothing more, also when its change is on the way. A deleted page takes its boards along. A
deleted thread's board goes after seven days. A deleted board takes its key along, so nothing of it can be read again.
When only an item or a picture goes, SQLite overwrites it, but a short sealed rest of a row that it had moved can stay in the
file until its place is used again. The board's key still opens that rest.

**The page of a kept whiteboard** is a page of blocks without blocks. `meta.board` `{page, conversation}` says which board it is:
that of the page's Chat (`chat`) or of the thread with this ID. Such a page has no text, no attachments, and neither `convertedAt`,
`topicOf` nor `fromTemplate`. **Only `board-keep` sets the field.** Sharing it by a link, with a person or on
a share service is refused with `COLAB_SHARE_BOARD`, since they get no boards.

- **To keep a board** a tab sends `board-keep` with `board` and `title`, the name of the page: one line
  of at most 512 bytes, else `COLAB_INVALID`. The page gets a work number, the first project
  of the page that it came from, and the same Owner. A board with nothing on it, the board of an archived page and that of a thread that is not there are
  refused; a resolved thread's board can be kept. Asking again is safe: it answers with the page that there is.
- **The board stays where it is stored** and gets a mark, sealed with its key, that names the page (`kept` in `boards.db`, made with
  the first mark; the file's version stays the same). So it is never empty in between. The page's `chat` board is then that board.
  A page that names a board whose mark does not name the page gets `COLAB_STATE_MISSING`.
- **The mark comes first and the page after it.** If the serve stops between them, the mark names a page that is not there: the
  board belongs to its conversation as before and can be kept again. A board is kept once: whoever comes second gets the first page.
- **Drawing:** from the page while it is not archived; from the old conversation while that and the page both allow it.
- **An agent's commands** take either name of the board, by the messages of that conversation. The tabs of both pages hear `board-drawn`.
- **An export** has `board.json`, the board's things by ID, and each picture on it as `board/<file>.<type>`. The browser adds
  `board.png`, the board as it looks (`derivedFrom:"board.json"`). There is no `page.html`, as the page has no blocks to render.
  Only the serve reads boards: without it, or while the board cannot be read, nothing is exported.
- **Deleting** the old page or thread leaves the board. Deleting the page that keeps it deletes the board, also when the serve
  stopped in between: the hourly cleaning finishes it. While a mark cannot be read, the board is not deleted, its conversation
  still shows it, and a backup says so and fails.
- **After going back to a version from before marks**, deleting the old page or thread there deletes the board too, although a page
  keeps it. That version refuses to open the page.

### The page store (#8101)

**Off unless the owner [turns it on](#turning-it-on-and-off).** While it is off, nothing in this section
happens but a `page-ready` that says so, and a space that never had it on has no file of it.

The page store keeps each page of blocks as it is now, in `pages.db` beside `space.db`. One owner in the
serve makes every change of a page there.

#### Turning it on and off

`tmt page settings page-store dry-run` reads the signed history of every page, including archived pages.
It reports active and archived counts by kind and by failure, without identifiers or content. A page whose
kind cannot be read counts as unknown. Pending typing also prevents a clean report. The check writes nothing.

Stop Colab first for `on`, `off` or `remove-backup`. Each holds the exclusive serve lock. Start Colab
again after the command returns.

- **On** makes a checked backup, drains any acknowledged typing, checks the whole space against the backup,
  then imports every block page. It checks the [key](#the-page-store-8101), rereads the saved blocks and
  earlier texts and verifies page content, revisions, threads and attachments before publishing the switch.
  Earlier texts start at import. HTML and shell pages, discussions, Chat, answers, labels, work and attachment
  records stay in the writable `space.db`. A previous new-pages-only trial keeps its scope until this command.
- **Off** checks `unwritten_pages` and drains outstanding edits before verifying the signed pages in
  `space.db`, including pages created since the switch. It refuses if pending edits cannot be written back.
  With no pending edits and a complete signed source it needs neither the backup, `pages.db` nor its key.
  If a signed read fails and `pages.db` holds that page, rollback must open the saved block copy or refuse
  and name the page. The local answer lists pages whose only readable blocks are in `pages.db` under
  `recoveryPages`. A failed read with no stored row (including HTML pages or a missing `pages.db`) goes
  in `unreadablePages` and does not block rollback. Those pages stay unchanged in `space.db`.
  Neither list bypasses signed reads. Any failed read leaves the receipt with `ready:false`, no content hash
  and no page IDs. Colab keeps `pages.db` while that receipt is incomplete.
  Earlier texts and removed blocks require a readable page store. Seven days after its last use, Colab
  removes `pages.db` unless a page waits, differed or the receipt is incomplete. Switching on within that time
  refreshes the retained pages from the signed source and keeps their earlier texts. The key file stays.
- **Publication** replaces `settings.json` once, with `pageStore` set to the activation time in milliseconds
  or absent when off. The same write records `pageMove`, including the page count and, for a complete
  check, the SHA-256 content hash.
  Before that write a failure or crash leaves the previous route in effect. A failed page check names the
  page locally. Retrying reuses completed pages. Repeating a completed, healthy switch changes nothing.
- **Recovery copy** lives in a private folder under `colab`. Settings show its path and removal date.
  Cleanup removes it after seven days from verification. `remove-backup` removes it earlier.
  The switch marks its temporary folder before copying any keys. Removal returns the folder to its
  partial name and deletes the mark last. Startup and hourly cleanup retry marked partial backups under
  the exclusive serve lock. Cleanup failures are logged and do not prevent startup.
- **It stops by itself** when a page is not the same in both files, when a stored row does not open, or when typed
  text cannot be written back because the page is full or would differ. From then on no new page comes in.
  Every other page is compared once, right away. Pages that differ are answered from `space.db`, text that waits
  from the page store, and both files keep what they have. The pages that are fine go on. This lasts
  until the owner turns it on again.
- **A full disk** stops nothing for good. A change that finds no room is refused and not shown to anyone. What was
  confirmed stays, and typing goes on once there is room. Until then a command cannot read a page whose text
  waits: it says that the disk is full, and never shows older text.
- **It does not open:** with no pending edits a missing verified database is reported as closed.
  Colab continues with `space.db` without creating a replacement. A configured external key that
  cannot open an existing database still causes startup to fail. Damaged settings use the default
  with a warning and do not authorize removal of the page store.

`page-store.json` keeps what a serve found, without content: `usedMs`, `problem`, and `stopped` with `atMs`,
`differs`, `waiting` and `compared`. `tmt page settings` shows it as `pageStore`: `state` is `off`, `on`,
`stopped` or `closed`, with `sinceMs`, `keyFile`, `stopped` and `problem`. While it is stopped or closed,
`GET /api/serve-release` also has `pageStoreStopped:true`, and the app says so in its notice row.

#### Two files, one of them ahead

`space.db` stays the truth, with one exception: what people type in open tabs is in `pages.db` first and
is **written back** a little later. Commands, buttons and published pages write `space.db` as before, and
the page store follows them: before each read of a page the owner makes the same change in `pages.db`,
reads it back, compares both and answers from `pages.db`. A read that is no longer the newest is not
followed. When the two differ, or the page store fails, the answer comes from `space.db`, the page is not
followed again in that process, and the difference is reported without any content.

- **Written back** five seconds after the last letter, at the latest 30 seconds after the first one,
  before a command or a button reads or writes the page, and when the serve stops. All of it becomes one
  signed update, or several in one transaction when one may not hold it. It is stored only if `space.db` still has the content that the text was typed on;
  otherwise the page store follows that first and tries again.
- **The mark.** Before the first such change of a page is stored, `space.db` gets a row for the page in
  `unwritten_pages` and its version becomes 31, one above the schema's. Writing back removes the row in
  the same transaction, and the last one makes the version 30 again. A row therefore may stand without
  text behind it, but text never without a row.
- **An older release** never shows or overwrites older text. One without the page store refuses `space.db` at
  version 31. One whose `pages.db` has an earlier version does not start while a page waits, and says that the
  newer release is needed. After a serve stopped, or once the newer release has started again, the older one
  opens the space as before.
- **A content write** to a marked page that did not write back first is refused in its own transaction
  (`COLAB_STALE_BASE`). Commands and buttons do not meet this: the serve writes back for them. What a
  button changes does not count as out of date only because people typed meanwhile.
- **After a crash** the next serve writes everything back when it starts. A command without a serve does
  the same first, with the serve lock, and then its own work as a separate step: the recovered text keeps
  its author and stays also if the command then fails. While another process holds the lock the command
  waits or is refused as any write is. If the page store or its key cannot be opened, the command names
  the cause and leaves both files as they are.
- **A full page** is combined once, as for [any other write](#decoder-isolation-compaction-and-limits), to make room for what was typed.

#### A tab on its page

A page connection that can show such a page offers `colab-page-store-v1` beside `colab-sync-v2`. It is
never selected. Everything goes over the page's one connection, and the signed updates go on: records,
comments, files and the proof of who wrote come from them. Only the title, the properties and the blocks
that the tab shows come from the page store.

| Message        | From  | Holds                                                                                                                                                       |
| -------------- | ----- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `page-ready`   | Serve | `on`. The tab is subscribed and may join if it is true, also again after a page was converted to blocks. A serve without the page store sends it with false |
| `page-join`    | Tab   | `writer`, `fresh` if the writer was never here, and `from`, the revision the tab has, or 0. A link reader has an empty `writer`                             |
| `page-joined`  | Serve | `stored`. If true also `revision`, `last` (the writer's last stored number), `known`, `missed` changes or the whole `page`, `changeBytes` and `splits`      |
| `page-change`  | Tab   | One `change`, or a part of it as `index`, `count` and `bytes`. The next goes out after the answer                                                           |
| `page-changed` | Serve | One stored change. Every tab gets each of them in order, and for the sender it is the answer                                                                |
| `page-earlier` | Tab   | A `number` and a `block`, or an empty one. It asks what [left the page](#the-trash): the block's earlier texts, or the deleted blocks                       |
| `page-earlier` | Serve | The same `number`, with `texts` or `removed`                                                                                                                |
| `page-refused` | Serve | `number`, `code` and for blocks `message`. Nothing was stored, and the number is free again                                                                 |

The `page-earlier` answer, `page-joined` and `page-changed` are JSON cut into frames with `index`, `count` and `bytes`, at most 32 KiB
each. A tab ends the connection on a change that does not follow the last one, and comes back.

- **Typing** shows at once. After 300 ms without a key, or one second of typing, it goes out as exactly
  what changed. What others change meanwhile moves it, and the caret, by the rules below; nothing is
  merged from whole texts. Letters that are still being composed are not redrawn. Any other edit of blocks goes out as the same batch as before,
  but a new text in it, as Enter and a paste write one, goes out as exactly what it changes (#9260). Merged as a
  whole, the half that Enter takes out would stay where someone types in it, and be in the new block too.
  The serve still merges a text when the tab no longer knows what it was made from, or 33 and more in one edit.
- **A large change** is still one change: one number, one revision, all or nothing, one Undo. If it does
  not fit in one frame, its JSON goes out in parts of exactly 32 KiB and a smaller last one, in order.
  `changeBytes` is the most that the serve takes that way. A serve that does not say it takes a change
  only whole, and the tab then refuses a larger one with the reason. A connection has one change under
  way. The serve checks the sender's right for each part, and the size that `count` declares before it
  keeps the first. A wrong part, 30 seconds without the next one or the end of the connection drops all
  of it, and the tab sends the whole change again.
- **`splits`** in `page-joined` says that a change may have a [split](#a-change) and `follows`. A serve
  that does not say it refuses both fields. No tab sends them yet: Enter goes out as a text change and a new block.
- **A change that cannot go out** is refused with a named reason and does not hold up the ones after it.
- **The connection ends:** the tab keeps the page and the change on its way. Back again, `last` says
  whether that was stored, and if not it goes out again from the revision the tab has by then.
  Until it has joined again the tab goes on showing what it had, so signed and typed content change
  together. What the tab changes while it joins, also for the first time, waits for `page-joined`. A change without an answer for 30 seconds ends the connection.
- **The page comes whole** for a guest or when the serve no longer has the changes between.
  The tab moves unstored typing over the difference between the old and new text of its block,
  even after the caret leaves. An unstored paste goes out again the same way. A tab that the
  serve forgot cannot know what was stored, and sends nothing again.
  A guest leaving with typing saved neither on the device nor at the service gets a browser warning.
  If a change needs Retry, the reconnect notice leaves Retry visible.
- **Who may join:** a device that may write the page, checked again whenever a change is stored. Removing
  a device ends its connections and refuses a change on its way. A link reader gets the page and sends
  nothing.
- **Asking what left the page** takes the same right as changing it. `page-joined` has `earlier:true` where a
  tab may ask; a serve from before this does not say so.

#### A change

A change has a writer, a number, the revision it was made on and its operations. An operation edits the
text of one block or table cell, sets a mark on a range, splits a block, or makes a structured edit (the
same as today's).
Positions count Unicode scalar values.
[`page-change-v1.json`](vectors/page-change-v1.json) holds the rules as cases for Go and TypeScript.

- **A writer is one tab**, with a random ID that the owner ties to its device. Numbers count from 1.
- **Order.** The owner moves a change over everything stored since its base, makes it, checks it, stores
  it and only then tells everyone. The stored order decides, and everyone follows it.
- **Two insertions at one place:** the writer with the smaller ID comes first. Letters typed into a range
  that another change deletes stay. New letters have no marks; a change that wants some sets them.
- **A split** (#9263) is `{id, split: {at, new}}`. It says where the person cut, not which letters move: the
  owner takes what the text has from that place on, marks included, to the new block `new`, right after
  the old one and of its type. It gets no properties, so a list item's indent is not carried on.
  Operations of one change count one after the other: a later one may type in `new`, or split it again.
  If the change is refused there is no `new`, and an operation on it is refused as well. Others get the
  text change that takes the letters out, with `to` naming the new block, and that block.
- **Following a split:** a change with `follows` has its operations moved over a `to`. Up to the cut they stay
  in the block. What is behind it goes to the new one, and an operation over the cut becomes two.
  Letters typed exactly at the cut stay before it. Without `follows` they all stay in the block that was
  cut, as a tab from before splits shows them. Pages that are not in the page store have no splits.
- **A bound:** a change has at most 256 operations as it is sent, and 2,048 once it is moved. One that others'
  changes make larger is refused as `COLAB_CAPACITY`, and can be made again on the page as it is now.
- **All or nothing.** If one operation is refused, nothing of the change is stored. An operation whose
  place another change deleted is no error and does nothing.
- **Sent twice:** the same number with the same content gets the first answer. With other content it is
  refused. A number may not be left out.
- **Coming back** closes the writer's former connection, so the owner's "stored up to number N" is final.
  A tab gets what it missed, or the whole page when that is no longer kept.
- **Who may write** is checked in the transaction that stores the change, for the device and for the owner
  itself: a process that lost the page cannot save to it.
- **Stored** means on the disk: a write-ahead log with `synchronous=FULL`, `fullfsync=ON` and
  `checkpoint_fullfsync=ON`. Changes that wait at the same time share one wait, and no answer goes out
  before it.

The owner keeps the last 200 changes, and up to 1 MiB of those younger than a day. Together they are at most
4 MiB, what a page can hold; only the newest one stays at any size. None stays longer than seven days. A
writer is forgotten 30 days after its last change.

#### The trash

A deleted block and everything under it leaves the page in the same transaction, into sealed rows of their
own. Opening and editing a page do not read them. They are read for `restore`, for a change that names a
deleted block, and where only they can tell a limit, an earlier topic code or the card of a kept to-do.

|            | Deleted block                  | Replaced text                                                                               |
| ---------- | ------------------------------ | ------------------------------------------------------------------------------------------- |
| Kept       | The block and what is under it | The block before the change, when the change took away text, a mark, a property or the type |
| How often  | Every time                     | Every structured edit. For typing, one for each person and block in ten minutes             |
| Until      | Seven days after the delete    | Seven days, or until a page's versions pass 8 MiB, the oldest first                         |
| Comes back | With `restore`, as it was      | As an ordinary change, which can be undone the same way                                     |

- **Who** took it away is kept with it: the device's name for what a tab did, and the agent's for a `block` command. It is
  shown and proves nothing. What an older command or one without a running serve did has no name.
- **In the app** a text block's menu has **Earlier text…**: the texts it had, with the time each was replaced. One that differs
  only in a mark, a property or the type is not listed. An answer holds at most 2 MiB, the newest first. **Put this
  text back** changes the text and its marks, nothing else of the block.
- The page menu has **Removed blocks…**. A block that was deleted before the one it is in is listed once that one is back.
- Text typed into a deleted block goes into it and comes back with it. Readers are told only the length
  of such text.
- A deleted block's ID cannot be used again while it is kept. Deleted blocks count in the page's limits.
- A to-do made from an Ask and the blocks it is under have no end, as [tombstones](#tombstones) do.
- What is past its time cannot come back, also if it was not removed yet.
- **Removal** happens when the serve starts and then every hour. It deletes the rows, writes the file anew
  and empties the log, because SQLite leaves copies of rows behind when it only deletes them. Afterwards
  no file of the store holds them, readable or sealed. Copies made before still do.
- Deleting a page removes its rows, its trash and its key the same way. An archived page keeps
  them.

#### A guest (#8764)

**Not reachable yet.** No command and no setting makes a serve a hub, so nobody can be invited and every
request below is refused. This is what the serve does once it is one.

A hub shares **one page of blocks with one person**, who reads, comments on and edits it in their own
browser. They hold no key of the page: the serve sends them its content, and signs for them.

**The grant** is a row in `pages.db`: Remote's member, the page, the invitation, its end, and when the person was
invited, joined and was removed. The name is sealed with the page's key. There is one live grant in a
space. A removed one never comes back; who is invited again is another member. A backup and
any other copy that tmt makes have no grants, so a restored hub is closed to guests. A plain copy of the data folder,
such as a snapshot of its volume, keeps them.

**What the owner does** are management requests with no revision, signed by the owner's device:

| Operation      | Payload      | What it does                                                                                         |
| -------------- | ------------ | ---------------------------------------------------------------------------------------------------- |
| `guest.read`   | `{}`         | Nothing                                                                                              |
| `guest.invite` | `{name}`     | Has Remote invite a `user`, and stores the grant. The answer has the link as `url`, and no other has |
| `guest.remove` | `{memberId}` | Removes the person, or takes the invite back. Again it changes nothing                               |

Each answers `{operationId, guest}`. `guest` is `{person, cleaning[, unavailable]}`: `person` is null or
`{id, name, state:"invited"|"joined"[, expiresAt]}`, and `unavailable` is `not-a-hub`, `other-page`,
`blocks-only` or `board`. An invite while there is a guest answers 409 `GUEST_TAKEN`.

**Removal**, in this order: the grant ends in `pages.db`, under the locks that every change and comment is stored
under; the person's connections are closed; the owner is answered. Nothing of the guest is stored after that.
Then Remote revokes the member. The serve asks again every 30 seconds, also after a restart, until
Remote confirms it or does not know the member; until then `cleaning` is true.

**What a guest can ask for** is only this. Everything else gets one and the same 403, whether it exists or not:

- `GET api/guest`, a WebSocket with the protocol `colab-guest-v1`. The guest names no page; the grant does.
- `GET api/guest` without that protocol: 204 while they have access. A socket that does not open cannot say why.
- `GET api/guest/files/<attachment ID>`: the bytes of a file that a block on the page shows. A file of a comment, of Chat,
  of another page, or one that is listed and not shown, is refused like one that does not exist.

The app itself is not in this list. Any person of the network gets its files, which are the same for everyone, and
`index.html` with `<meta name="tmt-colab-guest">`, by which it opens as the guest's view and tells who was removed so.

The device has to be the browser of a person that Remote admitted to its network, who is not its owner. The
first one joins with it while the invite lasts. A device keeps its key and never goes back to an earlier
revision. The grant is checked at the start, with each message, and in the transaction that stores a change.

| Message        | From  | Holds                                                                                                                                                                                                                       |
| -------------- | ----- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `page-join`    | Guest | `writer` and `fresh`, as [a tab](#a-tab-on-its-page) sends them                                                                                                                                                             |
| `page-joined`  | Serve | The whole page as it is now, always: changes that were missed could hold what was deleted since                                                                                                                             |
| `page-change`  | Guest | One `change`, or a part of it, as from a tab                                                                                                                                                                                |
| `page-changed` | Serve | One stored change                                                                                                                                                                                                           |
| `page-refused` | Serve | As for a tab                                                                                                                                                                                                                |
| `threads`      | Serve | `{page, writer, threads, replies}`: the page's ID, the comments on the blocks that the page shows, in the form of `conversations.json`, and what agents answered in them, each time they change. `writer` signs the guest's |
| `comment`      | Guest | `operation` and `comment`                                                                                                                                                                                                   |
| `commented`    | Serve | The `operation`, and `code` if it was refused                                                                                                                                                                               |

What the serve sends is JSON cut into frames with `type`, `index`, `count` and `bytes`, at most 32 KiB each. Any other
message, or a field that is not listed, ends the connection.

- **Of the page** a guest gets the title, the icon, the blocks and the files that they show. A block that names another page has
  what is stored in the block and nothing that the serve looked up. No properties, no list, no other title.
- **A change** is checked by its result, whatever the operations were. A guest changes the title and blocks. `mockup`,
  `question` and `work-bundle` blocks they only move. They edit the text of a heading or a to-do and tick it, but do not
  set, change or remove `topic` or `assignee`, nor delete a block that has one. They add no reference to a file that the page does not show. They
  restore what they deleted, with a name or without, and nothing that others did. What is refused has the code `COLAB_GUEST`.
  Who deleted a block is kept as the writer of their comments, never as their name.
- **A comment** is `{block[, quote], body}` for a new thread, `{thread:{writer,id}, body}` for a reply, `{message, revision, body}` for
  an edit and `{message, revision, delete:true}` to delete, the last two only for the guest's own. The serve makes
  the record, so it has no file, question, status or request in it. The same `operation` again stores nothing more.
- **Whose words:** each guest has a writer of their own, whose key comes from the owner's seed and the member's ID. The hub
  certifies it, and marks it: its `chains` entry has `guest:true`, and no part of Colab takes it for an owner device. So
  nothing in it answers a question or a review, resolves a thread or locks a block. The page, the export, `tmt page threads
--json` and what an agent is sent name the person as a guest. Their comments start no message to an agent.
- **Not sent:** Chat and its files, what an agent was asked, what a deleted comment said, files of comments, who was told of a resolved thread, [what left the page](#the-trash), and
  the [frames of agents' locks](#frames-on-a-page-of-blocks-8722). So a guest does not see that an agent works on a block. As for
  any person, no lock holds back their edit.

#### Sealing and the key

Every stored value is sealed with AES-256-GCM and a fresh random nonce. Page, table, block and revision
are bound into it, and for what ends also its time, so a row does not open in another place or with a
later end. Each page has its own key, sealed with the store's key. A writer's last change is stored as an
HMAC with the page's key. A copied `pages.db` still shows how many pages and blocks there are, their
sizes, times and IDs, which blocks were deleted together, and device IDs. It shows no text, title or name; who
deleted a block or replaced a text is sealed like a value.
An older copy of a whole row, put back in its place, is not noticed.

The store's key is a file of 32 bytes outside the data folder:

| Where                              | The key file                                                                                                                                                           |
| ---------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| The user's own data folder         | `$XDG_STATE_HOME/tmt/colab-keys/<space>.key`, else `~/.local/state/tmt/colab-keys/<space>.key`                                                                         |
| Any other data folder, as in tests | `<data folder>.keys/<space>.key`                                                                                                                                       |
| `TMT_COLAB_KEY_FILE` is set        | That file, which is only read. The serve does not start without it, or when it lies in the data folder or in the folder that holds it, which is the container's volume |

- A path that leads back into the data folder is refused, also through a link. The file is the user's own
  with mode 0600, in a folder with mode 0700, and is opened without following a link. Each open checks this.
- A file that is handed in may belong to another user and be readable by all, as a container's secret
  is. It is a regular file, not a link, and neither its group nor others can write it.
- The key is on the disk before the first page is stored. `pages.db` holds a sealed check value, so a wrong
  key is noticed before anything is read.
- **While there are pages, a missing or wrong key is refused and no new one is made.** Colab then goes on
  with `space.db` and reports it.
- Changing the key seals the page keys again in one transaction. The old file is replaced only afterwards,
  so a crash at any point leaves a key that works.
- A copy of the store is made only while its key can be read, and names the key's file.
- Messages may name the file. They never hold the key or the check value.

**Changes to the tables:** every change of the tables in `pages.db` needs a new
version and a migration from the version before. A version that a build does not know is refused, and the file is
left as it is.

`space.db` keeps its own copy of every page with its keys beside it (#8228) until a later stage.

## Decoder isolation, compaction and limits

The separate local-byte accounting and conservative cleanup estimate do not replace write admission
limits; see [Local storage and reclaim](#local-storage-and-reclaim-5283).

No process holding authority (local server, bridge or CLI parent) may decode or
merge foreign-writer Yjs updates in-process. The one thing it may decode itself is
[content its own writer signed](#own-content-in-process-8101). The #830 hostile-update smoke with yrs 0.28 on
rustc 1.95 produced five caught panics and one timeout in 261 cases. Catching
panics is insufficient. Isolation is crash/resource containment for malformed
data, not a sandbox against decoder code execution.

Rust decoding/merging MUST run in a bounded child, re-invoking `tmt-colab`
through `tmt-invoke`, with an owned process group, deadline, input/output caps,
platform memory limit where supported, and confirmed cleanup. Give the child
only necessary plaintext bytes on stdin, no keyring/grant paths or secret
environment and no network use. It retains the OS user's residual filesystem
authority; no filesystem or network sandbox claim is made. The existing invoke
leaf owns process lifetime, not decoder semantics; missing launch controls must
be reviewed in the implementation slice, not assumed to exist today.

Browser foreign-update decoding MUST run in a dedicated Web Worker with a time
budget that grows with the input it reads (the limits table), terminated on overrun. Give it only needed plaintext update/document
inputs, never keys, signing handles or bridge capabilities. A same-origin Worker
can access IndexedDB/network; this is not key isolation against hostile decoder
code. Its output is untrusted.

#### Own content in process (#8101)

The process that holds a writer's key may make an edit of a page itself, without a child, when that
writer wrote and signed every content update of the page. What an epoch began with counts as its own:
the owner's encoding of a checked page. One byte from another stream or signer sends the whole page to
the child, and so does every comment, answer and other `own` record. The signed log stays the stored
truth. Every edit still loads and verifies the page's current snapshot first.

The input limits of a child hold here too. The edit is replayed on a second document, as a reader
does, and its view must equal the expected one before anything is signed. If it does not, or a decode
panics, a child makes the edit. A decode in this process cannot be stopped: one that takes longer than
a child may is the page's last one here until the process starts again, and is logged.

The two documents of up to 8 pages (8 MiB of input together) stay open for the next edit, until five
minutes without one. Each is found by the digest of the exact bytes it was made from, and a page keeps
only the last one. After a cleanup, a new epoch, another writer's change, an edit that was not stored or a restart nothing has that digest,
and the page is decoded again from what is stored.

#### Output of a child or Worker

Validate child/Worker output against namespace roots, types, role and size limits
before atomic application. Panic, timeout, invalid output or cleanup failure
applies nothing and dispatches nothing; reject the update and flag the stream.
No repeated launch may bypass unconfirmed cleanup. A killed child may end only after the
cleanup budget: the owner asks again before its next launch, and starts children again once that child
was reaped. An owner runs at most two decoders
at a time, each with its own deadline and memory limit. An owner may answer a read with the projection a child already returned for exactly the same
input bytes; it never reuses one for other bytes, and a refusal is not remembered. The retained hostile corpus uses a one-second per-case deadline and
45-second suite budget, distinct from the production defaults below. L2/L4
must prove termination/backpressure at those production bounds. #830 established
process-time containment, not macOS memory containment. Its fixture budgets
MUST NOT be advertised as measured production limits.
Semantic tests that do not measure timeout behavior MUST inject a larger bounded
invocation/readiness budget through the decoder configuration, including callers
that fold content or produce baselines. Production constructors MUST retain the
defaults below. Timeout tests MUST retain the production deadline and use a
controlled blocking child with a readiness signal rather than successful-work
wall-clock headroom. Output-limit tests MUST distinguish output exhaustion from
timeout. Successful reuse controls may use the semantic-test budget but MUST
reuse the same runner without clearing its cleanup fence. The archived hostile
corpus retains its separate per-case/suite budgets and diagnostic requirements.

Keep the hostile corpus and timeout/cleanup/failure-propagation gates. Minimized
reproducers should be checked against upstream fixes before submission to yrs;
this contract does not authorize external reporting by itself.

Compaction is by the stream's own original device, from only that writer's
verified update set: the state encoding of exactly those updates, never of a
document that also holds another writer's. On a page that is
[eligible for collection](#content-collection-8101), the serve's content checkpoint GC-encodes that
one writer's self-contained content document in the isolated child, which drops deleted blocks'
bytes once purged and the old text of every edit. The child
requires no pending structs or delete sets, repeats the encoding until it is stable (at most six
passes) and verifies the identical projection, client clocks and bytes of a fresh replay. A content
document that does not settle keeps its ordinary merged representation. Every other page, owner
folds and the own namespace retain ordinary native merge semantics.

#### Content collection (#8101)

A writable, unfrozen page qualifies in its first epoch with no baseline or pinned content
checkpoint when the serve's owner writer wrote and signed all the content. A link, a member
or another device's discussion alone does not block collection. A different content writer or
signer does. The history mode does not affect eligibility.

On eligible pages the same seven-day restore window applies to deleted blocks and their subtrees
whether private or shared. Replaced text can disappear as soon as the writer combines its tail.
Comments, Chat and answers remain in their own streams. Collection changes no keys, epoch, grants
or history mode. A later joiner receives only what the page still holds under its history mode.
Collection cannot recall text a device already received, including quotes in discussion.

The transaction that publishes a purge or installs a collected checkpoint rechecks eligibility,
the membership head, epoch and stream cuts. A concurrent share, removal, pin or write invalidates
the prepared change even if the page would still qualify. Other pages keep their ordinary merge.

A browser device encodes the state of the document that holds
exactly its own admitted `own` updates (Yjs `encodeStateAsUpdate`), which also drops
the deleted content a merge keeps. A browser checkpoint is published only when that
encoding fits one update and decodes back to the same state vector, the same bytes
when encoded again and the same own projection, and carries no unresolved
dependency. Never use `encodeStateAsUpdate` of the merged shared document: that would
reattribute others' updates. A checkpoint covers seq 1..n and embeds the authenticated update head
hash at n, preserving namespace-specific updates and dependencies without
advancing the update chain. A namespace checkpoint covers that namespace's
subset within the shared sequence prefix; the signed descriptor binds the
prefix head. Namespace-specific plaintext remains raw merged Yjs update-v1.

Store may prune payloads through shared head `n` only when every namespace with
updates in that prefix has a committed checkpoint at exactly `n`, each binding
the same update hash in its signed previous-hash field. An unpaired checkpoint
is retained without pruning and is not selected for bootstrap. Completing the
pair atomically prunes both covered prefixes and superseded unpinned checkpoints.
After a prune commits, the local Store best-effort returns up to 64 free SQLite pages
to disk with incremental vacuum; reclaim failure never fails or rolls back the write.

Every edit the serve commits, and every update it takes from another device, combines the tails
that are due: a CLI write or an HTML save before its receipt, any other browser edit or update after
it. The tail of each owner device is due from 50 changes or 1 MiB, and all of them together from 100
changes or 2 MiB, whether the page's history is shared or not; another device's tail is combined by an
[owner fold](#owner-fold-3983). Writing without a pause, from any number of owner devices, therefore
does not fill the page's limit of recent changes. A write that still meets that limit, of whatever
kind, has every owner device's tail combined once and goes on. Combining keeps other writes waiting
until it is done, but open tabs only while each combined tail is stored; an HTML save in the browser
keeps both waiting, since its receipt comes after. The serve also cleans idle pages, one page a minute at most and
without requiring an object channel. A page is idle after five minutes with no write, or after an hour while it holds an
unreleased edit lock. The visit reads the page and prepares its changes on a decoder of its own with
no lock held. The serving path's locks cover only each commit, whose equality guard and publication
fence refuse a page that moved or was shared meanwhile; a later visit tries again. It compacts only
when that frees something: the automatic tail threshold is passed, a deleted block is due for its
[purge](#tombstones), or the page
stores over 1 MiB and three times what it shows. Archived and deleted pages are not visited, and an
unchanged page is not read again until its next deleted block is due or a day has passed.
Existing paired checkpoints without a tail remain immutable: their histories can
shrink at the next checkpoint after a new edit, not by replacing an existing head.
Every pinned checkpoint, latest paired original, signed-cut committed tail and
own record remains subject to its existing retention rule. In particular, a new
current-epoch pair does not authorize removing an older epoch's signed-cut payloads;
normal epoch transitions retain that cost. No new epoch reset is performed.

The dormant native publication tracker adds a fence only for an explicitly tracked own
stream. Its initial pending set is the current paired checkpoint plus its contiguous
retained tail; older pruned updates are covered by that checkpoint. A stream without
a checkpoint starts from its entire contiguous retained tail. The cut is not
presumed published. Only exact publish acknowledgements or verified readbacks advance
confirmation, either one consecutive update or both originals of a checkpoint cut.
Update pruning cannot cross that confirmed prefix. The latest paired checkpoint stays
retained while historical checkpoints may be superseded, so a new checkpoint and its
unconfirmed tail remain publishable without storing every historical checkpoint.
Missing bootstrap bytes or a noncontiguous tail refuses with `ResyncRequired`; a wrong
binding, uid, hash or epoch cannot advance progress. This bounded metadata lives in the
existing Store, copies no payloads and does not start serving.
Retain the existing update hash/receipt ledger, pinned checkpoints and the full
tail from `n+1` in both namespaces for chain verification and exact retries.
Never delete another namespace's payload solely because its sequence falls in
the prefix. A failed partner publication leaves the prior pair and updates
intact; this rule needs no new ledger or checkpoint schema.

For browser bootstrap, every observed namespace checkpoint for an author stream
MUST agree on one prefix sequence n and signed update head hash(n). Deliver all
checkpoints before the retained tail; that tail MUST be contiguous from n+1
across both namespaces. Receipt
ledgers support retries, not browser authority; no additional ledger proof or
signature scheme is required. Checkpoint plaintext is raw merged update-v1 bytes.
The browser MUST bound each checkpoint and the combined baseline, checkpoints
and retained tail plaintext by the 24 MiB read state budget, with at most 5,000
tail updates. Native writes (the CLI and the browser Save) retain the 200-update/4 MiB write tail budget and 256 KiB per update. Apply
checkpoints as single-item Worker steps before
the tail. Those unpublished steps may retain cross-writer pending dependencies;
the final tail step MUST resolve them and validate complete content before
publishing any view. The existing 2 MiB source projection cap remains in force.
Both namespaces count toward the combined plaintext budget.
The Worker MUST also bound total encoded content plus all own documents, including
pending structs/delete sets, and the serialized combined projection to 24 MiB each.
Pending fragments MUST survive candidate cloning; final catchup validates every
document before publication. Live content/own candidates commit only after all
validation succeeds. Failure terminates the Worker and flags the binding; reconnect
constructs fresh epoch documents. Own plaintext crosses the decoder boundary only
after the same authenticated scope, writer, chain and signed-cut admission as content.
The [raw own fold](#implemented-raw-own-fold-1264) defines its bounded projection.
Historical revoked-device objects MUST predate revocation and remain within the
exact signed namespace cut; checkpoint replacements require the cut's exact
envelope hash, and catchup MUST reach every nonempty signed tail endpoint before
publishing a view. The owner browser admits two kinds of author, exactly as native
does: a stream with an owner-member device chain, and a bridge named by a verified
`bridge.add` at the envelope's membership revision. A bridge's envelopes are admitted
only in the `own` namespace, only for a page its `bridge.add` lists, only when the
membership state at that revision has the page's current epoch, and verify against the
pinned `machineSignKey`; they stop at the bridge's signed `device.revoke` cut like any
device, and carry no owner-device provenance. Named-member and link author policy remains
outside this owner-browser slice (#1111/#1160). `contracts/vectors/bridge-own-v1.json`
freezes the signed membership logs and sealed envelopes that native and browser admission
both replay.

Crash before deletion retains replay-safe redundant data; concurrent tail
updates survive. A gone device's stream remains as signed data within quotas.
There is no cross-writer compaction checkpoint in v1 except the
[owner fold](#owner-fold-3983); the epoch baseline above is a distinct owner-authorized reset.

### Owner fold (#3983)

Core and security accepted the direction in
[#3983](https://github.com/pj-tmt/tmt/issues/3983#issuecomment-6283370867). The object model, the
browser's admission and fold-read, the native store and catch-up, and this machine's writer
(`tmt page compact`) ship; what the cloud channel cannot carry yet is the last bullet.

A **fold** is a checkpoint that an owner-member device signs for another owner-member device's stream
(its own included), so the owner's `tmt page compact` can clear every device's tail. It reuses what a
checkpoint is: it covers seq 1..n, binds the update hash at n, does not advance the stream, is
published by immutable object ID, and is paired across both namespaces at the same n before
anything is pruned.

- **Object.** A new kind `fold` in the `tmt-colab-object-v1` header, not a framing version. A `fold`
  header carries one extra trailing field, `coveredDevice`, so its frame has fourteen elements where
  every other kind has thirteen (the domain tag included). A reader of today's release requires
  thirteen, so it refuses a fold as invalid by that count before it reads the kind or any trailing
  field; a reader that knows the kind ties the count to it: a fold without the field, or any other
  kind with it, is invalid. `authorDevice` is the signer; the covered stream's `streamId` is
  `coveredDevice`; `streamSeq` is n and `prevEnvelopeHash` is the hash of the covered stream's update
  envelope at n. The plaintext is raw merged update-v1 of exactly the covered stream's verified
  updates 1..n in the header's `namespace`, built by the checkpoint rules above (never the merged
  shared document).
- **Who.** The signer is an owner-member device with a verified chain. The covered device is an
  owner-member device of the page's epoch. Bridge streams, link, commenter and named-member streams,
  and any device without an admitted chain keep the own-stream rule: they stay signed data and still
  count against the page cap.
- **Attribution.** The writer of every `own` root, thread and message is the covered device, never the
  signer: a reader takes identity from `coveredDevice`, not from the signature. A fold replaces the
  per-edit attribution of the updates it covers with its own statement, which names the signer and the
  covered range (the trade-off own-stream compaction already makes).
- **Bounds.** n is at most the covered stream's admitted head. For a revoked covered device n is at most
  the `tailHeadSeq` of its signed revoke cut, never past it (the cut an owner advance sealed after
  the fold's `membershipRevision` stands in for it, as for an update), so a fold cannot cover a tail
  the cut refused. The owner publishes a fold only after the existing source-equality guard: it decodes the
  candidate merged streams and requires the HTML, the complete metadata and every writer's own
  projection to equal the current page; a mismatch or decoder failure publishes nothing.
- **Anchor.** The store keeps the covered stream's update envelope at n un-pruned when it prunes a
  fold's prefix (at most one update envelope, 256 KiB, per covered stream). A reader admits a fold only
  with that anchor: an `update` envelope of `coveredDevice` at `streamSeq` n whose envelope hash is the
  fold's `prevEnvelopeHash`, verified under the covered device's chain, so the fold names a head the
  covered device itself signed and not a value the signer asserts. A reader applies nothing from the
  anchor; its state is in the fold. Catch-up delivers the anchor with the fold, before the tail, and
  the tail stays contiguous from n+1. A fold without its anchor is refused (`INVALID`) and nothing is
  applied. A stream has one sequence across its namespaces, so the one anchor serves the fold of both
  namespaces; it is the update at n, whichever namespace that update is in.
  On the wire each catch-up frame still carries one object. The anchor is its own frame, a `streams[]`
  entry `{streamId, namespace, checkpoint: null, anchor, tail: []}` whose `anchor` is the update entry
  (`namespace` is the update's), and the fold frame follows it with `streamId` the covered device and
  `checkpoint` the fold entry. The extra `anchor` key is what an older reader refuses (it requires
  exactly four keys). `chains` carries the chains of both the signer and the covered device. A reader
  keeps the anchor for the catch-up (one per covered stream, bounded) because one anchor serves the folds of both namespaces, and applies nothing from it.
- **Prior-epoch work-bundle proof (#6095).** Owner/management catchup may deliver the same retained
  anchor frame for a prior content cut. The trusted parent binds its exact epoch, stream, sequence
  and envelope hash to the signed cut and verifies the covered device's admitted chain and update
  signature. One update anchor covers both namespaces when their head sequence and hash match,
  regardless of the update's namespace. When an empty tail names a checkpoint, an ordinary
  checkpoint must itself match the signed checkpoint hash and the stream device's signature; a
  fold must match that hash and have its own verified covered-device update anchor. The covered
  device, never the fold signer, is the writer. No proof object is applied to the page or sent to
  the frame. Missing, pruned, oversized or unverifiable material leaves work-bundle access closed
  without stopping ordinary page viewing; the existing frame and object limits still apply.
- **Signer revoke commits its folds.** The `device.revoke` payload of a device that signed folds gains
  `folds`: a sorted, unique list of the fold envelope hashes the owner accepts from it (at most 512).
  A fold whose `authorDevice` is a revoked device is admitted only when its envelope hash is in that
  list; an unlisted fold is refused (`INVALID`), whatever `membershipRevision` it cites, because a
  stolen key can backdate that revision and, once a prefix is pruned, no reader can recheck the folded
  state against the updates it replaced. The list holds only retained folds: a fold superseded by a
  later paired checkpoint or fold of the same stream and namespace is pruned and not listed. A revoke
  that would list more than 512 is not signed; the owner first re-folds those streams under another
  owner device, which supersedes the revoked signer's folds, and then revokes, so a fold is never left
  unlisted after its prefix was pruned. Unseen offline folds beyond the list are rejected like unseen
  updates beyond a cut. A revoke cut for the covered stream may name a fold as its checkpoint
  (`checkpointEnvelopeHash` the fold's hash, `checkpointSeq` n).
- **Concurrency.** A fold does not advance the covered chain: the covered device's update n+1 still
  cites the hash at n and survives as an ordinary tail update, so an edit in flight during the fold is
  never dropped and the device continues from the fold. If the device also seals its own checkpoint at
  m, the greatest paired n wins; both fold the same verified updates and cannot disagree.
- **Store.** A fold is stored as the covered stream's checkpoint, with the signing device recorded
  beside it (schema 14, `checkpoints.signer`; empty means the stream's own device). A fold in one
  namespace alone prunes nothing: the stream is pruned to n only when both namespaces with changes
  up to n have a checkpoint at n, and the update at n stays as the anchor until a later checkpoint or
  fold of the stream supersedes it. A fold never replaces another checkpoint and must bind an update
  the stream holds. The native snapshot reads the anchors it needs from the store.
- **Wire.** Catch-up delivers the anchor frame and then the fold, as above. `append` of a fold sent by
  another device is not accepted yet: the only writer is this machine's own (below), which stores
  folds directly. The serve announces a `checkpoint` notice whose `streamId` is the covered device for each
  fold a browser's Compact wrote.
- **Writer.** `tmt page compact` (and the browser's Compact, which asks the same route) first
  combines the root-local device's own stream, then folds the streams of other owner-member devices
  with this machine's local writer as the signer, in steps: at most 16 namespace merges per run and
  the caller's deadline; streams not reached are counted and the next run continues. A fold is
  published only after the source-equality guard above, once per run for all of its folds. A stream is
  left as it is, and named with its reason in the report, when it is a bridge, link or commenter
  device or has no admitted owner chain (`not-owner-device`); when its merge would exceed one
  object (`too-large`); or when its changes did not merge into exactly the same page (`refused`).
  The report gains `folded` (each `{stream, through, mergedObjects}`), `left` (each `{stream, why}`)
  and `unfolded` (a count); the keys are absent when empty.

Frozen vectors, replayed by native and browser admission, ship with the code and must cover: a fold
admitted; an unlisted fold from a revoked signer refused; a listed fold from a revoked signer
admitted; a missing anchor refused; an anchor whose hash differs from `prevEnvelopeHash` refused; a
covered device that is not owner-member refused; a fold past the covered head or past a revoked
device's cut refused; an unknown kind rejected before its trailing field is read.
`contracts/vectors/fold-v1.json` freezes them (see its README entry). Native replays each case
through the model and a real store (the fold is written with the store's own fold call and read back
through the snapshot), except the two `advanceThenRevoke` cases, which the browser alone replays
through `Admission` and `Objects` with the whole catch-up.

## Pairing and machine-local grants

**Channel boundary: retired.** Pairing moves to remote; agent access follows remote trust grants.

Owner-device enrollment grants page access only. Agent access requires `colab-pair-v1`, distinct from Remote
`local-v1`. Machine-local grants contain `grantId, deviceKey, agentIds,
expiresAt, revision` and exist only on the owner's machine. Pairing scopes the
exact device, machine, space, agents and expiry.

The machine creates an offer with an offer ID, pinned space/machine/key, random
nonceM16 and expiry no more than ten minutes away, and shows a one-time uniformly
random 16-byte code C. Derive K with HKDF-SHA256(C, salt=ASCII offerId,
info=ASCII `tmt-colab-pair-v1`, L=32). C is not the four displayed words and is
not a password to stretch. Locate/tag constructions replace the early unframed
sketches in the design.

Every domain in this table includes version `1` immediately after its label:

| Domain                               | Fields after version / result                                                         |
| ------------------------------------ | ------------------------------------------------------------------------------------- |
| `tmt-colab-pair-offer-v1`            | offerId, space, machineId, machineEdPublic, nonceM, expiresAt                         |
| `tmt-colab-pair-device-v1`           | offerId, deviceEdPublic, certificateChainDigest, nonceD16                             |
| `tmt-colab-pair-transcript-v1`       | offerBytes, responseBytes; SHA256 = T                                                 |
| `tmt-colab-pair-possession-v1`       | T; device signature                                                                   |
| `tmt-colab-pair-grant-v1`            | grantId, revision, offerId, deviceEdPublic, agentIds, expiresAt, T; machine signature |
| `tmt-colab-pair-receipt-v1`          | grantBytes, grantSignature64; immutable receipt                                       |
| `tmt-colab-pair-recover-v1`          | offerId, T; separate device recovery signature                                        |
| `tmt-colab-pair-offer-tag-v1`        | offerBytes; HMAC(K)                                                                   |
| `tmt-colab-pair-device-tag-v1`       | T; HMAC(K)                                                                            |
| `tmt-colab-pair-grant-transcript-v1` | offerBytes, responseBytes, grantBytes; SHA256 = G                                     |
| `tmt-colab-pair-grant-tag-v1`        | G, grantSignature64; HMAC(K)                                                          |
| `tmt-colab-pair-recover-tag-v1`      | recoveryBytes, deviceRecoverySignature64; HMAC(K)                                     |
| `tmt-colab-pair-locate-v1`           | No fields; HMAC(C)                                                                    |

Offer, response, chain and receipt are each at most 16 KiB. Agents are a sorted
unique nonempty list of at most 256 core UUID references. Fingerprint is
SHA256(LP(`tmt-colab-pair-fingerprint-v1`, T)), without a separate version field:
first 44 bits, four 11-bit indices in the BIP39 English list at bitcoin/bips
commit `ce1862ac6bcffa1dd20aad858380e51e66e949ea`, file SHA256
`2f5eed53a4727b4bf8880d8f3f199efc90e58503646d9ff8eff3a2ed3b24dbda`.
The four words confirm the transcript out of band, not 128-bit code entropy.

The browser verifies tagOffer before trusting the machine key, then sends its
chain, nonceD, transcript possession signature and tagResp. The machine checks
all of them. Both display matching words. The owner confirms in the terminal
and chooses the exact agents and expiry (default 30 days). The browser MUST
retain its intended offer/response and compare returned approved grant fields.

Consume the offer, commit the grant and store the immutable exact receipt in
one transaction before returning machine signature/tagGrant. Three failed tags,
expiry, reuse or lack of confirmation close an uncommitted offer. “Nothing
stored” applies only before commit. A lost receipt can leave a real grant.
Recovery submits exactly `{offerId, T, possessionSignature, tag}`, reconstructing
the recovery input and verifying both device signature and HMAC. Until offer
expiry + ten minutes, return the same receipt byte-for-byte, with no new grant,
renewal or changed scope. Later show “result unknown”; `devices` exposes the
machine's grant. Altered transcripts/devices/offers/tags MUST reject.

## Explicit Send and bridge ledger

**Channel boundary: split.** Trusted browser Send and the encrypted own-stream
ledger belong to Colab; Remote owns operations, grants, hold approval, dedup and
receipt recovery. Local v1 uses the asking browser directly. There is no native
bridge ledger, native Ask route or additional SQLite migration.
The browser wraps the same verified Session held by registration and Live with
Remote's operations helper. The wrapper opens nothing and never reopens on
uncertainty: the helper resyncs its sequence and reads the original operation ID.
Each mounted tab opens its own Remote session and binds its sync WebSockets through
the SDK's `transportUrl`; tabs on one paired device may remain live concurrently.
After a socket disconnect, a read through the old verified operations helper
distinguishes ordinary session end from limit eviction. The page waits 5 seconds for that read and then
treats the disconnect as an ordinary lost connection, so it never reads as live while Remote is silent
(#8174). Ordinary end or
unrecoverable sequence state signals Registration to reconnect silently; eviction
stops that tab and shows the reported limit, optional Remote settings URL and
the `tmt remote settings sessions-per-device <n>` command. It MUST NOT reopen
automatically after eviction or resend an Ask. Closing a tab affects only its
own bindings.
The SDK returns verified pre-effect eviction from Send and operation reads as
`refused` states with `REMOTE_SESSION_EVICTED`, a positive `limit` and optional
`settingsUrl`. The adapter retains that eviction for the lifetime of the old
Session, including across later generic ENDED reads or opaque socket close.
Registration rebuilds both the RemoteClient and page AskControllers with the new
shared Session; old-session attempts cannot dispatch, and recovery reads the original IDs.

Only an explicit trusted Send, Approve or Decline activation in parent chrome
dispatches agent work. Ordinary comment publication,
sync, replay, compaction, reload and renderer messages MUST NOT dispatch. Ask
agent uses the same send path for annotation turns and page Chat. On explicit Enter,
the parent freezes the admitted quote/comment, page title, canonical mounted HTTP(S)
page URL and chosen agent/machine before signing.
Credentialed URLs and malformed Unicode refuse. Paused rendering or later edits
cannot replace frozen text. The shared plaintext message input sends without a confirmation screen
or an on-demand delivered-message view. The own stream retains frozen bytes and
destination UUIDs. The pane states that asks and replies are visible to everyone with page access.

Remote prepends its contract-defined `[remote: <device name>]` line and LF. The
recipient receives that line before the message; the parent signs and sends
only the frozen message below it. The verified device name and grant revision
and session expiry are pinned to the frozen intent; rename, revision change or session
end refuses dispatch.
No second prefix or post-freeze formatter is permitted. Delivery readiness is always unavailable in local v1; presence never becomes
channel readiness. The adapter drops the SDK's unknown delivery projection, and
Colab carries no delivery-readiness field.
Grant mode and expiry are shown only when supplied by verified Remote evidence;
missing policy remains unavailable, with no inferred hold warning.

The canonical send input is LP(`tmt-colab-send-v1`, version, space, page, thread,
messageIds, machine, agent, operationId, finalBytesDigest, senderDevice,
grantRevision, grantExpiresAt, issuedAt, expiresAt). `grantRevision` and the
verified session expiry reference the actual Remote grant; no fabricated grant
or client ID is used. `grantExpiresAt` is canonical millisecond text or `none`
when the verified session has no expiry. The sender is the certified asking device.
The digest binds exact unprefixed transport bytes. Sorted unique message IDs use
the existing list framing. The non-extractable extension signing key signs these
bytes. Default validity is one hour, maximum 24 hours. The mounted controller
caps composed delivered messages at 64 KiB, below core's request bound, and
checks expiry again after durable own publication and immediately before Send.
A mutable Yjs field is never execution authority.

Before any Remote call, a per-device/operation Web Lock reserves immutable signed
metadata in existing Colab IndexedDB and publishes the exact signed input,
signature and final bytes in the asking device's encrypted own stream. Plaintext
final bytes are not duplicated in the local metadata record. Same ID and signed
input returns the existing operation without sending; changed input/signature
is `INTENT_CONFLICT`. Interrupted reservation cannot authorize a second effect.
The existing Writer owns both namespaces, shared sequence/signing, durable exact
ciphertext staging and append retry. No second stream owner or keyring is added.

The browser ledger publishes `dispatching` before one signed Remote
`dispatch.create`, with envelope ID equal to the frozen operation UUID, anonymous
originator, one agent UUID and exact unprefixed message. Remote owns dispatch
admission and, once a send is admitted, its attribution to the person at the machine
([Identity attribution](../../../contracts/remote-channel-v1.md#operations)); the ledger
still sends only the anonymous form. When Remote's send result carries the optional `identity` notice, the
chat panel tells the person once per page session, in memory only, in a quiet dismissible line under the
composer: `anonymous` reads "Sent without your name." followed by Core's own message, with the command it
names shown as code; `person` reads "Sent as {name}: an agent already uses {renamedFrom}." An absent
notice, including from an older Remote, shows nothing, and the line never blocks, retries or changes the send. Core owns acceptance/advisory wake/final retention. Accepted is not
an agent final. Valid states are:

```text
dispatching -> accepted | held | uncertain | failed | refused | cancelled | expired
held -> accepted | uncertain | refused | cancelled
uncertain -> accepted | held | refused | cancelled | abandoned
```

Remote governs hold approval and rechecks its own grant at release. Local v1
does not supply a Colab page-policy hook at later approval. Browser observation
never dispatches or approves. Timeout, interrupted output or reopened
`dispatching` becomes uncertain. Recovery uses only `operation.show` with the
original ID; absence remains uncertain and permits no replacement operation. The person
may ask again for an uncertain operation (#9404): "Ask again" sends the stored signed bytes under
the original ID, and never by itself. The machine's journal takes one ID with one payload once
and asks Core for its receipt before it sends, so the recipient gets the message once, whether or
not the first try arrived. It is offered for 7 days after the Ask was signed, to the asking device,
for the same machine. Accepted, held and refused answers are recorded as for a Send; a refusal of
Remote itself (`REMOTE_*`) can come before the journal is read, so it is shown and the operation
stays uncertain. Explicit abandon records `MAY_HAVE_BEEN_DELIVERED`; it neither
proves absence nor cancels recipient work.

### Own-stream Ask records

Ask records are inert JSON values in the existing per-writer own Yjs roots:

| Root/key                             | Value                                                                                                      |
| ------------------------------------ | ---------------------------------------------------------------------------------------------------------- |
| `intents[operationId]`               | `{version:1,kind:"ask",signed:{operationId,senderDevice,input,signature,finalBytes},agentName,deviceName}` |
| `messages[operationId+":"+revision]` | `{version:1,kind:"ask-state",operationId,revision,state,requestId,reason}`                                 |
| `replies[operationId]`               | `{version:1,kind:"ask-reply",operationId,requestId,agentId,body}`                                          |

`agentName` and `deviceName` are display-only, publisher-asserted labels, each
bounded to 128 UTF-8 bytes. The asking publisher takes them from the verified
frozen intent (agents.list and owner session echo). They are outside the signed input
and never establish authority, route work, or replace the agent/device UUID.
Readers may show a UUID fallback when a label is empty.

Binary fields use canonical base64url. State revisions are positive canonical
decimal strings, ordered numerically. `requestId` and `reason` are explicitly
null when absent. Reasons are bounded sanitized codes, never raw transport
errors. Verified pre-effect Remote refusals preserve `REMOTE_SCOPE_DENIED`,
`REMOTE_INPUT_INVALID`, `REMOTE_RATE_LIMITED`, `REMOTE_INTENT_CONFLICT`,
`REMOTE_CLOSED`, `REMOTE_SESSION_ENDED`, `REMOTE_SESSION_EVICTED`, `REMOTE_INPUT_TOO_LARGE`,
`REMOTE_STATE_UNAVAILABLE` or `REMOTE_CORE_UNAVAILABLE`; unknown refusal codes become
`REMOTE_REFUSED`. A verified pre-admission Send refusal, including session end,
is definitive: it records refused with the reviewed code. A session-end Send
refusal then signals Registration to reconnect and requires new explicit input capture.
An eviction Send refusal instead stops the page with the verified limit/settings
notice; it remains refused, not uncertain, and cannot reopen automatically.
Adopted Sends never return refused; unknown outcomes remain uncertain. A typed
SDK `sequence_unavailable` Send outcome becomes uncertain
(`REMOTE_SEQUENCE_UNAVAILABLE`) and signals Registration to reconnect. The adapter never reopens. A session-ending result
read leaves the existing accepted record unchanged and stops observation until
reconnect. Every refused operation/result read leaves the ledger unchanged;
an eviction operation read stops observation with the same typed notice and
never changes the prior operation outcome or dispatches again.
missing operations do not prove absence. Transient state/core-unavailable refusals
continue bounded backoff. Read refusal copy is ephemeral, never an own-state
transition. Fresh input capture is required for each later Send. Unknown-effect errors
remain uncertain. SDK error handling branches only on the exported class and
reviewed code, never text or an unverified error-shaped object. Records are immutable under
the parent-owned publication API: the device's stream leader (the tab holding its writer lock)
refuses, before sealing anything, a write to an own key that the stream already holds with a
different value, whichever tab wrote the first value, because two tabs are two Yjs clients and
admitting both would let the higher client ID win rather than the first write. The refusal is a
typed `OwnRecordConflict` to the submitting tab only: nothing is appended, its connection and the
stream are untouched, and a byte-identical value is already present, not a conflict. A recovery
pass that meets it records nothing and reads the operation again at the next observation.

Viewers admit the encrypted own envelope and its writer chain before interpreting
records. They verify the intent's signature and message digest, space/page,
operation ID and sender-to-stream binding. State/reply records join only to an
intent in that same authenticated stream. State revisions respect the state
machine and preserve an established request ID. Reply agent UUID and request ID
must match the intent and accepted receipt correlation. Content author claims
cannot choose another writer or agent. The native isolated own decoder validates
Ask syntax/digests and bounds; it holds no keys or dispatch capability. General
annotations join verified Ask records to their existing thread and current comment
IDs, displaying agent replies inside the thread. There is no second discussion store.

Only the asking device observes its unresolved operations and publishes finals,
through Remote's device-owned result operation and request IDs already in its
admitted ledger. Empty finals are valid. The page copy is exact UTF-8, bounded
to 16 KiB; a larger retained core final yields `REPLY_TOO_LARGE`, with no silently
truncated copy. Unavailable core history yields `RESULT_UNAVAILABLE`. Core remains
final/retention authority; page copies follow page access and retention.

On page open and visible-again, read-only observation makes one sequential
catch-up pass over at most the 256 newest unresolved asks from the asking device,
regardless of age. Older asks outside that pass keep explicit re-check. Failed
older reads are not automatically retried. Continued visible polling uses 2-second
to 30-second backoff. A newly accepted explicit Send wakes the current read wait
and restarts its cadence; for ten minutes after the latest accepted Send in that
controller, read steps are capped at three seconds (two, then three seconds).
Reads never extend this active window. It is ephemeral per controller; a Session
replacement restarts observation from the fast step without carrying the window.
Polling pauses hidden pages and stops after the unchanged two-hour operation
horizon. Annotations and Chat then keep a static status, the accepted ledger state and read-only re-check action; activity is presentation only, apart from the restrictive owner busy state defined below.
Closing the asking browser delays page publication until it
reopens; it never cancels work. Synchronization and other viewers cannot perform
result reads as the asking Remote device.

The browser `RemoteClient` adapter consumes Remote's served operations SDK and
its verified session/responses. It does not compose raw envelopes, read Remote
storage or invoke core directly. Uncertainty recovers on the existing session;
only session end requires Live to replace it before original-ID recovery. Frozen byte/signature vectors live in
`vectors/send-preview-v1.json`, with independent Python regeneration.

The frozen `Link:` for a new mounted Ask or Chat turn is the page's short owner URL,
`<origin>/page/<selector>`, derived from its admitted full page ID and current discovery catalog.
Its signed scope retains the full space/page/thread/message IDs; the prefix grants no authority.
An older captured Ask without a short prefix retains its canonical full owner fragment URL.
For a new comment or retry, trusted parent chrome supplies the mount origin and pathname.
Navigation hints such as `?anchor=…` or `#block-…` stay in the tab. They never enter the
Ask input or the signed link. The freezer still refuses an input URL with a query, an
unrecognized fragment (including a reader seed), a mismatched full page fragment or a
`/read` path. After an accepted, held or uncertain
Send the admitted turn and inline outcome remain in their conversation; the input can compose another explicit turn.

### Member machines

Local v1 is owner-only: mounted writers are certified devices of the pinned
revision-1 owner member on this machine. The asking browser sends under its own
paired Remote grant to that same machine; page membership creates no agent
permission. Read-only page viewers receive the admitted Ask records without
Remote result credentials. Reply attribution combines the admitted asking device
and its signed intent's agent/machine UUID, never an author name in reply content.
The page copy is published by that asking device, not a native machine stream.

Cross-member machines and Colab before-effect page/member fencing at held/offline
adoption belong to the cloud stage. They require the asking page device and the
destination's certified page device to resolve to the same member at the latest
locally verified owner head, with current role/page/epoch and Remote grant policy.
Owner-machine fallback is forbidden. Page authorization and Remote agent grants
remain separate. Local v1 does not claim that cross-member or delayed-approval
page-policy fence, offline automatic dispatch or native reply publication.

### Admitted agent status (#1844)

The writer-only Agent status entry in the page More menu opens the trusted parent
view; closing it returns focus to More. Its Page, Session and Directory health
cells show Available, Read and Read only for successful observations. The view observes presence through the existing current
Remote context and signed `agents.list` normalization owner. Active, offline and
unknown are directory values, never inferred from a transport failure. Duplicate
names retain machine and stable agent-ID presentation; labels confer no authority.
Colab page admission, Remote session reads and directory reads are separate health
observations. Known session-end categories and verified eviction/refusal codes remain distinct from unexpected
unavailable reads; raw diagnostic messages and credentials are not displayed.

Opening or explicitly rechecking this view is read-only: no Ask destination-cache
admission, preparation, publication, dispatch, session reopen, pairing, grant change
or automatic retry. Existing Ask actions retain their separate fail-closed lifecycle
response. Current page/client generation fences late results. A transient directory
failure can retain a last successful snapshot clearly marked stale with its check
time; ended/evicted/scope-denied, lost admission or a replaced page/client clears the
cached observation and pending read. Restoring the same admission requires a new read. An empty
successful directory is separate from an unavailable read. The view does not change
conversation drafts or admit a message recipient.

### Ask recipients and the person (#7122)

The directory row Remote marks
[`person: true`](../../../contracts/remote-channel-v1.md#operations) is not offered in
Chat's `@` list, the comment recipient control or the question and answer recipient
pickers, and it is never a default: a page whose Owner is a person seeds no mention,
row or default answer recipient. This narrows choices only. A mention, typed
exactly or kept in a draft, resolves against the whole directory and is sent; the
recipient control lists a person already mentioned so that it can be taken off. Only the
mark decides, never a name or presence, so a list without it (an older Core or Remote) is
offered whole. The Owner field keeps the row.

### Agent working-state line (#3331)

A sent Chat or annotation message uses only the current Remote agent row's optional
`activity: {state, sinceMs}` and owner `observedAtMs`. Missing or invalid telemetry
shows plain `Sent`, without animation. A valid working state whose phase time is
missing or later than its owner observation also keeps plain `Sent` on this line:
the current Ask's turn cannot be classified, while shared chips still show the
known agent-wide working state. Unknown, ended, stale and refused telemetry keep
their existing unknown behavior. Sending shows a wordless pending mark that follows the
[busy-mark delay](../../../design/gui-style.md#transient-states); held, refused,
uncertain and failed outcomes keep their existing delivery actions. A verified reply,
including an empty reply, replaces the line. Presence and runningDriver never prove
working, delivery, completion or admission, and no activity observation dispatches.

The page Owner's agent row is also the page's one owner busy state (#7157). While its
`activity.state` reads `working`, actions that would ask that agent again (the rail panel's
To-dos Send and a diagram block's Tell) stay disabled, with the reason, and the shell pill shows
the agent as working in the place of its pairing dot; `idle`, `unknown` and `ended` leave the dot
and are spoken (#9242). Unknown, ended, missing, refused or unread telemetry holds nothing back,
and the pill says nothing for a missing, refused or unread row. The state only restricts: it never admits, sends or retries,
and an action it held back needs a new trusted press once the agent is idle. Between Asks, one
read of the agent rows runs while the page is visible, no more often than the Ask observation's
activity floor (60 s); during an Ask the observation's own read is used when it is newer.

Phase times belong to the owner's wall clock. The anchor for an explicit Send is
`observedAtMs` from the latest pre-Send directory read if it is younger than twice
the current Ask cadence interval; otherwise one directory read is made at Send,
beside the session check and never before it.
Without that fresh owner-clock anchor the line stays `Sent`; the viewer's intent
issuedAt is never substituted. Working since the anchor, including equality, shows
`⠹ <name> is working · m:ss`; earlier working shows
`◌ <name> is finishing an earlier turn · 3m`, with a static queued mark. Only an observed
working phase at or after the anchor followed by idle, without a reply, shows
`✓ <name> finished without replying · 2m ago`. Explicit unknown/ended or stale
telemetry shows `✓ sent · <name>'s activity is not reported`. Durations use owner
`observedAtMs − sinceMs` plus monotonic local time since acquisition, never an
owner/viewer wall-clock subtraction. No elapsed time claims that work is stuck.
Anchors and observed transitions are page/controller-local, never persisted or sent.

Optional activity acquisition shares the existing visible Ask observer across all
recipients and surfaces. Starts are at least 60 seconds apart, including refused
or failed attempts: the next permitted time is charged before acquisition starts.
New Sends, observer restarts and visibility changes never reset that time. There
is at most one inventory read in flight. Explicit Send destination/admission and
fresh owner-anchor reads are independent of this optional spacing; it never
refuses or delays Send.

Only an owned Ask awaiting a reply within its two-hour horizon permits activity
acquisition. Hidden, closed, replaced or no-longer-admitted generations discard
late results. A visible return reads only if the interval permits. One continuing
visible two-hour Ask allows at most 120 optional acquisitions per controller;
there is no lifetime cap that stops activity for later Asks in a long-lived tab.
Fresh activity is younger than 120 seconds; without another acquisition it becomes
static unknown, never an indefinitely working animation. Stopping observation
leaves plain `Sent` or the last non-working state. This is a controller-local rate
bound, not a cross-tab or per-device daily quota. Remote's current observational
reads are not journal-adopted; its separate call limits still apply.

Every shared agent chip in the current page uses the same observation, with no
additional reads. Its robot becomes a labelled working spinner only for a unique
matching agent with fresh, valid working telemetry; idle, ended, unknown, stale,
hidden and stopped observations keep the robot. This is agent-wide activity,
not a claim that the agent is working on this particular Ask: a queued Ask may
still name an agent working on an earlier turn. Name-only chips with ambiguous
matches keep the robot. Valid working state needs no phase timestamp or owner-clock
anchor; those clocks govern the separate elapsed-time copy. The chip never changes
recipients or Send admission.
Only that spinner and the finished check use the working/success colour; all text,
queued and unknown marks stay neutral. Reduced motion keeps working text static;
words carry every state, and text and marks remain visible under forced colours.
`NO_COLOR` is a terminal convention, not a browser setting.

### Message state of a sent message (#4317)

A pending `result` from Remote may carry Core's `messageState` for the message
([Remote's carriage](../../../contracts/remote-channel-v1.md),
[Message state](../../../contracts/request-response-v1.md#message-state)). Colab accepts it only
as exactly `{state, reason:{code,text}, latestMs, remainingMs, canSendNow}`: `state` one of
`sent`, `batched`, `delivered`, `working`, `unconfirmed`, `not_sent`; `reason.code` a lowercase
token (an open set: an unknown code still shows its text); `reason.text` non-empty single-line
plain text of at most 512 bytes; `latestMs` and `remainingMs` both null or both non-negative
safe integers; `canSendNow` a boolean. Anything else, and a field on a replied or unavailable
result, is no state and is never repaired or partly drawn. It is display only: with no state
(an older Remote, a reply, an unavailable result, a field that does not parse) the ask shows the
working-state line above, unchanged.

The state is a live observation, never a ledger record: `AskController.recover` reads it with the
result of each unresolved accepted ask, at the Ask observer's cadence, and reports it to the page
only when it changes what is shown (the state, Core's wording, `canSendNow`, the deadline, or a
remainder more than two seconds away from the page's own countdown). A failed read, a reply, an
unavailable result, the end of the session and the end of the observation take it away. It does
not touch the signed own-stream records, so a reload shows the plain line until the first read.

With a state the line is one symbol, Core's `reason.text` with its first letter capitalized, and
for a `batched` message with a remainder ` · in m:ss`, counted down by the page clock from the
remainder at the read and never below `0:00`: `○` sent, `◌` batched, `✓` delivered, the working
spinner for `working` (followed by the agent's elapsed `m:ss` when the activity observation has
it), `?` unconfirmed, `✕` not sent. Only `✓` and the spinner use the working colour and `✕` the
blocked colour; all text stays neutral. Colab's own states are not Core's and are unchanged:
`dispatching`, `held` (waiting for approval on the machine, never `batched`), `uncertain` (the
Remote send outcome is unknown) and the refused, failed, cancelled, expired and abandoned
outcomes before Core. `canSendNow` is kept with the state and drives the Send now action below.

### Send now (#4136)

A text action "Send now" sits in the status line after the countdown, before Check again, for a
message whose observed state has `canSendNow: true`, and for nothing else: not from the state's
name, not for Colab's own `held` (an approval hold has no Core state, so it never has the action
and Send now never shortens it), not for a state Core reports with `canSendNow: false`
(delivered, working, unconfirmed, a refused or approval-gated message, and every device that is
not the owner's own browser, for which Remote reports `false`). It is a 44 px target at 390 px
wide, shown in the chat and the thread's ask line alike.

A press makes one ask: `AskController.sendNow` calls Remote's `requests.sendNow` for the request
only while the last read of the state said `canSendNow`, a second press while it runs returns the
same ask, and Colab never repeats one (an uncertain answer is never asked again by Colab). While
it runs the line reads "Sending now…" with the spinner and the action is disabled. The reply is
verified by the SDK adapter: an unknown state, or any failure on the way that may have reached
Core, is `unconfirmed`; only a refusal Remote signed, or an SDK without the carriage, is known to
have typed nothing. Nothing is written to the signed ledger (Remote writes the audit row). Colab
then reads the state again, and the line moves on from that read, not from the reply alone.

What a press came to replaces Core's wording while the message stays in the state it was made in,
and goes when the state changes. `sent` and `already` add nothing (the re-read state, such as
"Delivered", is the answer). A refusal is drawn with Core's own sentence for its code, the
`reasonText` Remote carries with `reason` ([Send now](../../../contracts/remote-channel-v1.md#send-now),
[Core's table](../../../contracts/request-response-v1.md#send-now)), as plain text exactly as given:
Colab keeps no table of Core's codes, never draws a code alone, and accepts the sentence only as one
line of at most 256 bytes that comes with its code. Where Core has no sentence Colab writes one: a
device that did not send the message (`REMOTE_SCOPE_DENIED`, a refusal Remote itself makes) reads
"Could not send now: only the browser that sent it can send it early", and any other refusal reads
"Could not send now. It stays batched." The action becomes "Try again" while Core still says the
message may be sent. Core's `unconfirmed` reads with its sentence when it carries one
(`DELIVERY_UNCERTAIN`), else "It may have been sent, delivery unconfirmed, do not resend", and offers
no action, only Check again. "Your machine did not answer. Nothing was sent." (Remote could not ask
or answer) offers "Try again". The ticking countdown and the
agent's elapsed time are hidden from the status live region, so a screen reader announces a
change of the state and not every second of it.

## Renderer and live anchors

HTML runs in an opaque-origin iframe whose `src` is the same-mount
`renderer.html` document, behind the separate response CSP defined above. An inline mockup preview
whose source needs no Colab page UI uses the slim `mockup-renderer.html` shell instead (#8064): the
same bind protocol and frame behaviour, generated from `renderer.html`'s frame regions, under the same
CSP and sandbox, without page UI, morph, annotations, selection or outline.
It MUST NOT use `srcdoc` or inherit inline permissions from trusted chrome.
Scripts run on every page: the frame uses `sandbox="allow-scripts"`, without
same-origin, top navigation, popups, forms or modals. There is no static mode.
The renderer MUST deny app storage,
keys, cookies/session, bridge access, network APIs, other pages and top navigation.
Page-view data about other pages MUST remain in trusted parent chrome; the frame may report only
bounded slot geometry and MUST NOT receive the projection. The parent MUST draw a live page view only
under its existing owner-only-content gate, with recheck and revocation; an epoch baseline remains
unproven for this page-view gate. Work-bundle data about another page MUST
enter a frame only after the trusted parent proves every content writer in its current epoch is an
owner-member device, and MUST be limited to named pages the owner can read. The parent MUST recheck
on every epoch or writer change and revoke the hand-off when the proof fails. An owner-signed epoch
baseline alone does not prove earlier authorship: without proof that every prior writer was the
owner, the parent MUST fail closed, including after a baseline carries old source forward. For a
work bundle, the trusted parent may prove prior authors from the contiguous owner-signed epoch
advances and their complete content cuts, together with verified owner-device chains and each cut's
retained envelope verified against its exact hash, scope, sequence and the admitted writer key. It MUST reject
missing, invalid, revoked, link-issued or otherwise unclassifiable writers, incomplete history, and
missing or invalid retained envelopes or any proof that exceeds the existing chain limit. A failed proof withholds the work bundle; it does
not stop ordinary page rendering or change the page-view gate.
It MUST NOT claim complete exfiltration prevention: #830 observed iframe
self-navigation leakage despite CSP. Tear down any frame navigating after its
initial render. The tested CSP begins `default-src 'none'`, permits inline page
scripts/styles and data images, and denies connect-src, form-action, base-uri,
object-src and frame-src. Production CSP/selection message schemas and byte caps must be
frozen and attacked in L3; a spike CSP is not a general sanitizer audit.

There is no script policy and no automatic static mode. Who may view or edit a
page is the creator's choice through its sharing mode, and the creator owns that
risk. The share dialog MUST state plainly that anyone who can edit the page can
change what its scripts do for every viewer, together with the self-navigation
limit above. Renderer isolation is unconditional. Editors use a trusted parent
source editor bound to content; page scripts cannot edit content or change
sharing. Dashboard record
storage is deferred.

Document image sources may be `colab-attachment:<full attachment ID or unique id8>`. The trusted
host resolves them only against the current page's verified document descriptors, using the
same admitted `document-current` read as Files (including reader tickets). Only byte-checked PNG,
JPEG and WebP data URLs enter the existing renderer port; no object URL, key or new network
permission enters the frame. A host-generated image request ID and render ID fence every reply.
References are resolved in document order, at most 128 unique references and 64 MiB of declared
plaintext per render; aliases share one read/charge. Unknown, ambiguous, non-raster, unreadable
and over-budget references produce inert alt-text placeholders, never a fetch fallback. Scope or
binding changes clear display copies and suppress late replies. The same admission and bounds apply
to attachment images inserted later by a design-system component; inserting an image does not give
its component an attachment read capability. The local object backend supports this path. `data:` is
reserved in author guidance for tiny icons, not a workaround for the 2 MiB HTML cap.
An image or file block may request a download of a `colab-attachment:` reference. The parent
matches it uniquely against the current page's verified descriptors and presents the filename in
trusted chrome; only a trusted confirmation reads and downloads the attachment. A frame claim or
gesture alone never grants that read, and an unknown or ambiguous reference is ignored.
After the reader cancels the confirmation (its Cancel, Escape or a light dismiss), the parent
ignores that frame's download requests for 3 seconds (#6094), so page script cannot keep reopening
it. Requests during the cool-down neither restart nor extend it; a finished download starts none,
and a new render or page clears it. The bar asks about one request at a time: while it is open, the
frame's further requests are ignored.

The frame's sandbox cannot save files, so a trusted activation of a `download` link whose `href` is a
`data:image/` URL of at most 2,796,268 characters posts exactly
`{type:"colab.render.image-download", renderId, src, filename}` (#5981). The parent accepts it only
for the current render, and only as `data:image/(png|jpeg|gif|webp);base64,` with well-formed base64
whose decoded size, counted from its length before decoding, is at most 2 MiB and whose first bytes
match the type (PNG signature, JPEG SOI, `GIF87a`/`GIF89a`, `RIFF`…`WEBP`). SVG and every other
scheme or type are ignored. The filename is plain text: control, direction-override and path
characters are removed, leading dots trimmed, it is cut to 128 characters and ends in the verified
type's extension (added when it ends in another); an empty name becomes `image.<ext>`. The same
trusted bar shows that name, with the same cool-down and one-request rule, and only a trusted
Download decodes the bytes and saves them as `application/octet-stream`. Nothing is fetched.

On a content change, debounce about 300 ms. A viewer may pause live updates. Bind
each renderId to SHA256 of the exact captured source UTF-8 bytes; a Yjs state
vector is only sync metadata and MUST NOT identify the rendered bytes alone.
Paused preview and Send retain the captured source/quote/final bytes.

**In-place source updates (#5022).** The frame is replaced with a fresh
renderId/port, tearing down the old ones, whenever its frame key changes: the
page, its `layout`, its page type, or the source's own part of the key. A source
whose text could hold a `<script>` element, an inline `on*` handler attribute or
the runtime marker is keyed by its whole text, so every change to it replaces the
frame and its interactive JavaScript state is lost, as before; any other source is
keyed only by the design-system match that bind fixes. For a source that writes
design-system tags without a pin, the parent first rebuilds the frame's design
system from the new source (page-check findings, component script, runtime chunks
and capability tags); any difference from the frame's replaces the frame, so the
findings follow edits (#5966). Every other change is sent
over the render's MessagePort (never `window.postMessage`) as exactly
`{type:"colab.render.source", requestId, sourceDigest, source}`: a UUID request,
the SHA256 of the source bytes and the source, at most 2 MiB UTF-8 as at bind. A
newer request supersedes an older one; the parent waits for the newest only. The
renderer parses the source inertly in the bind shape (`<body>` holds it, so author
`<style>` and `<link>` change with it; the renderer's own head never does), and
recomputes its own key from that parse: any `script` element, `on*` attribute or
runtime marker, a different root attribute or a different design-system match
answers exactly `{type:"colab.render.source-applied", requestId, ok:false,
reason:"remount"}`. Otherwise it changes its body in place to the new source,
matching elements by `id` and then by kind and position. When the change lies within whole
top-level nodes and touches no `style`, `script`, document-level or table tag,
question, review or read block, inline handler or design-system marker, it parses
and changes only those nodes, and only where that gives the same nodes as parsing
the whole source; otherwise it parses the whole source. It keeps what it added
itself (its nodes, `data-colab-*` attributes, the `hidden` it puts on question
choices, drawn `tmt-icon` children) and what the reader changed (`open`, `value`,
`checked`, `selected` and the matching live state stay until the source changes
that attribute; kept elements keep their scroll). It then draws the page images
again from the current image request, resolves anchors, questions and slots and
reports height and scheme, and answers exactly
`{type:"colab.render.source-applied", requestId, ok:true}`. The renderId stays
the binding identity; the parent tracks the shown `sourceDigest` separately. A
refusal, no answer within 2 seconds, or a port error replaces the frame, so an
update is never worse than a replacement. The answer is an untrusted frame claim:
a forged success can leave at most stale content until the next update. No
capability, CSP allowance or source path is added.

A followed draft can change its stylesheet without replacing the frame when its
component script, runtime chunks and host capability tags are unchanged. The
parent sends `{type:"colab.render.design-style", requestId, style}` over the
existing port; the renderer accepts a UUID and at most 512 KiB UTF-8 of style,
replaces only its own design-system stylesheet, remeasures geometry, and answers
with the same `source-applied` acknowledgement. A missing stylesheet, changed
script or capabilities, timeout or port error falls back to a fresh frame. A
newer update supersedes an older one. No page-supplied message grants authority.

After the bootstrap document loads, the parent sends exactly one source-init
message containing `type:"colab.render.bind"`, `renderId`, `sourceDigest`,
`source` and `theme` (`"light"` or `"dark"`), and optionally `layout` (`"column"`,
`"full"`, `"canvas"` or `"freeform"`; absent is `freeform`), `runtime`, `ds`,
`taskCheckboxes: true`, `inlinePreview: true` and `mockupFit: true`, plus one MessagePort. The renderer accepts only these exact fields,
valid UUIDv4/digest metadata and source at most 2 MiB UTF-8 (`ds` is `{script, style}`: the style at most 512 KiB, the
script at most `DS_SCRIPT_BYTES`, `USER_LIBRARY_TOTAL_BYTES` + 512 KiB, since it carries a release's added libraries
inline, #8033), from
`event.source === window.parent`; origin is not an admission predicate for this
opaque channel. Direct top-level opening cannot initialize source. Invalid or
non-parent messages do not initialize it; after one valid init all later init
messages are ignored. No source enters a URL or request body. The bootstrap
replaces its own document using `document.open/write/close`, retaining the
response policy and prepending a trusted acknowledgement before author source.
Bootstrap load and initial source-document load are the only permitted loads;
further document loads/navigation tear down the frame.

**Page runtime (#1693, #6077).** A page that may use Tailwind utilities gets the runtime's `base` and theme,
so utility classes from the token theme work with no marker. It may when its source, as plain text, has a
`<script`, an inline `on…=` handler, or a `class` attribute with a token that does not start with `tmt-`
(the design system's own); any other page binds as before, with no compiler to load or run, and an edit that
changes the answer mounts a fresh frame. A page asks for React by its first
`<meta name="tmt-colab-runtime">` element in document order, found by HTML parsing with scripting off
(never by text search, so a comment, a `textarea`, a `title`, a `style`, a `template`'s content or a
script string holding the markup does not count, while `noscript` content is ordinary markup and does).
The `name` value matches exactly; the `content` value is split on ASCII whitespace into case-sensitive
tokens, and the page asks for React when any token is `react`. `tailwind` is still accepted and asks
for nothing more; other tokens are ignored. This rule is stated here once: the app's parent detection
and the native standalone export both test against the shared cases in
[`vectors/runtime-marker-v1.json`](vectors/runtime-marker-v1.json), so the two parsers cannot drift.

The parent chooses the page's chunks (#6085): the `base` (for a page that may use utilities, asks for React or
runs design-system components); `react` for a page that asks for it or names or
writes design-system components (they run on React); the chunks of the
[chunk vector](vectors/page-runtime-chunks-v1.json) that provide the `uiParts` and `parts` declared by the
verified design-system components whose tags the page writes (and the components those `requires`); and every
chunk those come after, in vector order. A tag counts only when the verified bundle has that component, so page
markup alone never adds a chunk past `react`. Without `react` the `style` field is the fixed text
`@layer theme, base, components, utilities;@import "tailwindcss/theme.css" layer(theme);@import "tailwindcss/utilities.css" layer(utilities);@layer base{:root{background-color:revert-layer}}`
and one LF before the theme: Tailwind's theme and utilities, no preflight, and the canvas the theme's base layer
paints taken back (`:root` outranks its `html`), so the frame's page style, the page's canvas and design-system
components keep their look. With `react` the `style` is the theme alone, which the compiler reads as
all of Tailwind, preflight included, as before. The compiler resolves only those virtual sheets and never fetches. The frame never names
a chunk or requests one. The parent fetches each chosen chunk and the theme `assets/colab-runtime.css`, next to
the renderer on the mount or at the root of the hosted origin, accepts a file only when its SHA-256 and length
equal the build's `runtime-pin.json`, keeps verified text once per path for the tab (never a failure), and sends
them as the optional `runtime` field: `{scripts,style}`, where `scripts` holds one to eight strings of at
most 1 MiB each and 3 MiB together, and `style` at most 256 KiB UTF-8. The bootstrap refuses the whole bind when
`runtime` has other keys or types, exceeds a cap, or a string contains an HTML comment opener or the closing tag
of its own element. A verified component declaring `TerminalFrame` selects the ordinary `ui` script.
The bootstrap writes `<style type="text/tailwindcss">` (the theme, as Tailwind source), then one
`<script>` per chunk in order, then a script that seals the runtime (freezing `window.tmt.ui` and the shared
parts and removing the chunk loader's globals) into the trusted head after the acknowledgement and before the
author's document, so the theme (and, with `react`, `window.tmt`) exist before any page script and each chunk runs
once per frame. If the base, the theme or an asked-for `react` cannot be fetched or verified, a page that asks for
React or runs design-system components ends `failed` rather than running half-working; a page that only may use
utilities binds with no `runtime` field, as it did before Tailwind was the default, and its classes stay unstyled. A later chunk that cannot is left out, and only the components whose declared parts it
provides draw a fixed "Part unavailable" status in their place. The same `mountRenderer` serves the owner view and the reader; no capability,
message type or CSP allowance is added.
The parent sets no deadline on the `colab.render.bound` acknowledgement, which follows the author
document's own `load`: a very large page binds late and shows its loading state meanwhile, and only
navigation or the page being left ends the frame (#3982).

**Growth fallback and part settling (#5981).** A window-scrolled frame takes the height its page
reports. A viewport-coupled page grows because the frame does, so after five growth reports within 2 s
the frame stands still for at most 250 ms (#9255). A page that grows meanwhile moves by itself, and the
frame goes along at once. One that is quiet gets its height. Its next `colab.render.height` may name a
`cause`, only with growth and only one of two (#9432): `"frame"`, when the page grew in the very step in which
the frame took another height at the same width and nothing had edited the page before it, or `"press"`, when a
trusted pointer or key press came since the last report. A page that is quiet and then grows by `"frame"`, twice
in a row, falls back to a bounded inner scroll. So does one that grows for 10 s without a pause of 1 s or a
press, which also bounds a page that follows its frame late. Growth at any other pace keeps the window's scroll
and the cards. Both causes are cosmetic claims: any other value drops the report, and a page that withholds or
forges one changes only its own scrolling, under the same height cap.
A page bound with the runtime and a design system paints its parts over
several frames, so their arrival is not counted: once every design-system element has committed its
first render (two quiet animation frames), the frame posts exactly
`{type:"colab.render.settled",renderId}` once, and growth reports count only after the parent
receives it for the current ready render, or 3 s after `colab.render.bound`, whichever comes first.
The frame stops asking after about 3 s too. A page without the runtime and a design system counts
growth from the start, as before. `colab.render.settled` is a cosmetic frame claim and grants
nothing: the parent accepts it at most once per current render ID, a page that withholds it delays
the fallback by at most the 3 s grace, and one that sends it early gets the previous behavior.

**Page links (#4083).** The bootstrap installs ordinary link interception before author HTML
executes. A trusted primary, keyboard, modified or middle activation of `a[href]` prevents the
frame's default navigation. A literal same-page `#id` scrolls locally through the existing bounded
anchor path without setting location. Other links post exactly
`{type:"colab.render.link",renderId,href,newTab}` to the parent; `href` is at most 8 KiB UTF-8 and
`newTab` is boolean. The parent requires the current frame's `event.source`, exact fields/types/bounds
and render ID. Before the frame is bound, it holds at most one valid link request; a newer request
replaces it, and stopping the frame discards it. Once bound, it delivers that request only if the
frame is still current. Invalid, stale or disposed requests do nothing. A render ID and a bootstrap
claim never authenticate a gesture or author content.

The trusted URL classifier uses the app's base, never an authored `base` element. Only a same-origin
`/page/SHORT` with a valid page prefix, or an exact same-space owner link, can select app navigation.
Only the page ID/prefix and one bounded cosmetic element fragment survive; extra/duplicate query
or capability fields, credentials, controls and invalid routes are refused. Short-link resolution
retains its cosmetic anchor through normal page admission. This adds no cross-space read authority.
Outside URLs allow HTTPS or HTTP on literal `localhost`, `127.0.0.1` or `[::1]`; other schemes are
refused with a trusted notice, without echoing their payload.

A same-space request navigates directly only when the parent observes
`navigator.userActivation.isActive` at receipt and, for a held early request, at delivery. Activation proves recent interaction, not which
link the person used. Without activation, even a forged current-render request requires the same
trusted Open/Cancel confirmation. At most one in-place navigation is allowed per render lifetime.
Modified/middle intent opens a new app tab without consuming that guard; plain intent uses the
existing router owner. Opening a tab leaves the current page's links available.
This is the only exception to renderer requests being unable to select a page or navigate.

Every outside URL requires confirmation, regardless of activation. A trusted bar within the opening
surface shows its complete frozen URL as inert selectable text, with Open, Copy link and Cancel.
Page links use the content area below the header. Links in a side panel use its body below the
Chat heading or panel tabs. The bar leaves the panel controls clear and closes when its opening surface is removed. One
pending request is retained; later frame requests cannot replace its destination. Escape or an
outside press cancels. Replacing/stopping/leaving the render clears the request. Only a trusted
parent Open activation opens the admitted frozen URL, using
`window.open(url,"_blank","noopener,noreferrer")` for a new tab. Open clears the request; there is no
automatic retry. A null return does not prove popup blocking, so the bar always offers Copy link
and says "If no tab opens, copy the link instead." Copy retains the bar. No destination is fetched
merely because a request or confirmation exists. Scripted location changes, forms and any missed
navigation retain the existing teardown and self-navigation limitation; sandbox/CSP are unchanged.

The parent derives the effective theme from its explicit root `data-theme` choice,
otherwise the current OS preference. Only user theme activation records a choice;
without one, OS changes remain live. Before author code runs, the bootstrap projects
the effective theme onto the renderer root as `data-theme="light"` or `"dark"`.
After binding, the parent sends the current value again to cover initialization races,
and sends subsequent changes over the existing port as exactly
`{type:"colab.render.theme", renderId, theme}`. The renderer accepts only the current
render ID and the two theme values. Theme changes update the same document without
source replacement or loss of interactive state. Renderer release/teardown removes
the parent theme subscription; author messages cannot choose the parent theme.

**Visible band (#6090).** A window-scrolled frame is as tall as its page, so its own viewport is the
whole page. While the frame is bound and not scrolling itself, the parent sends the part of it the
reader sees over the same port as exactly `{type:"colab.render.viewport", renderId, top, height, width}`:
whole CSS pixels in the frame's own coordinates, from under the trusted header to above the trusted
chrome at the bottom of the window (the Chat FAB group, from its measured box), clamped to the frame.
It is sent after binding and on scroll, resize and frame-height changes, at most once per animation
frame, only when it changed, and only while some of the frame is visible (`height` and `width` above
zero). The renderer accepts only the current render ID, integers from 0 to 1,000,000, a positive
height and width, a width within its own width and a band within its own height; anything else is
ignored. It sets `data-tmt-ui-viewport` and `--tmt-ui-viewport-top` / `--tmt-ui-viewport-height` (px)
on its root and dispatches `tmt-ui-viewport` on the document; a `colab.render.layout` switch to frame
scrolling removes them. The frame's own style fits page-level design-system modals, sheets, drawers
and their scrims to that band, and their layer geometry reads it; it also bounds the window-high
sizes of page-level parts in flow (the block sheet menu, the shell) by the band, since against the
frame's own viewport they grow with the page. A nested design-system stage keeps its own box. The message is cosmetic and grants nothing. It does tell author script where the reader
has scrolled, which is acceptable because the frame has no network.

**Reading place (#8816).** Opening or closing a panel or outline beside a window-scrolled frame changes
the frame's width, and the text above the reader wraps again. Before it changes the width, the parent
sends exactly `{type:"colab.render.measure", renderId, width}` over the private channel. The renderer
lays the page out at that width without painting it and answers with exactly
`{type:"colab.render.reflow", renderId, by, width}`: how many whole pixels the line at the top of the
visible band goes, from -1,000,000 to 1,000,000. The parent then changes the width and scrolls the
window by it in one step, or changes the width after 100 milliseconds without an answer. The renderer
sends the same message after a resize that moved the line further. The parent accepts one answer
before the new width and one after it, only within one second of a panel change it made itself, for
the current render ID and that width, and while the window stands where it left it. Any other message
is ignored. The value is cosmetic and grants nothing.

Author CSS must use the explicit root `data-theme` selectors to follow Colab's choice;
the bundled skill's starter includes them and matching `color-scheme` declarations.
CSS keyed only on `prefers-color-scheme` continues to follow the OS. This cosmetic
projection does not rewrite source, inject palettes, force author backgrounds or
change the existing white canvas for unstyled pages. Author code may tamper with it;
it grants no capability or truth about the page.

The cards the parent draws over the page take the scheme the page paints, not the app's (#4081).
The renderer measures the document's own canvas colour (the root's background, else the body's)
over the white frame canvas and sends the parent exactly
`{type:"colab.render.scheme", renderId, scheme}` with `scheme` one of `light` or `dark` (relative
luminance under 0.179). A page that paints no background is the white frame canvas, so it is
`light` in either theme. It sends the first value at the document's `load`, and again only when
the value changes, as the page repaints itself, the theme changes or the OS preference changes.
The parent accepts only the current render ID and those two values and scopes the cards to the
light or dark tokens; until the first value they keep the app theme. The value is cosmetic:
author code may send it, and it grants no capability.

A `column` or `full` layout makes Colab own the page frame. Before author code runs, the
bootstrap sets `data-colab-layout` on the renderer root and adds the stylesheet generated
from the app's `src/page-frame.css` in a CSS layer declared ahead of every author style.
The top-level blocks, the element children of `<body>` that the frame did not add itself,
share one centred column of `min(1280px, 100% - 32px)`; `<body>` is a flex column with a
16 px gap, 8 px above a block marked `data-gap="tight"` and 40 px above `"loose"`, and a
block marked `data-width="full"` runs edge to edge, over the marker lane below, with its text
padded onto the column.
An author's width, `max-width`, margin and the block gap, also with `!important` in a
stylesheet, do not apply to those blocks or to `<body>`'s own inline margin and padding;
colours, type and the layout inside a block stay free. An inline `style` attribute
with `!important` still wins: the frame is a cosmetic projection like the theme and author
code may tamper with it. A `column` or `full` page, and a page in a reader, also reserves the marker lane in
that stylesheet: `<html>` gets a 28 px `padding-inline-end` (`--colab-lane`) from the first
paint, so a comment's marker never stands on text and the first thread moves none; the
column above is the width left of the lane. A mounted page of any other layout is a sheet (#9003): its frame
binds with `sheet: true`, sets `data-colab-sheet` on the renderer root, has no lane and draws no markers, so
the page's own background reaches every edge. The parent draws its markers beside the frame, from the
passage rectangles in the admitted `colab.render.anchors` message, and keeps the same space at both sides
from the first paint. On a phone the frame has the full width and the markers lie at its
edge: a page whose words reach that edge keeps the 28 px lane, with or without comments. A sheet that
scrolls inside its frame draws its own markers. A mockup's frame binds with `inlinePreview: true`
and uses the whole width of its stage, with no lane; an Auto stage's also binds with
`mockupFit: true`, and the frame lays its page out at its natural width, centred, giving a root
that would collapse there the whole width (#7244). Its `colab.render.height` messages also carry
`width`: the narrowest width the page fits in, its body's min-content width with its margins. The
parent admits it only from a frame it bound with `mockupFit`, at most 4096. Any frame draws a `data-tmt-ds-scope` element that
measures no height while it holds something with `container-type: inline-size`, so it hugs its
content. `canvas`, `freeform` and an absent layout set
nothing else: no `data-colab-layout` and no column. The frame's own spacers are not blocks, and the parent draws its bands
and question lines on the same column. The layout is the page's verified `meta.layout`; the
browser binds the frame from the live view, so a change that arrives without a new source
(a `tmt page layout` from the CLI or another device) reframes the open page.

Every page frame, whatever its layout, also carries the product's design system (#5057): in a
`<style>` of its own, written before the highlight sheet, the leaf's generated `static.css` (the
`tmt-ui-*` classes and their tokens, which follow the frame's `data-theme`) and the page host profile
(`src/page-host.css`, the host metrics those classes read) in the layer `tmt-ui`, after the layer order
`colab-frame, tmt-starter, tmt-ui`; an author's unlayered CSS beats all three. The sheet is inlined
into `renderer.html` by `scripts/generate-renderer-style.mjs`, which fails when it grows past 120,000
bytes. The layer `colab-frame`, the lowest, also holds the paper and ink of a page that uses the design
system (`src/page-base.css`): when the page's source contains, ignoring ASCII case, `tmt-ui-`,
`<tmt-icon` or `tmt-starter`, the bootstrap writes `data-colab-design` on the root, and then `body`
takes `--tmt-ui-surface-paper` and `--tmt-ui-color-text` and a link takes `--tmt-ui-color-accent`, from
the tokens of the frame's `data-theme`, so components with no fill of their own (a table, a field) keep
their ink on their paper in either theme. The rule is on `body`, not `html`, so an author's `body`
background still fills the canvas, and the starter's layer and an author's CSS both win; an author who
paints only one of paper and ink paints the other. The same pages take the scheme they paint, not the
viewer's: the frame's paint measurement (the one behind the parent's card scheme, #4081) also writes
`data-colab-scheme` (`light` or `dark`) on the root, and the design tokens and the frame's annotation
roles follow it, so a page that paints its own light body under a dark viewer gets light components on it;
a page that paints nothing is painted by the frame and measures as the viewer's scheme. The
frame's annotation fallback roles sit in `colab-frame`, below a pinned design system's token roles;
the fallback still supplies them on ordinary pages. A tmt GUI pin uses palette B in that frame.
Each measurement drops the root's own `data-colab-scheme` first, so it reads the page under the tokens of
`data-theme`, and a page the frame paints follows a change of theme in either direction. Any other page
keeps the white canvas in both themes (#2267, #4081).
The same bootstrap defines the `tmt-icon` element: `name` names one of the Lucide icons the page
runtime lists (lowercase kebab-case), drawn as inline SVG at 16 px with stroke 1.75 and square caps,
decorative unless `label` is set; a name it does not have draws nothing. No network, script authority or
sandbox rule changes. `tmt page check` reports a `tmt-ui-*` class and a `tmt-icon` name the frame does not
have (`unknown-ui-class`, `unknown-icon`, in the table below).

Colab's own page elements (`tmt-icon`, `tmt-slot`, `tmt-question`, `tmt-questions`, `tmt-review`,
`tmt-read`, `tmt-thread-ref`) belong to no design system. Their one list is
[`vectors/page-elements-v1.json`](vectors/page-elements-v1.json); the design-system page check skips
exactly those tags on a page that pins a system.

For a fixed look, author CSS uses an unconditional palette and `color-scheme`,
without theme-attribute or OS-media palette overrides. The bootstrap overwrites an
author-pinned `<html data-theme>` with Colab's effective theme; the attribute is
not an opt-out. Explicit author CSS colours/backgrounds still determine the page.

The initial window handshake carries renderId and transfers a MessagePort;
accept its reply only with `event.source === frame.contentWindow` and matching
renderId. Highlight requests/results use that bound port; selections use the
bound window channel. Port events do not have the window-source predicate. Close it on rerender/teardown and discard stale
messages. Allow only bounded selection/rectangle/anchor-result/outline inbound,
known-thread view actions and narrow highlight/scroll/outline-jump/theme outbound. No secrets, signing/send capabilities or bridge actions cross it.
A frame may push the cosmetic `colab.render.outline` on that port, with exactly `renderId`, a
monotonically increasing safe-integer `snapshot`, and `entries` in document order. At most 200
rendered h2/h3 headings outside `tmt-question` are reported; each entry has exactly `level` (2 or
3), nonempty `text` (at most 256 Unicode code points and 1,024 UTF-8 bytes), and finite `top` in
frame viewport coordinates (absolute value at most 1,000,000). Parent admits only the current
render and a newer valid snapshot, renders its untrusted text as text rather than HTML, and drops
the snapshot on teardown. It may send exactly `colab.render.outline-jump`, `renderId`, `snapshot`,
and a nonnegative in-range integer `index`; the frame ignores a stale snapshot or missing heading.
The resulting scroll is cosmetic and uses the current frame and trusted header inset. These claims
carry no page, navigation, send or signing authority.
A trusted plain click or tap inside a current resolved highlight requests the same
known-thread view action as its keyboard-reachable marker. The shortest matching quote
wins, with stable thread-ID ordering for equal lengths. Hover uses a pointer-inert outline.
Drag/text selection, long presses, modified or synthetic clicks and editing targets do not
open a thread. Selection mode gives an existing highlight precedence over creating a new
annotation. Replacement clears resolved geometry; the parent still checks the current
render/request and known thread ID. Neither highlighting nor opening publishes or sends.

Interactive page scripts can intercept the port and forge a schema-valid quote;
port possession does not prove selection truth. Frame data is untrusted text,
never HTML in parent UI. A selection cannot silently
change the preview or sign anything.

A structured-page discussion anchor may instead be `{block,quote?}`, where `block` is a
canonical generated UUID and optional `quote` is a TextQuoteSelector. The trusted page resolves
it only against that page's admitted block tree. A missing or deleted block leaves an orphaned
thread in Discussion with no marker; it is never retargeted by matching text. A block's marker
remains on that block when its text changes; the optional quote is context, not a placement test.
An HTML page refuses creating block anchors but reads existing ones as orphaned threads, including
after a structured page is reverted. A block reference is cosmetic placement, never authority. The decoder admits only
these exact fields; an explicit null quote is invalid. `vectors/discussion-v1.json`
(`blockAnchorCases`) pins browser/native admission.
The structured editor opens the whole-block composer from the grip menu or the Comment
button. Selecting text offers Annotate. Block pages have no Selection mode or C shortcut.
These comment actions require an admitted discussion binding.

Quote anchors use the W3C Web Annotation TextQuoteSelector fields
[`exact`, `prefix`, `suffix`](https://www.w3.org/TR/annotation-model/#text-quote-selector).
The trusted bootstrap installs selection capture and cosmetic resolution before
author HTML. Both walk rendered text in document order, exclude head,
script/style/template/noscript and hidden descendants, collapse Unicode whitespace
to one ASCII space and trim outer spaces. Entity decoding and repaired markup are
the browser DOM's behavior; offsets are Unicode code points with UTF-16 range maps.
There is no source parser or Yjs relative-position binding. CSS visibility and
script-mutated DOM may change cosmetic feedback; neither selection nor successful
highlight proves source truth or authority.

Bound window selection messages to the current frame and renderId. Selection adds
`selector:null` or the bounded quote/context fields to `type`, `renderId`, `text`,
plus an optional `rect:{x,y,width,height}` in frame viewport coordinates. Its four
numbers must be finite, at most 1,000,000 in absolute value, with nonnegative
width/height. The parent clamps this cosmetic rectangle to the frame and visible
window when positioning its Annotate control and input popover; it never treats geometry as authority.
The bootstrap hides the affordance while a pointer drag or keyboard selection is in
progress and captures after release (coalescing other selection changes at the next
animation frame). Its rectangle follows the selection's focus end, including backward
selections; layout updates refresh only completed selections. Legacy text-only messages
supply no anchor. In a rendered HTML page, unmodified, non-repeating C annotates an existing
completed selection while mode is off; otherwise it toggles parent-owned selection mode. It stays outside
input/textarea/select/contenteditable/textbox targets, with all modifiers, handled-event,
IME and keyCode 229 guards. The frame requests only `type:"colab.render.toggle-selection",renderId`;
the parent enables it only for the admitted comment surface. Its bound port projection is
exactly `type:"colab.render.selection-mode",renderId,enabled` (boolean). Once an annotation's send
records its thread, the parent sends `type:"colab.render.clear-selection",renderId`: the frame
removes its text selection and reports none, so the passage shows only as the thread's mark (#6725).
The same port carries
`type:"colab.render.template-rules",renderId,show` (boolean) for a template's rule tags, sent after
each mount and `show:false` when the page is archived, loses metadata authority or stops being a
template ([Templates in the browser](#templates-in-the-browser-5076-5077)); equally cosmetic. Mode is cosmetic:
one hover outline, a completed text selection or a text-bearing click captured through
the same bounded quote owner opens the existing anchored discussion. A click inside an
element marked `data-ds-example` (a design-system example, #5866) targets that whole element,
so its quote is the example's own text; the anchor stays a text quote. Two examples with the
same text on one page would quote alike, so Design writes each example's `<component>:<id>` as a
visible label line inside its root. Textless clicks
show a temporary polite hint and create nothing. Starting a comment keeps selection mode as it
was (#6725): Escape closes the comment's window first and leaves the mode only on a later press,
so picking another HTML element needs no toggle each time. Each mode projection clears the
renderer's completed-selection gesture marker; the parent remains the sole mode owner.
Source replacement reprojects mode; page changes reset it. Readers have no toggle. Toggling never prepares or sends an Ask.
Escape consumes one level: a nested menu or mention list, then the active window or drawer (Chat closes even during a send, keeping its draft and the send, and a failure before recording after closing stays in Chat, counted with Chat's unconfirmed messages on its rail button, and reopening Chat shows its failed row, draft and files (#7544); Discussion closes without losing its draft, while an in-flight send or status change holds the panel), then the anchored window (draft retained; a pending send keeps running; a failure before recording after closing, whether a first comment or reply, is named in the shell's notices row, whose Open action restores that same window with its failed row, draft and files), then selection mode. A failed first comment also reopens on the same quote. Editing a failed row, deliberately clearing its text and closing releases the retained failure and alert; Send's automatically cleared field never discards it. The frame sends only `type:"colab.render.key",renderId,key` with the closed key set `Escape|@`, a current-render cosmetic notification to the same parent ladder; it grants no write authority. A separate seven-key `K` branch carries only `type`, `renderId`, `key`, and boolean `ctrlKey`, `metaKey`, `altKey`, `shiftKey`; the parent requires the current ready frame, exact keys and platform modifier with Alt/Shift false, and may only open its inert quick switcher. This key request cannot choose a page, navigate, close another overlay or send; selection requires a trusted parent action. Page-link requests have only the bounded activation/confirmation exception above. Outside the composer, the C editing/IME/repeat/modifier guards apply to Escape too. The bottom-right toggle stays at its content inset; horizontally overlapping anchored windows fit above its reserved strip instead of moving it into the header.
Alt+Enter still explicitly requests the annotation view with exactly
`type:"colab.render.annotate",renderId`; it cannot send. A trusted parent action captures
the quote. Page-wide comments have null anchors.
After the reader's own wheel, touch, key or pointer press inside it, the frame sends exactly
`type:"colab.render.input",renderId`, at most once every 250 ms: a cosmetic notice that ends the
parent's anchor reveal, so a reader scrolling a growing page is never moved back. It grants nothing.
After a plain press in the content (trusted, primary button, no modifier, not moved, under 500 ms,
the selection still collapsed, on no highlight, badge, reference chip or editing target, outside
selection mode), the frame sends exactly `type:"colab.render.content-click",renderId` (#7266). The
parent admits it only from the bound frame's window with the current `renderId`, with exactly those
two keys, while that render is bound; anything else is ignored. Page content can send it too, so it
is cosmetic: its only effect is to close an open saved annotation window, as a press on the page
around the frame does, keeping its unsent draft for the thread. A press that starts or extends a
selection sends nothing. It grants nothing.

The parent highlight request on the bound MessagePort contains exactly
`type:"colab.render.highlight"`, `renderId`, `requestId`, `anchors`, `threadCount`, `draft`,
`quiet` and `unsent`. `anchors` entries are exactly `{id,selector,ordinal}`; `draft` is the unsaved composer's
quote or `null`; `quiet` is `null` or exactly `{id,selector}`: the resolved thread whose
Discussion view is open, whose ID is not in `anchors` (#4931). The frame draws `quiet`'s passage
(see below) and reports its ID in `resolved` and its offset in `positions` like an anchor's, so the
parent can scroll to it; it is no marker, hover target or selection, and an ID or quote that is
not valid refuses the whole request as any other invalid field does. Comment bodies, reply text and discussion display labels
MUST NOT enter the author-code frame; the parent reconstructs these narrow objects
instead of forwarding caller records. Results contain `type:"colab.render.anchors"`, `renderId`,
`requestId`, `resolved` IDs, optional `positions:[{id,top}]` and optional `limited:true`; top is finite,
nonnegative and at most 1,000,000. Position IDs must be unique resolved IDs. The parent admits only unique IDs from its
current request; stale frame/request results cannot change current feedback.
`unsent` contains at most 64 entries, each exactly `{selector,state}` with the same quote
validation as `draft` and state exactly `sending` or `failed`. The parent projects only first
comments with no recorded thread, failed first then oldest creation order; the paint cap does
not discard sends or limit the page's failure notices. Recording the first comment removes its
unsent paint even while delivery continues; Retry changes failed to sending, and discard or
leaving the page clears it. The frame resolves these quotes within the existing bounded batch
and draws only a waiting or danger underline, using `color-waiting` or the existing danger treatment `color-blocked`, and the rule-width
token. Missing or ambiguous quotes detach. Unsent passages have no ordinal, marker, hover target,
selection, navigation or report-back: they never enter resolved IDs or position feedback. CSS
Highlights and the pointer-inert fallback leave authored text and layout unchanged. The page's
failure notice remains the primary signal; the underline only locates the passage.
Batches are at most 1,000 anchors and 256 KiB UTF-8, including all unsent entries. Collection is bounded to 20,000
text nodes and 256 Ki code points; matching considers at most 64 candidates per anchor, and an anchor
with more is ambiguous. One pass collects and matches in slices of 40 ms with a pause of 40 ms after
each, for at most 1 s of work, and draws after its last slice (#8157): until then the marks of the pass
before it stay. A new request or source stops a running pass; a mutation or resize waits for its end. A
pass that meets a limit draws what it found and adds `limited:true` to its result, and the thread then
says that the page was too large to look the text up, never that the text changed. Missing, changed or
ambiguous matches detach. The same pass, over the same text, first finds question, review and reading
headings and their threads, then the anchors above, then edit-lock passages (#8172). Its
`colab.render.questions` result also has `limited:true` when the pass met a limit before all headings were
done: a question without its heading then says why its answer cannot be sent, and a review or reading shows
that it was not looked up in place of its state and actions. An edit lock without its passage keeps its chip
at page level. A unique exact quote must match every supplied prefix/suffix.
There is no fuzzy automatic attachment. DOM mutations trigger bounded debounced
resolution; replacement/navigation/disposal closes ports, observers and highlights.

CSS Highlights, or pointer-inert range overlays when unavailable, leave author text
nodes intact. Resolved ranges keep a light accent tint (14 %) and a 1 px underline (45 %),
and under the pointer a stronger tint (20 %) and a 2 px underline, each drawn unbroken under descenders (`text-decoration-skip-ink:
none` on the highlight, which the page root's value does not reach), and a number marker, a 16 px circle in a 24 px target, in
the frame's right marker lane, centred on the line the passage ends on, so it covers no text
and moves none. On a `column` or `full` page the marker stands 4 px after the end of the
column, beside the text it belongs to; on any other page, whose content spans the frame, at the
frame's edge. Markers whose lines are closer than one target share one `+n` marker, a pill 16 px
tall and at least 16 px wide with 4 px inside each end, in the same 24 px target. Hover
shows the bounded quoted text. Comment first-line tooltips stay in parent chrome. A marker posts exactly `type:"colab.render.open-thread"`,
`renderId`, `requestId`, `id` on the bound port; the parent accepts only a known ID in
its current highlight request and opens that thread's Discussion view in the Comments panel. A `+n` marker
posts exactly `type:"colab.render.open-list"`, `renderId`, `requestId`, and one current grouped
thread `id`; the parent admits only a known ID in the current highlight request and opens Comments
(closing an open annotation window). The ID identifies the opener for focus, not the selected
Discussion: the parent retains its selection or chooses the first matching thread from its verified
filter sequence. On closing a Discussion opened by a marker, the parent can request focus with
exactly `type:"colab.render.focus-thread"`, `renderId`, `requestId` and a known `id`; the frame
accepts only the current render/request and an ID in its current highlight batch, and focuses its
current individual or grouped marker when present. Duplicate requests for that ID before the
next trusted marker or passage activation are ignored. A missing, detached, changed or stale
marker is a no-op. This cosmetic focus restoration cannot publish, sign or send. Forging either view-only
action cannot publish, sign or send. The passage of the thread whose anchored window or Discussion view is open
takes a selected look: the deepest tint (28 %) and a solid 2 px underline in the accent
(`color.annotation-rule-selected`), above the hover look, and its
lane marker, or the `+n` pill that holds it, wears a 2 px ring in the same colour, 2 px outside the
circle and inside the 24 px target, so the lane names the open thread even when its passage is off
screen; both return to rest when the window closes or another thread opens; a window for a new quote and a page without a
selection draw nothing extra. A resolved thread has no marker or tint; while its Discussion view is open its
passage (`quiet`) wears a 1 px dashed underline (45 %) and nothing else. The parent selects it with
exactly `type:"colab.render.select"`, `renderId`, `requestId` and `id`, where `id` is a thread ID
of its current highlight request or `null`; the frame accepts only the current render and request
and an ID its request holds, refuses any other value and key set, keeps the selection across a new
request (the parent sends it again with each) and paints nothing for an ID that does not resolve.
It carries no discussion content and draws only; it cannot publish, sign or send. Resize and DOM changes re-resolve positions;
thread-list navigation scrolls the window to the reported anchor offset (the bounded
viewport-coupled fallback scrolls inside its frame). Author scripts can tamper with these APIs, DOM or cosmetic results;
the parent sends bounded quote/tooltip data, never full records, keys or application capability through the channel.
Detached threads retain their quote and require a fresh selection plus explicit
parent confirmation to reattach. Re-resolve against every fresh render and epoch;
absent own history is never recreated automatically.

Structured documents reserve one 28 px comment lane at their inline end from first paint. A
24 px target starts 4 px beyond the text measure. Hover, publishing and resolving a comment
leave every row's text measure unchanged. A structured marker follows the first rendered line
of its exact quote within the anchored block. Whole-block comments and missing or ambiguous quote
matches use the block start. Targets that would overlap are spaced down the lane, and the desktop
Comment action uses the first available target position. On phones, readers with comment
permission and no edit permission can use the block Comment action directly in the lane.

### Structured pages (#6004)

A structured page keeps its content as blocks, not authored HTML. Each addition to this section
lands with the code that implements it; nothing below describes behavior that is not shipped.

#### Roots and creation

A page of blocks has `meta.pageType = "blocks"`, an `html` text and the content root `blocks`, a
`Y.Map` from block ID to block. A new page's `html` is empty. A page converted in place keeps its
old HTML there as a frozen legacy source: it is never rendered, `tmt page write` and `tmt page patch`
refuse the page, structured edits leave it byte for byte, and a new epoch baseline carries it
over unchanged; it counts toward the page limits as it did before. The root exists only on a page
of blocks, which holds none until its first block (an absent root reads as `{}`); a `blocks` root
on any other page is refused by every fold, with one exception: a page reverted to HTML has no
`pageType` and keeps the root a revert can only empty, never drop (a Yjs root type persists), and
it is admitted while it holds no block and is not part of the projection (a new epoch baseline
leaves it out). A dashboard has no HTML and no such root. Ordinary pages and
dashboards keep `{html, meta}`.

A page of blocks keeps the metadata of an ordinary page under the same schemas: `meta.title`,
`creator`, `questions`, `pageState`, `work` ([Work](#work-4050)), `resources`, `attachments`, `fromTemplate`,
and the creation fields. It never has `meta.template` (it cannot be a template) or `meta.layout`
and `meta.layoutReason` (the app draws its blocks). It alone may have `meta.convertedAt`, the
time in milliseconds it was converted in place from HTML (set with the conversion, removed with a
revert). Its presence marks retained legacy source even when the source is empty; new blocks pages
do not have it, and every other page is refused one. A new epoch baseline keeps all of them.
When conversion removes a chosen layout, `meta.legacyLayout` retains exactly `{layout,
layoutReason?}` under the same validation as the original layout. It is allowed only with
`convertedAt` on a page of blocks; a new epoch retains it and revert restores the two original
fields and removes `legacyLayout`. A page whose original layout was freeform has no such field.
Question registry entries created by blocks remain in the registry after revert. The vectors
[`blocks-page-v1.json`](vectors/blocks-page-v1.json) pin each rule, the legacy `html` included,
and run through the isolated decoder and the browser fold's Worker alike.

`tmt page create` creates an empty page of blocks by default; `--html` selects an HTML page.

`tmt page write` and `tmt page patch` on a page of blocks, and `tmt page block` on any other page, are
refused with the typed codes `COLAB_STRUCTURED_PAGE` and `COLAB_NOT_STRUCTURED`.

#### Blocks

A block is a nested `Y.Map` under its ID (a generated page ID the caller picks) with exactly the keys
below; any other key, type or shape is refused.

| Key       | Value                                                                                                                                                            |
| --------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `type`    | One of the types below, or the internal `row`. Changes by [retype](#retype-6742) or through a paragraph Markdown marker (#7104)                                  |
| `parent`  | `root` or the ID of a `card`; a card never holds a card; a `row`'s parent is its table                                                                           |
| `pos`     | Fractional sort key: 1 to 64 characters of `0-9A-Za-z`, never ending in `0`; siblings order by `(pos, id)`, so two writers that pick one key keep a stable order |
| `props`   | Nested `Y.Map` of plain values; only the keys of the type's schema                                                                                               |
| `text`    | `Y.Text` on the types that have text; marks are `Y.Text` attributes (below)                                                                                      |
| `cells`   | On a `row` only: `Y.Map` from column ID to a `Y.Text`                                                                                                            |
| `deleted` | Tombstone: the integer UTC milliseconds of the delete; absent while the block is live                                                                            |

A deleted block, with everything under it, is hidden; its descendants keep their own state and come
back with it on `restore`. Hidden to-dos and questions count nowhere, and `block ls --all` and
`block get` mark a descendant with `hidden: true`.

| Type          | Text  | Props (all optional unless noted)                                                                                                                                                                                                      |
| ------------- | ----- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `paragraph`   | rich  | `tone` `default\|muted`                                                                                                                                                                                                                |
| `quote`       | rich  | None. Drawn as a quoted passage.                                                                                                                                                                                                       |
| `divider`     | none  | None. Drawn as a horizontal rule.                                                                                                                                                                                                      |
| `heading`     | rich  | `level` 2 or 3, `progress` `off` (absent: its section counts automatically, #6619; a stored `done` counts nothing, #6997), `topic` (H2 only, #7243)                                                                                    |
| `list`        | rich  | `style` `bullet\|number`, `indent` 0-2                                                                                                                                                                                                 |
| `todo`        | rich  | `checked`, `assignee` (128 bytes), `due` (`YYYY-MM-DD`), `thread` (the comment thread whose Ask made it, #6474), `indent` 0-2                                                                                                          |
| `table`       | none  | `label`, `columns` (at most 32 of `{id, name, width?, hideNarrow?}`; column IDs are stable), `header`, `density` `roomy\|compact`                                                                                                      |
| `card`        | none  | `variant` `card\|section`, `title`, `meta`, `collapsible`, `collapsed`                                                                                                                                                                 |
| `question`    | plain | `kind` `single\|multiple\|short`, `description` (see [question description](#question-description-7436)), `agent` (ignored for routing), `choices` (at most 20), `other`, `otherMax`, `state` `waiting\|answered\|dismissed`, `answer` |
| `callout`     | rich  | `tone` `working\|waiting\|review\|blocked`, `label`, `heading`                                                                                                                                                                         |
| `code`        | plain | `language`, `filename`                                                                                                                                                                                                                 |
| `image`       | none  | `images` (at most 100 of `{src, alt?, caption?, tag?, filename?, status?}`), `files`, `layout` `carousel\|grid\|single`, `size` `s\|m\|l`, `variant`                                                                                   |
| `mockup`      | none  | `markup` (64 KiB) or `screens` (one of the two), `layout` `carousel\|grid\|single`, `system`, `lock`, `preset` `auto\|390\|1440\|custom`, `width`, `theme` `light\|dark\|both`, `height` (reserve), `toolbarLabels`                    |
| `work-bundle` | none  | `page` (required page ID), `number`, `work`, `editable`, `tickets` (at most 20, `https://github.com/` links only)                                                                                                                      |
| `page-view`   | none  | `label`, `rows` (at most 200, 24 KiB), `filters`, `columns`, `sort` `updated\|title`, `limit` 1-200, `groupBy`, `state`, `density`, `selected`, `selectable`                                                                           |
| `chart`       | none  | `kind` (required) `bar\|stacked-bar\|meter`, `title` (required, 128 bytes), `categories` (required), `series` (required), `max`, `decimals` 0-3                                                                                        |
| `diagram`     | plain | `title` (128 bytes)                                                                                                                                                                                                                    |

A `chart` (#6746) is data only; the page draws it with the design system's chart, so no block carries
markup or script for it. `categories` is 1 to 60 non-empty labels of at most 64 bytes. `series` is 1 to
8 of `{name, values}`: a non-empty name of at most 64 bytes and exactly one value per category, each a
whole number from 0 to 2^53 − 1 or `null`, which is no value: no bar is drawn and it never reads as
zero. A value is shown divided by 10 to the power of `decimals` (0 when absent), with that many places,
on the axis, in the tip, the bar labels, the data table and the export alike: 62.5 is stored as `625`
with `decimals: 1`. A `bar` or a `meter` has exactly one series. `max` (a whole number from 1, in the
values' units) is the top of the axis, or a meter's whole, 100 when absent; a meter row writes its
percent of it with the same places, after the series name ("Left 55%"). A `bar` writes each value above
its bar where it fits. The export writes a chart as its data, a `<figure data-chart>` whose table has a
row per series, each value with exactly `decimals` places (`60.0`), and `—` for no value.

A `mockup` (#7244) draws in a card with an always-visible toolbar. It opens at `preset`, `auto` when
absent: Auto draws the markup at its natural width, centred in the column, and a flex, grid or table
root, or one that measures nothing wide, takes the whole width instead of collapsing. Markup whose
narrowest width (its min-content width) is wider than the column is laid out at that width and scaled
down to fit, its aspect kept: Auto never clips. `390`, `1440` and
`custom` (with `width`) draw a stage of that width, scaled down to the column. Every stage is as tall as
its content. A stored `height` only reserves that much space until the stage first draws, so a page
whose stored heights match its mockups does not move as they draw; it never sizes a drawn stage, and
viewing a page never writes it. `theme` paints the stage `light` or
`dark`, or draws one of each (`both`), side by side when each keeps 11/14 of its size (an Auto stage
320 px) and Light above Dark otherwise; absent follows the viewer. Built-in `tmt-gui` markup that
reads no `--tmt-ui-*` token, uses no `tmt-ui-` tag or class, and has no Tailwind class that follows the
theme (a `dark:` variant or a paint-role utility such as `bg-paper` or `text-text`, #7828) paints its own colours: it draws once,
and Light, Dark and Both are off, each described by the reason. A space system's markup always offers
them, since its names are known only to its bundle. `toolbarLabels` is the toolbar's words in the
page's language, one comma list in the order Auto, Light, Dark, Both, Full screen, Close full screen,
Mockup settings (the toolbar's name), This mockup sets its own colours: all eight or none, so any
other count keeps English. The toolbar changes only the viewer's view and
never writes the page.

Before a stage first draws (#7449) it reserves the height it drew last in this browser, kept in local
storage as a number only, under a one-way hash of the block, its screen, stage, size and theme (the 500
most recent; a value outside 16 to 8192 px is ignored), else the height the markup declares on its first
`data-tmt-ds-scope` element's `style`, else a stored `height`, else a first guess of 240 px. The leaf's busy mark sits centred in that box
until the frame draws, then the frame fades in. Full screen lifts the same block into the top layer: the
frames it holds keep their pages and are not bound again, the rest of the page takes no input, and Escape,
in the toolbar or in a frame, or Close full screen ends it. A size or theme change also goes into the open
frames.

A mockup holds several screens (#7449) in `screens` instead of `markup`: one to eight
`{markup, label?, preset?, width?, theme?}`, each with the rules of a one-markup block's same-named
props. The props cap of 72 KiB covers them all. Omitted `layout`, `single` and existing
`carousel` values show one full-width screen at a time. Previous and Next stop at the ends.
A screen draws its frame when first shown and keeps it. The reader can expand a truncated label.
The stored layout stays unchanged. With `grid`, tiles sit two to a row while each keeps 280 px and draw as they
come near the viewport. The toolbar's size and theme change the screen shown; tiles keep their own
settings and each tile opens full screen on itself. Full screen shows one screen at a time and moves
between them with Previous, Next and the arrow keys.

A mockup's markup, and each screen's (#8036), shows the page's own attachments as the page does: its
frame reads `<img src="colab-attachment:…">` through the page's verified list and binding, with the
page's readiness gate and limits, and the [block attachment rules](#attachments-on-a-page-of-blocks)
count those references for admission and the sweep.

A `diagram` (#6746) holds its Mermaid source as plain text. The block stores any text, so typing through
a half-written source is never refused; the page draws a source only when its first line that is neither
blank nor a `%%` comment names one of five kinds: `flowchart` or `graph`, `sequenceDiagram`,
`stateDiagram` or `stateDiagram-v2`, `gantt`, and `classDiagram` or `classDiagram-v2`. It must be at
most 16 KiB of UTF-8 and carry no `%%{…}%%` directive (front matter fails the first-line rule). A
flowchart has at most 400 edges; a sequence or Gantt chart at most 400 lines that are neither blank nor
a comment, and a state or class diagram at most 300. The lines that restyle a diagram, link out or set
what the page sets are left out, each kind matched as its Mermaid lexer matches it: a flowchart's
`style`, `classDef`, `class`, `linkStyle` and `click`; a sequence's `link`, `links`, `properties` and
`details` (in any case); a state diagram's `classDef`, `class`, `style` and `click` (in any case); a
class diagram's `style`, `classDef`, `cssClass`, `click`, `link` and `callback`, while `class Name`
still declares a class; a Gantt chart's `click`, `tickInterval`, `todayMarker` and `excludes` (in any
case), since `excludes` makes Mermaid walk every task day by day. A node's `:::class` goes too, in every
kind but sequence. A left-out line stays as a blank one, and a Gantt chart gets `todayMarker off` after
its last line, so Mermaid's line numbers are the source's and a drawing never depends on today. A
sequence's `rect` and `box` keep their grouping in the design system's sheet, whatever colour they name.
Native block writes check each diagram source added or changed by the batch's final projection.
A refusal reports `COLAB_INPUT_INVALID` with a `findings` array. Each finding has the one-based
`operation` and source `line`, block `id`, reason `code`, `message`, and `limit` (null if absent).
The entire batch is refused before writing. `tmt page check` warns with the same reason codes and the
line of the diagram's HTML code element. These checks cover whether Colab can attempt a draw.
Mermaid checks actual syntax when the browser draws. Existing unsupported content stays editable.
On a failed draw, a person can open a diagnostic draft anchored to the block. It defaults to the
page's Owner when it is an agent, otherwise opens the agent picker with no recipient. The usual
trusted Send requires a visible, admitted recipient. A draw itself never creates or sends an Ask.

The design system draws every diagram alike. Anything else shows why, or Mermaid's line and message,
above the numbered source, and is never a blank. The browser draws a diagram with Mermaid 11.17.2,
loaded as one lazy chunk with all five kinds only when a page shows a diagram, in strict mode with SVG
text labels, in the page's theme. It then cleans the SVG again, keeping no script, link, image, foreign
HTML, `use`, event attribute, `href`, or `url()` or `@import` that reaches outside the diagram. Mermaid
11.17.2 is the last of its line: fixes land on 12.x first, so exposure rests on the five-kind input, the
16 KiB and line caps, strict mode, the absence of HTML labels and the second cleaning pass. Moving to
12.x needs its ELK layout kept out of the build, or a licence decision. The export writes a diagram as
its source, `<figure data-diagram>` with the title as `<figcaption>`, the source in `<pre><code
class="language-mermaid">` and the sentence "Open this page in Colab to see the diagram drawn.". A
drawing depends on the browser and the theme, and the export is the same bytes from every renderer.

Rich text carries the marks `bold`, `italic`, `code`, `strike` and `underline` (value `true`), `link`
(an `http://`, `https://` or `mailto:` target of at most 2048 bytes without whitespace), `agent` (a
label of at most 128 bytes without whitespace), `block` (a block ID on this page, or
`<pageId>/<blockId>` for a block on another page, both generated IDs), and `color` and `highlight`
(#7218), each one of the palette names `grey`, `brown`, `orange`, `yellow`, `green`, `blue`, `purple`,
`pink` and `red`, as `Y.Text` attributes and nothing else. A page never carries a colour value of its
own: a renderer draws a name from its design token (`browser.color.mark-<name>` for text,
`browser.surface.highlight-<name>` for a highlight) in the viewer's theme, and any other value (a hex or
CSS colour, another name, another case) is refused with the whole batch. An older binary refuses a page
that carries the four newer marks. Plain
text (`code`, `question`) carries no marks. Text holds no control character but line feed and tab.
A table row is a `row` block whose cells are rich text.

One rule covers every URL a block carries (`safe_url` in `blocks/text.rs`, `safeUrl` in `blocks.ts`, the
link mark's own check): at most 2048 bytes, one of the allowed schemes followed by something, no
control or whitespace character. A `link` mark and a file's `href` allow `http://`, `https://` and
`mailto:`; an image's `src` allows `https://` only (an image is fetched when its page opens). Both also
take `colab-attachment:` and a token, the grammar of an HTML page: 8 lowercase hex digits or a full
attachment ID. A `javascript:` or `data:` URL, a relative URL, a different case of a scheme and a URL
with a space are refused with the whole batch, so neither renderer ever writes one into `<img src>` or
`<a href>`. A work bundle's tickets stay `https://github.com/` links. `blocks-v1.json` holds the
refusals (`an image source …`, `a file link …`).

Autolinking (#7202) turns a bare URL into a `link` mark when its text is written. A URL is a token of
non-space, non-control characters that starts with lower-case `https://` or `http://`, after any
opening `(`, `[`, `<` or quote. Trailing `.,;:!?*>` and quotes, and a `)` or `]` without its opener in
the URL, stay out of it. It must pass the link mark's rule and overlap no `link` or `code` mark;
`mailto:` is not autolinked. `RichText::autolinks` (`blocks/text.rs`) and `autolinks` (`blocks.ts`)
implement it, and `blocks-v1.json` (`autolink`) holds the shared cases. An op with `autolink: true`
links each such URL that overlaps the text it wrote, with `format` steps in the same batch; the command
line sets it on every op that writes text unless the op says otherwise. The browser links a URL when a
space or Enter is typed right after it (the link is its own undo step) and the URLs in pasted text.
Stored text is not rewritten: an older bare URL is linked when an edit writes it again.

Inline Markdown (#7218) turns the Markdown a writer types into marks when its text is written:
`**bold**`, `*italic*` and `_italic_`, `~~strike~~`, `` `code` `` (its content literal) and
`[text](url)` when the URL passes the link mark's rule. Pandoc's bracketed span covers the marks
Markdown lacks: `[text]{.underline}`, `[text]{.color-<name>}` and `[text]{.highlight-<name>}`, with a
palette name, combinable as `[text]{.underline .color-red}`, each kind at most once; any other class
leaves the span literal. A delimiter run counts only at its exact length (one `*`, `_` or backtick, two
`*` or `~`) and a closer matches its opener's run. An opener is followed by a non-space and a closer is
preceded by one, `_` never opens or closes inside a word (`snake_case`, `__init__` stay literal),
content nests (`**a *b* c**`) and nothing crosses a line feed. A backslash before one of ``\ * _ ` ~ [ ]
{ } ( )`` keeps that character literal and is removed. Only a construct with a character in the text
the op wrote converts, and none with a character under a `code` mark, so literal asterisks in older
text stay. Its delimiters and escape backslashes are removed and its marks set, in scalar offsets.
`RichText::markdown` (`blocks/markdown.rs`) and `inlineMarkdown` (`block-markdown.ts`) implement it,
and `blocks-v1.json` (`markdown`) holds the shared cases. An op with `markdown: true` converts after
the merge, with `splice` steps that remove the delimiters (last first) and then `format` steps, in the
same batch; autolinking then runs on the written text where the conversion moved it. The command line
sets `markdown` on every op that writes text unless the op says otherwise (`--no-markdown`,
`"markdown": false`). The browser converts a construct when its closing delimiter is typed (the
conversion is its own undo step), the inline Markdown in pasted plain text (a pasted Markdown list keeps its own parser's bold, italic, code and links, and strike and spans in its items stay as typed), and a table cell's typing;
nothing converts in a plain block. A rendering (`blocks::html`, `renderBlocks`) writes `<s>`, `<u>`,
`<span data-color="<name>">` and `<mark data-highlight="<name>">`, and Colab's editorial layer draws
the names from the tokens.

A paragraph insert or text write with `markdown: true` also admits two structural markers (#7104).
A leading `> ` with nonblank content makes a rich-text `quote`. Its payload uses the same inline
rule and written offsets. A standalone `---` makes a text-free `divider`. The marker must overlap
text the op wrote after merge and must be outside code marks. Other block types, table cells and
escaped markers keep their structure. The CLI default and its opt-outs are the same as for inline
marks. A conversion preserves the block ID and its landed place. The text edit for a divider
replaces its block record as a unit, so changes to the old record by a concurrent writer do not
attach text to the divider.

#### Limits

| Bound                                               | Value                                           |
| --------------------------------------------------- | ----------------------------------------------- |
| Blocks, tombstones included                         | 2048                                            |
| `props` of a block                                  | 8 KiB (`mockup` 72, `image` and `page-view` 32) |
| Text of a block / of a table cell                   | 64 KiB / 4 KiB                                  |
| Cells of a row, rows of a table, columns of a table | 64, 512, 32                                     |
| The whole `blocks` value, canonical                 | 4 MiB                                           |
| A batch                                             | 8,192 ops and 4 MiB, as much as a page holds    |

An op that would pass a bound is refused as `COLAB_CAPACITY`. A large batch of edits is
applied once per text. One change takes 8,000 replacements over a full page, and about 500 whole texts of
1,000 characters, each rewritten to one that has little in common with it; send more in several batches.
A tab of a page in the page store sends a batch of any size within these bounds, see [a large
change](#a-tab-on-its-page). It sends 256 ops in a batch, and more as several batches in one change,
which have the bounds of one batch together. The page store is off by default. On a page without it, and
with files, a tab's batch has to fit in one UTF-8 JSON sync frame of 64 KiB and 256 ops, including the
base text, replacement, identifiers and any mark operations. Before it shows a paste, a split or an Undo
that cannot go out, or a paste that the page has no room for, the tab refuses it with its size or number
of ops, what fits and what works. A paste makes one block for each paragraph, list item or heading, as
many as the page has room for; one that is longer than a block goes on in the next paragraph, after its
last sentence end, else white space, before the limit; deleted blocks count, as they do for the serve. On a page without the page
store, one that cannot go out as blocks goes in as plain text in one block, if a block holds it, with a
notice.

No key waits for the save before it (#9308). Each change is drawn at once and goes out behind the ones on
their way, one after another, from the text that they leave. When 8 changes wait for their turn, a new one
goes out in the same batch as the last of them, up to 256 ops. A refused change comes back into the text it
was made from, in order, with all that was typed after it. What was made only on a block that was never
stored is not sent, and the person gets one notice. While the page reconnects, typed text is kept and any
other new change is refused with a notice; one that was made before that keeps its place and goes out after it.

Blocks that a batch inserts one after another between two siblings share the room between them, so their
`pos` stays short however many they are.

A batch of `tmt page block` is one signed update while that may hold it (256 KiB). A larger one is
written in several, all in one transaction, and so is what the page store writes back. The page is valid
after each of them: a new block is never cut, and a card or table comes before what is in it. A page in
the page store shows them as the one change they are. A tab without it may show the first of them for a
moment.

#### One batch entry

Every change to a page of blocks is one all-or-nothing batch `{ops:[...]}`, action `blocks.batch`
of the structured publisher. The browser save path (the `blocks` sync frame) and
`tmt page block` build it through the same function, validate it with the same
`blocks::ops::apply`, and write the same receipt and history entry. The isolated decoder replays the
normalized steps as granular Yjs edits and refuses a projection that differs from the validator's.
A batch carries no revision: ops address blocks by ID and merge into the current page, so two
writers' batches converge without a fence the caller supplies. The commit still rechecks the base
its preparation froze: a page that moved between the two refuses `COLAB_STALE_BASE` and writes
nothing. `tmt page block` then prepares the same ops again from a fresh snapshot, after a short
random pause and for at most 20 seconds, and only after that confirmed refusal, so agents that write
to one page at the same moment all succeed. An outcome in doubt is never
retried, and the refusal of the last attempt is the command's. The browser sends a batch refused
that way again as a new batch, at most 3 more times and inside its turn: a later batch of the
same tab waits until it settles, so a retry never lands behind a newer one. A batch that adds files
keeps its own recovery. After the last refusal the page says the change was not saved and offers
Retry; a batch whose outcome is in doubt is said to be, with no Retry.

A tab learns that its committed batch has reached it from the batch's position, not from the page
revision (#6735): a combine after the commit changes the revision but keeps the position as covered
history. The browser's page connection offers `colab-commit-position-v1` beside `colab-sync-v2` (the
two tokens and no others); the serve still answers exactly one `Sec-WebSocket-Protocol: colab-sync-v2`
line. A serve that saw the token adds `appliedThrough: {streamId, seq}` to a committed `blocksresult`:
the writer stream and final content sequence of the batch's publication, also on a replay; a
committed `savestatus` reply to that tab names it too, so a batch recovered after a lost reply
waits the same way. An
unchanged or refused batch, and every reply to a tab that did not offer the token, carry none, so a
bundle from before the token never sees the field. The batch is complete once the tab's objects hold
`streamId` at `seq` or later, from the verified update or from an admitted content checkpoint of the
same stream covering it, and its content is applied. A checkpoint notice alone does not complete it:
when the tab holds a notice covering the position and not the position itself, it reopens once so
catch-up admits that checkpoint, and if the caught-up view still does not hold it the batch is in
doubt. Without `appliedThrough` (an older serve) the tab waits for the reply's
revision as before. A batch that has not completed after 2 s, or waits behind one that has not, says
so in the page's status line until it does.

| Op                  | Shape                                                                                                                                                                                                                                        |
| ------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `insert`            | `{id, type, parent?, after?, props?, text?, autolink?, markdown?}`; `parent` defaults to `root`; `after` absent = last, `null` = first, else a child of `parent`; `row` is never insertable                                                  |
| `move`              | `{id, parent, after?}`: the subtree moves; the last move wins                                                                                                                                                                                |
| `props`             | `{id, set?: {key: value}, unset?: [key]}`: per key, checked against the type's schema                                                                                                                                                        |
| `text`              | `{id, cell?, autolink?, markdown?}` with one of `replace: {find, with, at?}`, `set` with `base` and optional `overlap` ([merge](#block-text-merge)), or `format: {from, to, mark, value}`                                                    |
| `delete`, `restore` | `{id}`; both are idempotent                                                                                                                                                                                                                  |
| `retype`            | `{id, type, props?, level?}`: a live block turns into another [retype type](#retype-6742) in place; `props` is the new type's complete props, else the shared ones stay and `level` sets a heading's                                         |
| `reask`             | `{id, text?, props?}`: an answered or handled question is [asked again](#asking-a-question-again-7452) in its block; `props` may hold `kind`, `choices`, `other`, `otherMax`, `description`                                                  |
| `table`             | `{id, action}` with `add-row`, `remove-row`, `set-cell` (`row`, `column`, `text`, optional `base` and `overlap`), `add-column`, `rename-column`, `move-column` or `remove-column`; `add-row` and `set-cell` take `autolink?` and `markdown?` |

In a text replacement, `find` must occur exactly once unless `at` is given. With `at`, the text
must match `find` at that zero-based Unicode code point offset in the current block or cell.

The receipt lists `ops` (`{op, id}` for each op) and `droppedHunks` (`{id, from, to, text}`; empty when
nothing overlapped). A batch with an attachment change also lists `attachments` (`{set, remove}`,
each a list of attachment IDs). Refusals are typed: `COLAB_BLOCK_NOT_FOUND` (an unknown or purged ID),
`COLAB_BLOCK_BAD_AFTER` (`after` is not a child of `parent`), `COLAB_BLOCK_TEXT_NOT_FOUND` and
`COLAB_BLOCK_TEXT_AMBIGUOUS` (`replace`), `COLAB_BLOCK_MARKUP` (a mockup's markup has page-check
findings), `COLAB_BLOCK_ATTACHMENT` ([attachments](#attachments-on-a-page-of-blocks)),
`COLAB_CAPACITY`, and `COLAB_INPUT_INVALID` for anything else.
The CLI's message names the operation by its number from 1, its block ID and the reason.

#### Question description (#7436)

A question block has a title and a description. The title is the block's text: the decision in one
line. `props.description` is the background drawn under it, above the choices: text, line
feeds allowed and kept, no other control character, at most 2000 UTF-8 bytes. The card draws it as
a Markdown subset (#7452), the comment parser's with blocks limited to paragraphs and bullet or
numbered lists: inline `code`, **strong**, _emphasis_ and `[text](link)` links, where a link opens as
a comment's does. A heading, fence, quote, rule, table, image or HTML stays the literal text written,
so plain text reads as before. The stored value, HTML export, `question ls` and the Ask are unchanged. The shape admits a
question without one, so questions made before the prop keep decoding, rendering and taking answers;
nothing migrates them. The batch validator requires it where a question is asked:

- `insert` of a question whose `text` is not blank needs a `description` that is not blank. An
  untitled insert (the browser's new block, which its editor fills in next) needs none.
- `props` may not set a blank `description`, nor unset one that is not blank.
- A question's title is at most 200 code points: `insert` refuses a longer one, and `text` refuses
  an edit that leaves it both over 200 and longer than it was. A longer title from before the limit
  stays and can be shortened.

Each is `COLAB_INPUT_INVALID` with a message that names the fix, and nothing is written. A `text`
op may still give a title to a question that has no description; that gap is accepted, and the
receipt names the block (below).

The description is not part of the asked form: the [form digest](#question-metadata-5052) keeps its
title, kind and choices only. Editing a description never reopens an answered question, never marks
an answer as given to an earlier version and never raises Needs you again. The answer comment, the
Ask sent to the agent, the Work Needs-you row and `question ls` carry the title, not the
description.

`question ls` adds `"description": "missing"` to the entry of a live question block that has none.
A successful `tmt page block` write that touched such a block (any op naming it) lists its ID in
`questionsWithoutDescription` and adds the `block-question-description-missing` hint; the member is
absent when there is none. `tmt page check FILE` on a JSON block batch reports each titled question
insert without a description as a `blocking` finding `question-description-required` (`element`
`question`, `ordinal` among the batch's question inserts, `id` the op's ID, `line` where that ID is
written) and exits 1: the serve would refuse the batch.

In the browser the editor has a Description field under the title. Done does not close a question
whose description is blank and names what is missing; Esc and focus leaving the editor still close
it, and a writer then sees "No description yet" with an action that opens the editor, which readers
never see. The editor shows a field's count from 80% of its limit and an error past it, and sends
no title or description the validator would refuse; the typed text stays in the field. When the
serve refuses a description the editor stays open with the text the person typed. Outside the
editor the page sends no batch these rules refuse either, and says why in a line of its own: undo
of a question's first description (the step stays taken, so the next undo goes on to the step
before it), an undo or redo that would make a title longer past the limit, and a copy of a question
that has no description or whose title is over the limit.

#### Asking a question again (#7452)

A question block that was answered or handled may be asked again in the same block: the next round.
The block keeps its ID, its thread and everything that points at it; the round asked now is the
block's title and props, and the rounds before it stay under it.

- `props.round` is the round asked now, 2 to 10 (absent: the first). `props.rounds` lists the
  rounds before it, oldest first, each `{round, title, kind, choices?, other?, description?}` as it
  was asked, numbered 1, 2, … in order; round N has N − 1 of them. A question's props hold at most
  80 KiB. Only the `reask` op writes them: an `insert`, `props` or `retype` that sets or unsets
  either is refused, and a copy (⌘D) of a question is a new question at its first round.
- `reask` (`tmt page question reask PAGE BLOCK --file FILE`, FILE a JSON object with any of
  `title`, `description`, `kind`, `choices` and `other`) appends the round asked now to `rounds`,
  sets `round` to the next one and applies the changes; the rest stays. A new title is checked as
  a question's title is, and the round needs a description. A short answer asks no choices: the
  earlier round keeps its own. The serve refuses it with `COLAB_INPUT_INVALID` and writes nothing
  when the question is still open (it is edited in place instead), when one of its verified
  answers is not yet recorded against its form (the owner serve records each on its first
  projection, a moment after it arrives), or past the tenth round.
- A handled question opens again in the same publication; an answered one is open as soon as the
  round changes its form. Its answers keep going to the same recipient.
- An answer to round 2 or later reads `Answer to “<question>” (round N): <answer>`; a first round's
  answer is byte for byte what it was before rounds. The marker is display text: the recorded form,
  never the words, says which round an answer counts for, and it routes nothing. Until a browser has
  the serve's recorded forms, its card shows an answer for a round from 2 on only when it was written
  to that round, so an earlier round's answer never shows as the current one.
- `question ls` adds `round` and `rounds` to the entry of a question asked again: each earlier
  round's `round`, `title`, `kind` and `choices`, with the `answer`, `answeredAt` and `answerRef` of
  the answer recorded against it, when there is one.
- The card names the round on its status line from round 2 (`Round 2`) and folds the earlier rounds
  under its actions, closed until opened: `Earlier rounds (N)`, each with its number, title and
  answer (or `No answer`). It replaces the earlier-answer line such a question would otherwise show.

Two blocks have a side effect that the batch carries in the same publication:

- A `question` block is registered as a `<tmt-question>` is: the batch that adds it also adds its
  entry to `meta.questions` (`{id: <block id>, state: "open", attribution}`, no `agent`, so it follows
  the page's Owner). Without an Owner or assigned agent, a writable participant can still answer
  an open registered block question. The answer is a question-bound comment attributed to the
  answering device. It stays on the page and sends no Ask. A block batch may add live questions only if the resulting page has at most 50. `COLAB_CAPACITY` names the limit and the current and requested live counts. Questions under
  deleted cards or sections and deleted questions do not count. The registry keeps at most 50
  entries. To register live questions, it evicts inactive entries only when it needs room, oldest
  first. An evicted entry has no live question block: the block was deleted, is under a deleted
  card or section, or is absent, as with a legacy HTML entry. Eviction removes registration
  metadata only. It preserves live entries, answer records and threads.
  Answers, state and routing are the existing [question metadata](#question-metadata-5052).
- A `mockup` block's `markup`, and each of its `screens`' markup, passes the page check (`tmt page check`) when the batch adds or
  changes it, or its `system` or `lock`: any finding refuses the batch as `COLAB_BLOCK_MARKUP`. The
  markup is checked as the frame draws it, with the block's pin written in (#7244), so for the built-in
  `tmt-gui` the design-system findings refuse it too, among them a `data-tmt-ds-scope` stage with no
  height (`ds-scope-unsized`: neither its own `style` nor a rule of the page's `<style>` whose selector
  is exactly one of its classes or its `#id` sets a height, a block size or an aspect ratio, and
  `auto`, `initial`, `inherit`, `unset`, `revert` or `revert-layer` sets none, #7287) and a
  `var(--tmt-ui-…)` the release never names
  (`unknown-ds-token`). Another system's release is not at hand, so its markup is checked when drawn.
  The parent admits it before the decoder is asked to prepare the batch, as it does an HTML page's
  source.

#### Attachments on a page of blocks

A batch may carry a typed change to the page's attachment list: `{ops, attachments?: {set?:
descriptor[], remove?: attachmentId[]}}`, the same `DocumentChange` and vectors
(`attachment-change-v1.json`) as an HTML save, applied in the same atomic update as the ops. A batch
with no ops is allowed when it carries a change (attach or detach alone). The list is
`meta.attachments`; it authorizes a read, so an image or file can only show if its descriptor is
there.

A descriptor is bound to the sha256 of the source written with it. A page of blocks has no source
to write, but its `html` root is stable (empty, or the frozen legacy source of a converted page), so
every added descriptor must be sealed against exactly that root, and the isolated decoder re-checks
it. Each added descriptor must also name this space, page and epoch and be witnessed by its
creator's own-stream creation proof, as for an HTML save.

A reference is a string in an image's `props.images[].src` or a file's `props.files[].href` that
starts with `colab-attachment:`; its token is the full attachment ID or the first 8 lowercase hex
digits of exactly one ID on the page (the grammar of an HTML `<img>`). A `mockup`'s `markup`, and each
of its `screens`' markup (#8036), references what its frame resolves: each `<img>` whose `src` is a
well-formed `colab-attachment:` reference, as the page check's markup parser finds it (at most 128
per markup, its `attachment-ref-too-many` cap). Text, links and a malformed `src` there are no
reference; the page check reports a malformed one. Anything else needs no
attachment and is not judged here: the block schema's URL rule (above) refuses what may not appear,
such as a `data:` URI. A batch is refused as `COLAB_BLOCK_ATTACHMENT`, with
nothing written, when:

- a reference it adds (live afterwards, not live before) is malformed or names no descriptor of the
  list the batch leaves; or
- a change removes a descriptor that a live block, after the batch, still names; or
- a change adds a descriptor whose first 8 hex digits a live short reference already uses while
  exactly one descriptor held them, so the reference would name two (`prefix.rs` finds such a
  prefix; a prefix two descriptors already shared is not judged again, and swapping the one holder
  for its twin is fine).

The rules are checked when a batch is admitted and not when a state is folded. Two writers can
leave a dangling reference on a merged page (one removes a descriptor while the other inserts an
image that names it); that page must still fold, and a reference that was already dangling in the
base is not judged again. The renderer draws such an image in its error state. A deleted block shows
nothing, so a reference on one is not live for these rules; restoring it brings its references back
and they are judged like new ones. The receipt adds `attachments: {set: [id], remove: [id]}`.

**Sweep.** On a page of blocks the [30-day sweep](#unreferenced-attachments-5284) keeps the
descriptors that a block on the page still references, live or deleted and not yet purged (an undo
or a restore keeps its image), the way an HTML page keeps what its source references. When no block
references a descriptor any more (the block was deleted and compaction purged it after seven days,
or it was never used) its object is swept after the same 30 days, and nobody has to detach it by
hand. A page converted in place keeps its old HTML in the `html` root so a revert can bring it
back, and that source can name an attachment in markup of its own (a design-system component asks
for a download with a `colab-attachment:` string, not only an `<img>`): an HTML page keeps every
listed descriptor so as never to parse it, and so does a page of blocks while its `html` root is
non-empty. Only a page with an empty `html` root narrows to the blocks. A short reference two descriptors share keeps both, and a reference that names none keeps
nothing. `detach` still drops the descriptor from the list, which frees its place in the 128. The
vectors [`block-attachments-v1.json`](vectors/block-attachments-v1.json) (`kept`) pin the
referenced-live, referenced-deleted, purged and unreferenced cases and, with a `source`, the
converted page that keeps every descriptor.

**Files panel (#9447).** On a page of blocks, Add to page inserts one image block or file card for each file
after the last block, in the batch that lists them, as a dropped file does: a file that no
block shows would be swept. The step's undo deletes the blocks and removes the files from the list, except
one that another live block shows, and redo restores both. Remove takes the file with the image blocks that show nothing else,
after a confirmation that says so. A file that a gallery, a mockup or its screens show among other things is not removed.

`tmt page attachment attach PAGE FILE` adds a file to a page of blocks through this batch (it
publishes the creation proof, then the list change); `tmt page block detach PAGE ATTACHMENT`
removes one. The vectors [`block-attachments-v1.json`](vectors/block-attachments-v1.json) run
through the native `blocks::attachments` and the browser's `admitAttachments`.

#### Tombstones

A deleted block stays so that history, comments and `restore` keep working, until it is purged. A
purged ID is gone for good: `restore` and every other op that names it is refused as
`COLAB_BLOCK_NOT_FOUND`. A thread on a purged block stays in Discussion, as one on a deleted block
does, and answers stay in their own records. A to-do made from an Ask (`props.thread`) is never
purged, nor are the blocks it is under: the browser adds it again to a page that lacks it.

**In place (#8101).** On a page [eligible for collection](#content-collection-8101), a tombstone older
than seven days goes with its subtree when the serve combines its own tail, when the owner runs
`tmt page compact` and when [the page is idle](#decoder-isolation-compaction-and-limits). The serve's writer publishes the removal as one ordinary signed `update`, which open
tabs receive like any edit, and the checkpoint after it drops the bytes. A crash between the two
leaves a whole page that the next compaction finishes. Every content change passes that one writer,
which refuses a late `restore` and a block placed under a purged parent, so no device has to have
synced first; a device whose cursor the checkpoint passed starts over with `RESYNC_REQUIRED`.

**With a new epoch.** Building an epoch baseline purges by the same rule on any page, and while the
page holds more than 1536 blocks the oldest remaining tombstones go too. The baseline replaces the
updates of the earlier epoch, so a `restore` meets it in one of two ways: it lands before the baseline and the
block (with its subtree) is in the baseline, or it finds the page without the block and the whole
batch is refused. Nothing of a purged subtree is ever left behind, and a refused batch writes
nothing. The decoder test `a_restore_after_the_purge_is_not_found_and_resurrects_nothing` builds
such a baseline and checks the validator, the isolated decoder and the base that follows, and the CLI
test `a_new_epoch_of_a_page_of_blocks_purges_old_tombstones_and_keeps_its_metadata` advances a page's
epoch through the owner path (the oldest tombstones go, a refused restore writes nothing, a kept
tombstone still restores, and the question registry and state come across).

#### Retype (#6742)

A block of one of the retype types, `paragraph`, `heading`, `list`, `todo`, `quote`, `callout` and `code`,
turns into another of them in place with the `retype` op (`tmt page block retype`, and Turn into in
the block actions menu). It keeps its ID, its `parent` and `pos`, and its `Y.Text`, so what points at
the block stays: discussion threads anchored to it, `block` mention marks on this or other pages, Work
orders and to-do numbers keyed `pageId:blockId`. The explicit `retype` op accepts only those types. It sets `type` and
the props, as one gesture:

| From → to       | Props after the op                                                          |
| --------------- | --------------------------------------------------------------------------- |
| `list` ↔ `todo` | `indent` stays; `style`, `checked`, `assignee`, `due` and `thread` go       |
| any → `heading` | `level` from the op (`level`, or `props`), else none; every other prop goes |
| any → `code`    | none; the text is the same characters without marks, since code is plain    |
| any other pair  | the props both types have stay, each only with a value the new type allows  |

A text block of these types but code also turns into a `question`, and a question back into one of
them (#7452). Into a question the op needs `props`, the question's complete props, and is asked as an
`insert` of a question is: a titled question needs a description that is not blank
(`COLAB_INPUT_INVALID` otherwise), its title (the block's text, after the batch's earlier ops) is at
most 200 code points, and it takes no `group`. The title is plain, so the marks go, as into code. The
batch registers the question as it registers an inserted one; a question turned back keeps its
registration and answers, as a deleted question block does. Turn into in the browser offers
Question… for these text blocks: it opens the question editor in the block's place with the text as
its title (one line, cut at 200), writes nothing while it is open, and on Done sends the title's
`text` op when it changed and the `retype` as one gesture, so one undo turns it back with its text,
props and marks; Esc or focus leaving the editor leaves the block as it was.

A shared name is not enough: `tone` is `default` or `muted` on a paragraph and `working`, `waiting`,
`review` or `blocked` on a callout, so a toned callout turns into a paragraph without its tone, and
a muted paragraph into a callout without its tone. An explicit `props` replaces this table: it must be the complete props of the new type. A retype to the
type the block already has, of a deleted block or of any other type is refused (`COLAB_INPUT_INVALID`).
Turn into in the browser, like `tmt page block retype`, names no props (a heading's `level`
only), so the serve keeps the shared props as it holds them when the op lands, including a change
another writer made to one meanwhile. Undo in the browser sends `retype` back to the old type with
its old props, and the marks code took off, as one step.

The op writes the block's `type`, a new `props` map and, into code, a new plain `text` in one update:
the old map and text are replaced, never edited key by key or mark by mark.

**Races.** Two devices can race a retype before either has seen the other's update. Because the
retype replaces whole objects, every merge is a block that every reader admits as it is, with no rule
of its own, in either order:

- a prop or mark the other writer sets for the type the block had goes to the replaced map or text,
  so it is lost rather than left on a type that has no such prop;
- into code, text the other writer types at the same moment goes to the replaced text and is lost
  too; their change to anything else in the block (its place, or its deleting) stays;
- two retypes at once resolve to one writer's type with that writer's props, never a mix.

**Version skew.** Every reader admits a page by the state an update makes, not by the op that
made it, so builds from before `retype` keep working with retyped blocks, races included:

- their readers (the isolated decoder, the browser fold, `block ls` and `block get`) read a retyped
  block as the type it now has;
- their CLI and browser writes are checked against that type, so a prop of the old type is refused
  as before;
- a CLI of this build prepares its own update, so its `retype` lands on a page that an older serve
  holds, and that serve admits it like any other valid update.

#### Topics (#7243)

A topic is an H2 marked as the page's big ticket: `heading` prop `topic: true`. It is not a new
type, so its ID, threads and section progress are unchanged. Only an H2 can be one: a write that
leaves `topic: true` on a level-3 heading is refused (`COLAB_INPUT_INVALID`), and a retype to
another type drops it with every other prop but `level`.

In the browser, the heading's block menu marks an H2 ("Mark as topic", after a confirm dialog) and
unmarks a topic with no dialog. Turn into H3 on a topic clears it in the same change. Each is one
undoable step. A topic and every block after it, up to the next H2, draw as one tinted surface edged with a rule with
a Topic chip before the heading's text and its progress after. In the outline strip, a topic and
its sub-headings form one tinted group with a longer, thicker tick; in the outline menu, topic rows
sit on the same tint with the chip and the progress. The export writes a topic and the blocks under it,
up to the next H2, as one `<section data-topic>` that opens with `<h2 data-topic>`. Its starter layer
draws the section tinted, rounded and edged with a rule, with a Topic chip before the heading, so the reader and an
exported copy show the same surface as the page.

A marked topic heading carries one optional `props.code` of the form `T-` plus 4 to 32
uppercase hexadecimal digits from the heading UUID without separators. An owner block write
assigns the shortest unused prefix within the page. Existing assignments remain fixed. A legacy
topic derives its code in ID order, and the next owner block write persists those assignments
before assigning new ones. A code stays on its heading when the topic mark is cleared. Only live
topics resolve by code. `block ls PAGE --topics` lists live topics and their codes. A canonical
`colab://block/PAGE/BLOCK` reference identifies the actual block ID. The CLI checks the
reference's page against the selected page before reading or writing.

Typing `#T-` in a block editor, Chat or Comments offers the current page's visible topics.
The block editor writes the existing block mark, and a conversation composer inserts a canonical
block reference. A cross-page topic chip uses the owner's admitted page and visible topic.
Unknown or inaccessible targets stay literal.

#### Topic blocks (#9479)

A block of type `topic` stands on the page and holds other blocks. A program from before it refuses a page that has one, as it
refuses every type that it does not know.

- `{op:"topic", id, through?}` (`block topic`) turns a level 2 heading of the page itself into one. It takes in the blocks
  after it, up to the next level 2 heading or topic, or up to and with `through`, which may pass headings but no topic;
  `through` with the heading's own ID takes in none. `{op:"untopic", id}` (`block untopic`) makes it a heading again and puts
  its blocks after it on the page. No block changes its ID or its place in the order. Deleted blocks between go along, so
  a `restore` puts them where they were; a deleted topic stays on the page. An agent needs the locks of the heading and of
  the live blocks that the topic takes in.
- `insert` makes a new one on the page itself, as a copy of a topic does; the next inserts of its batch may go into it. It sets
  no `code` or `archived`. `retype` does not make one and `block types` does not list it. `props` sets `owner` and `progress` only.

- Its `text` is its title, with marks. Its parent is always `root`. It holds every block but another topic; a card in it holds
  what a card holds. So a block can be two levels under it, and a deleted block takes off the page all that is under it, at
  any depth.
- Props, all optional: `code`, by the rule of a marked heading above, and unique together with those codes, but a new one
  has at least 6 digits, since it names the topic in the whole space; a heading that has a code keeps it; `progress`, as a
  heading's; `owner`
  `{id, name}`, as a page's owner; `archived` `{at, by}`, a time in milliseconds and a name.
- With `archived` it is the line that is left on the page, and the page and the export show it so. Its blocks are on a page with
  the topic's ID, so it holds no block that is not deleted: a page with one is refused, and so is an insert, a move or a
  restore into it. That page has `meta.topicOf` `{page, code, empty?}`: the page with the line, and the topic's code there. Only a
  page of blocks may have it, no block operation sets it or `archived`, and a guest does not get it.
- Text, `move`, `delete` and `restore` work as for a card. `restore` and `move` of one topic in one batch put a cut topic to
  another place with its ID.
- A topic that a person drags over the middle half of another one, or cuts and pastes there, stays on the page where it was. A
  paragraph with its title and a `block` mark of its ID stands there instead, as one step with its Undo. Opened on its own,
  a topic takes no topic that was cut from its page: the paste does nothing and says why.
- The browser's menu of a topic sets `owner` to an agent that the page can ask, or takes it off, which is the page's owner again.
  A guest's menu does not have it. A new comment on what is in the topic, and an answer to a question there that names no agent,
  ask the topic's `owner`, else the page's.
- Its Chat is an ordinary thread for each device, with `anchor: {block: <topic ID>}` and a `threadId` made of the writer's ID and
  the topic's: their digits, one XOR the other, as a version 4 UUID. It asks the topic's `owner`, else the page's. The topic on
  its own shows these threads as its Chat; the page and an older app show them as comments on the topic. As Chat, it makes no
  to-do, its messages take times after all that this Chat has, and a guest does not get it.
- What a person changes in the topic on its own goes to the page as one batch, with the topic as the parent of its top blocks. The
  browser refuses a batch, an Undo too, that names a block of the page outside the topic when it is sent. Drafts of
  such blocks, and what is about the whole page, are offered on the page only.
- A guest edits its title and what it holds, and moves it. They do not make, delete or archive one, nor set its code or owner.
- The page draws its title as a level 2 heading and its blocks after it, without a frame. Its code, owner and menu show at the
  title, for the pointer or the caret. An archived one is one line. Its section counts what it holds and nothing after it. The outline lists it with
  the headings in it as one group, what follows it apart, and an archived one not at all. The export writes `<section data-topic>` with `<h2 data-topic>` and its blocks.
- Sharing, taking a page home, the export and the check of a backup read it. A share service that is too old for it answers
  `COLAB_SHARE_SERVICE_OLD`, see [share-service-v1.md](share-service-v1.md).

##### Archive a topic and bring it back

`topic archive PAGE TOPIC` and `topic unarchive PAGE TOPIC` (`--check` changes nothing and says what would). `TOPIC` is the code
or the ID. The owner's serve does it: `POST /.tmt/colab/local/topics`, and `POST /api/topics` for an owner's browser, with
`{version: 1, operation, pageId, topicId, by, check?}`. The answer is `{pageId, topicId, title, archived, changed, blocks, files,
threads, questions, record, apart}`; a repeat answers `changed: false`.
For a browser the serve sets `by` to the name of its device, whatever the request says.

- **Archive.** The topic's page is made first, empty, with `meta.topicOf`. It gets the files that the topic shows and a file
  `conversations.json`. Then one transaction of the space writes both pages: the blocks are on the topic's page with their IDs,
  and here they are deleted and the line has `archived`. Cut off before that, the topic is still open here and the page waits for
  the next try: a topic that is open on its page counts, whatever its own page says.
- **Bring back.** The files come first, then one transaction puts the blocks back in place and empties the topic's page, which
  stays for the next archive. A block whose ID the page uses elsewhere by now gets another one. A line that is deleted comes back;
  one that is cleaned up comes back at the end of the page. If the page is deleted, `apart` is true and the topic's page becomes
  an ordinary page. The text does not need what was deleted here, which is cleaned up after seven days as ever.
- **Comments** are signed for this page and stay in it, on the IDs of their blocks, also after a clean-up. They are at the topic
  again when it is back. `conversations.json` is the serve's own statement of them, in the export's form: who, when, what, and
  that one was deleted, without its text. It is only shown. It is never read as a comment, and nobody gets a right, a message or
  a to-do from it. `record: true` says that some come back only so, as their page is gone.
- **A record that is the only copy** of a comment goes on into the record of the next archive, which does not begin while the
  earlier one cannot be read.
- **Refused:** `COLAB_SHARED` while the page is shared, `COLAB_TOPIC_LOCKED` while an agent has a lock on the topic, around it or
  in it, `COLAB_TOPIC_BUSY` while it keeps changing, `COLAB_TOPIC_UNFINISHED` when the time of one request is over (the same request goes on from there), `COLAB_TOPIC_FILES` without Remote if there are files or comments,
  `COLAB_CAPACITY` when a page does not take the files and the record, `COLAB_SPACE_FULL`, `COLAB_TOPIC_DELETED` when the
  topic's page was deleted, and `COLAB_TOPIC_UNKNOWN`. Room for the files is looked at before the topic gets a page, also by
  `--check`. Files that a try listed which was cut off go when the next one does not need them.
- **The topic's page** takes no edit, comment, file, lock, board or share (`COLAB_TOPIC_ARCHIVED`), and it is not archived itself.
  It takes no expiry, history mode or link either. It can be deleted, and its line then goes too. When the page of the line takes no
  edit now, neither goes: `COLAB_SHARED`, `COLAB_PAGE_ARCHIVED` or `COLAB_TOPIC_LOCKED`. It counts toward the pages of the space, and no list names it. `topic_pages` in `space.db` says which
  pages these are, only so that a list need not open them; `meta.topicOf` is what counts.
- **Whether it is archived** is said by the topic's page. `meta.topicOf` has `empty: true` on a page that an archive has just made
  and on one that the topic left. Bringing back a topic whose page is gone, when somebody else did so already, answers
  `changed: false` with the topic's ID as the page.
- **The list.** `topic ls` and `GET /api/topics` (an owner's browser) answer `{topics: [{topicId, pageId, code, title, pageTitle,
pageGone}], unread}`, from the topics' own pages. A topic whose page or line was deleted is in it, one that is back is not.
  `unread` counts topics that cannot be read now. Deleting a page keeps its archived topics, and the question before it says so.
- **Opening it.** `GET /api/pages` leaves the topic's page out; `GET /api/pages/with/<ID>` has it, for the
  owner's browser that opens that page after it did not find it in the list. It is shown as an archived page is: only to be read, with **Bring back** and a link to its place.
  Its address in the app is the topic's, `/page/T-…`, by whatever name it was opened: the name it was opened by, else the code, or
  six digits of the ID where the code is shorter.
  In Comments stands the record, as text of the owner's serve: it has no reply, status or recipient, and nothing of it is signed.
- **A block and a page can have the same ID**, which is new. Whatever is kept by an ID names its page as well: locks and threads
  are records of one page, files are listed by page, boards are stored by page and conversation, grants and links name a page, and
  work numbers have separate rows for a page and for a to-do, which a topic is not.

##### Convert a page's marked headings

`topic convert PAGE --backup FOLDER` makes a topic block of each heading of the page itself that is marked as a topic, and
`topic revert PAGE` marked headings again of its open topics. With `--check` neither changes anything. Nothing converts a page
by itself, such as opening it. The command asks at `POST /.tmt/colab/local/topics` with `{version: 1, operation: "convert" |
"revert", pageId, check?}`; an owner's browser cannot. It first makes the backup of the space, which is checked, and converts
only then.

- It is one batch of `topic`, or of `untopic` and `props` that sets the mark again, in one publication. IDs, texts, places, codes and
  whatever is deleted stay as they are. A marked heading in a card stays one, and its code is in `inCards`.
- The answer is `{pageId, changed, topics, inCards, owned, stay, blocks, threads, questions, files, list}`. `list` is a SHA-256 of every
  block with its text, of the order they are read in, and of the page's details, comments, answers and files. It leaves out
  `type`, `level`, `topic` and `owner` of a topic, a stored code that was only derived before, whether a block is in a topic or on
  the page, and every `pos`, for which it has the order. It has to be the same for the page as the batch would leave it, or nothing is written (`COLAB_TOPICS_DIFFER`), and for
  the page as it is read afterwards (`COLAB_TOPICS_UNSURE`).
- On the way back a topic loses its `owner`, which a heading cannot have (`owned`), and an archived or deleted topic stays one
  (`stay`): a program from before topics does not read the page until those are gone too.
- **Refused:** `COLAB_SHARED`, `COLAB_PAGE_ARCHIVED`, `COLAB_TOPIC_LOCKED` while an agent has any lock on the page,
  `COLAB_NOT_STRUCTURED` for a page that is not one of blocks, and `COLAB_TOPIC_UNKNOWN` for the page of an archived topic.

#### Block text merge

`merge(base, remote, local)` applies an agent's whole-text replacement of one block to the text the
page holds now. `base` is the text the agent read (`block get` returns it with the block), `local`
is the text the agent wrote and `remote` is the stored text. The base only locates the agent's
hunks; it never refuses a write. Both implementations, `blocks::merge` in the native crate and
`textMerge.merge` in `@tmt/colab-client` (the only TypeScript copy; the browser editor imports it),
run [`block-text-merge-v1.json`](vectors/block-text-merge-v1.json).

- Units are Unicode scalar values. Hunk and report offsets count them, never bytes or UTF-16 units.
- A hunk is a replacement of `base[from..to]` by `text`; an insertion has `from == to`. The hunks of
  `a → b` keep the common prefix and suffix, diff the middle with Myers' O(ND) algorithm and make
  each maximal run of changes between kept characters one hunk. A tie between a deletion and an
  insertion takes the deletion. When the distance of the middle exceeds 1024, the whole middle is
  one hunk.
- The page's hunks (`base → remote`) always apply. An agent hunk (`base → local`) applies unless it
  overlaps one of them: their deleted ranges intersect, or it inserts strictly inside what the
  other deletes. Insertions at one point, and an insertion at the edge of a deletion, do not
  overlap; the page's insertion comes first. A hunk equal to one of the page's applies once.
- An overlapping agent hunk is dropped by default (`overlap: "remote"`), because the text the page
  already holds wins. The receipt lists it as `droppedHunks` (`{from, to, text}` in base offsets)
  so the agent can run `block get` again and reapply it.
- With `overlap: "both"`, which the browser editor sends so a person's typing is never lost, the
  overlapping hunk's new text is kept right after the text the page holds where they overlapped
  (several hunks keep their order), and only its deletion is dropped and reported with `text: ""`.
  A hunk that only deletes is dropped whole. Both implementations take the mode as a fourth
  argument and run the second set, `mergesBoth`, of the same vector file; a generated set,
  [`block-text-merge-generated-v1.json`](vectors/block-text-merge-generated-v1.json), holds 500
  seeded triples merged under both modes. The Go and TypeScript tests must both match it.

### Dashboards (#3648)

A dashboard is an ordinary page with structured content, not authored HTML. It is the
name the UI, the CLI (`tmt page dashboard`) and the skill use; its stored value keeps the
older name `shell` (`meta.pageType`, `meta.shell`, `shell.json`, `shell-v1.json`), which is
signed data and never migrated. A space
may have many dashboards; none is a default or Home. Creation, membership, archive,
delete, epoch, signed content publication and revision fences retain their existing
owners. Only the owner and the owner's admitted agents edit a dashboard in v1;
shared viewers read it. References grant no access to their targets.

The content document retains its existing `html` and `meta` roots. A dashboard has an
empty `html` text and `meta.pageType = "shell"`; `meta.shell` holds the complete
closed value below as plain JSON, not nested executable markup. The empty text
is a wire container, never rendered as the dashboard's content. A dashboard cannot have
HTML text or document attachments. The discriminator and dashboard value occur
together. Ordinary HTML pages have neither field. The isolated native decoder
and browser fold validate this on every incoming state and prepared action;
raw Yjs updates cannot bypass the same schema. A dashboard's title stays in
`meta.title` so the ordinary list and search can display it.

```json
{
  "version": 1,
  "items": {},
  "order": []
}
```

`items` maps canonical generated UUID item IDs to one of these closed objects:

- page: `{kind:"page", pageId, note?, audience?}`;
- anchor: `{kind:"anchor", pageId, anchor, note?, audience?}`;
- reading: `{kind:"reading", pageId, readingId, note?, audience?}`.

`pageId` and `readingId` are canonical generated UUIDs. Targets belong to the
dashboard's space. An anchor is exactly
`[A-Za-z0-9][A-Za-z0-9_.:-]{0,127}`: it resolves by exact ID to exactly one
element, never by CSS/XPath, and scrolling or highlighting grants no action
authority. A reference to another dashboard is a link only, never expanded.
Deleted, absent, ambiguous or unreadable targets stay unavailable references;
they are never automatically removed or admitted.

Optional fields are omitted, never null. `note` is at most 512 UTF-8 bytes;
`audience` at most 128. Text is inert and contains no control characters or
unpaired surrogates. `order` contains every item ID exactly once. There are at
most 256 items. The whole dashboard value, encoded as compact UTF-8 JSON with
lexically sorted ASCII field/UUID keys and integral numbers normalized, is at
most 131072 bytes. Existing update, history and transport limits apply too;
the dashboard bound does not measure retained Yjs history.

An optional `summary` is
`{line1,line2,attribution:{writerId,timeMs,displayAgent?}}`. `line1` is at most
24 Unicode code points and `line2` at most 60, with the same inert-text rules.
The write owner records its authenticated writer UUID and owner-clock Unix
milliseconds. Optional `displayAgent:{name,id?}` is the existing Core-resolved,
validated display metadata, never proof of agent authority. Missing agent data
is omitted and never interpreted as a person. Actions cannot supply attribution.
There are no layout, style, section-heading, smart-search or seen-state fields.

Each action is trial-applied to a detached admitted document. Only a schema-valid
whole result becomes an ordinary signed content publication. The seven closed
bodies are:

| Action            | Body                                                  | Effect                                                       |
| ----------------- | ----------------------------------------------------- | ------------------------------------------------------------ |
| `item.add`        | `{itemId,item,beforeId?}`                             | Add a new reference; omitted placement appends.              |
| `item.remove`     | `{itemId}`                                            | Remove the reference and order entry, never the source page. |
| `item.move`       | `{itemId,beforeId?}`                                  | Move an existing reference; omitted placement moves it last. |
| `item.set`        | `{itemId,item}`                                       | Replace the whole item, preserving its position.             |
| `summary.set`     | `{line1,line2}`                                       | Set both lines and system attribution.                       |
| `summary.clear`   | `{}`                                                  | Remove summary; absent already is a valid no-op.             |
| `reading.suggest` | `{itemId,pageId,readingId,beforeId?,note?,audience?}` | Add a reading reference under the same add rules.            |

Extra/missing fields, invalid types, null optionals, overlimits, duplicate or
unknown IDs, unknown placement and an incomplete order refuse the
whole action with `COLAB_INPUT_INVALID`, leaving the base untouched. Moving an existing item before itself returns `changed:false`. A changed
revision is `COLAB_STALE_BASE`: read again, without an automatic retry. Adding
a caller-chosen item ID makes an uncertain outcome inspectable by reading it
back. Suggesting a reading never marks it read or sends a notice; those remain
the source reading's explicit person action and existing notification owner.

`tmt page dashboard create --title TITLE --json` creates an empty dashboard and never
opens a browser; its result adds `read: ["tmt page skill dashboard"]`, the only command to read
(a dashboard has no author markup, so the markup topics are not listed). `dashboard read PAGE --json` returns
`{spaceId,pageId,title,pageType:"shell",shell,epoch,membershipHead,revision}`.
There is one mutating subcommand per action: `item-add`, `item-remove`,
`item-move`, `item-set`, `summary-set`, `summary-clear`, `reading-suggest`.
Each takes `PAGE --expected-revision REV --json` and, except `summary-clear`,
`--file PATH|-` containing its exact JSON body. Revision is required. Existing
space selection and short page-ID resolution apply. No raw Yjs or whole-dashboard
replacement CLI is added. Ordinary publication receipts, no-op and retained
original-operation/unknown-outcome handling apply; no resend or offline
fallback follows a possibly published request.

HTML-only source operations refuse a dashboard with `COLAB_INPUT_INVALID` rather
than erase it. Export writes `shell.json` beside the usual metadata, never
`page.html`. The owner app draws a dashboard as a greeting, three counts and numbered chapters (one
per distinct, available, non-archived source page) joined by hairlines, with older pages in a list;
the shared reader opens it with a neutral notice explaining
`tmt page dashboard read`. Everything shown is computed from the space list and the owner chapter
details, never stored: the greeting and the first count are the sum of the pages' needs-you counts;
a page not waiting and edited within seven days is in progress; waiting chapters come first, then
in progress, each by update time with the dashboard's `order` as the tie-break; a chapter shows the
passage that most needs the owner (a pending item an item names, else the first by rank, else the
page's latest comment, else the item note). From 900 px a chapter's "Open to decide" opens a panel
beside the dashboard (the app's drawer: Esc, a click outside or Close dismisses it) listing what waits on
that page and its latest comment, with the page and passage links; narrower, it opens the page. The
panel is the page route's `open` search parameter (a page ID, dropped when it is not a chapter of the
dashboard), so Back, Forward, a reload and a pasted link keep it; the summary it shows changes nothing and
is never state of the shell. "Decide here" replaces that summary with the page itself, opened as the page
route opens it (one live page session, released when the panel leaves the page); it is panel state, not
part of the address, and the page there acts as the page does. The page never marks a reading read. List/search use its
title and needs-you counts do not treat dashboard references as authored questions or pending readings. No Today
integration or migration of older collection data exists. Native and browser
consume the shared `shell-v1.json` vectors.

### Page state and progress (#5504)

An ordinary page may also carry `meta.owner` (a validated agent ID and name), `meta.priority`
(`high`, `normal`, or `low`), `meta.next` and `meta.blocked` (non-empty text of at most 200
Unicode code points, without control characters). These values are signed content, not authority.
The owner-device `page.set` action changes only the named fields in one expected-revision write;
null clears a field. The CLI resolves owner names through the existing identity lookup. Invalid
values or a stale revision refuse the write. Native and browser decoders validate these fields,
and epoch baselines retain them. A shell cannot carry them.

On a mounted page the control under the title (#7678) shows the page's one
[Owner](#one-owner-of-a-page-9439) or Unassigned, and changes it. The adjacent Add label action is
available with no labels.
It and the existing label chips open the same picker for owner-local project memberships.
Done saves the staged set and Cancel discards it. Neither control gives a
link reader or editor management rights.

`meta.team` (#7314) names the squad whose Work page this is: 1 to 64 lowercase letters, digits
and hyphens, starting and ending with a letter or digit (`vectors/team-name-v1.json`). The owner
admits one page per team: naming a team that another readable, unarchived page holds refuses the
write with `COLAB_TEAM_TAKEN` (reason `team-taken`) and names that page; clearing a team needs no
admission. An archived page holds no team (#7508), as the team tree leaves it out: archiving frees
the name, and unarchiving keeps a team that another page took meanwhile, so both carry it until
one clears it. It is display and grouping data, not authority.
`meta.agent` (#7522) binds an agent's own page ([Agent pages](#agent-pages-7522)): a validated
agent `{id, name}`, as `meta.owner` is. The owner admits one page per agent ID with the team
rules: binding an agent that another readable, unarchived page holds refuses the write with
`COLAB_AGENT_TAKEN` (reason `agent-taken`) and names that page; clearing needs no admission, and
an archived page holds no agent. Only the owner's CLI and agent-page sync write it: a browser
`page.set` that names it is invalid. It is display and grouping data, not authority.
The Teams menu, a document tab's agent mark and a team's agent rows read `meta.agent` alone: every
page has an Owner now, so an Owner does not make a page an agent's own (#9439).
On a team Work page made of blocks, More > Needs you lists live registered
question blocks with a verified open state. Choosing an item goes to that question block.
The menu uses the existing per-reader acknowledgement, versioned against the admitted
question form and state.
`tmt page set PAGE` accepts `--owner`, `--priority`, `--next`, `--blocked`, `--team` and
`--agent` (a name or UUID, resolved as `--owner` is); the `--clear-owner`, `--clear-next`,
`--clear-blocked`, `--clear-team` and `--clear-agent` flags remove those optional fields. The owner's `ls --json` and `show --json` include the available fields and `workNumber`.

An ordinary page has an independent manual state: `todo`, `in-progress`, or `done`. It is the optional `meta.pageState` string in the encrypted content document; an absent value reads as `todo`. Invalid values are refused by native and browser decoders. A dashboard shell is not a ticket: it cannot carry this field and its state and progress read as `null`. Only an explicit owner-device structured `page.state` action `{state}` changes the field; its revision and operation follow the existing structured publication path. The owner's CLI, agents and paired browser use that admission; a share or non-owner writer gains no authority. Other devices and admitted readers observe the encrypted page state through normal sync. Source edits and epoch baselines retain it.

Page progress is derived at read time and never stored in the page or used to change its manual state. It is `progress: {done,inProgress,todo,unknown,total}`, all nonnegative integers, where `total` is the sum of the four buckets. It counts the page's direct [sub-pages](#sub-pages-5825), each once, by its own manual state; it is never recursive. A sub-page whose current state is unavailable or stale counts as unknown, never done. Archived sub-pages count normally. If the page's own current projection cannot be read, state and progress are null with an unavailable reason rather than invented counts.

`tmt page state PAGE todo|in-progress|done [--json]` writes a manual state; `tmt page show PAGE --json` returns state and progress; `tmt page ls --json` returns state. Owner page-list rows likewise carry state, not the progress buckets, to stay within the bounded discovery response. The existing owner-only per-page summary-details read carries the state and progress pair when its projection is fresh; pending, unreadable, or shell projections yield no progress. Mounted page reads return this bounded projection when available. A share reader gets its state from the encrypted fold and progress `null`. `ls --state` selects known pages in an explicit state and never matches shells. It succeeds when a page is unreadable and reports those page IDs in the top-level `stateUnavailable` array (and in text output), so callers know the filtered result may be incomplete. The list's stage (below) is derived from the same direct sub-pages.

### Agent pages (#7522)

Every saved agent has a page of its own. `tmt page agents sync [--json]` reads the saved
identities from Core's public `tmt ls --json` rows, only their `id`, `name`, `lifetime` and
`retired` (5 seconds, 4 MiB), and the configured person from `user.person`; temporary and retired
identities and the person get no page. Any failed, slow, oversized or malformed Core read changes
nothing, and is never taken as agents that are gone: the command fails with
`COLAB_IDENTITIES_UNAVAILABLE`, and a serve skips that run without a warning. A list that has an ID
twice, in rows of any kind, is malformed. For each agent:

- An unarchived page bound to it by `meta.agent` keeps it. When the agent was renamed, sync reads
  the page once, writes the new name to the title while the title is still the name the page
  holds, then to `meta.agent`, each write fenced on the revision before it: a person's change in
  between is a stale base, and a second write that failed is planned again by the next sync.
- Otherwise its own page is the one a local `page.new` names with the operation ID derived from
  the space and the agent ID as `page.new` derives a page ID, with domain
  `tmt-colab/agent-page/v1`: every sync names the same page, and a repeat is a replay. That page
  is made once, of blocks, titled with the agent's name, with `meta.owner` and `meta.agent` both
  the agent in its first update. An own page that is archived, deleted or cleared by a person is
  left as it is and never made again; `tmt page set --agent` binds another page.
- A new page goes under the Work page of its team when exactly one Core squad room (Ops' room
  `squad-<team>`, read with `rooms.roster`) of a team that has a Work page lists the agent. With
  none or several it starts at the top until a person picks its parent. Sync decides the placement
  once, when it makes the page, so a failed room or deletion read leaves the new pages to the next
  sync; renames still run. After that only a person moves the page, or its squad's new page takes
  it in.

A page that gets a `meta.team` and had none before that edit is a squad's new page, and takes in the
pages of its present agents (#9613). This happens once, after the edit is committed, and nothing
records it; sync never does it. Another name for a page that had a team takes nothing in.

- It takes the own page, as sync derives its ID, of each saved agent in the list, when the page is
  unarchived, bound to that agent and under no page, archived ones included, and when exactly one
  squad room of a team that has a Work page lists the agent, and it is this team's. An agent who
  joins the squad later keeps its page where it is.
- `tmt page set --team` does it itself, with or without a serve; the serve does it after an owner
  tab's `page.set`, which does not wait for it. Core is read as sync reads it, 15 seconds at most in
  all, while no lock is held.
- One `subpage.attachAll` on the squad's page lists the pages after its present sub-pages, in the
  order of the list. Its owner reads all pages again for it: a page that somebody moved, to the top
  too, or archived since stays so, and a squad's page that lost its team or was archived takes
  nothing. When the teams' pages are not the ones whose rooms were read, the rooms are read again
  within the same 15 seconds. Each page meets the [link rules](#sub-pages-5825). One that they refuse
  stays at the top and stops no other.
- The edit of the team stands whatever comes of this. After a failed, slow or malformed read of the
  list or a room nothing is taken in, and nothing tries again: the command says in one line on
  stderr that the pages can be attached by hand, and the serve logs one warning. The command's
  receipt has `agentPages`, rows of `agentId`, `name` and `pageId`, only when pages were taken in;
  its `revision` is then the one after that. Without `--json` it also says how many on stderr.

An agent is gone when a page is bound to its ID and no row of a complete list has that ID, be it
saved, retired, temporary or the person's. A list without a saved agent changes nothing. For each
agent that is gone (#9613):

- Its own page is archived if it holds only what sync wrote: the content of a new page with the
  bound name (after a rename the owner may still have an earlier one), written by this computer's
  own writer, in its first epoch. A comment, message, file, project, topic, board, pin, share,
  link, guest, held lock, removed block, kept version or waiting change keeps the page, and so
  does anything that cannot be read or is not known. A place under another page and a released lock
  do not count.
- The owner decides this and archives in one step under its writer lock (`agent.archive`; only a
  local caller may ask), so what was written after sync read the page keeps it. A page that stays
  has no row in the reply.
- When the same ID is in the list again, `agent.restore` brings the page back, unless another
  unarchived page is bound to the ID. The same run then treats it as any other page of that agent,
  so an agent that has a new name by then has a row in `restored` and one in `renamed`, or in
  `skipped` if the rename failed; the page stays restored. Names are never compared: a new agent
  with an old name gets a page of its own.
- What a person did wins. `agent_pages` in `space.db`, an optional table, has only pages that sync
  archived: `archived`, then `restored` once sync brought the page back, or `kept` once anybody
  else archived it or brought it back. The mark is written in the transaction of the statement.
  Sync brings back only an `archived` page, and archives only a `restored` one or one that the
  signed log never saw archived. It deletes nothing.

The owner serve runs sync in its own process, bounded to 2 minutes, through its socket as any local
caller does: once it is up, every 10 minutes, and within 10 seconds of the lifecycle hook marking a
change (a later mark never delays it), so a new agent and the room write right after it land in
one sync. The serve's end, a replacement included, ends a running sync. `{"agentPages":
false}` in `settings.json` (`tmt page settings agent-pages on|off`, default on) stops the serve's
runs, and a squad's new page takes nothing in; a person's own `agents sync` still runs. A failed run is one serve warning, and the next run
tries again. The JSON reply is `{created, renamed, skipped}`: rows of `agentId`, `name` and
`pageId`, with `parentPageId` (null at the top) on a made page, `previous` and `retitled` on a
renamed one, and `reason` on a kept one: `archived`, `deleted` or `unbound`; `unavailable` when a
room or deletion read failed; or `failed`, with `error: {code, message}`, when that agent's write
failed. `archived` and `restored`, with the same three fields, are there only when they have rows.
One agent's failure never stops the others, and the serve warns with its message.

After `tmt extension hooks enable colab`, Core delivers its lifecycle observations to
`tmt-colab __tmt-hooks 1 observe` (capability `lifecycle_observations_v1`). A batch with an
`identity.*` or `room.*` event rewrites the owner-only private file
`<dataRoot>/colab/agents-changed`, opened without following a link, when that Colab directory
exists. The hook reads `storage.root` within 300 ms, writes no page, starts no service and prints
nothing; a batch that is not version 1 exits 2.

### Page resources (#7322)

The page rail opens Resources directly in its own panel. Its count is the admitted,
non-removed resource inventory shown by the default list. Search narrows the view.
The owner's Show removed filter reveals retained tombstones.

An HTML page or a page of blocks may carry `meta.resources` in its encrypted content document.
It is a closed value `{version:1,entries}`. An entry key is `url:`, `colab:` or `attachment:`
followed by a 64-character lowercase hexadecimal SHA-256 digest of the UTF-8 canonical resource
identity. For an admitted web link with an ordinary ASCII DNS host, concatenate the
lowercased scheme, `://`, the lowercased host, the port when it is present and nondefault,
the normalized path, and the authored query and fragment. The port is `:` followed by its
decimal value without leading zeroes. The default is `80` for HTTP or `443` for HTTPS.
An absent path becomes `/`. Split the path after its initial slash at literal slashes,
preserving empty segments. A segment that becomes `.` or `..` when case-insensitive
`%2e` is replaced by `.` is omitted. A `..` also removes the preceding retained segment,
if any. A final dot segment leaves a trailing slash. All other segment bytes, including
non-ASCII characters and percent escapes, are kept as authored. The query and fragment
include their original `?` and `#` delimiters, even when empty. Their bytes are kept as
authored, with no decoding or re-encoding.

An ordinary host consists of nonempty ASCII alphanumeric or hyphen labels separated by dots,
with an optional final dot. Labels beginning with `xn--` and hosts whose last label is decimal
digits or `0x` followed by zero or more hexadecimal digits are not ordinary. Other admitted
spellings, including internationalized and numeric hosts, use the exact authored URL before
Markdown or browser URL normalization. The key spelling does not change how the link opens.
Local Colab links use the compact JSON tuple of space, page reference and anchor. A reference
matching the open page uses its full ID. A reference to another page uses its prefix or full ID
as written. An attachment uses its admitted attachment ID. See
[resource key vectors](vectors/resource-keys-v1.json).

Each entry holds at least one of `title`, `pinned:true`, `removed:true`, `agentTitle`, or `status`. A title is
nonempty, has no surrounding whitespace or control characters, and occupies at most 128 UTF-8
bytes. False flags, empty entries, unknown fields and unsupported versions are refused. The
map has at most 512 entries (including tombstones) and at most 65,536 bytes of canonical compact
JSON. An absent field is empty and an empty map is omitted. Dashboard shells cannot carry it.
Source edits and epoch baselines preserve the field. The native decoder and browser fold exercise
the same metadata cases in [the page vectors](vectors/blocks-page-v1.json).

The owner device changes one entry through the expected-revision metadata action
`page.resource {key,op,title?}`. Operations are `rename` (requires `title`), `clearTitle`,
`pin`, `unpin`, `remove`, and `restore` (each forbids `title`). A stale revision or a capacity
refusal leaves the existing value intact. Only explicit restore clears the removal flag. Pinning,
renaming, and the appearance of another occurrence leave a removal in place. The existing page
publication receipts and admissions apply. The CLI verbs `rename`, `pin`, `remove` and
`restore` follow the owner-device trust model: any caller with access to that device's
local Colab CLI can run them. Removing a resource clears its agent title and status while
retaining owner overrides and the removal flag.

An identified local agent with the existing CLI write access can use
`tmt page resource update PAGE KEY --title TITLE --status STATUS` with either or both flags.
It needs a running Colab door, which it starts itself when none runs, and a key present in the
visible resource index at the revision it checks. It uses the same revision fence and limits, and stores each changed field as `{value,agent}`
with the caller's Core ID and observed display name. The fixed statuses are `open`, `in-progress`,
`ci-running`, `merged`, and `closed`. The native action derives provenance from the admitted
write's display attribution. The action body cannot supply it, and the browser owner metadata
verb does not accept this operation. The owner title takes precedence over the agent title,
which takes precedence over the title derived from the occurrence. Agent updates leave owner
title, pin and removal intact. Only an admitted occurrence can add a destination to the index.

The visible index derives from admitted Chat and Comments in the current epoch.
`tmt page resource ls PAGE --json` returns the page ID, the revision of that same snapshot,
and resources with their keys, effective titles, groups, destinations, and first and latest
provenance. It needs a running Colab door, and starts one when none runs, so native
classification can use the same origin and mount path as the browser, and omits removed resources. The native and browser
readers use the same key vectors. A removal
survives a rotation even when its older occurrence is no longer in the index. A new
occurrence in the new epoch is still hidden until explicit restore.

### Page title (#6709)

`meta.title` is set at create and changes after it only through the owner-device structured
`page.title` action `{title}`. That action follows the same expected-revision publication path as
`page.state`, from the owner's CLI and agents (`tmt page title PAGE TITLE
[--expected-revision R] [--json]`) and the owner's paired browser (the title row, and Rename… in
More).

- **Title.** The title is one line of inert text, 1 to 512 UTF-8 bytes, with no control characters
  and no surrounding whitespace. Anything else is refused, as are a stale revision and an archived
  page. The same title again is a no-op (`changed: false`). Shell and blocks pages are renamed like
  any other page.
- **Authority.** A share reader or non-owner writer has no rename.
- **What is stored.** The stored change is an ordinary content update to `meta.title`, an existing
  key that every reader already folds. No new key or action reaches the wire, so readers from
  earlier builds show the new title.
- **What does not change.** The page's own text, an HTML page's headings included, stays as
  written.
- **Where the new title appears.** The page header, the tab and the CLI read the fold at once. The
  page list, search, sub-page rows and `ls` follow when the serve folds the change into
  [`page_titles`](#local-management-cli-1307) (schema 16). Messages already sent (comments, Ask and Chat
  requests, notifications) keep the title they were sent with.

### Page icon (#6997)

`meta.icon` is the page's optional icon: one emoji of at most 32 UTF-8 bytes. That is one
pictographic character (optionally with VS16 and one skin tone), a ZWJ sequence of them, a
regional-indicator flag pair, a keycap, or a black flag with its subdivision tags; text, spaces and
two emoji side by side are refused. `vectors/page-icon-v1.json` holds the cases that the native
decoder (`page_state::valid_icon`) and the browser fold (`validPageIcon`) both run.

- **Writing it.** Only the owner-device structured `page.icon` action `{icon}` sets it, on the same
  expected-revision path as `page.title`; `{icon: null}` removes the key. The owner's CLI
  (`tmt page icon PAGE EMOJI|--clear [--expected-revision R] [--json]`) and paired browser
  (the title row's icon and its picker) use it. A share reader or non-owner writer has neither.
- **Compatibility.** Decoders refuse unknown meta keys, so a build earlier than #6997 refuses a page
  that carries `meta.icon`; the owner's serve, CLI and app ship together.
- **Where it appears.** The page's title row shows it as a 64px tile before the title (48px on a
  phone), a scrolled bar shows it small before the title, and the page list and Work home show it
  before the title, from the list summary's `icon`.

### Work (#4050)

An ordinary HTML page or a [page of blocks](#structured-pages-6004) may carry work: its direct
sub-pages in order and a two-line summary, in the content document's `meta.work` beside its HTML or
blocks. A page with sub-pages is just a page, not a separate task type. Its optional owner and
priority are the page metadata defined above. A dashboard never carries work (it keeps its own
summary), and a page with `meta.work` is not a dashboard (`pageType` is absent or `blocks`). The
isolated native decoder and the
browser fold validate the value on every incoming state and prepared action, so raw Yjs cannot
bypass the schema. Writing a page's HTML source and rotating its epoch keep the value exactly. A
page that has had no work carries no `meta.work`; its first action starts from the empty value,
and an action that leaves it empty writes nothing.

```json
{
  "version": 2,
  "order": ["20000000-0000-4000-8000-000000000002"],
  "summary": { "line1": "", "line2": "", "attribution": {} }
}
```

`version` is `2`. `order` lists the direct sub-pages, each a page ID (a generated UUID) at most
once, in the page's order; there are at most 256. The value never says whether a listed page
exists or where else it is listed: those are the write owner's [link rules](#sub-pages-5825). The
whole value, encoded as compact UTF-8 JSON with lexically sorted ASCII field keys and integral
numbers normalized, is at most 131072 bytes, so a replacement stays within one update. Existing
update, history and transport limits apply too.

The optional `summary` is the dashboard's `{line1,line2,attribution}`: `line1` at most 24 and
`line2` at most 60 Unicode code points (where it stands, and what comes next), the same inert-text
rules, and attribution that the write owner records (its authenticated writer UUID, owner-clock
Unix milliseconds and the optional Core-resolved `displayAgent`, never proof of agent authority).
An action cannot supply attribution.

Version 1 is the task-era value (`{version:1,next,tasks,order,summary?}`, where `tasks` maps
`T-<n>` to a task and a task's optional `child` names a page). It is accepted only as stored input
to migrate: both validators check that its `order` and `tasks` agree, that a `child` is a page ID
and that the summary is valid, and readers project it read only as the version 2 value it migrates
to: the `child` of each task in task order, each page once, plain tasks dropped, and the summary
kept. Only `work.migrate` applies to a version 1 value: every other action on one is refused as
`COLAB_WORK_NOT_MIGRATED` and changes nothing, so its plain tasks are never dropped by an ordinary
write (a `subpage.create` is refused before it makes a page). When the owner's
serve opens a space it runs `work.migrate` (body `{}`, which changes nothing else) once on every page
still at version 1, under the serve's own write lock. Plain tasks are never dropped without a copy:
before rewriting a page the serve writes its whole version 1 value to
`migrations/5825/<pageId>.json` in the space's directory (directories 0700, file 0600, never
through a link) and logs that path; a page whose copy cannot be written is not rewritten. The copy
is unencrypted plain JSON; the owner may delete it once its tasks are no longer needed, and the
log line says so. A page whose work cannot be read is reported and left alone. A page it
cannot copy or rewrite keeps its value, the serve logs why, `tmt page show` and `tmt page ls` add
the warning `work-not-migrated` to it, and the next open tries again; the
serve still starts. Binaries from before #5825 cannot read a migrated value, so every device of a
space upgrades together. The browser never sends `work.migrate`.

Each action is trial-applied to a detached admitted document. Only a schema-valid whole result
becomes an ordinary signed content publication. The closed bodies are:

| Action              | Body               | Effect                                                                                                       |
| ------------------- | ------------------ | ------------------------------------------------------------------------------------------------------------ |
| `subpage.attach`    | `{pageId,before?}` | List a page that is not listed, in front of the listed `before` or last; admitted by the link rules.         |
| `subpage.move`      | `{pageId,before?}` | Move a listed page in front of the listed `before`, or to the end.                                           |
| `subpage.detach`    | `{pageId}`         | Remove a listed page from the list; the page itself is unchanged. Always admitted, so links can be repaired. |
| `summary.set`       | `{line1,line2}`    | Set both lines and system attribution.                                                                       |
| `summary.clear`     | `{}`               | Remove the summary; absent already is a valid no-op.                                                         |
| `work.migrate`      | `{}`               | Store a version 1 value as version 2; the serve's own migration only.                                        |
| `subpage.attachAll` | `{pageIds}`        | List one or more pages that are not listed, last and in order; the serve's own batches only.                 |

Extra or missing fields, invalid types, `null` optionals, overlimits, an attach of a listed page, a
move or detach of an unlisted one, a `before` that names the page being placed or is not listed, a dashboard
and any caller-supplied attribution refuse the whole action with `COLAB_INPUT_INVALID`, leaving the
base untouched. A changed revision is `COLAB_STALE_BASE`: read again, without an automatic retry. An
action that changes nothing is a no-op with the ordinary no-op receipt. The page's own HTML is
unchanged by every action.

The list's stage is derived and never stored: `discussion` without sub-pages, `done` when every
direct sub-page is `done`, and `in-progress` otherwise (an unknown sub-page is not done). The
browser folds and validates work, while the ordinary-page route and share reader draw a work panel
pinned under the nav as the page scrolls (#5820). Its head row is one toggle (pointer, Enter or
Space) holding the independent manual page state chip, which is its own menu and never toggles,
then a segmented bar, `N of M done` (`N/M` on a phone) and a chevron. The bar and count are the
direct sub-pages by their own manual states from the owner list (Done theme green, In progress
review purple, To do empty, Unknown neutral), the same count as the list row's `work`, never
recursive. An archived sub-page keeps its link but is left out at every level: no row, and it
counts toward no progress, head summary or attention dot; unarchiving brings its row back in its
old place (#5867). With no sub-page in use the head shows `No sub-pages yet` and no bar, and for
the owner opens Add, which never offers an archived page. A share reader has no owner list, so it shows the chip and sub-page rows without titles,
states or counts.

Opening the panel animates with the motion tokens (instant under reduced motion) and shows one
list: each sub-page row has a disclosure when the owner list names sub-pages under it, which expands
the next level in place (no depth limit, a level indented by `space-xl`, each level from the same
list's parent links, in the parent's own order; a stored loop is drawn once), a title link, its own
direct `N of M`, its state chip and a ⋯ menu. Right-hand columns align across levels. When the list
is taller than the room under the nav, only the list scrolls. The panel reports its measured height
to the existing renderer viewport owner, so the frame keeps one scroll region.

The owner state menu sends `page.state` through the expected-revision metadata route and captures
the shown manual value independently of creator/question editors; busy or refused writes do not
optimistically change the chip. A row's chip sets that sub-page's own state the same way, through
that page's binding opened only for the write; the row moves when the owner list reports it. The
⋯ menu offers Open, which navigates in the app like the title link, and Detach, which sends
`subpage.detach` on the page whose list holds the row and never deletes the page. Optional owner
progress details survive initial subscription and are read as before (one active and one trailing
read per burst, no timers). Page export includes the value as `work.json`
(see [Plaintext page export](#plaintext-page-export-1309)). Native and browser consume the shared
`work-v2.json` vectors, which carry version 1 cases as migration input.

#### Sub-pages (#5825)

A page is a sub-page of at most one page, a link never closes a loop, and sub-pages nest without a
depth limit: a sub-page may have sub-pages of its own, and a page with sub-pages may be attached
under another page. One page's document cannot see another's, so these are admission rules of the
write owner, never rules of the stored value. `subpage.attach` (and `subpage.create`) is refused as
`COLAB_LINK_REFUSED` when the page is the page itself, is not a page of the space (deleted, or one
the owner cannot read), is already listed by another page, or has this page below it (a loop). CLI
JSON puts a stable `reason` beside `code` and `message`; a rejected browser `workresult`
puts it beside `code` and `message`:

| `reason`            | Refusal                                                                                      |
| ------------------- | -------------------------------------------------------------------------------------------- |
| `second-parent`     | Another page already lists the page; the message names that page.                            |
| `cycle`             | The page itself, or a page above it, would close a loop.                                     |
| `invalid-hierarchy` | An existing connected hierarchy already has conflicting links; repair it before adding more. |
| `unavailable`       | The proposed sub-page is not an available page of this space.                                |

The refusal has no `reason` when the parent takes no sub-pages, has 256 of them or lists the page
already. A browser's `message` names the other parent by its title, but only for a device of the
owner; the command names it by its ID.

Self/missing-target and second-parent checks precede ancestor-cycle checks; existing-invalid-hierarchy
checks follow. A refused action publishes no page, content, work, membership change or successful
operation receipt; a rebuildable admission cache may be refreshed. Detach and move remain available
to repair links. Existing value, authority and revision fences still apply.

Two writers on different pages can still race to publish conflicting links; this is a working
agreement, not a cross-page lock. Existing cyclic or multiple-parent data stays readable and is
never automatically rewritten. `tmt page show PAGE --json` adds the warning strings `subpage-cycle`
and/or `subpage-multiple-parents` to `page.warnings` for pages in the affected connected hierarchy.
These explicit diagnostics use the same fresh `work_index::scan` graph as admission, refreshing
rebuildable cache entries only when their page fingerprints change; page content and links are
never rewritten. New links involving that hierarchy are refused; unrelated valid components remain
usable. Readers retain every stored link and resolve the displayed parent by the lowest page ID; a
stored loop terminates. An archived page keeps its link.

The rules and the list's progress read each page's manual state and direct sub-pages through a
derived file keyed by the page's own progress (`work-index.json` beside the settings: the epoch and
the content counts, not the membership head, so another page's creation or sharing refolds
nothing), which holds nothing the pages do not and may be deleted. Scans retain current entries for
other verified live pages and prune stale or deleted entries; when the 1 MiB bound is exceeded,
requested entries take priority and the largest unrequested entries are evicted first (ties by page
ID). If requested entries alone exceed the bound, the result is returned without replacing the
file. If the live catalog cannot be read, the result is returned without changing the file. A
revocation alone can leave an entry stale until the page's next write.

`tmt page subpage ls|attach|detach|move|create PAGE ...` and `tmt page summary set|clear PAGE`
run the actions above, one command per action, and never open a browser. A write applies to the
revision it just read, or to `--expected-revision`. `attach` and `move` take `--before SUBPAGE`;
CHILD and SUBPAGE are named as any page is. `subpage ls --json` returns
`{spaceId,pageId,title,children,summary?,epoch,membershipHead,revision}` plus `subpages` (one
`{pageId,title,state}` per direct sub-page, `null` where the owner cannot read it), `progress` and
`stage`; a page with no work lists none. A dashboard is refused with `COLAB_INPUT_INVALID`.
`subpage create PAGE --title TEXT` refuses what the attach would refuse before any page exists,
makes a new column-layout page whose first text is the title as an escaped heading, then attaches
it on the revision read after it; it prints `childPage` and `title`. If that attach fails the
command says which page exists and the `subpage attach` command that finishes it. It never searches
for a page to adopt, so running it again makes another page.

#### Reads while the space changes

`show`, `subpage ls`, `ls`, `storage`, `storage reclaim --dry-run` and `tmt page reclaim PAGE
--dry-run` print several parts of the space, so they take all of them from one read transaction
of the store and decode after it ends. A write by another command or the serve meanwhile does
not fail them, and the answer is the space as it was at one moment. `storage reclaim
--dry-run` computes its estimate this way also while a serve runs. Only a decoded page names its
sub-pages, so `show` and `subpage ls` take one more read when a sub-page was attached meanwhile.
After four reads that each found another, the command ends with a message that nothing was
changed and it can be run again. A page the store cannot list, such as a frozen one, is still
refused.

#### Browser work actions (#4051)

The owner browser changes work through the sync socket's `work` frame (`operationId, action, body`),
owner device only, never a link or a public reader. `action` is `subpage.attach`, `subpage.move`,
`subpage.detach`, `summary.set`, `summary.clear`, `subpage.create` or `subpage.createBatch`, and
`body` its closed body;
neither carries attribution, and the write is the root-local writer's, with no display agent. The
serve prepares it from a snapshot of its own outside the sync lock, like a browser Save, and runs
the write command's admission first, so the link rules cannot drift between the command and the
browser. An action the contract does not name, including `work.migrate` and every task-era action,
is a protocol violation. The action applies to the revision the serve reads when it prepares, so
the action's own preconditions fence it (a page that is no longer listed is `COLAB_INPUT_INVALID`),
and the commit's fences turn a page that moved meanwhile into `COLAB_STALE_BASE`; nothing is written
on a refusal.

The owner work panel has one Add window (#5820): a design-system dialog that searches the observed
page list with the list's own search field and matcher (#5868): `project:` and `by:` suggestions
become the same removable chips, and the free text and every chip narrow the pages by the list's
rules. Archived pages and dashboards are not offered. Arrows move through the results while focus
stays in the field, and Enter picks. Choosing a page sends one `subpage.attach`. When no listed page
has exactly the typed free text as its title, the first row sends one `subpage.create` with that
free text, never a chip. Pages the list shows cannot be
attached stay listed, dimmed, with why (this page, above this page, already under another page);
the owner's admission still decides. A refusal shows its words and leaves nothing to clean up; a
create that made its page but could not attach it says so, and the page can be chosen. An unsettled
outcome is not resent: the user is asked to check the sub-pages. Share readers and shell pages have
no Add control.

`subpage.create` with the body `{title}` and nothing else makes a page and attaches it, as
`tmt page subpage create` does; its batch form below, and the owner device's `page.new` from a
template ([Templates in the browser](#templates-in-the-browser-5076-5077)), are the other browser
actions that make pages. Page creation is otherwise root-only, so this is a narrow authority of the owner device (`Access::Publish`, checked
again under the sync lock when the page is made): the page's first text is the title as an escaped
heading, and no source, layout or agent comes from the caller. The serve refuses a source page the
shared hierarchy preflight refuses (`COLAB_LINK_REFUSED` with `reason`) before anything is made,
makes the page with the root-local `page.create` in process, and then runs `subpage.attach` through
the shared admission. The page's ID is a name-based ID over the space ID and the operation ID (a
generated-ID shape; its creation is recorded under a second ID derived the same way), so the same
operation never makes two pages, a replay finds its page, and a new operation makes a new one. A
committed `workresult` carries `childPage`. If the attach then fails, the result is rejected and
still carries `childPage`: the page exists and is not listed, nothing is retried, and
`subpage.attach` finishes it. `savestatus` for the operation carries `childPage` whenever that page
exists, so a lost reply says whether the page was made (`absent` with a page) and whether the attach
landed (`committed`). No page is ever searched for or adopted.

The one `workresult` has a `saveresult`'s fields: `state` `committed` with the `revision`,
`unchanged` for an action that changes nothing, or `rejected` with `code` and `message`. The
operation ID is recorded with the commit, so `savestatus` on it answers a lost reply, and an ID that
already has a recorded outcome never answers `unchanged` for another action. Like any frame, a reply
is acknowledged by the browser's `ack`.

`subpage.createBatch` makes ordered children of one parent. Its closed body is `titles` (one to
128 titles, each admitted by the existing title rule) and optional `format: "html"`; its compact
JSON encoding is at most 48 KiB. The entire body is checked before any page is made. Each zero-based entry
has a derived operation ID: SHA-256 of the UTF-8 bytes `tmt-colab/subpage-batch-entry/v1`, a zero
byte, the space ID, a zero byte, then the batch ID, `:`, and the decimal index. Take the first 16
bytes, set UUID version bits to 4 and variant bits to 10, and format as a lowercase UUID. The entry's
page ID is derived from it as for `subpage.create`.

The owner first checks that the parent may list the whole batch, then makes the pages in order, and
last lists them on the parent in one `subpage.attachAll` update under the batch ID (#8191). The
outcome recorded with that update also keeps how many pages the request asked for and a digest of its
titles and sources; it is the batch's only record. While the batch runs, `savestatus` reports running
progress. Afterwards it reports the outcome with every entry and the next index, also after a serve
restart.

Resending a batch that has its record writes nothing: the same request gets the recorded outcome with
its entries, and any other one is refused as `COLAB_INVALID`. Without a record the resend makes the pages
that are missing and lists those that no page lists yet. If the serve stops halfway, the pages made so
far are ordinary top-level pages of the owner until then, at most one batch of them. A page that
somebody placed under another page meanwhile stays there. The same rule finishes a batch of a version
before #8191, which listed every page by an update of its own under its entry ID: a page with such a
record that is no longer listed was taken off the list, and stays off.

With `format: "html"` a batch may also carry `sources` (#8182): one HTML source per title, in the
same order, at most 32 entries and 48 KiB of source text in total. Each page is then made with its
source in its one content commit, by the same owner writer, stream and decoder as any page made or
saved, so no reader sees a page without its text and a later save continues that stream. A page made
from a title only keeps the escaped heading. The other actions, and a batch without
`format: "html"`, take no `sources`; a reader or a link visitor sends no batch at all.

Every title and source is checked before the first page is made, by the checks an HTML save passes
and with its codes. One that is refused refuses the whole batch: `rejected`, no entry, no page, and
when one title or source was at fault, a message with its number counted from 1. A page made earlier keeps
the source it was first made with, whatever a resend carries.

An entry of a page that this request made from a source also names its `contentRevision`, the token
the [live page list](#live-page-list) gives it. It says that the page holds exactly the source that
was sent until the list names another token. An entry found on a resend has none.

The connection that sent the batch stays subscribed and receives the update that lists the pages as a
`broadcast` before the `workresult`; `subpage.create` answers first. Making a page moves no
[page head](#trust-root-statements-and-device-chains) but its own.

The browser's 30 s work-request budget includes waiting for its connection to become ready. If it
expires before the action is sent, the action was not applied and may be tried again. A lost reply
after sending is checked by operation ID; an outcome that cannot be confirmed is never resent as a
new operation.

Design-system creation makes its root as a top-level HTML page with the owner's `page.new`
([Templates in the browser](#templates-in-the-browser-5076-5077)), so a space with no page can start
its first system (#8436). The attempt keeps that operation ID: a resend after an unconfirmed reply
finds the page it made. It also keeps each sub-page batch's operation ID for the life of the
creation attempt. If a batch outcome is unknown, Resume first asks its status for that same ID. A
pending or unavailable status stays uncertain; a recorded outcome is used as-is; an absent operation
may be sent again with the same ID. A refusal is shown rather than silently retried. Closing and
reopening the dialog while the Design workspace remains open retains the attempt, so it cannot
accidentally create a second root.

### Answer blocks

An answer block is authored page HTML. Register its ID first through [question metadata](#question-metadata-5052); answers remain ordinary discussion records:

```html
<tmt-question
  data-id="10000000-0000-4000-8000-000000000001"
  data-kind="single"
  data-agent="Agent name"
>
  <p data-question>Which heading should we use?</p>
  <span data-choice>Keep it</span>
  <span data-choice>Change it</span>
</tmt-question>
```

`data-id` is a canonical UUID used only for control identity. Kinds are `single`,
`multiple`, `short` and `long`. The question has exactly one immediate
`data-question` child; choices are immediate `data-choice` children. Whitespace
normalizes as normal rendered quote text. At most 50 blocks, 20 distinct choices
per block, 200 code points per question/choice and 64 per agent name are admitted.
Duplicate IDs, nested blocks, empty text, control characters and invalid structures
supply no controls. Choice kinds require choices and always offer Other with a
free-text answer; `data-other` is accepted and redundant on them (#5998). Text kinds
have neither choices nor `data-other`. Short answers allow 200 code points; long/Other text allows
8192 UTF-8 bytes. The complete comment remains within the existing 16 KiB limit.

A choice may contain one optional immediate `span[data-choice-description]` child:

```html
<span data-choice
  >Click a marker
  <span data-choice-description>Open the discussion when a user clicks an inline marker.</span>
</span>
```

A question may contain one optional immediate `p[data-question-description]` child, its
background (#7436):

```html
<tmt-question data-id="10000000-0000-4000-8000-000000000001" data-kind="single">
  <p data-question>Which heading should we use?</p>
  <p data-question-description>The current one wraps on a phone.</p>
  <span data-choice>Keep it</span>
  <span data-choice>Change it</span>
</tmt-question>
```

It is non-empty plain text with the same whitespace normalization, no control characters and at
most 2000 Unicode code points, so every block description fits when a page of blocks is rendered as
HTML. Nested markup, comments, more than one marked child, a container other than `p` or invalid
text cause `question-description-invalid`: a warning on the admitted question that drops the
description only. The frame draws the child under the question's title in regular weight. The
admitted question holds `description?`; it is not part of the asked form, the registry or the
answer. A question with no such child is admitted as before, and `tmt page check` gives the
`question-description-missing` hint once per page. New questions belong in question blocks, which
require a description; this child exists so that rendered and older HTML pages can carry one.

A choice description is non-empty plain text, with the same whitespace normalization,
no control characters and at most 200 Unicode code points. Nested markup,
comments, multiple marked children, a different container or invalid text cause
`question-choice-description-invalid`: a warning on the admitted question that
drops the description only. All immediate children marked
`data-choice-description`, valid or invalid, are excluded from the choice label.
Other nested text keeps the existing label rules. Labels still decide emptiness,
length and duplicate-choice admission; a description cannot supply a missing label
or distinguish duplicate labels. The internal choice holds `{label, description?}`;
drafts, recorded answers and their publication remain label strings in authored
order, never description text.

When any admitted choice has a description, its choice group stacks the existing
shared choice rows; otherwise it retains the wrapped inline row. Each description
uses the shared choice's `aria-describedby`, with the label alone as the control's
accessible name. Clicking the description selects its owning choice. Native
radio/checkbox behavior, numeric shortcuts, Other, Send and refusal ownership are
unchanged.

Related questions can share one logical group across separate passages: set
`data-group="GROUP_UUID"` on each standalone `tmt-question`. A logical group has at
most 12 raw question placements, ordered as authored. Its ID holds the shared
question/group/review/reading namespace once; it cannot collide with a control ID
or a structural group's ID. A question inside a structural wrapper cannot also
supply `data-group`. Invalid references, conflicting identities and over-limit
logical groups supply no controls, rather than silently becoming standalone.

A structural group remains `<tmt-questions data-id="UUID">` with exactly one direct
`<p data-title>` and at most 12 direct question children. Its title has the question
text bounds. Optional legacy `data-label` retains its 24-code-point/control
validation; labels no longer create tabs. A lone question is an internal group of
one. The page markup check owns complete admission rules and ID-holder ordering.

Waiting questions render as a card with their title, asking agent, choices and Send. A structural
group stacks its waiting questions in one card with one Send; separate placements retain separate
Send scopes. Recipient chips appear above Send, with the existing attachment action beside it.
An answered question folds to a 32px strip showing its state, title, one-line answer and chevron.
Expanding it in place shows the answer once as “Your answer”, with its existing message actions and Ask status/retry, alongside the conversation, Change answer, Follow up and Dismiss. The underlying comment retains its full content.
An answer reads as answered once it is stored and its agents were asked. Until then the browser
asks before the page goes. Before a Send the device notes the answer and its agents in its own
storage, sealed with the key of its drafts; an agent leaves the note once it was asked. A page opened later on that device compares a
note that is left with the Ask records: an agent without one is shown as `Not delivered` with one
Ask again, and an Ask without a known outcome as `Delivery unconfirmed`. An answer without a note
is never shown so. The page waits for other tabs of the browser that still send the answer, and
never sends it by itself.
Follow up writes through the ordinary question conversation. Dismiss removes the element through
the existing browser page-edit path and marks its registration handled through the existing metadata
path. The edit remains in page history. Undo restores the element and reopens a question that was
open before dismissal. A successful page edit is never reversed by a failed metadata action: the
notice offers Retry for that action. An unknown metadata outcome is read through the existing
projection before reporting success or offering Retry. Expand, collapse and dismissal preserve the
ordinary source and metadata admission fences.

The authored text remains available to the normal quote/association owner while
the parent draws the compact title and controls. A local callback or frame claim
cannot provide a verified current answer. The whole question presentation follows
Colab's effective theme, including parent controls on a fixed-look author page.

The parent group owns drafts, answer publication and visible recipient chips using
BrowserChips. Each physical block owns its Send scope: a split question sends only
that question, with defaults from its asking agent; a structural wrapper keeps one
batched Send for its questions. A Send never includes a different passage's draft.
Asking agent names resolve through the existing directory: one default chip for
each uniquely resolved identity in that block's authored order, deduplicated within
the cap of eight.
Until initial recipient discovery resolves and default chips are committed, Send is pending
and cannot publish; answer drafts remain editable. Resolved-empty or failed discovery retains
comment-only Send. Removing a default is intentional and directory refresh never restores it. The
same directory/UUID recipient policy rechecks explicit chips; absent or ambiguous
asking names add no recipient. Empty chips allow comment-only Send and show
`Stays on the page, no one is asked`; at eight, Add is disabled with `At most 8`.
Question/choice text cannot add recipients. The primary label is `Send <N> answers`,
singular `Send 1 answer` when one is eligible in a multi-question group, or
`Send answer` for a group of one in every state. For groups of several, with no
eligible answers and no batch in flight, the disabled action reads `Send answers`.
Its accessible name starts with that visible text, followed by ` · to <recipients>`
or ` · to thread only`.

Only trusted explicit Send publishes complete unsent drafts in its own block, in authored order, through
`sendAnswers`; one-question short-answer Enter uses the same one-answer path.
Choosing answers, opening/closing rows, render, reload and sync publish nothing. Each
answer is one plain-text comment, `Answer to “<question>”: <answer>` (from a question block's
second round, `Answer to “<question>” (round N): <answer>`; [rounds](#asking-a-question-again-7452)),
followed by page title and the visible recipient text. Multiple choices retain authored order;
Other uses `Other: <text>`. Block-page single- and multiple-choice questions always offer one
built-in Other with a text field, including questions with absent or false legacy `other` props.
An authored literal Other label counts as that built-in choice on the answer card only. The
authored choices, form digest and existing answers keep their original data. The signed
question-bound comment, exports and agent Ask use the existing body format. The answering card
draws the question's description under its title and has no title or choice edit controls; a
writer sees a missing description named there with an action that opens the editor
([question description](#question-description-7436)). Block actions → Edit question opens the authoring editor.
Answer fields handle their keys without invoking page block commands. Partial Sends retain
untouched and failed drafts.
A short, a long and an Other answer carry files through the attachment tray of comments
and Chat (`AttachButton`, `PendingAttachments`, paste and drop, the same limits and
notices; choices have no tray). The parent group holds one attachment draft per question
beside its text draft: files survive opening, closing and switching questions, and, like
the text, not a reload. Adding a file only makes an inert local chip; the same trusted Send
uploads each answer's files under that answer's own message ID and publishes them with its
comment, so one answer's refused or lost upload fails that answer alone, before any comment,
and its chips and text stay. A file in transfer holds back its own answer only. A recipient
retry is an Ask over the recorded comments and uploads or publishes nothing. A verified
answer shows its images once, in its answer block, the way a comment shows them; its
comment in the Conversation keeps its text.
Sending freezes the answer/selector/thread/recipient snapshot, holds its controls
while the other compact rows remain available for reading. Long-answer Enter
inserts a newline. Digits select choice tiles only from an opened answer panel or tile,
never while typing in a text or recipient control. A composed-cap refusal shows
`These answers are too long to send together. Send fewer answers.` with no effects.

An admitted multi-answer Ask shows `Asked <recipients> with <N> answers.` on its
participating questions; a single answer keeps `Asked <recipients>`. Replies render
once in the canonical first-recorded question's conversation. Other participating
questions with a reply show `Open reply`, named `Open reply · <canonical question
label>`, which opens that question and focuses its reply after current placement is
admitted. Recipient retries retain the same recorded batch, per recipient, using
the existing AskAgainAction; they never republish its comments or appear under
every participating question. Change answer is an ordinary one-question follow-up.

The renderer's existing text-map owner produces a normal QuoteSelector for the
rendered question text and its surrounding context. The UUID never appears as a
synthetic quote. Inactive authored questions collapse through a renderer-managed
visual attribute, never `[hidden]`, and remain in this canonical text map. Switching
disclosure changes and reloading therefore preserve quote context and verified answer association.
Existing verified annotation threads whose selectors resolve
inside that block are associated cosmetically; the frame cannot supply comments,
answer state or recipients. Concurrent first answers may create sibling threads.
The canonical thread prefers associated threads holding a nondeleted verified
device answer, ordered by writer/thread identity; only when none has an answer
does it use that identity order across all associated threads. Its latest device
answer wins by Lamport/writer/message order, and later answers append there. An
empty later sibling cannot displace an answered thread. Agent replies never mark
Answered; sibling history stays visible.
Removed markup leaves its ordinary annotation in Comments; removal of quote text
detaches it through normal annotation resolution. Parent `inline-slots.ts` owns
one inline-block measurement batch, preserving sibling positions and focus.
Agents read these ordinary annotations through `tmt page threads PAGE --json`.

The existing `colab.render.questions` parent request is a closed
`{type,renderId,requestId,blocks,threads,groups}` object, at most 256 KiB.
Blocks are `{id,title}` (at most 50); threads are `{id,selector}` (at most 1000).
Groups are closed `{id,title,questions,active}` objects, plus `form:"chip"` for an opted-in
group and nothing else (at most 50), with a
canonical UUID, a bounded title or `null`, and 1–12 unique admitted question IDs.
Each block belongs to exactly one group; `active` is one of its members. An internal
lone group has its member's ID and a `null` title. The frame neither parses nor
supplies authoritative groups. Its closed response is
`{type,renderId,requestId,questions,reviews,readings}`, plus `limited:true` when the pass met a limit
(see the highlight request), with unique `{id,selector,threads}` objects
drawn only from the current request, exact quote text equal to the admitted title,
and only requested thread IDs. Unknown fields, stale IDs and over-budget responses
are ignored. No answer, recipient, count or activation authority enters this channel.

### Recommended reading

A reading anchor is inert page markup asking a person to read one passage:

```html
<tmt-read
  data-id="10000000-0000-4000-8000-000000000401"
  data-agent="Agent name"
  data-why="Read before deciding"
>
  <h2 data-title>Hosting</h2>
  <p>The passage to read.</p>
</tmt-read>
```

Its canonical lowercase UUID shares the question/group/review namespace. Exactly one immediate
`data-title` child supplies a whitespace-normalized title of 1–200 code points, without control
characters. `data-agent` is required (1–64 code points); `data-why` is required (1–200 code points).
Neither attribute permits control characters. At most 50 reading anchors are admitted per page.
Reading anchors cannot contain, or sit inside, reading anchors, questions, question groups or
review sections. Invalid anchors remain ordinary readable content without trusted controls.
Keep an ID for the same reading request; use a new ID when a changed passage needs a fresh read.

A trusted parent `Mark read` records an ordinary verified device comment on the heading's
annotation thread, then the existing person Resolve. The fixed comment is `Read “<title>”`,
`Reading: <full UUID>`, `Page: <page title>` and the uniquely resolved asking agent's mention,
each on its own line. Only that exact device-comment form associates the reading ID; HTML,
scrolling, agent replies and agent Resolve cannot mark it read. The effective person Resolve
carries the same publisher-assertion limitation as review closes, not a new authentication claim.
The canonical thread prefers an admitted reading comment, then the existing stable thread order.
The heading thread is located by its stored quote and context, exactly once, on the heading. When
nearby text changed and the stored context matches nowhere, the quote alone locates it if it occurs
exactly once on the page and lies on the heading, so editing a neighbouring passage keeps the read;
an ambiguous quote associates nothing. Changing the heading changes the title, so the fixed comment
no longer matches and the reading is unread again. The browser frame and the native summary apply
the same rule (#5841).
The existing review-close notification guarantee applies: at most one attempt per committed
person Resolve, with frozen operation IDs and only the named agent as recipient; a later
opposite action may supersede an attempt that has not started. Other mentions in the
heading, reason or passage do not add recipients. Unknown or ambiguous agents leave a visible
notification warning rather than guessing a recipient. A retry reuses an already recorded
comment; reload and reconnect never resend a notification. No separate request store is added.
Removing the markup removes its controls while its ordinary thread record remains.

The shared parent band sits immediately after the passage title, before its content. It uses
`Please read · <agent>: <why>` and trusted `Mark read` / `Next ↓` actions. `Mark read` is enabled
only when the page's discussion, status coordinator and the passage's selector are all live; until
then it is disabled, a muted `Connecting…` appears beside it on the same row if the wait passes
400 ms (its live region says `Mark read is available once the page has finished connecting.`;
nothing below the band moves), and a click that cannot act reports a failure instead of doing
nothing. After a person read it
becomes the neutral `Read` done band in the same spot, with the recorded time. Only an accepted
notification (including an admitted reply) says `<agent> notified`. Held, refused or unavailable
delivery says `<agent> not notified`; uncertain or missing outcomes say
`<agent> notification unconfirmed`. The named recipient is the admitted notification recipient,
not a later authored requester rename. A real `Why` button after `Next ↓` toggles the muted
reason below, with `aria-expanded` and `aria-controls`; it never retries or publishes. There is
no hover-only reason. Archived/read-only pages keep state without actions and expose any reason
as static text. Outcomes come from the existing status-notification projection, not Resolve or
Send adoption. No display path retries.

The parent exposes an ordered `{id,title,state}` projection (`unread` or `read`) for navigation.
Jump and `Next ↓` only scroll and highlight a currently resolved heading; they never open a
thread or publish. `read=<canonical UUID>` is an optional navigation hint on the existing owner
fragment. It survives full/short-page routing, waits for the current heading resolution, and is
inert when missing or stale. Explicit Ask capture
recognizes only that exact owner-page hint and removes it from the admitted page URL; other
query/fragment members remain refused rather than being stripped.

The existing `colab.render.questions` exchange also carries `readings` of `{id,title,closed}`
(at most 50) and returns only requested `{id,selector,threads}`. Heading quotes must equal the
parent-admitted title and references may name only requested threads. The separate cosmetic
`colab.render.scroll-reading` request has exactly `{type,renderId,requestId,id}`, bound to that
current exchange and a resolved reading ID; it has no publication authority. Unknown fields or
stale requests do nothing. Reading slots consume only the remaining existing 250-slot budget,
in document order, and never displace an existing question or review control.

The page’s Needs you menu under More includes only current anchored targets. Removing a target
keeps its authored and discussion records. Confirmed Clear all invokes the existing Mark read
for each listed reading, without navigation. For listed questions and reviews it
publishes a viewer-owned `messages` record keyed `<actionId>:needs-you-handled`, with exactly
`{version:1,kind:"needs-you-handled",spaceId,pageId,epoch,senderDevice,actionId,at,items}`.
Each item is `{kind,id,version}` (`answer` or `review`); `version` is the exact
unpadded base64url SHA-256 of the inert authored target HTML and its admitted owner-state
description captured by the header. Neighboring anchor context is excluded. Current own-write admission
and the existing discussion lock precede publication. Outer writer, sender, page and epoch
must match the admitted viewer; malformed records provide no handled state. A record holds
1–1000 items, each version at most 64 KiB and the complete record at most 256 KiB UTF-8.
Reload reads that viewer's admitted own stream; a new or changed version waits again. A published
acknowledgement is immutable: later own updates cannot change or remove its record, while
unrelated own records may still be appended. This acknowledgement never creates an answer,
or review close. The discovery summary below remains the owner's recorded pending projection; the header additionally applies
current placement and viewer acknowledgements.

### Review sections

A review section is authored page HTML, not a new discussion record, CLI command or concept. It
asks the reader to confirm one part of a page, and underneath it is an ordinary annotation thread:

```html
<tmt-review data-id="10000000-0000-4000-8000-000000000301" data-agent="Agent name">
  <h2 data-title>Hosting plan</h2>
  …the content to confirm, which may hold answer blocks…
</tmt-review>
```

`data-id` is a canonical UUID used only for control identity; it shares one namespace with
questions and groups and never appears as a quote. The section has exactly one immediate
`data-title` child, whose whitespace-normalized text (1–200 code points, no control character)
is its title. `data-agent` names the asking agent (at most 64 code points). At most 50 sections
are admitted per page, and a section may not sit inside another section, a question or a question
group. `tmt-question` and `tmt-questions` may sit inside a section. An ignored section supplies no
controls, and its questions remain ordinary questions. The page markup check below owns the
admission rules and reason codes.

**Thread.** The renderer's existing text-map owner produces a normal QuoteSelector for the
heading text and its surrounding context. A section's thread is an ordinary anchored annotation
thread whose quote is exactly that whole heading; a thread anchored on part of the heading, or
anywhere else in the section, stays an ordinary annotation. Only the reader's explicit action
creates it, never render, sync or reload. Concurrent first actions can create sibling threads. The
canonical thread prefers one holding a nondeleted verified device section comment (below), then
orders by writer and thread identity, like an answer block's.

**State.** The parent derives it from the canonical thread only; page HTML never supplies it.

- _Closed_: the thread's effective status is a Resolve whose `actor` is `person`. A
  `threads resolve` by an agent is labelled `agent` and leaves the section waiting. The label is
  the publisher's assertion, so this guards against an agent confirming in the reader's place; it
  is not authentication, and page HTML can publish no status at all.
- _Changes requested_: not closed, and the newest verified device section comment is a Needs
  change note with no admitted agent reply to it.
- _Waiting_: anything else, including a section with no thread yet.

**Section comments** are fixed plain text. The head is `Confirmed “<title>”` (optionally
`: <note>`), `Needs change to “<title>”: <note>` or `Answered “<title>”`, followed by
`Page: <page title>` and the visible recipient mention text. A Confirm note is one line of at most
200 code points without control characters; a Needs change note is required and at most 8192 UTF-8
bytes; the whole comment stays within the 16 KiB comment limit. Only verified device comments
record an action: agent replies and bridge comments never do.

**Actions** are explicit trusted parent activations. Choosing, rendering, reloading and syncing
publish nothing.

- `✓ Confirm and close` records the Confirmed comment, naming the asking agent when `data-agent`
  resolves to one directory entry (page names grant no routing authority), then publishes the
  person Resolve through the thread-status coordinator, which tells the named agent once. A
  thread an agent resolved is reopened first. If the comment lands and the Resolve fails, the
  section stays waiting and a retry in the same tab publishes only the Resolve.
- `✎ Needs change…` records the note and sends one Ask per recipient through the answer-block
  path. It publishes no status, so the thread stays open and the section shows _Changes
  requested_ until the agent replies. The note applies to the whole section; a reader who wants to
  point at one spot uses the normal Annotate.
- `Reopen`, offered on a closed section, is the ordinary person Reopen and notifies no one. An
  agent's `threads reopen` has the same effect on the section.
- Answering the questions inside: when an explicit Send of answers leaves every admitted question
  inside the section, grouped or lone, with a verified current device answer, that same
  activation then publishes the section's person Resolve (with an `Answered` opening comment and
  no mention when the thread is new). A partial group does not close it. If the Resolve fails the
  answers stay recorded and the section stays waiting; a state is never derived as closed.
  Changing an answer later does not reopen the section.

**Presentation.** The parent draws one band below the section in the shared needs-you look: a
light band with no frame, the mark plus a state word, who and why in neutral text, and inline text
actions on the right. `◆ Please confirm` names the asking agent and the section, a requested change
shows a neutral `◇ Changes requested` without the fill (it waits for the agent), and a closed section folds to one neutral line (who closed it,
when, the note) with Reopen. The note, the fields and `Goes to @<agent>` or `Stays on the page, no
one is asked` follow. It follows Colab's effective theme and takes its position from the inline slot channel (`{id,height}`, no
answer geometry). A closed section fades but stays expanded: the frame sets a renderer-managed
attribute from the parent's closed set, so its content stays in the DOM, selectable and in the
text map, and annotations inside it keep resolving. The page’s `More > Needs you (N)` menu counts
each waiting review section once, alongside unread reading anchors and unanswered question
blocks. A question group with any unanswered questions counts once; a standalone question is
one block. Changes requested from an agent and closed sections do not count. IDs are never
counted twice. These are projections of the admitted layer state after anchor resolution, not
stored counters. They are separate from `openThreadCount`: an open section thread also counts
in Comments like any open annotation, while a waiting section with no thread still counts in
Needs you. Archived pages retain cosmetic navigation without publication controls. The owner-list
count uses the same definition over its verified static-source fold (see [Page summary](#page-summary-2588)); collection per-item details are separate.

A waiting dot on More signals a nonzero count once the page is ready. The menu groups targets in reading, answer and review order, omitting empty groups.
Search results and in-app page links expose real hrefs. Modified clicks retain native browser
activation; Ctrl/Cmd+Enter opens the selected result in a new tab and Shift+Enter in a new
window, leaving the search open in the current tab. Plain click/Enter retain existing navigation.
Needs you target links open the full page, with the existing reading hint for reading targets;
ordinary menu selection retains the local scroll/focus behavior below.
Picking a target only scrolls and focuses its first available action (or its retained content
when read-only); a compact question group opens on its first unanswered question. It never
marks read, answers, confirms or sends. At zero the dot and menu entry disappear. The accessible
`✓ Nothing waits` status remains. When the open list empties or Escape dismisses it, focus
returns to More. Neither a menu count
nor a rendered target grants writer admission.

**Channel.** The `colab.render.questions` request carries a closed `reviews` array of
`{id,title,closed}` (at most 50, unique IDs, none shared with a question, group or reading anchor) and its
closed response carries `reviews` of `{id,selector,threads}`, drawn only from the current
request: the quote must equal the admitted title and only requested thread IDs are accepted. The
frame returns, for a section, only threads whose quote is exactly the whole heading. `closed`
only changes the fade, so a change of it keeps the resolved anchors; a new title does not. Unknown
fields, stale IDs and over-budget responses are ignored.

### Inline annotation conversations (#1587)

The Annotate control beside a selection opens one plain trusted-parent input in a
small anchored window at that span. On the first committed turn, the same input
continues below the thread's user turns, agent state and admitted replies; Comments
and Chat do not open automatically. The header and composer stay stationary; only
messages scroll. The window fits its header, quote, turns and composer without
reserved history height,
growing away from its selection edge up to the available viewport height. Only
history scrolls beyond that cap; the field and Send stay visible independently of
document bounds. The shared conversation history opens at the bottom and follows
new record identities while the reader is within 24px of the bottom. Above that
threshold, arrivals preserve the reading position and show a "New messages" text
action at the history's bottom edge. Activating it or manually returning to the
bottom clears it. An arrival that lands above the visible part, such as a late answer
under its question, shows the action to a reader at the bottom too, and moves nothing
that a reader further up sees (#9369). The action then leads to that arrival: it stands
at the history's top edge, centred, with an up arrow, and clears once the arrival has been
on screen. With arrivals above and below, only the one above shows first.
Only what comes in before a turn that was there lands above: a history that loads, or many
turns that come at once, stand at the end. This device's own new turns always follow latest. A delayed
admitted reply is an arrival; edits to existing replies, cloned publications and
size changes are not arrivals. Size changes retain following, and reaching the
bottom after resizing also clears pending state, including when every message fits.
Its placement is cosmetic; the captured quote
selector owns the thread anchor. With the mention list closed, Enter sends,
Shift+Enter inserts a newline, and Esc closes the input (an unsent draft is kept).
While the list is open, its first available option is highlighted; Up/Down wrap,
Home/End jump, and Enter, Shift+Enter or Tab inserts the highlighted agent without sending.
Esc closes only the list and keeps the text. Typing filters the options; no match
closes the list. Clicking an option is equivalent to Enter. IME composition does
not navigate, choose or send. There
is no confirmation screen or automatic send. The popover closes with its ×, with Escape from anywhere
inside it, with a press outside it, and with a selection cleared by a page click while
no nonblank message is typed; none of these interrupts a send in flight. Typed text is kept
for the page (see Draft retention) together with bound mention UUIDs and restored, with a "Draft kept"
note, when the same selection is annotated again; a known thread reopened from its marker restores the
draft into its Discussion view.
After a thread exists, an outside page press collapses it even with a typed draft;
Close never resolves or sends. The anchored collapse action uses ChevronUp with accessible name "Collapse thread" and help "Collapse · Esc"; Resolve uses CircleCheck, named "Resolve thread" in the anchored window and "Resolve" in the drawer. Existing writer-owned Resolve collapses only after
a successful explicit action; failure retains the window and draft. A live source revision preserves the mounted composer, its unsent text and frozen
quote/rectangle, even when the quote no longer exists in the updated page. Explicit
Send uses that captured quote; cosmetic resolution may then show the thread as
detached. After cosmetic resolution finds the quote missing, both the composer
and open thread show: "This text changed on the page; your note keeps the original quote."
Renderer loading leaves discussion inputs, focus, caret and agent list usable;
sending uses the frozen quote and remains subject to current connection admission.
Open threads, Comments/Chat panels and their drafts also survive source
revisions. The window scroll offset is retained on a best-effort basis within the
new document's bounds; no exact re-anchoring is required. A different page ID resets
this page-local state. Chat, thread replies and new annotations share one Message
field (accessible name only), one status row and one Send. With no bound or exact
mention, Send records a plain comment and prepares no Ask, including in Chat.
Exact typed `@name` binds on whitespace, punctuation or Enter only when one current
directory entry matches; picked listbox options bind the same machine/agent UUID
pair. Unknown names remain plaintext with "No agent named @name. This posts as a
comment." Ambiguous names open the list and block Send until explicitly chosen or
removed. Fuzzy matches never select a destination. Removing/replacing a token removes
its binding; repeated mentions of the same pair count once. Each fresh message in
Chat, an annotation or a reply seeds the page's [Owner](#one-owner-of-a-page-9439) from metadata on
its first visible frame when the page/viewer-device toggle for it is on (the default).
The chip's original label and agent UUID come from metadata. The machine stays unresolved
until exactly one current directory entry matches the agent UUID. Labels never
select a destination. Loading, absent or offline directory entries do not remove
the chip or hide the toggle; the existing checking, unknown and offline states
describe availability. An existing or deliberately edited draft wins, including
an edited empty draft; late metadata only fills an untouched draft. Directory
arrival updates the chip in place without reseeding, duplicating it or replacing
the text, focus or selection. Removing a chip suppresses it for that message only,
never reseeding during directory replacement.
When that draft has no mention and the page has an Owner, the existing
hint makes the comment-only outcome explicit. Its `Ask @<owner>` action inserts
a manual Owner chip plus a space at the start, preserving text and shifting the
selection; it changes no preference and sends nothing. Chat uses the chip as its
recipient cue; annotation/reply hints derive their audience as before.
An explicit on adds a missing Owner chip to the open draft; off removes only a
proven default-added chip, preserving manually typed/picked mentions and surrounding
text. The preference is a storage-safe, device-local convenience, never authority.
Provenance stays in editing/page memory and is stripped from the encrypted
v1 draft format; restored unknown-provenance mentions count as manual. Pending
references may omit the machine UUID; existing paired v1 records still load.
Every mentioned Send still needs a unique current admitted machine/agent pair,
and an unavailable machine or missing Ask binding retains the existing refusal.
Bound mentions are atomic, flat chips with the small radius token: a solid online dot, muted offline
state, or a dashed not-found border. Unknown/unavailable presence is labeled explicitly.
Same-name agents include their machine name. Hover/focus exposes the full name,
machine and state; the trailing remove action drops the binding without sending.
Missing/ambiguous UUID entries block Send until replaced/removed. Renames retain
the bound UUID pair and original message text. Chip decoration never enters the plaintext.

One Send freezes exact text and context, records one comment through the existing
own stream, then prepares and sends one independent Ask per distinct mentioned UUID
pair, at most eight. A ninth distinct recipient blocks before the comment or any Ask.
Each Ask has a new operation ID and its own signed record, outcome and reply; a
recipient's failure neither retries nor suppresses its siblings. The verified Remote
grant and current machine/agent UUIDs retain routing admission. An offline saved
agent on an online machine may receive through the core inbox; a disconnected
session or unavailable/replaced directory fences mention Sends while keeping the
same editor, draft and caret. Directory recovery uses only the page's reconnect (automatic
and explicit) or Try again. A plain comment remains available under content-write admission while
directory discovery loads or fails.
Composer copy comes from the page connection owner: ended shows the same ended
sentence/action as the page, reconnecting shows "Reconnecting…" with Send disabled
and the draft retained. Connection guidance takes precedence over recipient/discovery
hints, but never hides an explicit Send failure. Every pre-publication refusal keeps
the draft and displays a composer-local `role=alert` directly below the field,
with plain failure guidance and a closed reason reference. Only the failure mark
is coloured. Empty drafts keep Send disabled without an alert. That notice survives
connection changes and automatic editor normalization; a deliberate text edit,
explicit retry or successful Send clears it. Repeated
refusals are announced again. Already recorded or uncertain turns retain their own
status: S2 and S13 use neutral saved text with no failure mark or error colour,
still announced as alerts. A post-record failure clears the composer draft, keeps
the recorded fence and existing thread action, and never offers a resend.

Send references describe only the local branch, never error text or identifiers:

| Reference | Branch                                                 |
| --------- | ------------------------------------------------------ |
| S1        | Another Send is busy                                   |
| S2        | A prior message was recorded with an uncertain outcome |
| S3        | The page is archived                                   |
| S4        | Posting is on hold                                     |
| S5        | The discussion writer is unavailable                   |
| S6        | Current recipient or write admission refuses Send      |
| S7        | Mentioned recipients have no Ask binding               |
| S8        | The draft is empty                                     |
| S9        | Capturing the message failed                           |
| S10       | Attachment preparation refused                         |
| S11       | Attachment preparation threw                           |
| S12       | Recording the comment failed                           |
| S13       | An unexpected failure followed recording               |
| S14       | An attachment became stale                             |
| S15       | The own-record leader refused a record conflict        |
| S16       | The own append was refused                             |
| S17       | The Remote session ended                               |
| S18       | The Remote session was evicted                         |
| S19       | The Remote sequence is unavailable                     |
| S20       | Evaluating Send admission threw                        |

These references are ephemeral presentation state, never persisted, sent, logged
with message contents, or used as admission authority.

Each Ask freezes and signs the exact composed text with the real thread and message
IDs. A trusted "Ask again" action can prepare one new operation for one unsent
recipient on the original comment, without another comment, upload or sibling Send.
It refreshes the directory and matches the original machine/agent UUID pair; names
never reroute it. Local preparation rejection or explicit `adopted: false` retains
the original capture in memory only. Chat keeps it with its message until successful
replacement or close, including across a later Send. It does not survive reload.
A retry pressed while the message still goes to other agents waits for them, then goes out once.
If it fails, the message says why, also when its recorded row has replaced the first one.
Such an agent is no longer announced as Sending.
A rejected directory lookup or
preparation is a definite pre-send failure. Show the failed stage without exception
text or credentials, with the original recipient's explicit retry on the Chat message. Missing adoption evidence or a thrown Send is uncertain.
A signed refusal is eligible only in the asking device's own stream, with state
`refused`, no reply, null request ID and a reviewed `REMOTE_REFUSAL_CODES` reason.
Every own Ask on the same thread/message/recipient must remain provably unsent;
accepted, held, dispatching, uncertain, failed, expired, cancelled, abandoned or
unknown-refusal records block another operation. Re-check/Abandon remain the existing
recovery choices for uncertainty, beside asking again under the same operation ID (#9404); they never
permit a new operation. While asking again is offered, Check again
is not: asking again reads the state first.
Preparation uses `retryOf` absent for ordinary Send, null for a trusted local failure,
or the old operation UUID for a signed refusal. The fresh signed intent keeps the
same thread, sole message ID and machine/agent UUIDs, with a new operation ID. A
signed-refusal action captures the current original comment and only preceding
conversation; a local action re-admits its earlier captured references/revisions.
A pair-scoped Web Lock encloses the block-check, a durable marker write and adoption.
The existing IndexedDB record store holds only the latest replacement operation UUID
under the space/page/own-device/thread/message/machine/agent key. A marker whose own
admitted record is absent or not a typed pre-effect refusal blocks even a stale tab.
Read/write errors fail closed. Release is allowed only on authoritative `adopted: false`;
a later admitted typed refusal permits the next explicit replacement. There is no
history or plaintext in the marker. Existing per-operation locks and immutable record
rules still apply. The shared action fences trusted events, double activation, blocked/unmounted/replaced bindings and stale
context. All old outcomes remain unchanged; the new outcome is its own row and
there is at most one action per recipient group. Reload may restore a signed-refusal
action only if the entire own group still satisfies the predicate; it never sends.
Only the previous turn (the latest prior user comment with its verified agent replies) is
included as quoted data, capped at 2,000 code points and marked `… (truncated)` when cut, followed
by a pointer line naming the thread, how many earlier turns are not quoted, and
`tmt page threads <page ID> --thread THREAD` with the page's own full ID to read them (#6002,
#6012). The anchored passage in `Quote:` is
capped and marked the same way; the thread keeps both whole. All captured references/revisions,
quoted or not, are rechecked before signing. Display timestamps never determine record ordering or
authority. Deleted/stale context and byte overflow refuse. A failure after
comment publication retains that comment and shows the outcome; it never automatically resends.
The input and conversation show the composed text; no surface offers an on-demand
view of the transport message. Frozen bytes, including the quote and captured
context, remain in the existing Ask record. Held approval stays inline; approval
itself happens on the machine through Remote.
The existing ledger, expiry, recheck, abandon and uncertainty rules still apply.
A transient observation read failure shows the existing warning in the anchored
window. Subsequent permitted observation continues through the same bounded
observer; a successful cycle clears the warning without another dispatch.

Answer batches (#2875). One trusted Send of an answered question group publishes one answer
comment per answered question, each in its own question thread, then asks each recipient
once. That Ask is the ordinary signed send input: `thread` is the canonical thread, the
thread of the first recorded answer in tab order, and `messageIds` are the sorted, unique
IDs of every recorded answer comment of that Send. No signed field, record kind, stored
record or Remote path changes. Before capture the parent rechecks that each comment is this
device's own undeleted answer comment (`Answer to “<question>”: …`) to a question of the one
`tmt-questions` group the admitted page source names, in an anchored thread at
its recorded revisions, and that the answers follow the group's tab order with no question
twice; otherwise nothing is asked. The frozen message is the ordinary frame (page, link,
`Quote:` the canonical thread's anchor text) whose `Comment:` is `Answers to <N> questions:`
and one `<question>: <answer>` line per answer in tab order, without each answer's page and
recipient lines, and with no earlier conversation. A message over the 64 KiB cap is refused
before any comment is published. A failed comment means not confirmed recorded, including
an error before publication or a lost acknowledgement; it is excluded from this Ask and
its draft remains for a later explicit Send, which publishes it again. A late first
comment may leave an extra record superseded by `currentAnswer`, but no agent is asked
about that failed outcome. There is no same-ID recovery handle. One recorded answer is
the single-comment Ask above. The
reservation key and the `retryOf` check use the sorted message-ID set (the single-comment
key is its one-element case, unchanged), so a failed or uncertain batch Ask is retried as
the same batch for that recipient, never split and never per question. `conversationAsks`
returns a batch Ask for every question thread holding one of its comments; its reply, reply
notification and captured earlier conversation belong to the canonical thread alone. `Change
answer` is a new comment and an ordinary single-comment Ask; the batch is untouched.

On a paired page, Chat and comment Send retain the captured text and its destination in the
existing encrypted device draft store before showing an echo that replaces the draft or starting
publication. If retention fails, the composer keeps the text and says drafts are not saved. A
second explicit Send can publish without a recovery copy. The browser warns before leaving while
retention is pending or failed. With a retained copy, a reload can show the text as unconfirmed
with the existing possible-delivery warning. The entry's key names the ID that its message is written
under. Verified discussion that holds this very message clears the entry, for Chat, comments and
answers alike; equal words never do (#9419). Until the discussion is read no entry is shown. A retry
keeps the ID, so a message whose first write did arrive is not written twice. A copy is unconfirmed only once its send ended unrecorded or when an earlier visit left it,
never while this tab still records it (#7544). Chat lists its unconfirmed copies and counts them,
with a failed send, on its rail button; Comments lists its own, and with Comments closed the shell's
notices row names them. The page body never does. Restoring text to Chat, a
comment quote, or a live thread is an explicit local action and never republishes it. The signed
writer and exact-envelope recovery rules are unchanged.

Files of a message are uploaded before its record is written, and until then only the open page holds
them (#9337). The message's own line says that they upload, with a percent, and then that they are
stored; it keeps that line while the page is open, so nothing moves. The browser warns before leaving
until the record is written. The recovery entry's key names the files (`unconfirmed:chat:photo:<id>`)
until they are stored. An entry that still names them was not sent: the notice says so, and that the
files are not saved. When the draft store refuses to rename the entry, a mark in `localStorage` says
that its files are stored, and the notice says that the message may have been sent. The words alone come back; the files never enter the draft store.

The Comments overlay opens one annotation or page-level thread directly.
Its Open / Needs you / Resolved / All filter and Previous / Next arrows use the authenticated
thread projection, existing creation-order numbers and attention metadata; opening
performs no additional discussion read. Position (`n / N`) is text, not navigation.
The selected thread stays selected while Comments is closed and reopened. A margin
marker and a Thread notification select the same Discussion view; a route fragment
restores that selection without acknowledging new status. An anchored window exists
only for a new selection and the first thread it creates. Page-owned drafts survive
switching threads and closing the panel. Page-level comments are sent from Chat; the Discussion window does not offer a separate creation action.
In Discussion, Resolve and Reopen retain the conversation, quote, messages, composer
and unsent draft in the same mounted window. Resolving does not collapse it or
advance to another thread, even under Open. The header action changes to Reopen;
unknown or ambiguous recipients remain visible as Not notified. Resolve all confirms a
snapshot of the open threads in the current filter, then admits once and publishes their
statuses in the fewest own updates that fit (at most 32 records each, within the update
size); a refused thread or update leaves the other commits in place and is reported in the
existing state line. A mentioned agent is assigned to its first successfully committed status
in the batch and notified at most once. Reopen can supersede remaining attempts for its status.
Agent replies join verified Ask records to comment IDs and remain attributed to their
agent. Overlay geometry does not reflow page content.
Shared Source, Agents, Files and Export drawers leave an 8 px
header/right/bottom gutter (4 px through 480 px), with top/right/bottom safe-area insets, an opaque
square surface and a 1 px border. The header remains visible behind the scrim. All drawers use the shared leaf
Drawer with native modal focus containment at every width. The first header or
author-frame backdrop press dismisses only, without click-through; a second press
acts. The shared Close button retains draft/attempt owners. Action and Manage radio menus use the shared top-layer Menu; autocomplete
remains a listbox. A nested menu consumes Escape before its drawer. Chat and Discussion
are non-modal panels with no scrim, trap or inert page, sharing the single panel slot
with the drawers. At wide widths each is a `dock-width` floating card with available viewport height, `space-l`
above the measured dock, shortened as needed to remain below the header on short screens;
at narrow widths it keeps `space-m` side gutters. The top is `space-m` below the top bar;
the bottom retains the measured dock clearance. History scrolls above the pinned composer. Its compact
single-row header holds Discussion, position, filter, previous/next, Resolve or Reopen,
Resolve all and Close. Escape on the page or in Discussion closes it, retains the draft,
clears passage selection and restores the opener when available; an in-flight Discussion
send or status change keeps the panel open.
A trusted non-editing `@` key opens the existing Chat under the same admission as
the dock's Chat action: a mounted, unarchived page and no other menu or
dialog. An anchored annotation does not block it. Only a mounted editable composer
receives focus and one literal `@` on opening; an already open Chat only receives
focus. Modified keys other than Shift, repeat and IME confirmation are ignored.
The existing draft, mentions and Send admission remain unchanged; no talk-scope
probe or dispatch occurs on opening.

#### Draft retention (#1924)

An unsent, deliberately edited, nonblank message (annotation, thread reply or Chat) is
also saved on the device so a reload or hot-module reload restores it. The saved form is
one record per space, device and page, AES-GCM encrypted with a device-local key that is
separate from the title-hint key and bound to that scope as authenticated data; it holds
the exact plaintext, the intact mention references (agent UUID and, when known,
machine UUID) and the draft's target (a thread reference, the frozen quote selector, or Chat), at most 32 drafts per page with the oldest
dropped first and each message within the comment limit. A change is written at once; the next write
waits ten times as long as the last one took, at most 400 ms. When a message is recorded, its recovery
copy and the same words in its box are removed in one write, and words that a load finds in both are
offered only as the copy, so a sent message never returns to the box (#9394). Restoring only fills the
composer. It never opens a window, prepares, sends, signs, revokes or reopens a
Session, and nothing in it is authority: recipients are revalidated against the current
directory as for an in-tab draft. A draft returns only to the exact space, device, page
and target, or to the owner's next pairing as below; a record that fails decryption, scope, version or shape checks is ignored
and replaced by the next write. A selection draft is listed under Comments as Saved drafts
with its quote and text until that quote is selected again or the draft is discarded; a
reply whose thread no longer exists is listed the same way. Nothing is deleted,
re-anchored or sent automatically. The send ledger keeps the original operation for any
adopted send, so a reload shows ledger state and never becomes a fresh send. When the
device cannot store drafts (unavailable, blocked, full), the draft stays in the tab and a
single line says `Drafts are not saved on this device.`; success is claimed only after
the storage transaction completed. Source-editor text is outside this record.

Stored words fill only a box in which nothing newer is typed, and only that box is drawn anew. Any
other composer stays the same element while drafts are read, with its words, caret and composition.
A composer reports each edit at once, not after its next render (#9459).

Pairing the browser again gives it a new device. Once the new pairing is proven to be the space
owner's, with the admission that [block draft recovery](#block-draft-recovery-after-pairing-again-6796)
needs, opening a page moves the message drafts that the owner's earlier pairings in this browser
kept for it to the new device's record. Each pairing is marked as the owner's while that admission
holds. Records of a pairing without the mark, such as a visitor's, stay as they are and are never
offered. A draft whose place holds newer words, or for which the record has no room, stays where it
is until a later open. The move copies before it removes, so a stop leaves the text twice and never
nowhere, and it only fills composers. The notice of an ended pairing says that the text is kept,
and shows none of it. A pairing that is not the owner's recovers nothing.

#### Block draft recovery after pairing again (#6796)

Colab can offer kept block drafts after a new pairing in the same browser profile and
origin. Listing, opening, migrating and clearing owner drafts require a live owner-device
session and verified Colab owner-device admission for the space in that session. Colab
rechecks that admission when it uses the namespace and closes it when admission ends.
A member, link reader, or different owner or space at the same origin cannot see or
alter these records. The old Remote grant plays no part in recovery.

The non-extractable key is local to the verified owner root, space and block-draft
purpose. On every unlock Colab compares the owner root recorded with the key to the
currently verified owner root. A failed comparison leaves stored records untouched.
Each draft record authenticates that scope and its page. This protects drafts at rest
and separates owner and space namespaces in the app. Script running at the same origin
can use keys in that origin's IndexedDB, including the older device-scoped keys. Drafts
and keys stay in this browser. A different profile or origin, or clearing site data,
loses access to this local copy.

A bounded, resumable migration uses the original device key and authenticated scope
to open a legacy record for the verified space. The old sealed record is kept until
its replacement is durable, and plaintext never enters storage. If the original key
is missing, Colab leaves that record in place and explains that the typing from that
pairing cannot be recovered. Recovered text enters the existing recovery offer once,
uses the ordinary conflict checks, and is never sent or merged automatically.

### Owner page and space-home header

Owner page and space-home header presentation follows the [page-chrome reference](../../../.agents/skills/tmt-colab/references/page-chrome.md): one row with the title, an original-author caption next to it, and compact actions in More (inside the TMT web shell the row sits in the shell's header slot and draws the title alone, because the rail carries the mark and names the module; a standalone row starts with the TMT mark and Work, below 480px the mark only, the wordmark kept in the brand's name). The display-only Remote identity (`local · <device>`) is in the header's accessible name (the brand link's name and title in a standalone row); it never supplies connection state or authority, and the connection chip retains its existing owner (below 480px its words lead the More menu as a non-interactive line instead of a visible header chip).

### Transient reply notifications (#2726, #2727)

Chat, anchored Thread and Answer replies use the shared presentation-only FIFO queue.
The parent reads admitted page Ask finals from this device's ledger and new live
comments in conversations where the authenticated Yours writer has participated.
Names, author HTML, renderer messages and Send outcomes cannot admit a reply.
Initial history and the binding's first available current view establish baselines,
including when it follows a cached loader snapshot; repeated
reads, edits, reconnects and remounts do not replay arrivals. Stable page/viewer,
writer and record identities select events; no new signed record or storage field
is introduced. Answer destinations use the question layer's checked association. Body labels cannot
establish participation or choose a destination.

A destination already visible and following the history end suppresses its
arrival. Trusted activation opens the existing Chat window and reveals the exact
reply, or scrolls the canonical Thread quote and opens its Discussion view in Comments with
the existing unresolved-anchor fallback. It never sends or creates a conversation.
Actual Drawer/Menu/Manage/attachment owners, an open anchored Thread window and
document visibility suspend the queue; closures cannot resume it while another
active surface remains. Held items retain FIFO order and do not re-announce.
Before display or announcement,
resume rechecks every retained/pending event against the latest admitted view and
silently drops withdrawn destinations. Header counts remain the persistent record.

Answer arrivals are suppressed only when their exact reply is in open,
visible block history. Activation opens the answer, scrolls and focuses the existing block.
The pointer-visible arrival outline uses the focus token and clears on blur or
the next pointer/key interaction. Activation never publishes a decision or Reopen,
creates a composer, or changes Send/recipient admission. Busy clicks are retained
behind the existing fence for at most five seconds; pending activation and reveal
are cancelled on page change, withdrawal or timeout with no late visible effect.
The destination remains accessible through normal Chat/Comments or inline blocks.
All three tags announce once on first display through the leaf's existing polite
region, deferred while suspended. There is no legacy announcer, relocation or
second event observer. Presentation grants no routing, recipient, Send or storage
authority.

### Page Chat (#1645)

On mounted documents the right column opens Chat. The outline can expand independently
or sit beside Chat. The Chat heading identifies the page Owner and shows activity and Close.
Only Chat restores its open state across pages in the same window. The heading's Pin keeps
a document tab in that window. Pin to Home in More uses the existing stored page pin.
More opens Comments, To-dos when available and Resources. HTML pages retain Selection mode
for picking rendered elements. Block pages use text selection or a block's Comment action.
A block marker opens the retained discussion below its block. The Comments list and HTML
markers use the panel. A panel pushes the page at desktop width when there is room and
otherwise lies over it. On phones Chat fills the screen.
Switching panels preserves Chat and Comments drafts and the mounted To-dos view. Close or
Escape retains the draft and returns focus to the opener when appropriate. A Discussion
opened by a marker returns to that marker when available. No close action sends a message.
Chat keeps its audience caption, scrollable history and shared message input.
Chat uses the same shared history owner and scroll policy as inline annotation
conversations: it opens at the bottom and follows new record identities within
24px of the bottom. Above that threshold, arrivals preserve the reading position
and show "New messages" at the history's bottom edge; activating the action or
manually returning to the bottom clears it. An arrival above the visible part is
told of and led to as there (#9369). This device's own new turns always
follow latest. A delayed admitted reply is an arrival; edits to existing replies,
cloned publications and size changes are not arrivals. Size changes retain
following, and reaching the bottom after resizing clears pending state, including
when every message fits. Closing retains the draft and admitted history. Enter
explicitly captures, freezes, signs and sends;
there is no confirmation screen or automatic send. Composed text remains in the
conversation; frozen transport bytes stay in the Ask record. The pane states that the conversation is visible to
everyone with page access.

Eligible verified replies in this device's Chat conversations carry a persistent
mark plus `Unread`, without a count, on the floating control; the Chat menu entry
also reads `Chat · Unread`.
The device-local seen position records reply identities, scoped to space, page,
epoch and viewer device; it is presentation only, not a signed read receipt.
Only a visible Chat history at its end advances that position. Closing, reload,
notification expiry/dismissal and reading older history do not acknowledge replies.
Other people's conversations and this device's own comments do not raise the mark.

Each asking device uses one designated null-anchor discussion thread in the existing
page/epoch own stream: `threadId` equals its writer device UUID. Creation batches the
thread and opening comment atomically under the existing writer lock. A second first
turn, from another tab, becomes the next comment of the thread that stands (#9350); when the
writer refuses its thread record because the other tab's is stored but not read yet, it waits up to
five seconds for it. Subsequent turns reply to that thread through the existing writer.
There is no new store or record kind. Ordinary Comments excludes designated
Chat threads; Chat shows every device's page-visible Chat history as one conversation in
the order of the comments' times (#9369). A new Chat comment carries its device's clock, but at
least one millisecond more than the newest Chat comment that device has admitted, from any writer.
So it stands after all its sender had, on every device and after a reload; two that cross on the way
may stand either way round, as may those after a comment that claims the latest possible time. A device's own comments keep their order. No time later than the viewer's
own clock is shown. Each input continues only its asking device's thread. Chat offers deletion of individual messages,
not its designated thread, so deleting a message does not prevent further turns.
Existing unthreaded Ask records remain
readable in Chat. The same captured-context validation and byte limits apply.

A team's Work page (#7314) keeps one Chat for the pages under it. On a page whose
`summary.parent` chain reaches a Work page, Chat writes to the nearest such Work page's designated
thread, in that page's own stream under its writer lock, and its audience caption names that page.
Each such comment carries `fromPage: {pageId, blockId?}`: the page it was said on (never the
record's own page) and, when there is one, a block of it (`vectors/discussion-v1.json`
`fromPageCases`). The field is optional and bounded to two generated IDs; comments without it,
including every earlier one, stay valid. The owner validates the hint's syntax and authenticates
the signed writer stream. The browser re-checks the named page against the live team subtree
when it renders the link. A writer can label a comment in its own stream with another real page
in the same team. The label alone cannot establish where the writer composed the comment or
grant access to a page. Owner-authored provenance is deferred to #7405. The Work page's Chat
shows "said on ‹page›" for a turn whose named page is still under it, and the Ask text names
that page for the agent. When the viewer
cannot open or write that Work page, Chat stays on the page's own thread and says so. A page under
no Work page keeps its own thread; stored turns never move.

Verified agent replies join only to their originating comment IDs. Chat and annotation
threads share one turn component and attribution: each reply has one agent-name,
agent-role and time byline followed by plain reply text. Pending, held and failed
outcomes appear as a quiet mark-plus-word line in the requester turn; delivery state
and recheck/abandon controls disappear when a reply exists, including an empty reply.
A verified reply can cite a structured block with a bare
`colab://block/PAGE_UUID/BLOCK_UUID` token. `tmt page block link PAGE BLOCK` prints
that token, or `{pageId, blockId, reference}` with `--json`, after local owner page
resolution and the same live non-row check as `page open --block`. It performs
no write, network lookup or browser handoff. The token is host-independent and grants
no authority. HTML pages, deleted blocks, table rows and unknown IDs cannot be minted.

The block menu copies a single HTTP(S) deep link for a visible structured block.
Opening that link uses ordinary page admission and the existing block anchor to scroll
to and briefly highlight its live target. A Chat or comment draft can represent either
the bare token or the same-page deep link as a block chip while retaining plain text
for send, drafts and CLI read output. In Chat and annotation history, the trusted parent
projects up to 16 distinct references in human or agent Markdown text into
`{blockId,label,state}` (#7542). It reads the bare token, the
`colab://page/PAGE_UUID#block-BLOCK_UUID` spelling and a Markdown link to either,
`[label](colab://…)`, where CJK text, brackets and punctuation, ASCII or CJK, may touch a
token; a token inside emphasis reads in place. Code, formatted links to other targets,
malformed IDs and over-budget references retain literal text. HTML pages and table rows do
not participate. The current visible structured projection supplies the heading text, the
first 40 characters of other block text, or the block type; another page's live non-row
block is named from the owner-only page catalogue, a topic by its code. Never use a title
supplied by a reply. An absent block resolves to a muted, inert Deleted block chip and
becomes live again if restored. Another page's block that a finished catalogue read lacks,
and a page token the owner's page list does not hold, resolve to inert Block unavailable and
Page unavailable chips; in a sentence such a citation keeps its author's link label. A
target whose read has not finished stays literal. A live reference is an input to the panel's local jump behavior,
which must recheck the current block; reference parsing never authorizes navigation,
a write, or sending data into the author-code iframe.

A thread turn leads with the shared avatar, name and muted time. Chat uses the shared
panel header with `Chat` and a `Close Chat` action. Only the person's own turn has a filled
bubble. Agent replies start at the left, unwrapped, below the agent's name.
Spacing separates turns, while local-day headings derive only from admitted
timestamps. An empty Chat shows `No messages yet` and teaches `@` only where
that action is admitted. The pinned composer is one bordered box: the field, then the existing
Attach and recipient controls at the start of its row and a primary `Send` (the paper plane and the word) at the end;
`Posts as a comment.` appears only without a recipient. In Chat, a manually edited
draft without the Owner mention hides the toggle for the default; a fresh default-only
draft shows it again. The stored preference and send decision are unchanged. Failed delivery shows
`✕ Not delivered` and the existing ask-again action labelled `Retry` on the message, in Chat and
in comments as soon as that agent failed, also while the message still goes to other agents.
Chat and comments reserve one delivery row per message. Sending, sent and delivered
keep the same space without dots on the person's message. One `Recheck` on hover or
keyboard focus checks all eligible current records for that message. Failures keep
their recovery action visible.
While an agent is observed working, three unwrapped dots sit where the reply text will
start, once per agent. The reply replaces them in place under the original message.
Sending and approval holds alone never imply that an agent has started working.
At the live end, Chat follows arrivals with a short height and opacity transition.
While reading earlier turns, incoming messages and history loads preserve the reader's
position. Sending a message on this device follows it to the end. Reduced motion skips
the transition.
Recovery actions stay bound to their original
operation, and the optimistic display does not admit a delivery or release a draft.
An owned Chat bubble has its message menu on its leading side. The control is
reachable by keyboard and takes no vertical space outside the bubble's normal turn.
Thread actions retain their existing Lucide icons and accessible labels. Agent activity follows the bounded working-state observation above; after its two-hour horizon the status is static and keeps its accepted ledger state and read-only recheck action. No
elapsed time authorizes a resend or changes durable ordering. Chat text never enters
the author-code renderer; highlights carry only anchor IDs, quote selectors and bounded paint-only ordinals.
The internal highlight message separates an optional unsaved quote from numbered anchors;
its admitted thread count bounds unique positive safe-integer ordinals.
Saved-anchor positions are exact `{id,top,rect}` entries with one known unique ID,
a finite bounded navigation top and a final-text rect using the existing selection
rectangle keys/bounds. The parent keeps one position map and clamps cosmetic window
placement to the canvas below trusted chrome. Rectangles remain untrusted display
claims and grant no open, send, focus or routing authority. Invalid anchor
keys, duplicate IDs/ordinals or out-of-count ordinals reject the whole message.
Numbers derive from revision-1 author-clock creation time over non-deleted threads,
with writer/thread UUID ties; deletion renumbers and resolved threads keep their
list number but have no page marker. The same number labels the list, thread header
and hover hint. Creation time and ordinals are presentation only, never trust or
dispatch claims; signed records and Remote/native wire protocols do not change.

## Sync and backend admission

**Channel boundary: split.** Edge admission, bindings and transport frames move to the remote relay; page, epoch, role and writer checks stay as colab's admission hook.

**Colab-v1 deliberately replaces #478 signed-edge admission** with Auth/Rules
or server-session admission of ciphertext, plus client verification and
machine-bridge signature/grant admission before effects. It claims no inherited
Remote transport authority. Before-effect verification is not edge verification.

Bindings transport immutable encrypted objects, signed statements, wraps and
bounded scoped cursors. Read/subscribe require page admission; append additionally
requires current writer/epoch, scoped stream and create-only sequence. Ack is a
scoped sync cursor only, never core X acknowledgment, task completion, deletion
permission or Send. Reconnect re-verifies the highest retained log head and
current epoch before accepting data/writes. Index fields or a successful socket
upgrade cannot establish authorship. Removed access terminates live subscriptions.
An upgrade that offers only `colab-sync-v1` (a tab loaded before #5876) is accepted under that
protocol only to send `{"type":"error","code":"upgradeRequired"}` and close; nothing of the space
is read or sent, and reloading the tab loads the current app.
A page connection may also offer [`colab-page-store-v1`](#a-tab-on-its-page) and `colab-commit-position-v1`. Neither is ever selected. The first
adds the `page-` messages of its section; the second only asks for block batch positions
([One batch entry](#one-batch-entry), #6735).
`colab-sync-v2` uses strict typed JSON control frames with version `1`, type,
space, page and epoch. The backend moves bytes, not Yjs state vectors. The wire
operations are:

| Type             | Additional fields / behavior                                                                                                                                                                                                                                                                                                                                                                                                                                                                      |
| ---------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `hello`          | `device, membershipRevision, cursors`; authenticated session/proof from upgrade, page/epoch admission before catch-up                                                                                                                                                                                                                                                                                                                                                                             |
| `catchup`        | `membershipHead, baseline, optional baselineObject, streams, more`; bounded pages of each stream's namespace checkpoints and subsequent tail                                                                                                                                                                                                                                                                                                                                                      |
| `subscribe`      | `cursors`; observe only the admitted page/current epoch                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| `append`         | `streamId, seq, envelopeHash, envelope`; create-only, exact frozen retry returns original receipt                                                                                                                                                                                                                                                                                                                                                                                                 |
| `save`           | `operationId, baseSha256, sourceSha256, source[, attachments \| hunks]`; owner device only; the browser's Save, prepared and committed natively                                                                                                                                                                                                                                                                                                                                                   |
| `savestatus`     | `operationId`; owner device only; what the page recorded for an earlier `save`                                                                                                                                                                                                                                                                                                                                                                                                                    |
| `saveresult`     | `operationId, state` and `revision[, merged, sourceSha256]` or `code, message[, conflicts]`, plus `childPage` where a `subpage.create` made a page, or `entries, nextIndex` of a `subpage.createBatch`; the one reply to a `save` or `savestatus`                                                                                                                                                                                                                                                 |
| `work`           | `operationId, action, body`; owner device only; one closed work action of the page ([Work](#work-4050)), prepared and committed natively                                                                                                                                                                                                                                                                                                                                                          |
| `workresult`     | as `saveresult`, plus optional `reason` on `COLAB_LINK_REFUSED` (the stable hierarchy reason above), and `childPage` for a `subpage.create`; the one reply to a `work`                                                                                                                                                                                                                                                                                                                            |
| `metadata`       | `operationId, expectedRevision, action, body`; owner device only; closed `question.handle` or `question.reopen` (`{id}`), `question.agent` (`{id, selector?}`, the serve resolves the selector), `template.set` (`{name, description?}`) or `template.clear` (`{}`), admitted as `template save` and `template remove` admit them ([Templates in the browser](#templates-in-the-browser-5076-5077)), or `html.checkbox` (`{input, checked}`), committed through the conditional content publisher |
| `metadataresult` | as `saveresult`; the one reply to a `metadata` frame; `savestatus` settles a lost reply for the same operation ID                                                                                                                                                                                                                                                                                                                                                                                 |
| `usage`          | no fields; owner device only; how full the page is                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| `usageresult`    | `usage` ([Page usage](#page-usage-and-requested-compaction-2846)) or `error: {code, message}`; the one reply to a `usage`                                                                                                                                                                                                                                                                                                                                                                         |
| `compact`        | no fields; owner device only; combine the root-local device's own stream                                                                                                                                                                                                                                                                                                                                                                                                                          |
| `compactresult`  | `report` (the compaction report) or `error: {code, message}`; the one reply to a `compact`                                                                                                                                                                                                                                                                                                                                                                                                        |
| `receipt`        | `streamId, seq, envelopeHash`; durable acceptance, not task completion                                                                                                                                                                                                                                                                                                                                                                                                                            |
| `broadcast`      | `streamId, seq, envelopeHash, envelope`; subscriber must verify before applying                                                                                                                                                                                                                                                                                                                                                                                                                   |
| `checkpoint`     | `streamId, namespace, seq, envelopeHash`; a notice that the serve stored a paired checkpoint; grants nothing                                                                                                                                                                                                                                                                                                                                                                                      |
| `ack`            | `cursors`; scoped delivery positions only                                                                                                                                                                                                                                                                                                                                                                                                                                                         |
| `awareness`      | `device, data`; bounded ephemeral presence, never persisted or authority                                                                                                                                                                                                                                                                                                                                                                                                                          |
| `error`          | `code`; one of DENIED, EXPIRED, STALE_EPOCH, INVALID, GAP, CAPACITY, CONFLICT, RESYNC_REQUIRED                                                                                                                                                                                                                                                                                                                                                                                                    |

### Implemented stream subset (#1156, #1166)

The externally driven local sync module implements the strict operations below.
Registration is #1162; `serve` composes mounted socket sync in #1211. Remote owns upgrade admission and
supplies the authenticated principal. The module takes an already-upgraded
nonblocking duplex stream, not HTTP headers.

Every client message is one UTF-8 JSON object with exactly the common fields
`version:1, type, space, page, epoch` and the operation fields listed below.
Epoch is a positive canonical decimal string. Duplicate/unknown fields, nulls,
wrong types, noncanonical values and unsupported operations reject.

| Client type  | Exact additional fields                                                 | Implemented behavior                                                                                                                                                                                                                                                                                                                         |
| ------------ | ----------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `hello`      | `device, membershipRevision, cursors`                                   | Device matches principal; one successful hello per connection starts server-driven catchup, then live delivery.                                                                                                                                                                                                                              |
| `subscribe`  | `cursors`                                                               | Empty list starts live delivery; nonempty list resolves cursors and starts catchup, then live delivery.                                                                                                                                                                                                                                      |
| `append`     | `streamId, seq, envelopeHash, envelope`                                 | Inline update or object reference; verify complete exact bytes and durably append before receipt. Kind `checkpoint` is accepted only for the sender's own stream, namespace `own`, at its head (`streamSeq` the head, `prevHash` the head hash); it is stored and receipted, then announced to subscribers as a `checkpoint` notice (below). |
| `chunk`      | `objectId, envelopeHash, index, count, bytes`                           | Complete the connection's pending referenced append or save; no standalone upload or partial append.                                                                                                                                                                                                                                         |
| `save`       | `operationId, baseSha256, sourceSha256, source[, attachments \| hunks]` | Owner device only. Inline source or `{objectId}` plus chunks; see Browser Save below.                                                                                                                                                                                                                                                        |
| `savestatus` | `operationId`                                                           | Owner device only. Answers from the root-local operation record; see Browser Save below.                                                                                                                                                                                                                                                     |
| `work`       | `operationId, action, body`                                             | Owner device only. Runs the write command's admission, then commits as the root-local writer; see Browser work actions in Work.                                                                                                                                                                                                              |
| `usage`      | none                                                                    | Owner device only. One `usageresult` from the serve's own snapshot; no state changes.                                                                                                                                                                                                                                                        |
| `compact`    | none                                                                    | Owner device only. One `compactresult` after the same combine `tmt page compact` runs, under the sync lock.                                                                                                                                                                                                                                  |
| `ack`        | `cursors`                                                               | Resolve retained scoped positions and release one frame credit; no deletion, core acknowledgment or application authority.                                                                                                                                                                                                                   |
| `awareness`  | `device, data`                                                          | Device matches principal; at most 4 KiB canonical base64url bytes, ephemeral.                                                                                                                                                                                                                                                                |

`cursors` has at most 256 strict objects `{streamId, namespace, seq, envelopeHash}`,
unique by stream/namespace. Sequence zero is an explicit bootstrap sentinel and
requires zero32 hash; an omitted namespace also bootstraps. A nonzero cursor must
match an exact retained update or checkpoint identity in that namespace. ACK validates
that identity even after its payload is pruned: partial chunks report the last admitted
position while consuming the existing frame credit, without granting read authority.
Hello/subscribe catchup additionally requires the matching payload; a retained receipt
alone cannot resume catchup after pruning. Unknown, wrong-namespace and hash-substituted
cursors return `RESYNC_REQUIRED`. A client restarts with zero/omitted cursors to receive
the latest paired prefix checkpoint and retained tail.
What is written to the page while the serve waits for a tab's ACK does not stop the catchup (#8348): the
tab gets the rest of its snapshot, and then those updates and checkpoint notices, in order. Past 1,024 of
them or 12 MiB the catchup stops with `RESYNC_REQUIRED`.
If compaction invalidates a cursor during catchup, catchup stops with
`RESYNC_REQUIRED` instead of silently skipping data. A tab that gets this while it reconnects keeps what was
typed and reconnects again with growing delays, as after a lost tunnel. It never ends the page. Store preserves the durable
receipt ledger, so pruning never permits accepting a sequence again.
An owner tab reconnecting to the same local Colab page MAY send the existing
nonzero `hello.cursors` with the last verified membership revision. It MAY do so
only if it still holds in memory the verified page fold and the exact stream and
namespace positions that fold has applied, for the same space, page, epoch,
owner key and registered device. Position advancement and fold completion MUST
agree. The replacement connection runs the normal Remote origin admission and
Colab owner admission again, then verifies membership and key material through
the ordinary catch-up path before using the retained fold. A baseline sent by
that path MUST match the verified baseline of the retained fold before the tab
can reuse it. The server resolves each cursor to its exact retained payload and
sends the missing tail under the existing rules.

If the retained state is incompatible, incomplete or over the cursor bound, the
tab discards it and opens with empty cursors. If a resume attempt cannot prove
its baseline, receives `RESYNC_REQUIRED` for its position or receives a valid
checkpoint of updates the retained fold already applied, the tab discards
that state and tries full catch-up with empty cursors at most once for that
reconnect. A typed unreachable error during offline session replacement MAY leave the fold
inert until a fresh admission succeeds. An admission refusal or revocation MUST
drop the retained fold from memory. A new
tab or reload starts with full catch-up. No retained state is written to storage,
and resume replays no object-channel operations.

An admission check or catchup that cannot read the store because SQLite stays busy or locked past
its 2 s timeout answers `RESYNC_REQUIRED`, never `DENIED` (#2956): it says nothing about the
device, and the client resyncs. A refusal the store answered keeps its code.
An owner device's or link session's append that cites an earlier membership revision than the log head is admitted when every membership
statement after the cited revision, up to the head, is page-scoped (see Page scope under the
statement table) and names a page other than the append's own: a page created or shared elsewhere
changes nothing for this page or this writer, and every authority fact (revocation, chain, role, page
policy, epoch) is read at the head in the same snapshot. Any other statement in that window, one that
names this page or is not page-scoped, leaves the append stale, and it answers `RESYNC_REQUIRED`,
never `DENIED` (#4088): the session's view is out of date, which says nothing about the device. A
window of more than 256 statements also answers `RESYNC_REQUIRED`. A revision the head has not
reached is `DENIED`, and so is one before the device certificate's own `membershipRevision`
(#4103). The device, link, role and epoch checks never use the cited revision: a revoked device, a
removed link or an ended epoch is refused although the write cites a revision from before it. The refusal stores nothing. The owner browser keeps no copy of this rule: it retries the exact
bytes of an interrupted own append, sends nothing again when its catch-up shows those bytes already
at the stream's head (the receipt was lost), and drops one only when the serve answers
`RESYNC_REQUIRED` after the revision the session would now cite has moved past the entry's, because the
signed header cannot change; it then seals the next write under that newer revision.
A receipt that does not arrive within 10 seconds replaces the connection instead of ending the page;
the interrupted write is settled there by the same rule, once, before its sender is told.
A write whose connection is replaced, at any step and whatever that step failed with, finishes on
the replacement the same way, once. A refused append is not such a write, though a refusal also
closes a link session's connection: its sender is told, and nothing is sent again. A send that outlives its Ask binding asks through the one that replaced it, and again only when
the first one adopted nothing; an uncertain Ask is never sent again by itself.

`append.seq` is positive canonical decimal text. `streamId` equals the principal
and signed author. `envelopeHash` is canonical base64url hash32. `envelope` is either
canonical base64url of the exact frozen model envelope JSON or the strict object
`{objectId}` (canonical 64-character lowercase hex). These alternatives have no
optional fields. Signed scope, sequence, object ID, hash and `update` kind must
match. Current caller-owned namespace/role/revision admission precedes the model
signature verifier. The server never opens ciphertext or decodes Yjs.

Server `receipt` has `streamId, seq, envelopeHash`; `broadcast` additionally has
`envelope` in the same inline/reference shape. Both use the common fields.
New appends broadcast to admitted subscribers, including the subscribed sender;
exact retries return the original receipt without a second broadcast. Server
`checkpoint` has `streamId, namespace` (`content` or `own`), `seq` and
`envelopeHash`, and nothing else: it names a checkpoint and carries none of it.
The serve sends it to admitted subscribers only after the checkpoint is stored and
paired, right after the receipt or result of whatever stored it: a browser's
checkpoint `append`, a `save`, a `compact`, `tmt page compact` or the combine
after a native write. An exact retry of a stored checkpoint sends nothing. A notice
grants nothing. A subscriber records it as an unseen cut, unless it already holds
that cut or a later one (a stale notice changes nothing); editing, rendering and
Save continue unchanged, and no cursor, cut or revision moves. The page revision
counts every checkpoint the serve holds, so a read fenced by that revision (a
document file, the export) first settles an unseen cut: the subscriber reopens its
connection once, and catch-up admits the checkpoint, verifying everything it
verifies today. A cut still unseen after that one reopen fails the read as
`changed`; nothing reopens a second time or on a timer. An ordinary reload or
reconnect admits checkpoints through catch-up as always. A notice that is not
exactly this shape closes the connection. Server
awareness has `device, data`. Scoped errors have `code` from the table above.
Malformed, oversized, binary or inbound server-only frames close with code 1008
and reason `INVALID`. Capacity never evicts accepted receipts or payloads.

#### Browser Save (#2032)

The browser publishes its whole source over this socket, never as a content update it signs
itself. Only a registered owner device may send `save`, `savestatus`, `usage` or `compact`; readers
and public readers are denied by the same per-frame admission as `append`, and the socket gains no body route and no
change to any body cap.

`save` carries `operationId` (a client-chosen generated ID), `baseSha256` (canonical base64url
SHA-256 of the UTF-8 source the editor started from), `sourceSha256` (the same for the new source)
and `source`: inline canonical base64url when it is at most 32 KiB, otherwise the strict object
`{objectId}` (lowercase hex SHA-256 of the source) followed by `chunk` frames whose `envelopeHash`
is `sourceSha256`, exactly 32 KiB each except the last. At most one upload assembles per
connection, at most `SAVE_CHUNKS` (64) chunks and 2 MiB, and it completes within `SAVE_UPLOAD`
(10 s) of the `save` frame; anything else, a digest that does not match the bytes, or a second
request while one assembles ends the connection with `INVALID` and commits nothing.

`attachments` is optional and is a typed change of the document's `meta.attachments`, never
free-form metadata: `{set?: descriptor[], remove?: attachmentId[]}`, each list at most 128. Every
`set` descriptor is a valid document asset (`namespace` `content`, `source.kind` `document`)
whose `sourceDigest` is the SHA-256 of the `source` being written, so a change cannot ride on
another source; IDs are unique across both lists. Descriptors are immutable: a `set` of an
existing ID must be identical (a no-op), a `remove` of an absent ID, a different descriptor
under an existing ID and a result over 128 are refused. The list is applied removals first, new
descriptors appended, and an empty result removes the key (absence is the no-attachment
grammar). The serve checks structure and source binding when the frame assembles; the isolated
decoder re-checks them and applies the change in the same atomic content update as the source;
native preparation additionally requires each added descriptor to name this space, page and
epoch and to be witnessed by its creator's own-stream creation proof, so the browser publishes
that proof first and waits for its own fold to admit it. A change that violates a check is a
protocol error (`INVALID`) or a terminal `rejected` result and commits nothing; a change
that leaves the list as it is publishes nothing. A change also may not make a short reference
(`colab-attachment:` and 8 hex digits) of the source it saves ambiguous: when the page held exactly
one descriptor with that prefix and the list afterwards holds several, the save is refused (the
same rule as on a [page of blocks](#attachments-on-a-page-of-blocks)). The browser checks the requested attachment change
against its projection. Only the serving machine prepares content updates.
Both sides check
[`attachment-change-v1.json`](vectors/attachment-change-v1.json) (oracle
`attachment-change-reference.py`).

The serve verifies the digest, then prepares natively exactly as `tmt page patch` does
(`page::prepare_publication` in the isolated decoder) from its own fresh read-only snapshot,
outside the sync lock, with the base-source digest as a precondition. It then re-takes the lock
only to commit through `commit_publication` with the same fences, so a page that moved while the
save prepared refuses as `COLAB_STALE_BASE` and never overwrites the newer content. A commit is
signed by the root-local writer (`Keyring::local_writer`), the same stream the CLI publishes on,
never by a browser device: the browser holds no content-signing authority, and its edit appears
in catch-up under the root-local stream. Subscribers receive the same ordered broadcasts as for a
CLI write. A source equal to the page's current source is `unchanged` and publishes nothing.

`hunks` is optional and is how an edit survives a change made elsewhere: the editor's change as
anchored hunks against the base it opened, `[{oldStart, old, new}]`. Each `old` is non-empty whole
lines (the removed lines with up to three lines of context on each side), `new` is what replaces
them, and `oldStart` is the 1-based line of the base where `old` starts. At most 64 hunks, and the
whole frame stays within the 64 KiB frame limit, so an edit too large to anchor in one frame is
saved as a whole source, as before. The serve uses them only when the page moved since the base
(`baseSha256` no longer matches the page): it places them on the page as it now is with the rules
of `tmt page patch --diff` (each `old` must match exactly once at a line start, or once at its stated
line when it occurs more than once; all hunks apply or none does), prepares that result against
the page and commits it as for any save. A page still at the base is saved from `source` and the
hunks are not read. A page that moves again between the evaluation and the commit has its hunks
evaluated once more, at most three more times, and then refuses as `COLAB_STALE_BASE`. A save with
`hunks` and `attachments` is `INVALID`: an attachment change is bound to the editor's own source,
which a merge replaces. The browser tests each case with the shared evaluator's rules and never
evaluates hunks itself.

`saveresult` has `operationId` and `state`: `committed` or `unchanged` with the opaque `revision`
(a `committed` result of a merged save also has `merged: true` and `sourceSha256`, the digest of
the source the commit holds, which the editor never had, so it can tell when its own view shows
it), `rejected` with the stable `code` and a person-readable `message` (`COLAB_PATCH_CONFLICT`
also has `conflicts`, the 0-based indices, ascending and as sent, of the hunks that do not fit,
and nothing is written), or, for `savestatus` only,
`pending` (the save is still preparing, even if its connection is gone, so its outcome is not
final) or `absent` (the operation never reached the page, so nothing changed). It is the one reply to a `save`
or `savestatus`. A wide fan-out may end the originator's connection with `RESYNC_REQUIRED` before
its reply; the browser then reconnects and sends one `savestatus` for the same ID, answered from
the root-local operation record by (page, root-local stream, `operationId`). A reused
`operationId` with different bytes is `COLAB_OPERATION_CONFLICT`, and so is one whose recorded
outcome exists when the new save would change nothing (an operation ID answers only for the
save that used it, never `unchanged` for another, including a different attachment change). The browser never resends a
save: an unanswered status names the original ID, and a later Save is a new operation.
A `blocks` batch is different, since more typing waits behind it: the browser asks on each new connection until it
has an answer, and sends an `absent` batch again with the same `operationId` and bytes.
The browser queues concurrent save, work, blocks, metadata and status requests in admission order
on one connection. Each retains its operation ID, base and deadline. Closing the connection or
expiring a request before it sends leaves that request unsent. A sent request keeps the status
recovery described above. The browser refuses a source over 2 MiB before sending, naming its
size and the limit.
Measured with incompressible fixtures through the real door: a fully different 1.5 MiB source
replaces a 1.5 MiB page repeatedly, exactly 2 MiB saves onto a small page, and 80 consecutive
8 KiB-growth saves each land. Replacement of a page by a fully different 2 MiB source is bounded
by the same tail as the CLI write above.

### Implemented catchup and chunk protocol

Owner discovery on the mounted socket uses read-only `GET /api/session` and
`GET /api/pages`. Missing or non-owner context returns 403 JSON `{code:"DENIED"}`, and so does
every data route for a device whose revocation the serve has recorded, registered or not.
Session returns exactly `{deviceId, publicKey, grantRevision, name}`; revision
is decimal text. It works before Colab extension-key registration and forwards
no credential. Pages returns exactly `{spaceId, ownerKey, revision, projects, pages, pageIds}`;
`projects` is the space's [project names](#projects-3747), sorted by code point;
`pages` names no deleted page. A row carries `shortLength`, 9 to 36, when the first 8 characters of
its ID do not name it alone among all pages the space has had, deleted ones included; that many do.
The app also accepts an optional display-only `pageType`, exactly `blocks`, on a row: with it, the
frame of a slow first open draws the page's head in its place, and without it the ring alone. No serve
sends it yet, because an app that was loaded before it was known refuses the whole list.
`pageIds` repeats the IDs of `pages`, in ID order, each exactly `{pageId, deleted: false}`. Only an app
loaded before #8678 uses it: it refuses a list without it, and its reader would then see an error
in place of the notice to reload. It goes once no release before #8678 is upgraded from.
Browser discovery caps the complete serialized metadata response at 2 MiB.

### Live page list

The owner list also carries `listToken`, 64 lowercase hex digits: a digest of every listed page's
store fingerprint, opaque to the browser. Each row may carry `revision`, the page's revision token
exactly as `tmt page read` returns it (`v1:` and 64 hex digits), with `contentRevision`, 64 lowercase
hex digits; a page whose epoch an equivocating stream froze has neither, and the list still names
it. A row carries both or neither. `listToken` moves with any membership statement and with any
page's content. `revision` includes the [page head](#trust-root-statements-and-device-chains), so creating or archiving another page leaves it,
and a statement that can concern every page (a member, a link, a revoked device) moves every page's
revision. `contentRevision` is a digest of the page's progress
(its epoch and content counts, the fingerprint without the membership head), so it moves only when
the page's own content does ([#6179](https://github.com/tmt-ninja/tmt/issues/6179)). It is opaque,
never a write fence, and only says which pages a follower must read again. A page whose fingerprint
did not change adds no traffic.

`GET /api/pages/after/<listToken>` is the same owner-only read held open: it answers with the full
list as soon as the list's token is no longer `<listToken>`, and otherwise after the hold with
exactly `{listToken, unchanged:true}`. The serve checks every 250 ms (`PAGE_LIST_POLL`); while the
store's write generation (SQLite `data_version` and the serve connection's own changes) is the one
the last token was made at, a check reuses that token instead of digesting every page again. It holds at
most 10 s (`PAGE_LIST_HOLD`) and at most 4 such reads at once (`PAGE_LIST_HOLDS`); a fifth gets 503
`{code:"CAPACITY"}` at once and is never queued. A read whose client leaves, or whose serve stops,
ends at once. The hold must stay under Remote's mounted-reply deadline, `limits::MOUNT_RESPONSE`
(15 s) in `extensions/tmt-remote`; a change to it changes this one. It need not stay under the 3 s
grace a serve gives its Remote to stop (`REMOTE_STOP_GRACE`): at stop the door closes in-flight
mounted requests as it closes tunnels ([#6171](https://github.com/tmt-ninja/tmt/issues/6171)), so a
held read never delays it. A held read takes one of the door's 32 connections (`limits::SOCKETS`) and one of
the serve's 16 non-tunnel workers, never a sync tunnel. A non-owner read is 403 `{code:"DENIED"}`, a
malformed token 404, and a method other than GET or an upgrade `{code:"INVALID"}`.

A browser holds at most one such read for a mount, however many tabs and pages listen
(`PageListFeed`). Browsers allow six HTTP/1.1 connections per host across all of a profile's tabs,
so a held read in every tab would queue behind each other and starve the origin. The tab holding the
Web Lock `colab-page-list:<mount>` reads the list once, holds with its token and holds again after
each answer; it posts each list's revisions on the BroadcastChannel of the same name, and answers a
new tab's `hello` with the latest. The other tabs only listen: a message that is not exactly
`{v:1,type:"hello"}` or `{v:1,type:"revisions",listToken,revisions:[[pageId,revision,contentRevision],…]}`
(a canonical list token, at most 4,000 canonical page IDs, revision tokens and content revisions)
is ignored, and a valid
one is only a hint that pages moved, since every tab compiles from its own verified page reads. The
hint also decides whether a page open may reuse the last verified owner list (below), so a forged
same-origin broadcast can at worst open a page from a stale but authentic verified list. A
tab that becomes visible takes the lock (`steal`), so a hidden or frozen holder never stalls the
rest; at that handover the old read is cancelled as the new one starts, held on the last token the
tab heard, so a handover reads no whole list (a stale token only answers at once). When the holder closes, a waiting tab takes the lock. Where
`navigator.locks` or `BroadcastChannel` is missing, each tab holds its own read and the serve's cap
bounds them. A refused or failed read is never shown as an error: the reading tab waits 30 s
(`PAGE_LIST_BACKOFF_MS`), reads the whole list once and tries a held read again. Only the mounted
owner transport has the live list. A page open on that transport reuses the owner list the last open
verified, for the same session, while the live list names the same revision for the page (the token
covers its epoch, cuts and the membership head); otherwise it reads and verifies the list again.

A serve running from an installed release (`<lib>/tmt-colab/releases/<id>/tmt-colab`)
follows the install's `current` selection (`serve/release.go`); version direction belongs to
installation, not Colab. A different release with a different receipt version is checked
at most every five seconds while serving, including background and JSON modes. The release
must remain under the same `releases` directory, with an owned regular executable matching
its receipt SHA-256 (bounded to 512 MiB and ten seconds). The selected executable's hidden,
read-only `serve --upgrade-check --json --no-open` confirms its bundled app, existing root
keys and supported store before any cutoff. It does not migrate, open a door or pair a device.
The check and the replacement call the Core that started the serve. When that executable is gone,
they call `bin/tmt` of the serve's own installation.
A failed check leaves the old service live, with its own release's decoder, and prints one
warning naming both versions and
`Run tmt page stop, then tmt page serve --background.` It is not final: the same version is
checked again after five seconds, then after twice the pause before, up to five minutes, until it
passes or another release is selected. As long as the last check failed, every `tmt page` command
except `stop` prints the same text on stderr, because a background serve's own output is not kept; a
command that fails in JSON mode prints only its error. Commands read this from the owner-only
`POST /.tmt/colab/local/serve-release`. The same session-admitted
`GET /api/serve-release` returns `{running, installed, restartFailed:true}` for that failed
selection; otherwise the existing `{running, installed}` or `{running}` shapes apply.
Versions are at most 64 characters of `[0-9A-Za-z.+-]`; malformed selections and development
binaries cannot start a replacement. A same-version reinstall remains unchanged.

A verified replacement waits up to 60 seconds for an idle point, then fences new requests
and peer writes. Admitted page saves, attachment work and commits finish before the old
socket and store close. The new service opens the store through ordinary startup, applying
its existing migrations. Normal stop first reaps only a Remote door this serve started;
an attached door stays up. The selected release then execs in place and performs normal
startup, attaching or starting Remote as usual. An owned door has a brief outage and Remote
reuses its saved port, so page links stay unchanged. There is no guardian, ownership handoff,
browser opening, pairing or installer hook. Failure after the
cutoff makes no rollback claim: `COLAB_RELEASE_REPLACEMENT` and the private failure record
name the selected release and manual recovery, and the service exits unsuccessfully.
An older serve that predates this behavior still needs the named manual restart. Browser
reload remains explicit and follows the existing draft rules.
`pages`is sorted by page ID, at most 4,000 entries, each exactly`{pageId, epoch, sharing, history, archived, retentionDays, lastUpdateAtMs,
projects}` plus `pinned:true` on a pinned page ([Pins](#pins-4356)). `projects` is the page's [display-only project set](#projects-3747). Retention and last edit use the same verified projection
as `ls/show`, defined in [Local management CLI](#local-management-cli-1307).
Local creation/epoch records own
existence; sharing/history/archive/delete derive from verified owner statements.
Absent sharing/history mean private/shared. Deleted pages are excluded. Titles
are encrypted content and never returned here. `revision:"0"`means no owner log
has been initialized yet. State faults return 503 JSON`{code:"UNAVAILABLE"}`.

Catchup is server-driven. Strict hello additionally requires decimal
`membershipRevision` (`"0"` means no verified log). Its first page carries
`membershipHead, baseline, streams, more`. The exact head DTO is
`{revision, statementHash, ownerKey, statements, more}`. Statements are canonical
base64url of exact stored statement-envelope JSON after the client's revision,
at most 64 per page. While head/membership `more` is true, later pages carry
`membership:{statements,more}` before stream objects or wraps. The pinned retained
head is the target for this catchup; unknown, missing or above-head revisions
return `RESYNC_REQUIRED`. Clients independently verify owner signatures, chain,
root pin and target hash; a client-side fork cannot be detected from the unsigned
revision alone. A statement entry is either an inline canonical base64url string
or exactly `{statementHash}`, with a canonical base64url hash32 reference to the
model membership hash. Envelopes above 32 KiB use references. A referenced
statement is the only entry on its membership page and is followed immediately
by scoped server `chunk` frames with exactly `statementHash, index, count, bytes`
beyond the common fields. Object chunks retain their separate
`objectId, envelopeHash, index, count, bytes` shape; mixed identities and unknown
fields reject. The transferred bytes are exact stored statement-envelope JSON,
not reconstructed payloads or a new raw-JSON hash.

Membership pages contain at most 64 entries and 60 KiB of encoded inline data;
the first page additionally respects its metadata/baseline wire budget. When the
first page supplies a `baselineObject` (inline or referenced), inline statements
may fit that budget, but any statement reference is deferred to the next
membership page. Baseline chunks, if any, stay consecutive first, so there is
only one pending assembly.

Statement envelope admission uses the existing model cap:
`floor((768 KiB + 1 KiB) * 4 / 3) + 2 KiB`, or 1,051,989 bytes and at most 33
chunks. SQL checks that cap before loading the transfer bytes. Chunk bytes/order,
consecutive delivery and frame credit follow the object-transfer rules below;
the client gives the assembly no deadline of its own (see the catchup paragraph on
reconstruction). Partial bytes never advance
or persist the referenced statement. Before admission, clients check strict model
syntax and payload digest, the reference's model statement hash, pinned owner
root/space, owner signature, next revision and previous hash. The completed
membership page must agree with its advertised target head before log persistence
and dependent chain/wrap/content admission. Invalid/oversized/interrupted transfers
discard partial bytes without truncating durable statements; payload admission
remains 768 KiB.

After membership, pages carry `wraps` addressed to the caller-admitted recipient:
owner devices/the management member, only the reader's link, or none for public,
ordered by numeric epoch, kind, recipient and revision. They include retained
epoch-advance and history-join wraps for the 64 latest retained epochs through
the requested epoch, and are bounded by 512 entries and 60 KiB encoded bytes per
page. An empty list means no wraps exist. Each stream-object page carries
`chains:[{deviceId,chain}]` (and `guest:true` for the writer of [a guest](#a-guest-8764)) with exact chain transport as canonical base64url for
its author if not already sent on the connection (at most 64 per page). Retained
revoked-author chains can be delivered: clients MUST enforce the verified log's
[signed-cut restrictions](#decoder-isolation-compaction-and-limits) on historical
objects before applying them. A chain never grants current authority.
An owner/management catchup may include retained prior-epoch content-writer chains in
that same field before catchup completes, deduplicated with the chains already sent and
within the same 64-chain limit. Link and public catchups receive no additional chains.
The browser classifies writers only from the pinned owner log and verified Remote device
identity, never from the server's list or a chain's unverified claims. Missing or excess
chains leave the prior-writer proof false without refusing the page itself.

`baseline` is null or canonical base64url of exact model baseline-descriptor
JSON, bounded to 8 KiB. Its scope/revision must match the admitted page/epoch and
retained head. The caller verifies its exact signed `epoch.advance` binding.
The owner engine produces and persists reset baselines; mounted owner catchup
reads the exact descriptor through `Store::baseline`. Native sync delivers the
matching scoped stored encrypted object after caller admission.
When `baseline` is non-null, the first page MUST also contain exactly
`baselineObject: {envelopeHash, envelope}`. When `baseline` is null that field MUST
be absent. `envelopeHash` is canonical base64url hash32 and MUST equal the signed
descriptor's `objectEnvelopeHash`; `envelope` is the existing exact inline
base64url envelope or `{objectId}` followed immediately by consecutive chunk frames. Later pages MUST NOT
repeat either baseline field. The first page still has empty streams; baseline
retrieval does not advance any device stream or cursor. Missing stored objects or
descriptor mismatches resync; malformed or hash/scope/kind/revision mismatches
reject, never substitute old-epoch source. The same frame credit and
complete-object admission rules apply.

Before publishing a reset view, the browser MUST finish owner-log verification,
match every descriptor field to the signed epoch transition, obtain the admitted
new-epoch wrap, and verify the exact baseline envelope hash, management-member
signature and `html/content` sequence-zero context. Its author is the pinned owner
management member, not a device certificate; its revision equals the descriptor's
revision. Plaintext is strict JSON with only `source` and `update` as specified in
[current-view baseline](#current-view-baseline-and-history-modes). The dedicated
Worker verifies the source digest, LP commitment and exact source/title projection
from that identical update before initializing a fresh content document. Apply
current-epoch tails only after that initialization; publish nothing on any failure.
Old-epoch envelopes and a missing baseline for a reset epoch MUST reject. The
browser implementation is tested with signed fixtures; those fixtures do not
establish native mounted browser E2E.

The first page has empty `streams` and `more:true`. Later pages carry
`streams, more` and the applicable membership, wraps or chains fields. Each stream entry is exactly
`{streamId, namespace, checkpoint, tail}`. A checkpoint is null or
`{seq, envelopeHash, envelope}`; tail is a list of those same entries. A page
contains at most one object: either the latest paired prefix checkpoint for
bootstrap, or the next update after the resolved cursor/checkpoint. All bootstrap
checkpoints precede tails. Each stream's tail merges both `content` and `own`
namespaces in shared sequence order; updates from either namespace are required
to verify the signed previous-hash chain. The final page has
empty streams and `more:false`. Clients do not re-request pages. Clients verify
all log, envelope and chain/namespace bindings before applying an object; a page
or receipt is not that verification. A stream sequences namespaces together,
so namespace-tail sequence numbers may interleave rather than being consecutive.

After hello, every server-to-client application frame (metadata, chunks, final
page, receipt, broadcast, awareness and errors) consumes one frame credit. At
most eight frames are outstanding; each valid scoped client `ack` resolves its
cursors and releases exactly one credit. Empty/unchanged cursors are valid for
metadata and partial chunks; they grant no object admission. An ack with no
outstanding frame is `INVALID`, so credits cannot be banked. No frame is sent
while credit is exhausted, even if the socket is writable. The reference and
all chunks stay consecutive across credit releases, with no interleaved receipt
or live frame; clients admit only the fully reconstructed object. Live frames
awaiting credit use the existing bounded queue and overflow still resyncs.
The client gives neither a reconstruction nor the whole catchup a wall-clock deadline of its own: a
reconstruction ends with the last chunk, a protocol violation (order, count, hash or size), or the
connection closing, and the catchup ends with the page's final frame, so a large page or a busy
server only makes the page open slowly. Liveness stays with the server's 30 s WebSocket ping and
the connection's close handling (#3975).
A read of the page's own objects (attachment configuration and content) has no deadline either: it
ends with its reply or the connection closing. An upload request keeps its own 15 s bound (#3982).
Pre-hello live-only subscribe remains available without the hello credit flow.

Pages are generated only when that peer's outbound queue is empty, its buffered
write is complete and frame credit is available. Store reads use a transaction, current-epoch fencing, SQL-side
payload-length checks and a bounded inventory of at most 256 stream/namespace
pairs per page scope. A larger inventory returns `CAPACITY`, without eviction.
Every page rescans the inventory: appends to already visited namespaces and newly
created streams are included before completion. Under the same server lock that
observes no remaining objects and queues the final page, the peer becomes a live
subscriber. Appends after that boundary broadcast behind the final page. Callers
must serialize authority transitions and sync writes through that server owner.
An empty-cursor subscribe remains live-only and makes no historical-data claim.

Large catchup/broadcast envelopes reference `{objectId}` with their outer
`envelopeHash`, followed by the server's chunks. On a live connection each chunk is one binary
message (#5876): a kind byte (`0` object, `2` statement), the 32-byte envelope or statement hash,
the index and count as big-endian u32, then the bytes; it continues the transfer the preceding
text frame named, under that frame's scope. The history channel, which wraps frames in JSON, keeps
text `chunk` frames using the same common scope
and exactly `{objectId, envelopeHash, index, count, bytes}`. An envelope over
32 KiB uses chunks. Raw `bytes` are canonical base64url, nonempty and at most
32 KiB; every nonfinal chunk is exactly 32 KiB. `index` and `count` are JSON
integers: consecutive zero-based index, positive bounded count, index below count.
Transfer scope, object ID, envelope hash and count cannot change.
Baseline transfers use the model's non-update envelope ceiling (16 MiB plaintext
plus authentication tag, framed header and base64/JSON overhead), exposed by the
browser model as `MAX_ENVELOPE_JSON`; their chunk-count ceiling is that serialized
bound divided by 32 KiB, rounded up. This does not raise the update ceiling below.
The same one-transfer rule and queue bounds apply, and the client gives the reassembly no
deadline of its own (see the catchup paragraph on reconstruction); a maximum accepted size
is not a delivery-time promise. Consumers retain
only one bounded incomplete object and apply nothing until exact reassembly,
model hash/signature and application admission succeed; abnormal close discards it.

Inbound append references reserve one transfer per connection. Its two-second
absolute acquisition deadline starts at the reference and never renews per chunk.
The serialized update cap is `(256 KiB + 2 KiB) * 4 / 3 + 2 KiB` bytes (integer
arithmetic), at most 11 chunks. Oversized aggregate bytes return `CAPACITY`;
invalid count/order/identity returns `INVALID` and discards the transfer. Deadline
expiry closes `INVALID`, including when no more input arrives. Completion alone
passes the full original append admission/signature/create-only checks; partial
bytes never reach Store or broadcast. Error, revocation, disconnect and drop
release incomplete bytes. The outbound object cap remains Store's 16 MiB + 2 KiB,
at most 513 chunks. No all-chunks-in-memory frame list is generated.

Both WebSocket frame and assembled-message payload caps are 64 KiB. The outbound
queue holds at most eight entries including a buffered write; a lazy object
transfer reserves an entry and emits one bounded frame per turn. Transfer bytes
are immutable/shared across broadcasts and bounded by the object cap per entry.
Overflow clears pending delivery and closes `RESYNC_REQUIRED`; catchup pages
larger than the queue budget are emitted lazily, never enqueued all at once.
A blocked write has a one-second deadline driven by the caller (`poll` or
`poll_at`). A transport that cannot close without flushing blocked ciphertext is
dropped. Authority is rechecked on every operation, delivery and caller-applied
change; previously written bytes cannot be recalled. Clients resync on abnormal
close. The foreground socket workers drive this library over accepted registered
owner upgrades. `registration::OwnerAdmission` reads a durable authority snapshot
on each check: active registration/device, certificate lifetime, pinned owner
management member and editor issuer, retained head and current page epoch. The
owner management member admits local pages regardless of its empty genesis page
list. Append additionally requires a membership revision that the window rule above admits (the
head, or an earlier one when every statement after it is page-scoped to another page; any other
earlier one answers `RESYNC_REQUIRED`) and an allowed namespace, and returns the registered extension signing key for model signature
verification. Upgrade verifies the full remote binding and device chain; repeated
Read checks do not redo signatures or reserve the SQLite writer. Catchup takes its
head from `Store::owner_head` and the exact persisted reset descriptor through
`Store::baseline` when one exists. Workers preserve upgrade read-ahead, drive silent transfer/write deadlines,
apply the tunnel cap/idle bound, and close retained sockets before shutdown joins.
An established connection sends a WebSocket Ping every 30 s (`limits::KEEPALIVE`) and the
browser answers with a Pong, so a quiet tab keeps bytes moving both ways inside the 120 s
tunnel idle bound of both this server and the remote door; a browser cannot send pings itself.
Without it every idle tab reconnected every two minutes, and each reconnect costs one journaled
Remote read (1000 per device per day, after which the agent directory is refused, #2170).

The #830 fixture used 64 KiB frames/messages, queue 8, receipt/tail capacity 64,
16 sockets, ten-second connection lifetime, two-second handshake reads and
one-second writes. L2 must pin product caps separately, with positive large-
update/chunk controls, strict framing, gap errors and slow-subscriber closure;
these fixture numbers are not production capacity promises. An overflowing
subscriber is explicitly closed with RESYNC_REQUIRED and must catch up; accepted
durable payloads and receipts survive.

Local storage uses extension SQLite/files and `colab-sync-v2` WebSocket. Colab's
local listener is only its owner-only socket `<dataRoot>/colab/door.sock`, which
remote mounts at `/r/<prefix>/x/colab/` (#1039): remote's door owns Host, Origin,
DNS-rebinding and cookie admission, and colab trusts the forwarded
`tmt-device-context` because only the owner can reach the socket. Its HTTP
handling uses bounded std-thread workers, workspace tungstenite and strict
framing. Upgrades require an active registered owner context or the page-scoped
[read-only reader ticket](#mounted-read-only-reader-sessions-1310). Public grants
no write/agent authority; a bare unauthenticated upgrade rejects before effects.

### `serve` and the Remote door (#1584)

**Modes (#2383).** Human `tmt page serve` starts a detached worker and returns once the serve
lock is held, `door.sock` is bound and the door is resolved (attached, started or local-only).
It prints `Colab is running in the background`, the status rows and the page link, `tmt page
stop` and `--foreground`. `--foreground` keeps the process attached until Ctrl-C or SIGTERM and
says how to run in the background next time. Bare `--json` is the foreground serve (supervisors
keep owning the process they start); `--background --json` prints the same line plus
`"background":true`. The launcher opens the page after the handoff, with the same settings and
flags as before; the worker never opens it. Rerunning human `serve` while it runs starts
nothing and succeeds: `Colab is already running` and the page link, opened under the same
settings; `--json` modes keep the error `COLAB_ALREADY_SERVING`. The handoff lifecycle (exact self-exec worker, one
startup deadline, no kill authority past the accept cutoff, no PID signals, the second-start
rule) is written once in the
[extension-serve contract](../../../contracts/extension-serve-v1.md). Colab
adds only its readiness record (the status rows and JSON line), the codes
`COLAB_STARTUP_UNCONFIRMED`, `COLAB_STARTUP_CANCELLED`, `COLAB_ALREADY_SERVING` and
`COLAB_READY_OUTPUT`, and a private bounded `colab/serve-error.json` for a failure after the
handoff. A door the worker started stays the worker's and stops with it.

`tmt page serve` is the one command for browser access. After its socket is bound it
learns the door only through Remote's public CLI, run through the invoking core executable
with a bounded call each (three seconds, 16 KiB), never Remote's files:

- `tmt remote status --json` → `{running:true,origin,path:"/r/<prefix>"}` **attaches**: nothing
  is started and the door is never stopped. `{running:false,...}` is the only answer that
  starts a door (next bullet). A Remote error envelope (`{error:{code,message}}` with a
  non-zero exit, for example `REMOTE_SERVE_OUTDATED` from a serve that predates `status`) is
  shown as Remote wrote it, with no start attempt, because a second door would race the one
  that may be running. No answer at all (missing command, timeout, malformed) is the install
  line below.
- `tmt remote serve --json` is started as a supervised child in its own process group and its
  first stdout line `{state:"ready",address,...}` gives the door (15-second bound; Ctrl-C
  aborts the wait). If startup fails, Colab reads a bounded first line from stdout and stderr
  and shows a Remote error envelope through the same warning path as a status error;
  the message retains Remote's port and explicit `--port` choices. Other stderr diagnostics
  keep streaming. Colab passes no port: Remote owns port reuse. On Ctrl-C or SIGTERM Colab
  closes its socket, then sends SIGTERM to the child's whole group, SIGKILL after three
  seconds while retaining the unreaped leader, then attempts a bounded reap and read-only
  group-absence confirmation. Reaping and all pipe/watcher joins share a five-second cleanup
  bound. No destructive group signal follows reap. An unexpected exit is observed without
  reaping and its remaining group is killed before reap; a failed startup uses the same abort.
  A door that exits on its own is reported once and the local space keeps running. Signal,
  reap, absence or join failure reports cleanup unconfirmed, preserving the original error.
  Darwin's KILL EPERM clears only after bounded reap and read-only ESRCH. A SIGKILL of Colab itself cannot clean up; run `tmt remote serve`
  separately to recover.
- No door can be started: Colab runs local-only. When Remote gave no answer at all, the
  warning is `Browser access needs the Remote extension: tmt extension install remote --yes`;
  when Remote answered but would not start, Remote's own error message if available,
  otherwise `The Remote door did not start; ...`.

Pairing is never done by `serve`: it reads `tmt remote members --json --limit 10`, then
`tmt remote members machines <member-id> --json --limit 10` for each member. Each view
follows its own `nextCursor` until null, within one three-second lookup deadline. Only
machines whose `revoked` is false count; `grantLive` and sending scope do not determine
pairing. Persons with a non-null `revokedAtMs` are skipped before reading their machines.
A failed, malformed or incomplete lookup is unknown. It only reports. Running
`tmt remote serve` separately keeps working and is the attach path.

`serve --json` prints one line, then nothing until shutdown. Keys are stable and absent
facts are `null`: `spaceId`, `socket`, `profile:"colab-sync-v2"`, `state:"mounted"`,
`door` (`"attached"|"started"|"unavailable"`), `origin`, `url` (the app link
`<origin>/page/`), `paired` (`true|false|null` when unreadable or no door),
`devices` (count), `pages` (count of non-archived pages, `null` if unreadable), `page` (the
first page's full link, or its relative path without a door), `shortLink` (its short owner link,
`null` without a page or door), `next` (commands still
needed: `tmt remote pair` unless paired, `tmt page create --title <title>` when there
is no page) and `warning`. Human output is the `LOCAL SPACE` detail view with the same
facts and the next step: `door`, `paired`, `open` (the page link or `create one: ...`) and
`pair` (`pair for page access: tmt remote pair`, or `if this browser is new, pair for page access: ...` when
pairing is unknown), shown before `open` because the link needs a paired browser. Without a
door, `open` shows the relative path and the reason (the install line, or `browser access
unavailable: see warning`), never a command that `serve` replaces.

Bare `tmt remote pair` grants page access without sending. Sending an Ask or Chat to an
agent requires a yes at the pairing prompt, `tmt remote pair --talk`, or the owner enabling
sending for that member in Remote settings. Only a refusal the SDK verifies as `reason:"REMOTE_SCOPE_DENIED",
scope:"talk"` becomes the retained own-stream reason `TALK_NOT_ENABLED` and the specific
read-but-cannot-send notice, which also names `tmt remote members sending <member-id> on`.
The row retains its browser ID and directs the owner to `tmt remote members` and `tmt remote members machines <member-id>` to find
its member; a device ID is never substituted for a member ID. An absent scope or a recipient
restriction keeps the generic permission copy. No Ask identity, record shape or retry rule changes.

### Page links and opening the browser (#1614)

Every command that names a page tells a person where to open it, from one door and pairing
lookup per command (`tmt remote status --json`, then the paginated member/machine pairing observation while a door
runs; the same bounded lookup as `serve`). `tmt page create`, `ls`, `show` and the `share` commands
print the **short owner link**, `<origin>/page/<selector>`, while a door runs: a route of the
[one TMT web app](#colab-in-the-tmt-web-app-3937), which does not bypass pairing or grant
admission. The selector is the work number when available, else the unique ID prefix.
During an upgrade, Colab advertises `pageRoute: true` only if Remote asks for the
`page` feature. The browser follows the public root the door served. For local links the
CLI checks the running loopback door with a one-second `HEAD /page/` without following
redirects. Unless it answers 200, the CLI uses `/colab/` and `/colab/p/<ID prefix>`.
Colab uses validated Remote `tmt-mount` only for its internal transport, as defined below.
Without a door they print root-relative `/page/<selector>` and the
reason: the install line when Remote gave no answer; Remote's own message for an error envelope,
with one shared wording for `REMOTE_SERVE_OUTDATED` (`The running Remote serve is older than
this Colab. Stop it with Ctrl-C in its terminal, then run tmt page serve.`; the `serve` row then only says `(Remote serve is outdated; see warning)`; else `run tmt page
serve to get a full link`; never a manual `tmt remote serve`. When no paired device is known, the same pairing step
as `serve` follows (`pair for page access: tmt remote pair`, or `if this browser is new, pair for page access: ...`).

`--json` results that name a page carry `path` (root-relative `/page/<selector>`), `link`
and `shortLink` (the same short owner URL, `null` without a door), `paired` (`true|false|null`) and `next` (`["tmt remote pair"]` or `[]`). `ls` carries
`path`, `link` and `shortLink` on each page and `paired`/`next` once; its human rows lead with
the title (`Untitled page` when empty), then its shortest unique catalog prefix (at least eight characters) and the
audience/history. Each link is on its own indented line under the row. `show` retains the full
page ID and prints rows of words (`title`, `link`, `pair`, `page`,
`sharing`, `history`, `retention`, `membership`, `members`, `links`; `–` for none), never an
embedded JSON object. `tmt page create` keeps `url`'s role under the name `link`.

`tmt page open [PAGE]` explicitly opens Work in the existing space, or a page selected
through the same verified catalog and UUID-prefix resolver as `show`. It requires
running Colab and Remote services and never starts another service, pairs a browser,
changes access or writes content. Explicit opening ignores the automatic-open setting
and noninteractive-terminal suppression, using the shared `tmt-invoke` opener; like every
browser handoff it only prints the link under an agent (nonempty `TMT_AGENT`) unless
`--open` is passed. Over SSH without a display it also opens nothing unless `--open` is passed:
it prints the link, and on standard error the tunnel command for the other computer. `--no-open` and `--json` suppress launching. Missing, deleted and ambiguous pages refuse
before opening. Archived pages print their link and open read-only in the paired local browser. An unavailable
service prints the current link/path and next step. Opener failure warns once and
retains the link. JSON adds `spaceId`, full `pageId` (null for home), `running` and
`opened: false` to the existing path/link/shortLink/paired/next facts; a stopped Colab
adds `tmt page serve` to `next`. Browser navigation still undergoes existing admission.

With `PAGE --block ID`, `open` validates the exact block ID against the selected page's
admitted block map before handing off. The existing path, link and shortLink use
`/page/<selector>#anchor=block-<id>`, including the root-relative path when no door
is available. The fragment is a scroll target and carries no admission. The block handoff
uses the plain browser opener and never starts a pairing. A missing, foreign or deleted
block or a table row refuses with `COLAB_BLOCK_NOT_FOUND`. An HTML outline ordinal
is not a block ID. `--block` on a page without blocks refuses with `COLAB_NOT_STRUCTURED`.

### Colab in the TMT web app (#3937)

The door serves one TMT web app document for its routes
([remote-channel-v1](../../../contracts/remote-channel-v1.md#public-browser-routes)); Colab is
the route `/page/…`. Colab describes its module script as `entry`
(`/assets/colab-module.js` under its mount); the app loads it only from an owner's composed
shell and mounts it into the shared shell, using the shell's one Remote session for the tab. When
another route opens, the app keeps Colab suspended in place, treated as a hidden document: its
polling and observation pause while its page bindings and renderer frame stay, a live write still
reaches the frame, and coming back shows the same page without opening, registering or
discovering again (#5954). The shell's global search and the Colab route share the mounted
transport while either uses it; the last user closes it. The app releases the route under the
[route module lifecycle](../../../design/browser-ui/README.md#route-module-lifecycle) bounds.
Without an owner session the route says, in plain words, to pair the browser and loads no Colab
code; a module that cannot load says Colab could not start.
The renderer stays its own sandboxed frame under the mount, with its own policy. The reader
(`/read/<id>`) and the hosted bundle stay outside the app.

The same entry has a second export, `mountSearch(container, options)` (#4841): the global search's
Colab half, which the app mounts on any route, not only `/page/…`. It opens one dialog on request
(`open(opener)`), reads the page list each time the dialog opens, lists the groups of the search
registry the app passes beside Colab's pages and projects, navigates a page through the app's own
page navigation and anything else through the app's `go(href)`, and holds no keyboard shortcut:
the app's top bar owns the one Command/Ctrl+K. `dispose()` closes the dialog and removes it. It is
loaded from the same entry and only from an owner's composed shell. `options` may carry a
`placeholder`, which replaces the field's text (which otherwise names the ready groups).

A host that has no page transport of its own mounts the same search with
`mountSearchSession(container, options)` (#5267), where `options` is `mountSearch`'s without
`transport`, `space` and `pageId`. The session owns Colab's mounted transport (its admission,
bootstrap and lifetime) and closes it, so the host never builds or closes one; it keeps the import,
the prefetch and its own generation and disposal. The paired mount is the one this module was
loaded from (`<mount>assets/colab-module.js`), so the host passes none and the session works from a
document that is not Colab's: its discovery neither reads nor rewrites the document's location, and a
module that was not loaded from a same-origin Colab mount never reaches the pages (the dialog says so
as it does for any failed read). The transport starts when the session is mounted.
`open(opener)` opens the dialog at once, on the groups that are ready, and the pages join when the
transport is; the dialog says so while they load and when they cannot (the same states the search
has), and a failed start is tried again by the next `open`. `dispose()` aborts a bootstrap that is
still running, closes the dialog and closes the transport, once however often it is called; the
tab's `pagehide` closes the transport too, and a page restored from the back-forward cache opens a
new one on its next `open`. It returns `{ open(opener), dispose() }` like `mountSearch`.

The public locations are `/page/` (Work), `/page/settings` and `/page/<selector>`.
A page with a work number shows that number, such as `/page/W-116`, in the address bar
and in the app's own links, whichever form opened it (#8075). A page without one accepts
its ID or unique prefix. Search keys and `#t=` survive reload, Back and Forward.
A number the owner's catalog does not name opens no page and stays in the address.

- The door redirects `/p/<selector>`, `/colab/p/<selector>` and `/colab/pages/<id>` directly
  to `/page/<selector>`, and other `/colab/` paths to the corresponding `/page/` path.
  The 308 keeps the query and the browser carries the fragment.
- The mount root `<mount>` with an owner fragment (`#space=…&path=/pages/<id>&read=<id>` or
  `anchor=`/`open=`) or a preview fragment (`#/pages/<id>`): the mounted document moves to
  `/page/` with its fragment, which becomes the page's address with `?read=<id>` (or `anchor`, `open`).
- `#t=<threadId>` stays a fragment.

**Document tabs (#7522).** `tabs=` on any of these paths holds the pages open in the window: page
UUIDs in tab order, separated by commas, with `-` as the place of the page the path names. It is
cosmetic like the hints above: it admits nothing, supplies no title, and one malformed entry or more
than 4096 characters drops the whole set. Navigation inside Colab keeps it, so a page opened from the
list or a link takes the current tab's place; opening or closing another tab replaces the history
entry. Work and the page list show the same tabs (#8723): there `-<page UUID>` is the page the reader
left, whose place the next page they open takes. A page link Colab copies or hands to page content
never carries it. Only the page on screen is opened: an inactive tab is a title from the owner's list and holds no connection. A mounted address
outside the app has no tabs. The window draws one tab bar beside its pages, never inside one: a page that
opens, loads or leaves neither adds a bar nor moves a tab (#8815). It shows for one open page too, and
its "+" opens a chosen page in a tab of its own, or refuses in words when the 4096 characters are full
(#8814). A person puts the tabs in another order by dragging one along the bar, with Ctrl+Shift+Left or
Right on a focused tab, or with Move up and Move down in the menu of a row of the "+N" list or the
phone's sheet; the new order replaces the history entry too (#8819). A mouse press opens the tab it
then drags.

### Browser settings reference (#4710)

General lists browser opening, expiry, agent pages and the [page store](#turning-it-on-and-off)
as **CLI managed**. The browser cannot read or write the settings file. It offers
`tmt page settings` on the serving machine and shows the existing serve-release
stop indication when reported. Absence of the flag implies no particular state.
The product never substitutes examples or defaults for missing observations.
A supplied settings read shows its own values. The page store row omits key paths,
raw diagnostics and page IDs. A failed read offers retry. Copying the command
changes only the clipboard.

Settings uses `?tab=templates` for the Templates tab. Switching tabs replaces the
current history entry so Back from a template returns to the selected tab.
Templates lists the owner catalog in its original order and changes the
[serving machine’s default template](#templates-in-the-browser-5076-5077) through
`template.default`. It appears immediately after Blank page in the unfiltered
New page picker. A blank page still starts without a template.
Preview opens New page on the chosen built-in template. Open
navigates to the selected space template. Neither action changes the default.
An in-flight choice survives a tab switch. If the reply is lost, Refresh templates
reads the owner catalog without submitting another change. If the configured
template is gone, the owner can explicitly choose starter to clear the stale
setting even though the fallback is already selected.

### Short owner-page aliases (#1688)

Remote forwards `/read/<id>` without device context.
Colab validates Remote's absolute `tmt-mount` and returns catalog-independent bootstrap
bytes, never a redirect or existence-dependent response. Missing/invalid mount refuses.
Page and link identifiers use the Remote entry grammar; actual page-prefix resolution
happens only after SDK admission and verified catalog discovery. Mounted owner assets,
API and sync keep their existing admission and cookie scope; there are no root aliases
for them. Public recovery admits through the SDK before loading protected app assets
in place, retaining the visible short URL. Mounted legacy entry canonicalizes only
after verified discovery and carries its owner reading or anchor hint over. Internal mount and
space pins remain separate from visible location; reload and history use short paths, with at
most one display-only fragment target: `#t=<threadId>`, `#read=<readingId>`,
or `#anchor=<elementId>`; short-page resolution retains the anchor until the full page opens. Like
every hint it is cosmetic and admits nothing: at most one hint is read, and a second or a malformed
one is dropped. The task-era `task` hint is no longer a display target, so an old link that carries
it opens the page at the top.
A plain `#<elementId>` names the same element, and the location then
keeps it as `#anchor=<elementId>`. A fragment that names no display target is ignored: the page
opens at the top and the location drops the fragment. Only a fragment that carries `space`, `path`
or `seed` refuses.
Reader entry uses only existing public reader assets and never obtains owner authority.
Public responses for active, absent, revoked and archived/deleted-associated IDs are
identical apart from any echoed display ID; they disclose no title, page, space or author.

The shortest unique canonical page UUID prefix in the complete current catalog is the
`shortId`, with a minimum of eight ASCII characters. Archived pages participate even when a
listing hides them. Retained deleted IDs also participate, so a historical link cannot rebind
to a later page after deletion. No alias table, stored short ID, plaintext title or schema is added.
A missing catalog entry uses its full UUID rather than borrowing another page's prefix.
Previously copied aliases can become ambiguous when another page is created; they never
choose an arbitrary match.

After admission, the parent resolves 8–36 canonical lowercase UUID-prefix characters
against the page list, and what that cannot tell against the owner's lookup of every ID
([Page limit](#page-limit-8658)), without decoding Yjs. A unique live match
opens the internal full-page route while retaining the short public path. Ambiguous aliases
show the matching pages, at most 20, as plain link rows; missing or malformed aliases show the existing
unavailable-page view. A sole deleted match shows "This page was deleted"; deleted chooser
rows are disabled and have no title. Choosing a live row emits its shortest unique public
alias. Display title hints and thread, reading and anchor fragments confer no authority. Unexpected fragments
are refused both at discovery and during history navigation, without changing the mount pin.
Reader capabilities retain their fragment and are never interpreted as owner aliases.
New Ask Link values use short owner URLs; already captured Ask bytes are not rewritten.

`serve` (once the door is ready, attached or started) opens the page when the space
has exactly one, else Work. `tmt page create` opens its committed page using
the short link, including when an agent has no terminal or requests `--json`.
Automatic opening is skipped with `--no-open`, the setting `open` off, `CI`, an SSH
session without a display, Linux without `DISPLAY` or `WAYLAND_DISPLAY` (WSL
excepted), or no opener on `PATH`. `serve` also skips without a terminal or with
`--json`. The explicit `--open` flag overrides the setting and environment checks;
`--no-open` and a missing opener still refuse, and `serve --json` still suppresses
launch. Openers: macOS `open`, Linux `xdg-open`, WSL `wslview` then `explorer.exe`.
The human row reads `opened in your browser: <short link>` or just the link; a
failing opener warns once and keeps the printed link without undoing creation.
`serve --json` and `tmt page create --json` report `opened: true|false`; page creation
still emits exactly one JSON document with the short-link fallback.

When Colab decides to open, it calls Remote's hidden `tmt remote launch <short-target> --open`
once through the invoking core (target `/page/` or `/page/<id>`; 15-second deadline), and
Remote opens the browser and connects an unpaired one. The launch URL and its code never reach
Colab, its output or its logs. The answer `{version:1,link,opened,state}` with `state` one of
`opened`, `skipped`, `no-opener` or `failed` sets `opened` and the row; `failed` warns once.
A versioned `{version:1,error}` is Remote's answer: Colab prints the short link with that
message and does not open a second time, and a call with no complete answer warns that Remote
did not answer in time and opens nothing more. A usage error, an unknown version or state, or
unreadable output means an older Remote, and Colab uses the platform opener above, never a
guessed URL. A suppressed open (`--no-open`, `--json`, the setting or the environment) calls
no seam, so no offer exists.

`tmt page settings [open on|off] [--json]` shows or sets the open setting, stored as
`{"open":true|false}` in `<dataRoot>/colab/settings.json` (default on; unknown keys ignored; a
damaged file reads as the default with a warning). `agent-pages on|off` sets
`{"agentPages":true|false}` the same way ([Agent pages](#agent-pages-7522), default on).
`page-store on|off|dry-run|remove-backup` manages the [page store](#turning-it-on-and-off) for block pages (default off). JSON:
`{open,source:"default"|"settings.json",pageExpiryDays,agentPages,pageStore}`, `source` naming where `open`
came from.
A change replaces the file whole under the shared document lock, so concurrent changes each
survive and a reader never sees a half-written file; one that cannot get the lock within five
seconds fails naming the file and the exact retry, and a file past 4,096 bytes is refused, never
replaced.

<a id="firestore-deployment-declaration"></a>

The former deployment declaration is retired.

### `tmt page stop` (#1594)

`tmt page stop [--json]` asks the serving process of this data root to shut down. It never
signals a pid. The request is `POST /.tmt/colab/local/stop` on the owner-only
`door.sock`, a root-local route like page patch: a request carrying a forwarded device
context, a non-POST or an upgrade is refused (403/400), and the mount never forwards the
reserved `/.tmt/` subtree from a browser, so no new network surface exists. The reply
`{stopping:true,door:"attached"|"started"|"unavailable"}` is written before the accept loop
sees the flag, then shutdown is exactly SIGTERM's: close the socket and workers, then stop the
door `serve` started (never an attached one). Pairings, grants and data are untouched.

If the serve lock is held but the private listener is absent or refuses the connection, stop
polls for up to five seconds during replacement. During automatic replacement the old serve passes its exclusive flock across exec on stdin.
The replacement verifies the descriptor against the private serve.lock, adopts it, and restores
stdin to /dev/null before starting any children. Preflight verifies that the candidate accepts
this handoff before the old serve drains. If the lock releases first, cleanup is checked
and the result is `{state:"stopped",door:null}`. If the listener returns, stop sends its request
once. If the deadline expires with the lock held, `COLAB_UNAVAILABLE` reports a serve replacement
in progress. A transmitted stop request is never repeated.

After a stop reply the command waits up to 10 seconds for the serve lock to release. Output: when nothing
runs (including no state at all) it succeeds with `Colab is not running`, JSON
`{state:"not-running",door:null}`; after a stop `Colab stopped` (`, and the Remote door it
started` for a started door) and, for an attached door, `Remote is still running; stop it with tmt remote stop`; JSON `{state:"stopped",door}`. A refused or unanswered request is
`COLAB_UNAVAILABLE`; a request accepted but a serve still running after the wait is
`COLAB_OUTCOME_UNKNOWN`; both exit 1 and are never retried. A `stop` sent while `serve` is still
waiting (at most 15 seconds) for a starting door is not answered until the wait ends.

When the lock releases, no private failure record (including an older serve) or an empty
cleared record keeps the stopped result. A `cleanup` failure in `serve-error.json`, or an
existing unreadable record, returns `COLAB_OUTCOME_UNKNOWN`, names cleanup and asks for a
manual `tmt remote status --json` check; it never claims the owned door stopped. Every serve
mode clears the previous record at startup and records unconfirmed cleanup before releasing
its lock. There is no required successful-completion record and no new socket message.

The local space is loopback-only: there is no `--bind`, LAN or other non-loopback mode.
Remote owns browser access and Host allowlisting. Local acceptance verifies owner-only socket
admission, body and acquisition caps, timeouts and shutdown.

## Retention and management

Local reclaim preserves the retained objects described below; its storage accounting and explicit
owner-only cleanup are specified in [Local storage and reclaim](#local-storage-and-reclaim-5283).
Pruning uses the local paired checkpoint and preserves pinned checkpoints and fold anchors.
Legacy publication cursors remain stored without limiting local pruning or recovery.

Local expiry never deletes local data. Pages remain readable and
writable subject to signed policy, including archive and deletion. Local retention accepts
its existing positive day count or forever; this is separate from signed archive or deletion. Local page data (content, comments and their revisions, the receipt ledger) is never
automatically deleted; an attachment object that no retained reference reaches is removed 30 days
after this machine first saw it unreferenced ([Unreferenced attachments](#unreferenced-attachments-5284)).

The space's page expiry (#2600) is the days a page may sit without activity before it is
archived: 180 by default. `tmt page settings page-expiry DAYS|off|default` sets it to a whole
number from 1 through 3650, to `off` (never archive for inactivity), or back to the default. It
is a machine-local setting in `settings.json` (`{"pageExpiry": N|"off"}`, absent for the
default; any other value makes the file read as damaged and the defaults apply) and settings
output reports it as `pageExpiryDays`, null for `off`. A page's own signed `retention.set`
overrides it (`forever` never archives), and one function decides which applies: a page with no
`retention.set` takes the space's setting. Each owner machine applies its own setting, so where
several machines serve one space the shortest wins. The setting signs nothing and changes no
stored statement. Nothing applies it yet; the scheduled archive of #2600 will.

The local `ls` and `retention` reads report the auto-archive setting per page.
The browser catalog and `show` omit it. `lastActivityAtMs` is the page's effective activity (the later of the last activity and
the last content edit; null when neither was ever recorded), `archiveAfterDays` is the days that
apply to the page (its own `retention.set`, else the space setting; null for never), and
`archiveAtMs` is `lastActivityAtMs` plus those days, or null when the page is already archived,
never expires, has no recorded activity (an unknown activity is never an old one) or the time
would not fit a record. `ls --expiring` lists the pages whose `archiveAtMs` is within seven days
of now or already past. Human `retention` adds `last activity` and `auto-archive` lines
(`never`, `in 12 days`, `◷ in 4 days` within seven days, `due now`, or `N days after last activity
(none recorded yet)`). Reading never refreshes the evidence.

Archive hides
and freezes; delete ceases access and removes ciphertext. Neither promises
secure erasure or recalls offline copies. The local owner engine signs retention
changes without scheduling expiry. Archive allows reads/catchup but denies writes;
delete denies reads, writes, catchup and queued delivery and removes the page's
ciphertext, checkpoints, baselines, wraps and epoch secrets in the owner
transaction. Signed policy, operation receipts and the reserved page ID remain;
exact replay returns the saved outcome without restoring deleted data.

The local-build management surface is defined in [Local management CLI](#local-management-cli-1307);
`serve` and `spaces` remain available. The remaining proposed surface is
`create <file|->`, `cat`, `edit (--file|--patch)`, `snapshot`, `restore`, `comment`,
`pair`, `devices [revoke]`, `approve`, `refuse`, `retry`, `abandon`.
Those commands are proposals, not installed usage guidance. Edit computes minimal text diffs as Yjs
operations so concurrent browser/CLI edits merge. Comment never dispatches.
Space home/CLI management expose sharing, threads, anchors, conversations,
snapshots, activity/expiry and held/uncertain sends. Device enrollment and
local-agent grants remain distinct controls.

### Local management admission (#1306)

The owner socket accepts `POST /api/management` with strict JSON containing exactly
`request`, `payload`, and `signature`: canonical base64url of the existing framed
management input (at most 1 KiB), exact payload JSON (at most 16 KiB), and signature64.
The HTTP body remains bounded to 64 KiB. The registered Colab signing key verifies
possession; no request-selected key is authoritative. The forwarded Remote context
must be live, owner-bound, registered, unrevoked and match `senderDevice`. The request
must match this space, use an admitted page context, and satisfy
`issuedAt <= now < expiresAt`, with the existing ten-minute maximum window.

Request payloads contain user selections only, separate from owner statement DTOs:

| Operation                                                        | Exact request fields                                                         |
| ---------------------------------------------------------------- | ---------------------------------------------------------------------------- |
| `epoch.advance`, `page.archive`, `page.unarchive`, `page.delete` | `pageId`                                                                     |
| `page.share`, `page.history`                                     | `pageId, mode`                                                               |
| `retention.set`                                                  | `pageId, days` (positive safe integer or null)                               |
| `link.add`                                                       | `linkId, role, pages, seed`                                                  |
| `link.remove`                                                    | `linkId, pages, replacement` (required null, or a complete link-add request) |

`page.unarchive` uses the same live owner management admission, expected owner-log head and
operation-receipt binding as archive. A new request requires an archived, non-deleted target;
an active or deleted target is refused. The owner signs exactly `{pageId}`: the browser cannot
supply replacement keys, epochs, recipients, history, expiry or restored content.

Page IDs match the framed initiating context. Page sets are sorted, unique and
bounded to 256 generated IDs. The engine fences the affected assignment in its
plan and writer transaction; link removal includes the complete stored
assignment. A non-null replacement requests atomic Reset through the link engine,
not a new signing operation. Requests cannot supply cuts, baselines, epoch numbers,
wraps, publishedKeys, grant revisions or signing instructions. Public publication
is selected by trusted local composition, never a browser-supplied backend flag.

Seeds are caller-held, transient inputs in the local stage: canonical base64url
seed32. They are never persisted in statements, projections, receipts or logs.
Before any relayed transport, the seed MUST be encrypted to the owner; plaintext
seed payloads through a relay are forbidden. A lost caller seed requires explicit
Reset, not regeneration during retry. Revocation of Remote devices/grants remains
separate from these management requests.

Browser replay binding is SHA256(LP(`tmt-colab-management-transport-v1`, requestBytes,
payloadBytes, signature64)). The engine binds that digest plus normalized action and
request scope in the existing owner-operation transaction. An exact eligible retry
returns its stored outcome/head without fresh signing, wraps or baselines; changed
signed bytes with the same operation ID conflict. Expired or revoked callers cannot
recover authority by retrying. New operations fence the expected owner revision.

The owner-only `POST /.tmt/colab/management` route takes exactly
`space, page, expectedRevision, operationId, operation, payload`; revision is canonical
positive decimal text (the empty string for `page.projects`, `project.manage` and `page.pin`, see [Projects](#projects-3747) and [Pins](#pins-4356), and for `page.new` and the browser's `template.default`, see [Templates in the browser](#templates-in-the-browser-5076-5077))
and payload is canonical base64url of the same typed JSON.
The root-only `page.create` selection is `{pageId,title,source}` with optional bounded `publisherAgent`, optional complete `creationRecipient` (a dashboard's alone), an optional `owner` selection `{id,name}`, optional `template` name (a compiled template's, or a user template's with `templatePage`, the page that carries that name) and, for an HTML page, an optional `layout` `{kind,reason?}` (the `kind`, and for a `canvas` its `reason`, as `meta.layout` and `meta.layoutReason` define; a dashboard has none) as defined
in the content-root definition above; it accepts
revision `"0"` only when initializing owner genesis. Browser-signed management
creates pages only through `page.new`, which may name a template but never a source. Its source/title bounds are 2 MiB/256 KiB in UTF-8; the
local route has a separate body cap for worst-case JSON escaping plus base64
(`LOCAL_CREATE_PAYLOAD_BYTES = 6 * (2 MiB + 256 KiB) + 1024`, body cap
`ceil(payloadCap / 3) * 4 + 2048`). Other management selections retain 16 KiB
payloads and mounted browser requests retain the 64 KiB body cap.
It is authorized solely by the owned private Unix socket. Any `tmt-device-context`
or `tmt-device-event` header, including an empty or malformed value, is DENIED
with 403 before payload parsing; forwarded headers never grant root authority.
Remote refuses browser forwarding into `/.tmt/`. Its digest is
SHA256(LP(`tmt-colab-local-management-transport-v1`, exactBodyBytes)). The root-local
caller supplies no fabricated browser device. Offline CLI composition can call the
same library service under the owner lifecycle lock; public CLI commands remain #1307.

Routes serialize through the sync lock before Registration, matching append/event
admission. The existing engine owns all transitions, atomic receipts and root signing.
Sync rechecks live subscriptions after the callback before sending queued data.
Success is JSON `{operationId, membershipHead:{revision, statementHash}}`, using the
operation's committed head even after later mutations. Clients refresh and verify
the owner log/wraps through bounded catchup; this reply is not authority. Errors are
400 INVALID, 403 DENIED/EXPIRED, 409 CONFLICT/STALE_HEAD/STOPPED/TEMPLATE_CHANGED/COLAB_TEAM_TAKEN/COLAB_SPACE_FULL and 503 CAPACITY/UNAVAILABLE.
`STOPPED` answers a link removal or replacement that is in force and whose statement did not
follow yet ([Ending access](#ending-access)); no replacement was made. The browser takes it as an
unknown outcome and offers the same request again. That goes on from there, or answers the changed
head once the statement has followed by itself; the owner then refreshes and makes a new link. The
CLI maps `STOPPED` to `COLAB_LINK_STOPPED`.
`TEMPLATE_CHANGED` is a pre-write user-template copy refusal; the CLI maps it to
`COLAB_TEMPLATE_CHANGED` with a hint to retry the same create command.
The unsuccessful body of the browser `POST /api/management` is the same as the reserved
socket's: the exact textual code with its status. The browser also reads JSON exactly
`{code}`. It takes only INVALID, DENIED, EXPIRED, CONFLICT, STALE_HEAD, CAPACITY and
UNAVAILABLE with their status above and shows that code (#5916); any other body, code or
status is an unknown outcome.
The runner implements link/epoch and sharing/history/retention/archive/delete
actions. This socket composition selects loopback publication; the page-policy
engine owns rotation, published keys and deletion. Methods other
than POST and upgrade attempts are INVALID. Unknown reserved routes
remain unavailable. No schema, dependency or separate replay store is added.

### Bundled agent guidance

`tmt page skill [<name>]` prints human-only guidance before core discovery or
state access. Without a name it prints the embedded root `SKILL.md` exactly.
Names are the files of `extensions/tmt-page/guides` and the companion skills,
not paths; unknown names return `COLAB_INPUT_INVALID` and list the valid keys.
Authority, pairing, bearer-seed, user-only sharing, write/retry and receipt rules
stay in the root, at most 10,400 bytes. The guides hold the detail: the executable
embeds them verbatim, and the archive does not install them. The release archive's
full skill tree equals its source, and each companion skill equals the relocated
executable's `skill <name>` output; guidance probes create no config, home or workspace state.
The name `tmt-design-system` prints the companion skill installed beside the root one
(`skills/tmt-design-system/SKILL.md`), which covers using a published design system (#5921).

### Design systems from the command line (#5921)

`tmt page design ls [--json]` lists the built-in tmt GUI system, then the space's design systems:
pages in the reserved project `tmt:design-system` whose source holds the
`data-tmt-ds="design-system"` config block. Each row gives `system` (`tmt-gui`, or the root page
ID), `name`, `prefix`, the released `versions`, `latest` (null before the first release) and
`builtIn`. It reads only the local store, and lists the built-in system even before a space exists
(`spaceId` null). The built-in release is `design/systems/tmt-gui/generated/bundle.json`, embedded in
both the executable and the app: `tmt-gui` resolves to it with no page behind it, and a lock
`tmt-gui@<version>#<hash>` only while this build carries that exact version and hash.

A page names one system with `<meta name="tmt-ds" content="PIN">` (#5967). `PIN` is `SYSTEM`, which
follows the system's live draft, or `SYSTEM@VERSION#sha256-HEX`, which locks one release. The app
compiles a followed draft from the root page's config and each component page's block, as publish
compiles them; a page that follows it redraws when one of those pages changes (edits settle for
500 ms, so a burst is one recompile, and a newer recompile replaces an older one's frame). While a
page follows, only the root stays subscribed, so a follow holds one page connection whatever the
system's size: component changes come from the [live page list](#live-page-list)'s content
revisions, and a component page is opened only for the compile itself. A temporarily unavailable root is retried
with the same bounded page-open policy used by the compiler. A compile reuses each component's block read
at the content revision the live list still names, kept for the session across every page that follows the
system, so the next open page reads only the pages that moved, and a membership change elsewhere in
the space recompiles nothing. The tab that made a system keeps each component's block from making it
(#8182), so its first draft reads none of those pages again unless one was edited. A follow's first
compile waits up to
1 s for the list's first revisions so its reads can be kept. If the first list arrives only after an
untracked compile starts, that draft is invalidated and recompiled against the list. A component
change while the watched root opens is compared with the draft's list baseline once the root names
its components. Where no live list exists (hosted, readers)
a component edit shows on the next open or root change. A draft that does not compile shows the page's design-system notice, never a blank page.
A page waits for its design system as long as the read takes, showing that it is loading; only a
read that fails (an unreadable release, a hash mismatch, a draft that does not compile) draws the notice.
A lock is verified against its release's hash and never changes. Publish records a release and
keeps the system's own tree following its draft; the Design header can show a release in place of
the draft for viewing. A release entry's optional `source` is what it compiled from: SHA-256 over
the root's design-system config without `releases` and `version`, and each component page's
content revision in the live page list. Runtime 5 also includes the build library versions and
chunk pins, so a runtime update can offer a new release without a source edit. The comparison is unknown if any component revision is
missing; such a publish records no `source`. The header offers the next publish when the live
revisions give another `source`, or when the latest release has none, a revision is missing, or no
live list exists. The initial release created with a new system has no `source` and remains unknown.

Design-system runtime 2 supplies React, html and cn. Runtime 3 also supplies its system prefix and permits a component to declare
named shared parts in its `parts` list; the host currently permits only `PageListTable`. The
component's skeleton exposes only its declared names, and asking it for another part throws. That
is a declaration check, not an isolation boundary: component code runs in the page frame and can
reach the frame's runtime directly, which holds no host data or capability beyond what the parent
has already sent to that frame.
When an admitted component declares `PageListTable`, the host supplies no page-list records to the
frame: a live list is painted by the trusted parent in the component's reserved slot, only on a page
that passes the owner-only-content check below. The host identifies eligible tags from the verified
bundle, including systems with a custom prefix; markup alone cannot declare that capability.
Runtime 2 bundles keep their existing skeleton and cannot declare shared parts. A reader without
runtime 3 reports that the page needs a newer TMT rather than executing that bundle.
Runtime 3 components that nest another tag of their own system list its unprefixed name in
`requires`; compilation refuses a missing or self-referential dependency. The runtime supplies
the current system prefix so a copied system does not draw tags from another system.
Runtime 3 separately permits a component to declare the `page` data capability: the work-bundle
hand-off of the referenced page's bounded display metadata, read through the current viewer's
admitted transport. It enters the frame only under the owner-only-content check, which the parent
rechecks on every epoch or writer change and revokes when it fails, and for at most 20 named pages
per frame mount. The frame is not given a transport, management methods or an arbitrary page-read
function.
Runtime 4 retains runtime 3's capabilities and adds `ui`, a renderer-owned namespace of named
browser-ui parts running on the page runtime's React. A component declares its needed names in
`uiParts`; the [runtime 4 UI vector](vectors/design-runtime-4-ui.json) owns the versioned allowlist. Unknown, duplicate, undeclared,
or pre-runtime-4 names are refused. The component source admission rule is unchanged, and `ui`
does not grant host data or transport capabilities. A reader without runtime 4 refuses the bundle
as needing a newer TMT.

Runtime 5 retains runtime 4 and adds the frozen `libs` object. A component declares its
groups in `libraries`. Unknown, duplicate and pre-runtime-5 declarations are refused; an
undeclared group is absent from that component's `libs`. The groups are:

- `icons` is the existing `lucide-react@1.52.0` (ISC) projection: `ArrowRight`, `Calendar`,
  `Check`, `ChevronDown`, `CircleHelp`, `Plus`, `Search` and `X`.
- `layers` is the existing browser-ui wrappers over `radix-ui@1.8.1` (MIT):
  `Dialog`, `DialogTrigger`, `DialogContent`, `DialogTitle`, `DialogDescription`, `Popover`,
  `PopoverTrigger` and `PopoverContent`. The two roots supply their own scoped portal theme.
- `dates` is `dayjs@1.11.23` (MIT), core plus UTC, exposed only as `parse(iso)`,
  `format(iso, pattern)` and `addDays(iso, days)`. Dates must be explicit ISO dates or UTC
  instants. These helpers return text or `null` for invalid input. Formatting patterns are
  at most 64 characters; day deltas are integers within ±36,600. Parsing and arithmetic
  return ISO UTC text and never imply the current time or the system time zone.

The trusted runtime provides the listed built-in groups. Declaring a library adds no module
resolution, network access, parent transport or outside capability. Component source admission
and the frame policy stay the same.

### Added design-system libraries (#7450)

The owner can open **Libraries** in a runtime 4 or 5 Design system and enter an npm package with
an exact numeric version (optionally a prerelease) and a unique lowercase alias. The confirmation
names the package, version and `esm.sh`. The first successful intake of a runtime 4 draft moves
that draft to runtime 5 in the same save. Published releases retain their runtime. A page, renderer, annotation, Chat request or agent CLI
cannot initiate intake: an agent may only propose a library, and the owner confirms it in the browser (below). The mounted owner-only `POST /api/design-libraries/intake` accepts
`{package, version}` and returns `{package, version, sourceUrl, source}` to the trusted Design
chrome. It stores nothing. Non-owner requests are denied before acquisition.

Native Colab requests `https://esm.sh/<package>@<version>?bundle&external=react,react-dom&target=es2022`
over normally verified TLS, with a generic user agent and no cookies or credentials. It follows
one terminal bundle path from the stub on the exact origin, package and version. A default
re-export may repeat that path. Redirects, path traversal, extra modules and other hosts are
refused. The stub is limited to 4 KiB and the terminal body to `USER_LIBRARY_BYTES` (1 MiB, #8033; counted on the bytes received, whatever `Content-Length` says), with a single four-second
deadline and no retries. Native returns an explicit refusal or timeout without publishing data.

**Lookup (#7826).** While the owner types, the dialog may ask the mounted owner-only
`POST /api/design-libraries/lookup` for exactly one of `{search}` (lowercase package-name text of 2–64
characters, at most once per 250 ms pause and once per session for the same text), `{package}` (its
dist-tags) or `{package, all: true}` (its full version list, only when the owner asks). Native Colab
answers from `https://registry.npmjs.org` only (`/-/v1/search?text=…&size=10`, `/-/package/<name>/dist-tags`,
or the abbreviated metadata `/<name>`), under the intake's rules: the owner check before any request,
a generic user agent, no cookies or credentials, verified TLS, no redirects, no retries and the same
four-second deadline. Bodies are capped on the bytes received: 128 KiB for a search, 8 KiB for tags and
4 MiB for the abbreviated metadata, of which only the version keys are read. It returns
`{packages: [{name, version, description?}]}` (at most 10, valid names and exact versions, the exactly
named package first, descriptions trimmed to 200 characters), `{tags}` (at most 16 valid exact
versions) or `{versions}` (the newest 200 exact versions). The dialog shows every value as text, fills
the entry and a free library name from the owner's picks, and stores nothing; only the confirmation
below downloads. A page, renderer, Chat request or agent CLI cannot reach the lookup. One serve runs
at most one lookup at a time; another is refused as `lookup-busy` (503). `esm.sh` and
`registry.npmjs.org` are the only hosts library work reaches, and a registry answer is never a
download URL or an integrity value: a picked version goes through the exact intake above, which
checks it and pins its own SHA-256.

Design chrome parses the JavaScript without evaluating it. The package must lower to one
synchronous classic script with a final local export list. Only `react`, `react-dom` and
`react/jsx-runtime` may be external, mapped to the pinned runtime's existing React instances, plus the
allowlisted peers (#8033) `@emotion/react` and `@emotion/styled`, imported exactly as esm.sh names them in
a bundle (`/<peer>@^<version>?external=react&target=es2022`); any other import, a peer under another shape,
or one peer under two ranges refuses the intake. An import with no bindings is dropped.

**Peers (#8033).** Each peer a package imports is taken through the same owner-only intake: the request
names the allowlisted package and its caret `range` instead of `version`; native Colab reads the range stub
`https://esm.sh/<peer>@<range>?bundle&external=react,react-dom&target=es2022` under the same rules (no
redirects, byte caps, one deadline for the whole request), takes the exact release its path names, checks
it is in the range, and runs the exact intake, returning that version. A peer is stored once as its own
library (alias `emotion-react`, `emotion-styled`), before the libraries that use it, and is reused only when
the range resolves to the stored version; otherwise the intake is refused. A `userLibraries` entry may
carry `peers: {<peer package>: <alias of an earlier entry of that package>}`; a peer entry needs no
component naming it when a later entry names it. The resolved version and digest are recorded and
released; nothing is resolved again when a page renders. The frame installs a release's libraries in
order and gives each its peers by package beside React, so every library shares one instance of each
peer. The confirmation names the peers that may be downloaded with the package.
Dynamic imports, import metadata, top-level await and additional files are refused. Package
installation scripts never run. The verified result is stored as one attachment of the Design
root along with its SHA-256 and acquisition metadata. The root's `userLibraries` records
`{name, package, version, sourceUrl, sha256, attachment, peers?}`. A failed download or parse creates
no attachment. The root records at most eight distinct aliases and rejects a repeated package
version instead of replacing its bytes.

**Proposals (#8034).** An agent proposes a library with `tmt page design library propose SYSTEM
PACKAGE@VERSION [--alias ALIAS] [--json]`. The CLI checks the package name, exact version and alias
with the dialog's own rules and records one pending entry in the Design root's `libraryProposals`:
`{id, package, version, alias?, proposer, proposedAt, state}`, with `proposer` the publishing agent's
label and `state` `pending`. Recording a proposal fetches nothing: no request reaches esm.sh, the
npm registry or any other host, and no attachment or `userLibraries` entry is written. A root holds
at most eight pending proposals; one that repeats a pending or added package version, or an alias in
use, is refused as `COLAB_INPUT_INVALID`. `tmt page design library proposals SYSTEM [--json]` lists
them with their state.

The owner's Libraries dialog lists pending proposals as inert text (package, version, alias, the
proposer's label). **Add** opens the same confirmation as a typed entry, naming the package, version,
`esm.sh` and the proposer's label (a proposal without a free alias first fills the form); only the owner's own click there runs the owner-only intake above, with all its rules,
and a successful intake sets the proposal's state to `added` in the same save. **Decline** sets it to
`declined` and fetches nothing. A failed intake leaves the proposal pending. Confirmation is a
person-only browser action: no CLI command, agent, page, renderer, annotation or Chat request can
approve, add or decline a proposal, and a proposal grants no capability. Decided proposals keep
their state for the CLI to report; the root keeps at most 32 decided entries, dropping the oldest.

A release includes the declarations it uses as `userLibraries` entries
`{name, package, version, sourceUrl, sha256, script, peers?}`, each script at most `USER_LIBRARY_BYTES` (1 MiB) and with up to `USER_LIBRARY_TOTAL_BYTES` (2 MiB, peers counted, #8033) of combined script
bytes. The release hash covers these exact bytes and metadata. The opaque frame and standalone
verify each stored digest before executing an inline classic script and only expose its frozen
exports under the declared `libs[alias]`. Missing, mismatched or failing libraries produce the
library-unavailable notice. The release retains its original bytes after other intakes. Integrity
means equality to the stored digest. esm.sh builds the response, so the digest does not establish
npm provenance. Rendering, opening, serve startup and standalone export never contact esm.sh.

The tmt GUI Work display tags render authored work rows, counts, ratios, completions, field chips
and the Next line using the Work home stylesheet. They accept display values only. Counts, cells
and ordered titles are JSON arrays in attributes. Their catalog entries give examples and list the
enumerated values. They request no host data and create no navigation or order writes.

The tmt GUI tree tag (`tmt-ui-tree`, #7522) renders authored rows that fold, such as teams and their
agents: depth-first entries with a depth, a label, an optional agent mark and a needs-you count, the
current row with its parents open, and a filter field from a row count. Its stylesheet is
`@tmt/browser-ui/tree.css`, loaded only by a frame that declares the part. It accepts display values
only, requests no host data and creates no navigation.

The tmt GUI document tabs tag (`tmt-ui-document-tabs`, #7522) renders the pages open in a window as
one row that never wraps, every tab equally wide whatever its title: authored entries with a
title, an optional kind (page, team or agent) and
a needs-you mark, the current one always on the row and the rest behind "+N", or one count button
and its sheet when the strip is narrower than two tabs. Its tabs switch and close inside the mockup
only. Its stylesheet is `@tmt/browser-ui/document-tabs.css`, loaded only by a frame that declares
the part. It accepts display values only, requests no host data and creates no navigation.

The tmt GUI's block and structured-page tags (question, image, mockup, work bundle and page view
among them) render their browser-ui part through `ui`; the `page` data and `PageListTable` slot
capabilities above stay declared by the tags that need them, and a page view with authored `rows`
draws them in the frame while a live one holds its slot for the trusted parent's list.
Runtime 4 also supplies an immutable `pagePin` with the page's system identifier, resolved version,
and lock (`follow` or `version#hash`). It describes the already admitted system; it grants no
additional resolution or transport capability. A mockup inherits that pin when its system or lock
is omitted. If an explicitly requested system or lock differs, it shows the page's system and
version and does not render a stage. A locked version may be named by version alone or by its
complete `version#hash`; a following page accepts only `follow`.
When a component element leaves the document, its React root is released after a microtask if it
has not reconnected. Moving a component within the same turn keeps its root; a later reconnection
mounts a new root with the original slotted nodes. This releases component-owned resources such as
chart resize observers on removal.
When a page whose content only its owner wrote includes a live `tmt-ui-page-view`, the trusted
parent renders its bounded page-list projection in the reserved slot: at most 200 records and
64 KiB. The records' page identifiers, titles, projects, stage, update label, author and access are
parent-only: none of them reaches the frame, nor does a transport or management capability. The
frame receives the slot's height, which follows the rows drawn. The parent applies its existing
owner-only-content check when the view subscribes and withholds every later refresh once
the page stops qualifying (an epoch or writer change). A page that does not qualify, or a view
without an owner list, shows the fixed unavailable state, whose height depends only on the view's
authored attributes. The subscription ends with the frame and follows the owner list's refreshes.
A work bundle reads at most 20 distinct referenced pages per frame mount; each opens that page
through the viewer's transport and reads the space catalog once.
A page with design-system tags is never updated in place: an edit to it remounts the frame, so its
page views and work bundles are always bound from the source the frame shows.

The built-in tmt GUI is not stored as pages (#6060). `/design/ds/gui` draws it from the
`generated/pages.json`, `generated/nav.json` and bundle the build ships, by the docs site's paths
(`components/button`), in the page frame with annotations and Chat. Its nav is the docs site's own
(`nav.json`, compiled from the docs app's model): the same sections, names and pages, Principles
included. Its component pages use `tmt-ui-component-docs`, which
renders the docs site's own page for a path with the same live scenes. Visiting Design writes
nothing. The first Comment or Chat on a built-in page makes one top-level page for that path: titled
`<page title> · tmt GUI`, in `tmt:design-system`, holding a `data-tmt-ds="annotates"` block
`{system: "tmt-gui", path}` and the shipped source. Later visits find that page by title and block and
use its threads, but Design always draws the shipped source, never the page's stored copy. When two
first comments race (two tabs, or one tab's press while another's is still being made), the lowest
page ID for the path is the discussion: every lookup by a viewer who can manage pages archives the
path's other discussion pages, whoever made them. One tab makes at most one page per path at a time,
and a page whose block or Design mark fails is archived. A later build may change the shipped source; a thread whose quote no longer matches keeps its
discussion and loses its anchor. A built-in page has no Publish.
Foundation pages render the shared live docs in the frame, so token values follow its theme and
the motion examples respond to their controls. A copied system owns the foundation component on
its Colour page and uses its own prefix for all seven pages.
Live pattern pages render the shared pattern scenes in independent scoped stages; composed scenes
show 1440 and 390 pixels in both themes. Their controls remain local to the frame. A copied system
owns the pattern component on its Tabs row page and uses its own prefix for those pages.
`tmt page design show SYSTEM[@VERSION] [--json]` resolves SYSTEM as a `system` ID (a root page ID
or unique prefix, or `tmt-gui`), else the prefix or the name, with a space's own system before the
built-in one, and VERSION (default: the latest release). A space's release is the root page's
attachment, read through the running serve under current access; the built-in release is read
from the executable. The bundle must match
its release record (version and hash) and hash to it as the renderer checks a pin (SHA-256 over
the bundle's JSON without `hash`, keys in written order, as `JSON.stringify` writes it) or the
command returns `COLAB_DESIGN_RELEASE_INVALID`. Runtime 5 records the declared groups and exact
package versions in `libraries` as `{name, version}` entries. The manifest order is icons, layers,
dates, omitting unused groups. The manifest and each component's declarations participate in the
bundle hash. The renderer and standalone binder match every recorded version against the versions
their pinned runtime carries. A lock with an unavailable version shows a notice and defines no
components. A built-in version bump must keep the previous version available or be called out as
breaking locks. The standalone export carries the runtime's chunks, with their own integrity
checks. The release carries no copies of those chunks.
[`design-release-bundle-v1.json`](vectors/design-release-bundle-v1.json) holds the bytes the
browser's publish uploads for a one-component system; both implementations test that it hashes to
its own `hash`. It
prints `pin` (the system, which follows the draft), the `meta` line to copy, `lock` and `lockMeta`
(this release's lock), `principles` and each component's `tag`, `props`, `slots` and `examples` of
that release, never its code or CSS. An unknown system is `COLAB_DESIGN_SYSTEM_NOT_FOUND`; a missing
release `COLAB_DESIGN_RELEASE_NOT_FOUND`. Both commands change nothing.

### Page limit (#8658)

A space holds at most 1,000 pages. Archived pages count and deleted ones do not. Every way to make a
page checks this in the transaction that makes it, before anything is written: 409
`COLAB_SPACE_FULL` over HTTP, a `rejected` result with that code and a message on the socket, and
`COLAB_SPACE_FULL` from the CLI. A `subpage.createBatch` counts all the pages it still has to make
first and is refused whole.

However many pages were deleted before, the space takes new ones up to that limit. A deleted page
keeps its ID, so that its short link never names another page: the list reads that ID and nothing
else of it, and does not send it.

`GET /api/pages/named/<selector>`, owner-only like the list, answers what a selector names: the start
of a page ID, at least 8 characters, or a work number. The answer is exactly `{pages, more}`: at most
20 entries `{pageId, deleted}` in ID order, and whether there are more. It carries no title. A selector
that is neither, or that names no page, gets an empty `pages`. The
browser opens a listed page by itself only when the selector is at least as long as that page's
`shortLength` (else 8), or is its work number, and asks here otherwise. The CLI resolves every page
operand the same way. `tmt page ls --deleted` lists the deleted pages in parts.

`GET /api/topics/named/<code>`, owner-only in the same way, answers which topics of the space a code names (#9479): `T-` and 4
to 32 hexadecimal digits, in any letter case. The answer is exactly `{topics, more}`: at most 20 entries
`{pageId, topicId, code, title, archived}` in the order of their IDs, and whether there are more. They are the topics with that
code; when none has it, those whose ID starts with its digits. `pageId` is the page that holds an open topic. An archived one is
a page of its own, so there both IDs are the same, and the line that it left is not listed. A heading that is only marked as a
topic is not one here. Anything else gets an empty `topics`. When a page cannot be read the request fails, since "no such topic"
would not be known. The serve reads the topics from the pages and stores them nowhere.

In the app `/page/<code>` opens the one topic that the code names, on its own: a view of its page over the page's own
connection, with only the topic's blocks, the comments on them and its Chat. When the code names more than one topic, or also a
page's work number, the person chooses. An archived topic opens as the page it is. Opened
by another name, its address becomes its code, or six digits of its ID when the code has fewer. When that would name another topic
too, or cannot be checked, it is `T-` and all of its ID.

A space that an earlier version let past 1,000 pages still lists, opens, archives, deletes, exports
and backs up its pages. It takes new pages once it is under the limit.

### Local management CLI (#1307)

The root-local CLI is a client of the reserved management IPC while serving and
calls the same library service under the lifecycle lock offline. It MUST NOT
fall back to an offline writer after an IPC send. The owner runner alone signs,
mutates and records replay outcomes. Read commands MUST NOT initialize missing
state, change journal mode or migrate schemas.

Command names precede operands, following the shared CLI style audit (the lead's
#1307 decision replaces the positional-first #1111 sketch):

```text
ls [--archived] [--expiring]
ls --deleted --json [--after <revision>]
show <page>
share mode <page> <private|link|public>
share link list <page>
share link add <page> [--role <viewer|commenter|editor>] [--seed-file <file|->] [--link-id <uuid>]
share link reset <page> <link> [--seed-file <file|->] [--link-id <uuid>]
share link remove <page> <link>
share history <page> <shared|current>
retention <page> [<days>|forever]
archive <page>
delete <page> --yes
project ls
project create <name>
project add <page> <name>...
project remove <page> <name>...
project rename <name> <to>
project delete <name>
```

`ls --deleted --json` (#6739) lists every `page.delete` in the verified owner log, in log order, as
`{pageId, revision}` (the statement's own revision), plus the log's `membershipHead` and `spaceId`. A
delete statement carries no time, device or title. One answer has at most 1,000 of them; when there are
more it carries `next`, the revision to pass as `--after` for the next part. Since store schema 29 the owner records each delete
in its own transaction, owner-locally (never a statement, never synced or exported), and the row adds
`deletedAt` (the owner's clock, ms) and `by`: `{kind:"device", id}` for a browser's verified sender
device, or `{kind:"cli", id}` for a local command, `id` being the TMT caller it ran as (the same source
as a page's publisher agent) or `null`. A local delete body names that caller as `actor`; a serve from
before schema 29 refuses such a body. The CLI sends it only to a store on the current schema,
which a serve that accepts the body has migrated. No title is kept. It takes no other list filter and has no human
form.

All commands support human output and one `--json` document. Human retention
reads show a day count or forever and omit policy fields absent from that view.
Mutation summaries use readable operation, expected revision and membership labels;
JSON retains canonical full IDs. Top-level `ls`
and `share link ls` have hidden `list` aliases, following the shared CLI style.
Every `<page>` operand, including `show`, `tmt page read/write`, `export` and all
management commands, accepts a full UUIDv4 or a lowercase UUID-shaped prefix of
at least eight characters (#1720). One CLI resolver reuses the short-link helpers
against the complete verified owner catalog, including archived and retained
deleted IDs, before reading write/seed input or producing effects. A unique live
match passes its full ID to the existing domain operation; no alias state is stored.
Malformed syntax returns `COLAB_INPUT_INVALID`, no match returns
`COLAB_PAGE_NOT_FOUND`, and a unique deleted match returns `COLAB_PAGE_DELETED`
with the full `pageId`. Multiple matches return `COLAB_PAGE_AMBIGUOUS`, with no
effect and `candidates:[{pageId,shortId,title,deleted}]` in JSON. The message reads
"Page prefix <prefix> matches N pages: <shortId> (<title>), ...", using the same
shortest unique IDs and authenticated titles; empty titles read
"Untitled page", archived titles read "Archived page (title unavailable)",
unreadable titles read "title unavailable", and tombstones read "Deleted page".
The catalog and owner head are rechecked after title projection. Link and operation IDs still require their full canonical UUIDs. Successful JSON and
confirmations always name the resolved full `pageId`, never the input prefix.
A delete without `--yes` asks a person at a terminal, naming the page's title; an agent, a script or
`--json` gets `COLAB_CONFIRMATION_REQUIRED` with the exact command.
Audience widening and link addition/Reset MUST require explicit `--yes`; absent
confirmation sends and writes nothing. Each refusal is `COLAB_CONFIRMATION_REQUIRED`
and names the resolved full `pageId`, the consequence of that command alone (a
widening never prints the deletion text) and the retry, as
"<consequence> Run again with --yes to <action>." Shared-history pages add that the
retained history includes snapshots, comments, agent replies and any remaining deleted text. The full management commands (#1572)
also require `--yes` for history widening and every deletion. Archive and retention changes
are explicit commands without an additional confirmation. A seed is canonical
base64url seed32 from an owned regular 0600 file or bounded stdin (`--seed-file`,
for scripts and exact retries), never argv. Without `--seed-file`, `link add` and
`link reset` generate a fresh seed from the OS RNG. The seed is persisted nowhere
and appears in output only inside the [reader link](#read-only-reader-link-1545)
fragment (`readerPath`) that a successful add or reset prints once; `ls`, `remove`
and every other output never carry it. After an uncertain outcome, retry with the
same `--link-id` and `--seed-file`; a generated seed is not recoverable, so the
fallback is Reset.
New links default to viewer. Reset keeps the link's role. Removal and Reset
capture complete verified assignments. Page access never grants agent access.

Retention without a value reads verified policy without folding content. Day
counts are canonical positive safe integers; `forever` means null. Archive freezes
writes while leaving the page readable; retention and explicit deletion remain
available. Deletion removes local content, receipts, checkpoints, baselines, wraps
and epoch keys, retaining page, signed-policy and owner-operation tombstones.

Mutations accept `--operation-id` and `--expected-revision`. A non-frozen local
management intent may be rebuilt once after a verified pre-effect `STALE_HEAD`:
capture a fresh head, resolve the same full page ID and revalidate selections,
roles and admission. The affected targets and confirmation scope must remain
unchanged; otherwise refuse `COLAB_CONFIRMATION_CHANGED`. The rebuilt intent
has a new operation ID and generated link capability. A second stale head refuses
`COLAB_STALE_HEAD`. An explicit operation ID or expected revision freezes the
intent and never takes this path; neither does an unknown outcome. Success is `{pageId, operationId, expectedRevision,
membershipHead:{revision, statementHash}}`; link creation/Reset also returns the
nonsecret replacement `linkId`. An explicit retry MUST retain the same IDs,
revision, selections and caller-held seed. Unknown IPC outcomes MUST retain this
nonsecret correlation, never regenerate a request or claim no effect.
An explicit delete retry with both operation ID and expected revision MUST still
reach the existing receipt after the page disappears from the visible catalog.
This is the sole deleted-page resolution exception; its operand must still resolve
uniquely against retained IDs, and `--yes` is still required. Retain the full ID
from the original result for retries so a later prefix collision cannot block one.
The owner engine returns the original committed head; a changed frozen request
conflicts and an unsaved request cannot revive the deleted page.

Link listings return `{pageId, membershipHead, links}`.
Retention reads return `{membershipHead, page:{pageId, retentionDays,
lastUpdateAtMs, lastActivityAtMs, archiveAfterDays, archiveAtMs}}`.
Page lists return `{spaceId, membershipHead, pages}`; an uninitialized list has null
space/head and empty pages. Show returns `{spaceId, membershipHead, page, members,
links, discussions:"not-available"}`. Shared page fields include `pageId, title, epoch,
sharing, history, archived, retentionDays, lastUpdateAtMs`. Only `ls` adds
`lastActivityAtMs, archiveAfterDays, archiveAtMs, warnings`. Its warnings array is
empty unless the archived title is unavailable.
IDs, epochs and revisions retain canonical full values; times are UTC
milliseconds. Policy derives from verified owner statements. `ls` reads titles from current
`page_titles` rows; only missing or stale rows use the authenticated fold and isolated decoder.
A successful miss fills the rebuildable projection through a non-creating, non-migrating
`Store::write_existing` handle, subject to the fingerprint check below; cache-write failure
never fails the list. Thus a newly CLI-created page still shows its title immediately.
Only pages folded on this read undergo whole-content validation; a failed fold keeps that
page listed with a null title, `error` and `page-unavailable`, independently of other pages.
Cacheable titles use the same display-text normalization on a miss as on a hit. Empty or
oversized titles are returned from the fold without storing a row and remain misses.
A current cached title is display text, not evidence of content health. `show` always performs
the full fold and reports content errors and layout. `ls` has no `layout` or `layoutReason`.
Archived titles are null with `title-unavailable` because the fold refuses archived pages. Members/links expose
ID, role, page assignments and revocation, never secret material.

Schema 5 adds nullable, nonnegative safe-integer `pages.last_update_at_ms`. The
server clock is sampled only when a new admitted content envelope is appended,
including initial creation and browser/local writes, in the receipt transaction.
The stored time never decreases for a page. Exact replay, failed/rolled-back
updates, own/discussion/Ask updates, reads, checkpoints and policy/epoch changes
never refresh it. Schema-4 migration preserves content and receipts and leaves
legacy times null without backfill. No client envelope time, file time, read time
or fabricated zero establishes it. The next admitted content edit starts evidence for a
legacy page. The time is the page's last edit and is not what expiry is computed from.

Schema 15 adds nullable, nonnegative safe-integer `pages.last_activity_at_ms`, the page's
last activity: the server clock at the last new admitted update of either namespace or an
explicit owner `page.unarchive` (as defined above), so a
content edit, a comment and a reply all count. The store holds sealed bytes and cannot tell a
comment from an Ask record in the same `own` stream, so Ask records count too. The rules are
those of `last_update_at_ms`: sampled in the receipt transaction, never decreasing, and never
refreshed by exact replay, a failed or rolled-back update, a read, a checkpoint or a
other policy or epoch change. The migration leaves legacy times null without backfill. A page's
effective activity is the later of `last_activity_at_ms` and `last_update_at_ms`; null is
unknown, never old. No command reports the value yet.

Schema 16 adds `page_titles(page, progress, title)`, the owner's local plaintext title projection of an
active page: one row per page, `title` 1–512 UTF-8 bytes of one line of plain text (control and bidirectional formatting characters become spaces and whitespace collapses; a title that is then empty or too long is not stored and removes the old row). It is derived only from the owner's
own verified fold (a decoder-folded title of a page whose authority is writable), never from
browser input. Summary workers and CLI `ls` title-cache misses write it. Each captures the page's
fingerprint before folding and installs the row in an immediate transaction only if the
page's full fingerprint, membership head included, is unchanged; a changed, archived or
deleted page installs nothing. The row stores the page's head-less progress key, and a
read serves only a row whose key equals the page's current one, so another page's creation
or sharing does not discard every title. Archiving a page, manually or by the inactivity
lifecycle once applied, drops its row in the same transaction as the archive flag; deleting
a page drops it with the page's other data and the tombstone stays. A later unarchive waits for the next
verified fold. The serve starts one fold of every page without a fresh summary when it starts, and each
list read schedules the same, so a store that gained the projection by an upgrade fills without
anyone opening the list; there is no backfill state. The projection is rebuildable,
so losing it loses no source or authority, and it never enters an owner statement, sync or cloud
payload, share-link bootstrap or export.

Each page in the owner-served `GET /api/pages` list may carry that row as `title`, a string of 1–512
UTF-8 bytes without a control character: only while the row is current for the page, so a page
changed since its last fold has none until the next fold, and never for an archived page. Titles
are added most recently updated page first (equal times by page ID), each only if the whole reply
stays within its 2 MiB bound; one that no longer fits is left out, never the catalog. Like the
summary it appears only in this owner list, not in a reader link's or a member's views, and not in
the CLI's `show`; the owner's `ls` uses it as described above. Every consumer treats it as untrusted text.

Retention defaults to 30 days. Forever is null. Discovery and CLI reads ignore
historical cloud records. JSON keeps exact UTC milliseconds for the last edit and
activity. Display hints never change stored time, grant authority or delete data.

One verified owner-log projection supplies these hints to CLI and `/api/pages`.
Discovery metadata never grants signed policy or write authority. Local expiry
never automatically deletes or denies access. Discussion summaries in management
listings remain deferred; the page view projects verified discussion separately.

Failures exit 1. JSON is `{error:{code,message}}` with page/operation/revision/link
correlation when captured; human failures use styled stderr. Management codes
map explicitly to `COLAB_INVALID`, `COLAB_DENIED`, `COLAB_EXPIRED`,
`COLAB_CONFLICT`, `COLAB_STALE_HEAD`, `COLAB_CAPACITY`, `COLAB_UNAVAILABLE`.
CLI failures add `COLAB_INPUT_INVALID`, `COLAB_CONFIRMATION_REQUIRED`, `COLAB_CONFIRMATION_CHANGED`,
`COLAB_PAGE_NOT_FOUND`, `COLAB_PAGE_AMBIGUOUS`, `COLAB_PAGE_DELETED`,
`COLAB_PROJECT_NOT_FOUND`, `COLAB_OUTCOME_UNKNOWN`; existing state failures keep
their codes. An older schema with a
known migration path returns `COLAB_STORE_OUTDATED`: "The running Colab service is
older than this CLI." Its next action is "Run tmt page stop, then tmt page serve --background."
A schema newer than this binary returns `COLAB_STORE_NEWER`: "This space was
saved by a newer Colab." (with a copy to go back to, see Copy before a migration) Its next action is "Run tmt upgrade, then try again."
Human output uses a separate styled `hint:` line for those sentences. JSON uses
ordered runnable commands in its top-level `next` array:
`["tmt page stop", "tmt page serve --background"]` for an
older store and `["tmt upgrade"]` for a newer one. It adds numeric `storeSchema` and `supportedSchema` fields in
`error`. The supported version is derived from the migration history. Refused
reads leave the database unchanged; only the existing initializing/serving paths
apply migrations, never an inspection command. Operation correlation preserves
these recovery fields. Success exits 0. Neither acknowledgments nor unsigned output
create browser authority; browser refresh still uses verified catchup.
The reserved management socket's unsuccessful response body is the exact textual
management code with its corresponding HTTP status. The CLI maps that existing
wire directly; malformed, mismatched or interrupted replies are unknown outcomes,
with captured correlation and no offline fallback.

**Copy before a migration (#4280).** `Store::open` copies an existing store before the first step of
a migration that will run, once, while it holds the writer lock: `space.db.pre-v<N>.bak` beside the
store, N the schema it is leaving, owner-only (0600), written as a `.partial` file that is synced and
renamed, then the directory is synced. A second upgrade from the same schema replaces that copy; after a
committed migration only two copies stay: the one just taken, whatever schemas the others are at, and the
newest other by schema. A migration that fails, in whole or in part, leaves the store as it was and removes no copy. A store with no schema yet and one
already current make none, and `Store::read` and `Store::write_existing` never migrate, so never copy.
If the copy cannot be written the migration does not run and the store is untouched:
`COLAB_STORE_BACKUP_FAILED`, "Colab could not save a backup of this space before updating it.
Nothing was changed.", with the hint "Free disk space or fix the permissions of the Colab data folder, then try again."
A copy is store data (it holds epoch secrets) and stays in the private data root. Recovery is manual:
when a store is newer than this build, the `COLAB_STORE_NEWER` refusal names the newest copy at a schema
this build supports, "This space was saved by a newer Colab. Run tmt upgrade to open it. To stay on
this version instead, stop Colab, delete space.db-wal and space.db-shm if they exist, and replace space.db with the backup
from before that update (<path>); changes made since then are lost.", and is unchanged when there is none. No command restores a copy.

After schema migrations commit, `Store::open` separately converts a store to SQLite
`auto_vacuum=INCREMENTAL` with `VACUUM` outside any transaction. This physical conversion
is transactional and creates no backup; copies and their pruning remain tied to schema
migrations only. Conversion is best effort: failure leaves the store usable and retries on
the next open. The stored vacuum mode marks completion, with no schema-version change.
Reads never convert or reclaim the file; per-prune reclaim failures stay silent.

**Optional derived data (#8101).** A store may hold `page_views`: at most one sealed copy per page of
what its signed history decodes to. It is optional, belongs to no schema version and is never a source.
A missing table, or a missing, damaged or foreign row, means the page is decoded. A build that opens the
store for writing may add the table, only together with the triggers that delete a page's row in the
transaction that drops any of its history, changes its epoch or deletes the page.

### Projects (#3747)

The owner assigns an ordinary page a permanent `workNumber` once, as a prefix and positive
number. An initial project selects its current prefix; a page without one uses `W`. Later changes
to a page's projects never renumber it. `project_meta` holds each current project's prefix,
`work_counters` retains the next number for every prefix even after deletion, and `work_numbers`
retains issued pairs, which are unique and never reused. Rename keeps the prefix; merge uses the
target's prefix for future pages. Changing a prefix uses that prefix's retained counter. A derived
prefix uses up to six uppercase ASCII letters from the project name, or `P` when none or `W`;
collisions use at most five letters and append `A`, `B`, and so on in canonical project-name
order. An explicit prefix already used by another current project is refused. On migration the
owner allocates existing pages in the order readable admitted log rows first name them; unreadable
rows are skipped. For an old multi-project page it uses the canonical first project. Pages with no
readable page-scoped creation statement follow in page-ID order. The number is owner-local
display data, not authority.
`tmt page create --project NAME` sets the initial project before allocating the page number;
`tmt page project set NAME --prefix PREFIX` can change the generated prefix until a work number has been issued with it. The owner then refuses a change, including after the numbered item is deleted. Saving the same prefix remains valid.
`tmt page show tmt/page/COLAB-119 --json` also accepts the bare exact work number
`COLAB-119`. It resolves in the selected local owner space. A numbered page returns the
same result as its canonical page ID. A numbered to-do returns
`{kind: "todo", workNumber, pageId, blockId, revision, block}` and the normal link facts;
`revision` is the page's content revision and `block` is the current admitted to-do. The
registry lookup is independent of omissions in the Work list. Foreign or malformed references
return `COLAB_WORK_REFERENCE_INVALID`, unissued numbers return `COLAB_WORK_ITEM_NOT_FOUND`,
and a retained number without its live page or to-do returns `COLAB_WORK_ITEM_UNAVAILABLE`.
The command uses the existing owner read policy and allocates no numbers.

`tmt page project set NAME --release-tag-prefix PREFIX` sets an optional owner-local filter for
release tags; `--clear-release-tag-prefix` removes it. A page uses the first canonical project
with a filter, or accepts any release tag when none has one. A merged PR is released only when
its merge commit is an ancestor of an eligible GitHub release tag from its repository. Show that
tag; an empty release list, a failed read or an unavailable `gh` means unknown, not released.

The owner service derives computed work status as unsigned, owner-local display data. It may call
the user's logged-in `gh` executable, never reading, storing or forwarding a token. An owner work item binds explicit GitHub PR URLs and PRs in its configured project repository
whose titles contain its complete work number, case-insensitively. Letters, digits, underscores
and hyphens are token characters. Each repository and PR number contributes facts once. An
owner may ignore or restore a title match. An explicit URL continues to bind independently.

The owner configures the repository with `tmt page project set NAME --repo OWNER/REPO` and
removes it with `--clear-repo`. The first canonical project with a repository supplies it for
the page and its numbered to-dos. A project without one still uses explicit links. Repository
settings, title observations and exclusions are owner-local and excluded from share reads,
non-owner Remote views and standalone exports.

A mounted owner catalog row may carry a bounded `ticketRepository` hint, the same canonical
project repository used for Work. The trusted structured page UI uses it to resolve bare
`#N` references without reading GitHub. Work numbers resolve against the admitted space list,
and opening a target page requires the usual page admission. Links are derived display spans
within one text run, outside code and existing links or mentions. They never become document
marks. The drawer uses the admitted page in read-only mode, or the GitHub repository and
number with an external link. Links to anchors, including cross-page block mentions, use
the existing navigation. The hint is absent from share reads and exported documents.

Title discovery shares the open-page reader, its single in-flight slot, cancellation and
deadlines. It searches at most one work number per page per 60 seconds and one per serve-wide
refresh interval. A validated repository and quoted work number are separate gh arguments.
Twenty matches are considered, with a 21st result marking discovery partial. Failed searches
back off, including on rate limits. Missing gh or credentials leave discovery unknown.
Stale or capped observations remain partial and cannot establish completion from title matches. An owner
page must be open on its admitted sync connection for a read; closing it or moving its content
cancels its in-flight request. At most one GitHub read is in flight per owner service. Open PRs
are read at most once per 60 seconds; each command has a five-second deadline, and a page refresh
starts no further GitHub commands after its 30-second budget. Release lists are read at most once per repository per five
minutes and fetch at most the newest 100 releases including prereleases; after applying the page's prefix, at most the newest ten matching tags are compared. A failed read backs off;
missing `gh`, logged-out access, unknown checks and unproven release facts remain unknown. A
successful comparison is retained per PR, merge and candidate tag; a positive release and tag are
retained and never polled again for that filter. The reader requests only the checks rollup state.
No GitHub output is added to page HTML, and share readers receive none of these observations.

The browser calls this module Work. Extension and CLI identifiers remain `colab`. Work Overview is the landing at `/page/`. The former `/page/work` index replaces its history entry
with `/page/` and carries its search. All pages keeps `/page/work/list`, including the public
`?work=list` form. The explicit `/page/all` alias replaces its entry with List and forwards validated
list search. Overview, All pages, Team and To-dos share a title row and tabs in Work. On phones, the tabs scroll horizontally. The Work menu also opens Work, All pages and saved shortcuts.

Work Overview is one column: Pinned chips, Needs you, In progress, then Recently updated.
Pinned chips scroll on phones. It shows one row per page with a `waitingQuestion`
summary, with the oldest dated question first and pages without a date ordered after those by
title. The row shows that prompt and its age if known, with a count badge for multiple questions.
A page shown there is excluded from In progress. Empty sections
are absent. Recently updated shows the
five latest active non-dashboard pages by catalog time, with their title and age, and links to
All pages. Pinned uses the same admitted non-archived pins as the catalog. In progress includes
pages with counted sections and pages with a working state. Done and archived pages are excluded.
Rows with a section that needs the reader sort first, then by newest activity. On desktop the
tracker progress, count, section and state align across rows. On phones the title and state share
a line, then the bar and the section each take their own line. A working page without sections
shows its title, state and last activity, with its time on a second line on phones.

The Work menu's Team, To-dos only and Pages only links still use `view=team`, `view=todos` and `view=pages`
on the Work address. A bare address always opens the landing. `project` selects a project in the
filtered views, `period` selects today or month (omitting it selects week), and `status` selects an
overview count. `day` identifies a chart cell by its start in Unix milliseconds. `more` lists
expanded project sections, with an empty name for unassigned projects. `order=true` opens the
selected project's order editor. Team uses `open` for its expanded page IDs. The page list uses
`q` for submitted text, `project` for project names, `by` for authors, `state` for page states,
`stage` for the tab, `needs` for work needing the viewer, `archived` and `includeArchived` for archive
filters, `sort` for ordering and `shortcut` for the saved shortcut. Applying a filter adds a history
entry. A remembered project fills an unspecified choice in the filtered views by replacing the
current entry.

Work and the page list may POST `{owners}` to `/api/work-activity`: at most 256 owner ids, when the
view opens, the tab becomes visible, or another caller re-reads the list. Neither view polls. A read
that failed or left an owner out is made again after two seconds, three times at most, while the tab
is visible (#9811).
The serve answers only for ids some page with a fresh fold names as its owner, after one
`changes.cursor` read and one `identities.status` read for the owners whose cursor changed:
`{owners:{<id>:{state,lastActivityMs,observedAtMs}}}`. An owner the read cannot report keeps its
earlier observation. A read that overlaps another one waits for it and then asks Core itself, as the
earlier one may have asked before an agent changed (#9811); reads that wait together ask once. The list
answer never waits for this read. The view reads the list again when an owner's activity state changed. The activity read serves
display only and fetches no GitHub facts.

Pages only uses active pages with a fresh summary. Its progress uses counted sections when available,
then direct sub-page progress. To-dos only uses open numbered to-dos that name an assignee or have
an open Ask awaiting the owner, with those awaiting the owner first. Each links to its stable block
in the parent page. The project order editor includes all open numbered to-dos in its project,
so unassigned to-dos can still be ranked and assigned there (#6688). A page whose status is `unchecked`
or `unknown` is in none of the page numbers; the line under them says `N pages not checked yet`, only
while there is one. When Remote's describe request
names the `home` feature, Colab claims the shell Home launcher with `homePage: "/"`, opening Work.

The owner browser may POST `{pageId}` to `/api/work-facts` only while its owner sync connection
for that page is open. The reply is `{pageId,known,pulls,state,ownState?,activity,asOfMs,sections}`: `pulls` holds
only admitted PR URLs and bounded derived facts, `activity` is a bounded local owner-agent observation
or null, and `lastActivityAtMs` is the page's owner-local admitted activity time or null.
`ownState` (#6997) is present only for a page of blocks whose waiting questions alone make `state`
`needs-you`: it is the state computed without them, which the page's own status (its bar chip,
details and band) shows, since its outline marks the questions. `state` keeps them, so the page
list and Work home's Needs you still find the page; a to-do's facts carry no `ownState`. A page
with no retained receipts or checkpoints in any epoch has no links or to-dos and is discussing;
unavailable written pages remain unknown. Activity is read from `identities.status` for the admitted
owner on page open, visibility, owner sync events and PR refresh, after comparing `changes.cursor`;
there is no activity timer or watcher. A missed update between those events is accepted. An
activity observation at least 30 minutes old cannot claim working or
possibly stalled. Last activity is not a heartbeat. The current owner-local result is retained by
page fingerprint for `ls --json` and `show --json` as `computedStatus`; these reads do not start
GitHub requests. The retained `asOfMs` is the observation time and can be old; reads do not restamp it. A missing, stale or failed observation is unknown. With a fresh working observation, 30 minutes since the last activity qualifies as possibly stalled. There is no automatic stalled-work follow-up in this version.

A structured to-do block also receives an owner-local number, keyed by its page and stable block
ID; delete and restore keep that number. After a new content publication commits, the owner queues
its existing background summary refresh, which uses the admitted page view to best-effort allocate
missing numbers separately from the publication and its reply. The owner startup scan retries
missing numbers, without changing page content; a reader
never allocates them. The paired owner browser can POST `{pageId,blocks}` to `/api/work-numbers`
for at most 2,048 distinct block IDs and receives `{pageId,numbers}`, where `numbers` maps only
known requested IDs to labels. The body and reply are bounded to 192 KiB; invalid IDs, non-owner
contexts, and unknown pages are refused. Share readers have no number lookup.
After an acknowledged owner block publication or an admitted change to the shown to-do set, an
owner browser with missing labels retries the lookup at most three times, approximately 0.5, 1.5 and
4 seconds after that event. It cancels the sequence when the page closes, all labels arrive, or a
newer acknowledgement or to-do set starts a fresh sequence; no retry timer runs when all shown
to-dos have labels.

Projects are display-only names the owner uses to organize the page list; a page can be in
several. They carry no authority and are **not signed**: a project never changes who can read
or write a page, is never an owner-log statement and never enters a page's content or any
stream. A project exists on its own, so a new one may hold no page. They live in the owner store
(`projects`, one row per name, and `page_projects`, one row per page and name, schema 13; the
assignments are removed with a page's data when it is deleted, the page's tombstone row keeps
none, and the project stays). They reach browsers only in the owner-served `GET /api/pages`
reply, as `projects` on each entry and at the top level, and in the CLI's `ls`/`show --json`
pages: arrays sorted by code point, empty when a page is in none; the top-level array names
every project of the space, those with no page too. Their integrity is the Remote session's, like
the other owner-served reads; a client treats them as untrusted text. Schema 13 turns every
page label (the earlier name for this feature) into a project of the same name with the same
pages; no label command or field remains.

A name is 1 to 32 code points (`PROJECT_POINTS`) with no control character, no whitespace
(Unicode `White_Space`) other than single interior spaces and no leading, trailing or doubled
space; case is part of the name and two spellings are two projects. `vectors/project-name-v1.json`
pins the grammar for the owner store and the browser. A page is in at most 8 projects
(`PAGE_PROJECTS`), the space holds at most 256 names (`SPACE_PROJECTS`) and 1,000
page-in-project assignments (`SPACE_PROJECT_PAGES`), so the discovery reply stays within its
1 MiB cap. A write that would add a name beyond 256 is `CAPACITY`; a space migrated from labels
that already holds more keeps its names and refuses only a new one. The constants live in
`limits.rs`; the app's `bootstrap.ts` and its test hold the same numbers (it accepts up to 1,000
names, which a migrated space can hold).

There are two writes, both management operations available to a device-signed browser request
from an admitted owner device and to the local CLI over the same local management path as every
other command. Neither is a log operation: they append no statement, change no membership head
and record no operation receipt. Neither carries a revision: the signed `expectedRevision` field
is the empty string, any other value is `INVALID`, and a log operation with an empty field is
`INVALID` too. Each applies in one store transaction, so it applies fully or not at all. A
read-only reader link has no write path and cannot change projects, and there is no owner-only
gate beyond the paired owner device or local CLI that every management write already requires.

- `page.projects` replaces the projects of the pages it names. Its payload is exactly
  `{pages:[{pageId, projects}]}`: at most 64 entries (`PROJECT_REQUEST_PAGES`), page IDs
  strictly ascending, the request's own `page` among them, every `projects` array the complete
  new set for that page. Last writer wins per page. A name no project has yet creates that
  project. A malformed name, a repeated name, an unknown or deleted page, or a repeated page is
  `INVALID`; more than 8 names on a page, more than 1,000 assignments in the space or a name
  beyond 256 is `CAPACITY`; both refuse the whole request with no partial effect.
- `project.manage` changes the space's projects without naming a page. The signed frame binds
  one page, so this request names the space scope page
  `00000000-0000-4000-8000-000000000000` in `page` and no other request may; any other value is
  `INVALID`. Its payload is exactly `{action, name}` with `action` `"create"` or `"delete"`, or
  `{action:"rename", name, to}`, or `{action:"prefix", name, prefix}`. `to` is present for a
  rename and for nothing else; `prefix` is present only for a prefix change, and `null`
  is not an absent `to`. `create` is idempotent. `rename` moves every page that is in `name`
  (archived pages included) to `to`; if `to` already exists the two merge and a page in both
  keeps one entry, and no page is deleted. `delete` removes the project and its assignments
  only, never a page. An unknown project for `rename` or `delete`, an invalid name or
  `to == name` is `INVALID`. With `action` `"pins"` it replaces the owner's pinned-project list
  and its payload is exactly `{action:"pins", names}` (see [Pinned projects](#pinned-projects-5073)).
  `{action:"create-with-prefix", name, prefix}` makes a new project with its prefix in one step; an existing
  `name` is `INVALID`. A prefix that another project has is `STALE_HEAD`, and one that cannot change because
  a work number has been issued is `PROJECT_PREFIX_ISSUED` (409).
  `{action:"order-show", name}` answers `{operationId, projectOrder}`, and
  `{action:"order-move", name, revision, item, position}` answers `{operationId, projectOrder, conflict}`, with
  `position` `"last"`, `"unrank"` or `{before}`. A move from an old `revision` changes nothing and has
  `conflict` true. A change of projects sent again with the same bytes gets its first answer, also when that
  was a refusal, and changes nothing, so it cannot undo what was done to the project since. The serve keeps
  these answers in memory until the signed request expires, not as operation receipts. It holds 256; a
  further change is `PROJECTS_BUSY` (503) and changes nothing, until the oldest expire after a few minutes.
  A restart of the serve empties the memory, so the same bytes sent again after it, before they expire,
  run as a new change; the browser signs a new operation for each press.

The CLI keeps the commands below to those two operations. `project create <name>` is
idempotent and reports `changed:false` for an existing name. `project add <page> <name>…` and
`project remove <page> <name>…` read a page's set and replace it, and report `changed:false`
without writing when nothing differs. `project rename <name> <new>` and `project delete <name>`
are one request each. A name that is not a project is `COLAB_PROJECT_NOT_FOUND` for `rename`,
`delete` and `ls --project`; a name outside the grammar is `COLAB_INPUT_INVALID`; a full page or
space is `COLAB_CAPACITY`. `project ls` lists each name with its page count, including projects
with none, and `ls --project <name>` lists only the pages in it.

#### Pinned projects (#5073)

The owner keeps an ordered list of pinned projects. The browser side menu no longer lists projects
(#5662): it reads the explicit list once, as the source of the shortcut migration below; the CLI
still reads and writes it. The list holds existing project names, at most 20 (`SPACE_PROJECT_PINS`), kept in the owner store with the other
project metadata (`project_pins`, one row per name with its place, and `project_pin_choice`, one row
once the owner has written the list; schema 18). Like projects it is display-only: **not signed**,
never an owner-log statement, never in a page's content or any stream. It belongs to the owner, not
to a device: every owner browser and the CLI read the same list from the owner-served reply, and a
browser without management shows it with no way to change it.

Until the owner writes the list the effective list is automatic: the five
(`AUTOMATIC_PROJECT_PINS`) projects whose newest non-archived page was updated most recently
(`lastUpdateAtMs`), newest first, ties by code point; a project with no such page never qualifies.
The first write makes the list the owner's for good, an empty list included, and nothing returns it
to the automatic default. The owner-served `GET /api/pages` reply and the CLI catalog carry the
effective list as `projectPins: {names, automatic}`, `automatic` true only for the default; the
owner computes it so every reader agrees. A client treats it as untrusted display state.

`project.manage` with `{action:"pins", names}` replaces the whole list: `names` is ordered, holds no
repeat and names only existing projects (else `INVALID`), may be empty, and parses at most 256
entries; more than 20 is `CAPACITY`. It applies in one store transaction with no partial effect and
the last writer wins, like `page.projects`. A client that changes one pin sends the whole list it
shows, so the first change turns the automatic list it shows into the owner's and then applies the
change. Deleting a project removes it from the list in the same transaction; renaming moves it,
and a rename onto a pinned name keeps the earlier of the two places; `create`, `page.projects` and
page patches never pin.

The CLI adds `project pin <name> [--position N]` and `project unpin <name>`. Each reads the
effective list, writes the whole list and reports `changed:false` without writing when the list is
already so; `pin` puts the project at place N (1 to one past the others; default last, and a pinned
project moves), `unpin` on a project that is not pinned changes nothing. `--json` prints
`{spaceId, name, pinned, position, changed}` (`position` is 1-based, `null` after `unpin`). `project
ls --json` adds `pinned` (the 1-based place or `null`) to each project and `pinsAutomatic` at the
top level; the human output marks pinned projects and says when the list is automatic. A name that
is not a project is `COLAB_PROJECT_NOT_FOUND`, a place out of range `COLAB_INPUT_INVALID` and a
21st pin `COLAB_CAPACITY`.

#### Browser-local shortcuts (#5507)

The page list can save its current validated filters as a named shortcut, edit that shortcut,
and manage saved shortcuts. Manual `state` (`todo`, `in-progress`, `done`) is independent of the
sub-page-derived `stage` tab. `includeArchived` includes active and archived pages; `archived` retains
its archived-only meaning and takes precedence. Projects intersect; no selected project means
all projects. Saved filters retain text, creator, sort and stage clauses; a project scope becomes
a project condition. Missing manual state never matches a selected state.

Shortcuts use one versioned browser-local record per space (`tmt-colab-shortcuts-v1:<space>`),
with stable IDs and explicit order. Before the space is defined, there is no shortcut store,
record read/write or shortcut event subscription, and Save/Manage are unavailable. They are not page metadata, management statements or sync
records, and are not shared between browser profiles. Mutations synchronously reread the record,
apply one change and persist it before reporting success; storage failures retain the draft.
Corrupt or newer records are reported and left unchanged. Same-page changes and browser storage
events refresh the local view without polling. Names contain 1–80 characters without control
characters; filters retain the list's existing bounds.

The Colab side menu is a fixed list (#5662): All pages, a Shortcuts group of the saved shortcuts
in their order (with Manage and **+ New shortcut**), Dashboards (the space's shell pages, when it
has any), then Work settings. Exactly one row is selected. A saved shortcut selects All pages under the shared Work title and applies its removable filters. It lists no project and
the browser has no Pin to sidebar or pin-order controls; All projects… and New project… sit in a ⋯
beside the list's project filter. When a managing list loads, it migrates the owner's explicit pins
(`automatic:false`) once, in order, into project-only shortcuts; automatic recent-project
suggestions do not migrate. The marker and records commit together, failed persistence leaves
migration retryable, and legacy owner pins are not written or removed.

### Pins (#4356)

A pin puts a page at the top of the owner's page list. Like a project it is display-only owner-store
state: **not signed**, never an owner-log statement, never in a page's content or any stream, and
never synced, published, exported or shared. It lives in the owner store (`page_pins`, one row per
pinned page with its pin order `seq`, schema 17). Pinned pages are listed first, in pin order: the
owner-served `GET /api/pages` reply and the CLI catalog put them before every other page and mark
each with `pinned:true`; an unpinned page has no `pinned` field, and the remaining pages keep their
page-ID order. A client treats the field as untrusted display state, and a reader link or member
never sees it.

`page.pin` is a management request, available to a device-signed browser request from an admitted
owner device and to the local CLI over the same local management path as every other command. Like
the project writes it appends no statement, changes no membership head, records no operation receipt
and signs the empty `expectedRevision` (any other value is `INVALID`). It names its own page in
`page`; its payload is exactly `{pageId, pinned}` with `pageId` equal to that page and `pinned` a
boolean. It applies in one store transaction: a pin goes last in the pin order, pinning a pinned page
or unpinning an unpinned one changes nothing, and an unknown or deleted page, or pinning an archived
page, is refused (`INVALID`, `COLAB_PAGE_ARCHIVED` in the CLI). At most 20 pages are pinned
(`SPACE_PINS`): a pin beyond that is `CAPACITY`, and no older pin is dropped. Archiving a page
removes its pin in the same transaction as the archive statement, and deleting a page removes it with
the page's data; unarchiving does not restore it.

The CLI has `pin PAGE` and `unpin PAGE` (`--json` prints `{spaceId, pageId, pinned, changed}`;
`changed:false` means nothing was written), and `ls --json` carries `pinned` on each pinned page.

### Page summary (#2588)

Each page in the owner-served `GET /api/pages` list may carry a display-only summary alongside its title. The baseline fields are `{comments, waiting, needsYou, waitingQuestion?, author?, work?, parent?, fields?, icon?, todoCount?}`. Like projects it is **not signed**,
is never an owner-log statement and never enters a page's content or any stream, and it
appears only in this owner list: not in a reader link's or a member's views, and not in the
CLI's `ls`/`show`. A client treats it as untrusted text.

- `comments` is the number of non-deleted comment records in the page's annotation threads,
  open and resolved, agent replies included. An annotation thread is a thread that is not
  deleted and is anchored. Chat messages, status actions and question answers are not counted; a question answer is the plain-text comment
  that starts `Answer to “`.
- `needsYou` is the number of pending targets, at most 150 (50 readings,
  50 answer blocks and 50 reviews), with a target ID counted once. The order for deduplication
  and the page-header menu is readings, answers, reviews. A reading is unread until its canonical
  exact fixed-form device comment and a person's Resolve exist. Each registered open question counts
  once, including source-removed registrations; group wrappers do not collapse those targets.
  Answered is projected from verified question-bound ordinary own comments, independently of Ask.
  A review waits unless person-closed or its latest device change request is still waiting for an
  agent reply. Agent prose, device labels and publisher clocks cannot substitute for provenance.
- `waitingQuestion`, when present, is `{count, prompt, asker?, askedAtMs?}` for an active non-dashboard page.
  It counts the effective open questions (1–50) from the same verified pending-answer projection,
  including HTML and block questions. Verified current answers and handled questions leave the
  projection. Legacy HTML groups contribute each pending member here and keep their existing
  aggregate semantics in the mixed `needsYou` count. Readings, reviews, replies and blocked state
  do not contribute to this field. The prompt is one line of inert page text, capped at 200 code
  points without control characters, from the oldest dated question or the first in projection
  order if none are dated. A missing source prompt uses its registry title or ID. The optional
  asker is that question’s registered agent name, capped at 64 code points. A positive safe
  integer registry attribution time is the asked time; an edit updating it counts as asking again.
  Missing or zero time omits age. This optional field stays in the paired owner's bounded browser
  catalog, may be omitted at the discovery byte limit, and is never logged.
- `waiting` is exactly `needsYou > 0`, not a separate definition.
- `icon` (#6997) is the page's [icon](#page-icon-6997) when its `meta.icon` is valid, omitted
  otherwise. `todoCount` (#6997) is `{done, total}`: a page of blocks' visible to-do blocks, checked
  and in all, or an HTML page's saved task checkboxes (the inputs section progress counts, without
  the sections); omitted when the page has none. Both come from the page alone, so the page list,
  Work home, the list's search and `tmt page ls --json --work` read the same values; neither is
  written by an agent.
- `author` is the `originalAuthor` label: who made the page, not its [Owner](#one-owner-of-a-page-9439), a routing reference, an identity proof or the last editor.
- `fields`, when present, is the owner fold's `{owner?, priority?, next?, blocked?, team?}` using the
  admitted work-field bounds. It is display-only and may be omitted when it does not fit the
  discovery response budget. Its text is never interpreted as HTML or authority.
- `work` is the page's direct sub-pages as the list shows them (see [Work](#work-4050)), omitted
  for a page without sub-pages, so a fresh summary without it is in discussion. It is
  `{stage, done, total}`: the derived stage and the direct sub-pages done and in all, each counted
  by its own manual state and leaving archived sub-pages out, the same count the page's work panel
  shows. The stage agrees with the
  counts: `total` 0 is never sent, `done == total` is `done`, and anything else is `in-progress`. A
  sub-page without a fresh entry counts as unknown, never done.
- `parent` is `{page, index}`, the page that lists this page and this page's position in that list,
  omitted when none does. With several (two writers raced) it is the lowest page ID.
- `status`, when present, is the page's list status (#6474). It is the computed work status an
  owner page view retained for this page's current fingerprint (the projection `show --json`
  reports as `computedStatus.state`), else the status the background fold alone decides with the
  same ordered rules and no external fact: `blocked`, `needs-you`, `done` (every to-do checked and
  no PR link) and `discussing` (no owner and no PR link) need no GitHub or activity read. When a
  PR link or the owner's activity could change the answer, it is the last status that an owner page
  view retained, of any age and any fingerprint, provided that it is one of the answers the page's
  present content still allows: a page with an open to-do is never `done`. A retained `unknown` says
  nothing. Without such a status it is `unchecked` (shown as "Not checked yet") until an owner page
  view computes the status. Only this field uses an old status: a retained status counts for 60
  seconds in `computedStatus`, in a project order's completed rows and in `work`. Values: `done`, `blocked`,
  `needs-you`, `waiting-ci`, `waiting-release`, `working`, `possibly-stalled`, `discussing`,
  `unknown` (the facts were unavailable) or `unchecked`. An owner's activity the serve already
  observed (by a page view or a Work home read) counts as a known fact for the owner rules. A list
  read never reads GitHub or Core
  activity. A page's sub-page progress (`work`) counts a child by its manual state, except that a
  status an owner page view retained for the child's current fingerprint less than 60 seconds ago
  decides when it is not `unknown`: `done` is done and any other is not. What the content alone
  gives does not count. Display only, never authority.
- Work home data (#6474), all display only and owner-local:
  - `tmt page ls --json --work` opts into the same `summary`: a running serve uses its owner-list
    read, including retained activity and observation stamps, while an offline read folds the
    local store, uses fold-only status, and reports retained times without stamping them.
    A command that finds a running serve which does not give its list within 2 seconds, or answers
    with an error, answers as offline and says `serveLate: true`: statuses and times can then say less than the serve knows.
    The field is absent otherwise. Such a serve still keeps what it read, so a later list says more.
    An owner-list read begins no page after 500 ms and always ends the one it began, so each list
    gets at least one unread page further, however slow the computer is. Pages that could not be
    read at their revision come after the others. When such a failure took longer than the 500 ms,
    no list tries a failed page again for 30 seconds; a new revision is tried at once.
    Both paths include the bounded owner list’s `projectOrders` and `projectOrdersOmitted`
    with `--work`. Plain `ls --json` omits both fields.
  - `pages[].summary.sectionProgress` and `tmt page show PAGE --json`'s
    `page.sectionProgress` use the same fold-only reducer over at most 64 counted sections.
    The object has integer `done`, `inProgress`, `todo`, `unknown`, and `total` counts.
    A section in state `done` counts as done, `not-started` as to do, and `unchecked` as unknown.
    Other counted states count as in progress. The aggregate holds no titles and is omitted without
    counted sections or a readable section projection. The selected page's separate `progress`
    field describes direct sub-pages.
  - `doneAtMs` and `blockedSinceMs` are the page's last admitted activity (`lastUpdateAtMs`, never
    later than the read) when an owner list read first saw its status `done` or a non-empty
    `blocked` field, so work already done when the list first sees it keeps the time of its last
    edit and needs no backfill. A page without a known last activity gets no time, never the time
    of the read. A read that sees the page reopened or unblocked clears the time, also when its
    status is not known but its content rules out `done`. Otherwise a status it cannot decide
    (`unknown`, `unchecked`) changes nothing. A retained status older than 60 seconds never clears
    a time, and starts one only when it is `done` at the page's current fingerprint: an edit since
    then would give the finished page the time of that edit. A read during a write, or
    one that the store refuses to write for, is answered all the same and leaves the times to the
    next one. Work counts a page as done by its `doneAtMs` only while its status is `done`. A stamp does not move `listToken`.
  - `release` is the release tag a retained owner fact proved for one of the page's PRs (the last
    such PR); absent when none is retained or the tag is longer than 128 bytes. It holds for as long as
    the page keeps the fingerprint of that fact, also when the status beside it is too old. The
    list read never reads GitHub for it.
  - `todos` lists the page's visible to-dos in page order, at most 64:
    `{id, text, checked, number?, assignee?, due?, doneAtMs?, ask?}`. `due` is a YYYY-MM-DD string, absent when unset. `ask` is the state of the Ask a
    to-do came from, linked by the block's `thread` prop: `sent` (no reply yet), `needs-you`
    (answered, its thread still open) or `answered` (answered, its thread resolved); omitted for a
    to-do no Ask made. It is owner-local, display only, and never sent to share readers. `text` is cut at 256 bytes on a
    character boundary; `number` is the to-do's issued work number; `doneAtMs` is when a list read
    first saw it checked (its page's last activity then, as above), cleared when it is unchecked
    or no longer listed by a read that lists all of the page's to-dos. Deleting a page removes its
    times and its to-dos' times. Omitted for a page without to-dos, an
    HTML page and a read-only page.
  - `todos` are bounded within `DISCOVERY_BYTES`: a page whose items do not fit carries
    `todosOmitted: true` instead of some of them. The times live in the owner's store
    (`work_observed`), so another device reads the same ones.
  - `sections` (#6619) lists the page's counted sections in document order, after the to-dos within
    the same bound: `{id, title, level, done, total, state, questions?}`. A section is a heading and
    what follows it up to the next heading of the same or a higher level, so a heading nests under
    the nearest heading of a lower level and its counts include its sub-sections'. It counts when it
    holds a to-do, a pull request link or a question still waiting, unless the heading's `progress`
    prop is `off`. Progress is counted, never marked (#6997): `done`/`total` are its checked and all
    to-dos, and a `progress: done` stored by an earlier build is read and counts nothing. A question
    block waits while its registered question has no answer (the page's pending answers; an open
    page, its verified question states), never from the block's props; `questions` is how many wait
    in the section, omitted at zero. `state` uses the page status vocabulary in its order (done; blocked, from a callout with
    `tone: blocked`; needs-you, from a waiting question; then what its pull requests say) and then
    the to-dos: `working` when some are checked, `not-started` when none are. The list's state is
    what the fold alone decides, else `unchecked`; the page's `/api/work-facts` reply carries the
    same `sections` decided with the facts it read. At most 64 counted sections are summarised (titles cut
    at 256 bytes); a page with more, or whose sections do not fit, carries `sectionsOmitted: true`.
    An HTML page's sections are its `h2` and `h3` outside questions and hidden subtrees, as the
    page outline lists them, keyed `h1`, `h2`, ... in order. Each enabled native
    `<input type="checkbox">` in the visible source contributes one task to every open section
    that contains it. The type match is ASCII case-insensitive. Presence of the boolean `checked`
    attribute contributes one done task. Inputs with `disabled` or `form`, or inside forms,
    fieldsets, question groups or excluded subtrees, are ignored. The projection reads saved HTML
    without evaluating CSS or scripts. On an owner device, a click on a saved task proposes
    the matching input for confirmation in a trusted parent popover by the checkbox. The frame can nominate an
    input but carries no write authority. The parent derives the label, section and requested
    state from its saved source and requires a trusted activation to publish. The prompt receives
    focus before the save button so Enter on a forged nomination cannot publish. Other readers can
    change their frame's display only. An owner frame that loses its connection keeps the
    checkbox at the saved state until live admission returns. Work and the outline always use
    saved counts.
    `html.checkbox` selects the zero-based native HTML input ordinal in the source fragment and
    sets its boolean `checked` state. The serve authenticates the owner device, requires the
    exact expected revision, verifies that the input is eligible and has an exact source tag,
    and changes only its `checked` attribute. If the page moved, the action refuses without
    retrying and the live page shows the latest saved state. A lost reply uses `savestatus` for
    the original operation. HTML checkboxes contribute section progress only.
    The data is omitted for a read-only page and is display only:
    it never authorizes anything. An open structured page counts its own sections live from the
    blocks it draws (#6687), the serve from its fold; `vectors/sections-v1.json` holds both to the
    same cases, and the page keeps the serve's state only where pull request facts decide it.
  - Work home includes active pages with a fresh summary and to-dos with a work number and an
    assignee. Checked to-dos are `done`; open to-dos are `needs-you` for that Ask state,
    `working` for another Ask state, and `discussing` without one.
  - Within a project, order open work by `blocked`, `possibly-stalled`, `needs-you`, `working`,
    `waiting-ci` and `waiting-release` together, then all other states. Within each group, show
    high priority first, then most recent activity first, then item key in locale order.
  - The overview counts open items in the order `working`, `waiting` (CI and release combined),
    `needs-you`, `blocked`, `possibly-stalled`, `discussing`, and `unchecked` (including
    `unknown`). Show `discussing` and `unchecked` only when nonzero.
  - After the to-dos and sections, the owner list includes whole orders that fit in the same 2 MiB reply.
    `projectOrders` maps project names to `{revision, items}`; `projectOrdersOmitted` lists
    the names whose complete orders did not fit. Project membership arrays remain strings.
    An item whose page the list could not read is hidden from the order and keeps its stored
    position. A stored order that cannot be decoded is left out of both fields.
    Work home reads an omitted selected project directly. The CLI direct read
    `tmt page work order show PROJECT --json` returns its complete visible order: the ranked IDs in `items` and matching `itemDetails` rows with `id`, `number`, and `title` (to-do text for a block).
    Each project holds up to 256 ranked page IDs or `pageId:blockId` keys. The owner preserves
    a rank while an item appears in Now. It omits completed, deleted and moved-away items and
    prunes their stored positions on the next successful move. An unavailable fold cannot
    establish deletion. A stale CLI move returns `COLAB_ORDER_CONFLICT` with `error.current: {revision, items}`. A move to the same position succeeds with `changed: false` and keeps its revision.
  - `projectPrefixes` maps each project to `{prefix, issued}`. `issued` is true once a work number
    with that prefix was given out, by the rule that refuses to change it.
  - A page that is neither archived nor a shell and has no summary, because the list could not read
    it or had no room for its summary, carries `state: null` with
    `stateError: "page-unavailable"`.
  - When the list is over 2 MiB, whole orders give way first, then `ticketRepository` hints, then
    summaries and titles. If the list still does not fit, it is sent without the prefixes, orders
    and `stateError` marks. These fields never cause a refusal.
  - Only the owner's browsers, a remote owner's included, get prefixes, orders, repositories and
    `stateError`. Guests, share readers and exports get none of them.

The owner's static-source projection uses the same admitted markup, normalized quote context,
unique-match and containment rules, canonical thread order and verified device provenance as the
browser. `vectors/needs-you-v1.json` pins both owners' pending IDs. The owner never executes authored
scripts; later author-script DOM mutations remain cosmetic browser claims and can change which
anchors the renderer can display, not any saved record or admission. An unresolved quote never
adopts another heading's answer or read; a text/match-budget failure or the 200 ms projection
deadline leaves the summary unavailable, never a false zero. The decoder keeps its existing 2 s bound.

The list's needs-you filter keeps the pages whose summary says `waiting` or whose `status` is
`needs-you` or `blocked`. A page without a
summary is unknown, never a false zero, so the filter does not count it. Navigation back to Home
or a browser reload makes the existing owner-list read again. While a page that is not archived
still has no summary, the visible Home list also reads again every 2 s, at most 15 times, and stops
at once when every page has one or the route changes; a hidden tab does not read, and a re-read
leaves the window where the reader scrolled. Work, a project's order included, does the same while a
page has a `stateError`. Chapter reading
descriptors use the separate bounded owner-only read below; they never enter discovery.

The values come from the owner fold, which is too slow for a list read, so the serving process
keeps them in memory (no schema, no table), each valid for the page's _fingerprint_: its epoch,
the membership head and its receipt and checkpoint counts, read in the same store transaction
as the list, so an accepted write or a membership change makes it stale. A read replies at once
with the summaries that are fresh and omits `summary` for every other page; it never waits for the
fold and shows no placeholder. It also schedules a refresh of every stale page, most recently
updated first, run by one background worker, one page at a time, through the same materialize path
and 2 s decoder deadline as `threads`; the worker reads the order again every 8 pages
(`REFRESH_PAGES`), so a page that changed before its turn is served next, and a read that finds a
worker running schedules nothing. A run folds each page at most once: a page whose fold fails or
times out stays without a summary, and one that changes after its fold waits for the next read,
which tries the pages that have not failed at their fingerprint first. A restart refills the cache
lazily.
The cache holds each page's _own_ work (its manual state and direct sub-pages); the effective
`work` and `parent` are resolved from the fresh entries on every list read (`work_links.rs`) and
never cached, because a page's progress changes when a sub-page's state does.
`summary` is at most `{comments:4294967295, waiting, needsYou:350, author:128 bytes, work:{counts
to 256}, parent}` per page (the author escapes to at most 256 bytes on the wire), so a full space of
1,000 pages with the longest labels measures 1,022,197 bytes before titles and revision pairs.
The browser boundary test also checks the 2 MiB discovery cap with revision pairs.
The owner adds titles only while the encoded reply fits.

### Owner chapter details (#3578)

The numeric discovery summary stays small. The owner/paired-only
`GET /api/pages/<pageId>/summary-details` reads one canonical lowercase page UUID,
with no query, request body or upgrade. It uses the same Remote-authenticated owner
context and local-space owner-read admission as `/api/pages`; a member, reader or
hosted adapter gains no route or owner metadata. It never opens a page connection,
Subscribes, touches the active page, stores a record or sends a notification.

The JSON result is exactly one of:

- `{pageId, state:"ready", fingerprint, summary, readings, needs, latest?}`. `fingerprint` is the
  lowercase SHA-256 of the existing cache fingerprint's UTF-8 bytes, not a signature
  or admission token. `summary` has the discovery summary shape. `readings` is the
  complete ordered list of admitted, uniquely anchored reading descriptors from
  that same cached fold: `{id,title,agent,why,state:"unread"|"read"}`. The four text
  fields retain their markup bounds: canonical UUID, 1–200 title code points,
  1–64 agent code points and 1–200 reason code points, without control characters.
  Read state uses the same canonical device comment and person Resolve as the
  page; labels or agent prose never count as a read. Pending reading IDs must
  agree with the shared pending-target projection, including cross-kind ID
  deduplication. These descriptor links only open unread readings; they never mark read.
  `needs` names the pending items the count includes, ordered review, question, reading
  and by page order within a kind, at most 20 (the count stays `summary.needsYou`):
  `{kind:"review"|"question"|"reading", id, title, agent?, why?}`. `id` is the
  pending-target ID (a question's is its group's); `title` is 1–200 code points and `agent` at
  most 64; `why` appears on a reading only. A pending item the page no longer lists is left out.
  `latest`, absent when the page has no live comment, is `{who?, atMs, text}`: the newest
  non-deleted comment by its device clock, excluding the records the page controls write
  (answers, confirmations, reads), with whitespace folded to single spaces and at most 160 code
  points; `who` is the device label it was written under, display-only and never proof of
  authorship, and is absent when that label is empty once made inert. `needs` and `latest` come from the same fold and fingerprint as the rest.
- `{pageId, state:"pending"}` when no fresh cached fold is available and it has
  not failed at the current fingerprint. The existing bounded summary refresher
  may schedule it; the request itself never waits for a decoder or starts another
  worker.
- `{pageId, state:"unavailable"}` when the fold failed at the current fingerprint,
  the source is unavailable, the cache has no room for another page, or the complete
  result exceeds a projection or reply bound. No descriptors or numeric zero accompany pending/unavailable.

The owner samples the page's current fingerprint through the existing owner-read
transaction and returns only a matching cache entry. The summary and descriptors
are cached and replaced together, never assembled from different folds. The cache
holds at most 1,000 pages, including failed entries; a catalog read prunes deleted
pages, while an existing entry can be refreshed at capacity. A missing
or deleted page is denied. Malformed requests use existing `INVALID`; owner-context
refusals retain `DENIED`/`EXPIRED`, and failed store admission retains the existing
error mapping. There is no partial success or truncated descriptor list.

Each UTF-8 JSON reply is at most 192 KiB, with at most 50 descriptors, 20 named passages and no
pagination. Replies contain only these allowlisted descriptors and the one bounded `latest`
excerpt, never passage HTML, other discussion bodies or certificate bytes. The browser validates exact keys, byte/count/text bounds, UUID
uniqueness and states before rendering any descriptor as inert text. A malformed,
failed or stale result remains unknown, never an empty complete list. Discovery
keeps its 2 MiB and 4,000-page bounds.

The owner app's dashboard is the one browser consumer: it reads this route for its first 20
chapters' pages to show each chapter's passage, without writing anything. The route never marks a
reading read, and neither does opening a chapter from a shell.

## Root-local page creation

`tmt page create --title <title> [--json]` creates an empty structured page at epoch 1.
`--structured` is an explicit synonym. HTML-specific creation options require `--html`; they are
never silently ignored. Every HTML create requires `--reason <one line>` to explain
why blocks do not meet the need. A missing or invalid reason refuses before reading
source or initializing the space and names the block route. The trimmed reason is
at most 1024 UTF-8 bytes and contains no control characters.
An authored page takes `--layout column|full|canvas` and optional `--file <path|->`.
For an explicit canvas the same reason describes the layout. Freeform
is not a choice. On success the result adds `layout` (and `layoutReason` for a canvas) and
`read`, the runnable `tmt page skill NAME` commands to read before writing markup: `layout`,
`components` and `page-style`, then `runtime` for a `canvas` page or a source that asks for React
(`tmt-colab-runtime` marker with `react`). `next` stays the
user-only pairing step. The human result prints the layout and one `read first` row of those
commands. The title is nonempty and bounded to 256 KiB UTF-8. Omitted
`--file` means empty source; a file or stdin uses the page-write reader (2 MiB
UTF-8, five-second stdin EOF deadline). A source over 192 KiB is published as ordered
content updates of at most 192 KiB of text each (stream positions 1..n), so every reader admits them as
ordinary updates and a 2 MiB page fits the 200-update/4 MiB write tail; the isolated
decoder keeps its composition limits (limits table).
Capacity rejects rather than truncating source or title.

Creation initializes a fresh local space under the serve lifecycle lock. It
uses the reserved management IPC while serving and the same lifecycle-locked
owner service when stopped. An uncertain IPC result never falls back, resends
or creates a replacement page. IDs and selections are frozen once per invocation.
The Engine prepares the Yjs document in the isolated decoder outside the writer
reservation, then commits the create-only page row, revision-one owner genesis
when needed, private `page.share`, epoch secret, eligible owner/device wraps,
certified local-writer encrypted initial content and exact operation receipt in
one transaction. An error rolls back that complete page transition; keyring and
empty database initialization may remain. Deleted page IDs cannot be reused.

`tmt page layout <page> column|full|canvas [--reason <text>] [--expected-revision <revision>] [--json]`
changes only the page's layout: the source, title and attribution are the page's own, and
the change publishes through the same atomic content batch as `tmt page patch`, through serve when
running or under its lifecycle lock when stopped. The kind and reason follow the same rules as
creation; moving to `column` or `full` removes the reason. Setting the layout the page already
has publishes nothing and reports `changed: false`. `--expected-revision` refuses a page that
moved since that revision. The JSON result is the write receipt plus `layout` and, for a
canvas, `layoutReason`. A page that has no layout (freeform) can be given one this way; there
is no command that returns a page to freeform.

`tmt page create --html --reason <text> --title <title> [--template <name|id>] [--json]` starts from a template
instead of a layout choice and a file: `--template` conflicts with `--layout` and
`--file`, because the template brings its own layout and source. A create that names none of
`--template`, `--layout` and `--file` on an HTML create starts from the machine’s default template (below);
one with `--layout` or `--file` and no template keeps its meaning and its refusals.

A template is a compiled one or a page of the space marked with `meta.template` (#5066).
The compiled catalog is closed and compiled into the binary: `starter`, `report`, `review`,
`compare` and `gallery` (layout `column`) and `board` (layout `full`); these names are reserved
and cannot be a user template's. Each source is under 8 KiB and passes the page check with no
finding. A card, table and callout is the design system's markup (`tmt-ui-card`, `tmt-ui-table`,
`tmt-ui-notice`; `gallery` is a copyable catalog of the documented subset). It starts from the
page-style starter (`tmt page skill page-style`, the `tmt-starter` layer) without that starter's
`body` rule, which frames `canvas` and `freeform` pages, and adds no width, margin or gap CSS of
its own: those stay the frame's (`data-width` and `data-gap` are the only declarations it uses). A
one-line HTML comment before each block names the rule and the `tmt page skill` topic and section
that teaches it; the comments are not rendered. Each `{{uuid:NAME}}` placeholder becomes one fresh
canonical UUID per name on that page, so no two pages share a block ID. A selector (`--template`,
`template show`, `template default`, `template remove`) is a compiled name, a user template's name,
or the ID of a template page or a unique prefix of at least 8 characters. Two pages carrying one
name (a sync race) are refused with both IDs, never chosen between. The create result adds
`template` (the name as resolved; the human result a `template` row, marked `(space default)` when
the default chose it), `templateDefault` for that case, and `readFirst` (the commands to run first,
`tmt page template show NAME` before the skill topics) to the layout fields and `read`.

A page created from a user template starts with a copy of the template page's current source and
layout, its question blocks naming the new page's Owner and registered for it (see the question
registry above), and `meta.fromTemplate {name, revision}`; it is independent of the template from
then on. The CLI refuses a template page that names no layout. Copy edits use start-tag byte
ranges observed from the admitted HTML fragment parser. Attribute, comment and script/raw-text
lookalikes are not block tags; bytes outside mapped block attributes stay unchanged. A range that
cannot be mapped exactly is left unchanged, and normal source/creator admission still decides
whether the copy is valid. The owner re-reads the template before preparing or writing a new page;
a changed mark or mismatched copied source refuses with `COLAB_TEMPLATE_CHANGED`, leaving the
page listing and new-page registry publication unchanged. Retrying is a deliberate new create,
not an automatic replay against a different template.

The machine keeps one default for its local space (`defaultTemplate` in `settings.json`). It is
independent of the project and does not sync between machines. The value is a user template’s
page ID or a compiled name. It is absent for `starter`. When creating from a template, the CLI
resolves `--template`, then the default, then `starter`. A default
whose template is gone (its mark removed, its page deleted) is not a failure: the create starts from
`starter` and prints `warning:` naming the setting. `template remove` and the CLI `delete` of a
default template page return the setting to `starter` themselves and report it (`delete` adds
`templateDefaultReset: true`).

### Templates in the browser (#5076, #5077)

The owner's browser lists templates, makes a page from one, saves and removes a template and sets
the default through the rules the CLI uses: one owner per rule (`template_catalog`), so the two
paths refuse the same input with the same code.

- `GET /api/templates`, admitted exactly as `GET /api/pages` (owner context, 403 `{code:"DENIED"}`
  otherwise), answers the `template ls --json` document: `{default, templates, defaultGone?}`, the
  compiled templates first. The browser refuses any other shape.
- `page.new` is a device-signed management request of the owner device. Its frame names the space
  scope page and the empty revision: a new page reads no membership head, and the owner makes it at
  its own head. Its payload is `{pageId, title}` with an optional `template`, an optional `project` (#6707)
  and an optional `owner` agent `{id,name}`; `title` is the sub-page title grammar
  within the page title bound, `template` a selector of at most 64 bytes (a compiled name, a user
  template's name, or its page's ID), and `project` a project name under the [Projects](#projects-3747)
  rules, which the page starts in (the page list sends the one project its view is filtered to).
  For a blank page, optional `kind` is `blocks` (default, empty) or `html` (explicit only, column
  layout with the escaped title as its heading, as for an HTML sub-page). A template and `kind`
  together are invalid.
  The new page may also name `team` and `parentPageId`. Owner and team follow the work-field
  grammars and enter the first signed update. The serve checks team uniqueness before creating
  (`COLAB_TEAM_TAKEN` on a live conflict, archived holders ignored), and preflights a parent as
  an active team Work page that can accept a new child. No reader or link gains this authority.
  The same request on the local route, with the empty revision, is how agent-page sync makes a
  page; only there may the payload name `agent` ([Agent pages](#agent-pages-7522)), which the serve
  admits as `tmt page set --agent` does and refuses as `CONFLICT` when another page took the agent
  meanwhile. A space with no page yet makes its first one at revision zero.
  `pageId` must be the name-based ID over the space and the operation ID: SHA-256 of
  `tmt-colab/page-new/v1`, a zero byte, the space ID, a zero byte and the operation ID, the first 16
  bytes with UUID version 4 and variant 10 bits, as a lowercase UUID. The creation is recorded under
  the ID derived the same way from `tmt-colab/page-new-create/v1`. The serve checks the signature
  against the owner's current registered devices under the management lock (a revoked device is
  `DENIED`), recomputes `pageId` (`INVALID` on a mismatch), resolves the template itself, and runs
  `page.create` (in `project` when named) with the template's source, with its question agents set to the Owner (none
  when anonymous), the template's layout, and `fromTemplate` as a CLI create from it records. The
  caller never sends source bytes or a document layout object; a payload that does is `INVALID`. An unknown or
  ambiguous template, or a bad title, is `INVALID`; a user template that changed while it was read
  is `TEMPLATE_CHANGED`; each writes nothing. The reply is `{operationId, pageId, membershipHead}`.
  When a parent was requested, the serve next publishes `subpage.attach` on that parent using the
  same ID derivation with domain `tmt-colab/page-new-attach/v1`. The reply adds `parentAttached`,
  true on confirmed attachment. A false result still names the saved page. Open that page to
  check or finish the link. A retry with the same operation ID finds the existing page and checks
  the requested link without creating or attaching again, even if the page has since moved.
- The owner browser's Team Work page dialog checks live team names against the catalog, excluding
  this page. It writes changed team and owner fields in one expected-revision `page.set` (owner
  by identity selector), then moves the page through the existing sub-page actions when needed.
  A failed move does not undo saved metadata. Clear team sends only `team: null`.
- `template.default` is the same kind of request with the payload exactly `{template}`: a selector,
  or `null` for `starter`. It writes the serving machine's default through the setting `template
default` writes (below); it is that machine's default, not a space-wide value. A selector that
  names no template is `INVALID` and writes nothing. Setting the same default again is the same
  change. The reply is `{operationId, default}` with the default's name.
- Save as template and Remove template are the owner browser's `template.set` and `template.clear`
  metadata commands on the page's socket, with its expected revision and operation status. Their
  admission is `template save`'s and `template remove`'s: the name grammar, a name no other page
  carries and no compiled name, a register-clean page that names a layout, the description rule
  (no description keeps the existing one, else the title); only a user template can be removed, and
  removing the default returns it to `starter` once the clear commits (a refused clear leaves the
  default, and a default chosen since is kept). Saves across pages are ordered by one lock in the
  data root (`template-saves.lock`), which `template save` also holds from its name check until its
  write commits, so two pages never both take one name.
- Rule tags (#6333): while the open page has `meta.template`, the viewer holds owner metadata
  authority and the page is not archived, the parent sends
  `{type:"colab.render.template-rules",renderId,show:true}` on the frame's bound `MessagePort`
  (exactly these three keys, `show` a boolean, the current `renderId`), again after each mount of the
  frame. It sends `show:false` as soon as any condition stops holding: the page is archived, the
  viewer loses metadata authority, or `meta.template` is removed. A frame that receives nothing shows
  none. No rule text crosses: the frame numbers the non-empty comments of its own body in document
  order, whitespace collapsed to one line (the numbering `template show` uses), and draws
  `rule N · TEXT` (a leading `rule:` dropped) as an `aria-hidden` frame node marked `data-colab-rule`
  before each top-level block that a comment directly precedes (only whitespace between). A nested
  comment or one before no block counts but draws nothing. The node is the frame's, as a marker is:
  an in-place update never compares or moves it, each resolve redraws or removes it, quotes and
  selection skip it, and it never reaches the source, a save, page check, an export or a read. Its
  colours follow the scheme the page paints. Readers and share readers never send the message, and a
  page made from the template has no `meta.template`, so neither draws tags.

`tmt page template` commands, each with `--json`:

- `ls` lists `BUILT-IN` and `THIS SPACE` and marks the default; JSON `{default, templates:[{name,
layout, summary, source: "builtIn"|"space", default, usedBy, id?, author?}]}` (`defaultGone` names a
  setting that no longer resolves). It reads no state a space does not have: without a space it lists
  the compiled templates.
- `show NAME|ID` prints the id, layout, where it comes from, how many pages were created from it and
  its numbered rules: the HTML comments of its source, in order; JSON adds `rules`, `revision` (the
  digest above) and `lastUpdateAtMs`.
- `save PAGE --name NAME [--description TEXT]` writes `meta.template` through a structured
  `template.set`. The name is 1 to 40 of `a-z0-9-`, not reserved and not another page's template; the
  description is one trimmed line of at most 200 bytes (the existing one when saving again, else the
  page title). The page must name a layout, must not be a dashboard and must be register-clean as a write
  requires. A page already carrying the name is saved again as a rename or a new description.
- `default [NAME|ID | --reset]` shows, sets or resets the default.
- `remove NAME|ID` clears the mark through `template.clear`; the page and every page created
  from it stay as they are. A compiled template cannot be removed.

Every refusal is a `COLAB_TEMPLATE_*` code with a message and a fix printed as `error:` and
`hint:` (JSON `error.hint`): `UNKNOWN`, `AMBIGUOUS`, `NAME_RESERVED`, `NAME_INVALID`, `NAME_TAKEN`,
`DESCRIPTION_INVALID`, `BUILT_IN`, `UNSUPPORTED` (a dashboard), `NEEDS_LAYOUT`, `UNREADABLE`
(question blocks that cannot be copied) and `CHANGED` (the template no longer matches the copy). The marks of all pages are read through
`template-index.json` beside the settings: the epoch and content counts of each page, the same
derived, rebuildable, never signed or synced file `work-index.json` is, so a lookup folds only the
pages that changed; the page's own fold is what decides. `tmt page read` adds `template` and
`fromTemplate` when the page has them. A create without `--layout`, `--file` or `--template` uses the
default instead of being refused.

`show` reports the page's layout from its verified metadata: JSON `layout`
(`column`, `full`, `canvas`, or `freeform` for a page without the key; `null` when the page's
title cannot be read, as for an archived page) and, for a canvas, the whole `layoutReason`;
the human view prints `layout <kind>` and, for a canvas, `reason <text>` on one line, control
characters escaped and nothing truncated.

Already admitted, unexpired, unrevoked owner devices receive wraps through the
existing recipient planner. Later owner-device registration supplies missing
forward wraps for existing non-deleted pages, including read-only archived pages, inside the same authenticated device
transaction, without a new log operation. A wrap for another verified device of the same owner
enrolls no sharing recipient and grants no write access to an archived page. Current history supplies only the current
key; shared history supplies at most 64 retained epochs. Registration creates at
most 512 missing wraps per transaction, active pages first, then archived pages
by descending archive revision, newest eligible epoch first within each page.
At the limit registration succeeds. A later registration or renewal skips existing
device/epoch wraps and continues filling the remainder. Opening a deferred page in the
current session also completes its eligible wraps for the verified owner device before
the sync catch-up returns the page. Once complete, a retry adds no wraps; revoked devices receive nothing. These wraps confer no new Remote rights.

JSON success is `{spaceId,pageId,title,path,operationId,membershipHead,warnings}` with
`membershipHead:{revision,statementHash}` (decimal text and canonical base64url
hash32), and `warnings` the [page markup check](#page-markup-check-2753) findings of the source (`[]` when clean). `path` is the root-relative short link
`/page/<selector>`; it carries no space and pins nothing. The CLI learns the door only through
Remote's public `tmt remote status --json` (`{running,origin,path}`, one call with a
three-second cap, run through the invoking core executable), never Remote's files. See
[page links](#page-links-and-opening-the-browser-1614) for what is printed with and without a door.
JSON
failures use `{error:{code,message}}`,
with generated `operationId` and `pageId` when available for inspection after an
unknown outcome. Existing input/capacity/denial/conflict/stale-head/state/unknown
codes apply; failures exit 1. The browser home empty state names this command.

## Root-local page source CLI (#1438)

`tmt page read <page> [--json]` captures existing state through the
owner-authenticated fold and isolated decoder. Raw stdout is exact admitted UTF-8
source, without an added newline; stderr carries the verified head, epoch and
page revision. A page of blocks and a dashboard have no source: without `--json` the command refuses
with `COLAB_INPUT_INVALID` and names the command that reads them. JSON is `{spaceId,pageId,source,title,epoch,membershipHead,
revision,memoryLimit,usage}` (`usage` is defined under
[Page usage and requested compaction](#page-usage-and-requested-compaction-2846)) with optional bounded `publisherAgent` and `originalAuthor` and the effective `owner`, omitted
when absent. `membershipHead` is `{revision,statementHash}` with decimal
revision and lowercase hex hash. Reads never initialize or migrate state.
An admitted root-local read can read an archived page's exact source; archived pages remain
read-only. Deleted operands fail through the shared CLI resolver described above.

`tmt page write <page> --file <path|-> [--expected-revision <token>] [--json]`
refuses an existing page with exit 1 and `COLAB_INPUT_INVALID`, naming
`tmt page patch` and `tmt page skill editing`. It reads no source file or stdin,
prepares no publication and changes nothing. `--replace` is unsupported. Create a new page with
`tmt page create --title TITLE --html --reason TEXT --file FILE`; existing pages use anchored patches, even for large changes.

The shared source-publication owner used by `tmt page patch` and browser Save
retains the title and prepares the replacement as an ordered batch of text deltas in the
isolated child against admitted Yjs structs (`page::prepare_publication`). It does not
recreate the shared document, execute HTML, advance membership or restore
discussion/authority state. Source is bounded to 2 MiB. Each update is at most 256 KiB, and
the batch added to the tail retained since the last checkpoint is at most 200 updates and
4 MiB, the effective CLI write limit (limits table); composed decoder input/output and the
5,000,000-byte gzipped page budget still apply, as do the deadline and cleanup limits.
A source over 2 MiB refuses with `COLAB_CAPACITY` naming its size and the 2 MiB limit; a
batch past the tail or page budget refuses with `COLAB_CAPACITY` naming the page and the
size or count it would reach. The 2 MiB source cap is the most a write accepts; whether a
replacement fits also depends on the retained tail. A fully different 1.5 MiB source replaces
a page of that size repeatedly, while a fully different 2 MiB replacement of a freshly created
2 MiB page is refused for the 4 MiB tail. A source equal to the page's current source publishes
nothing: it exits 0 with `changed:false` and the captured revision. Stdin has a
five-second EOF deadline. Invalid UTF-8, capacity, stale-base and inactive-page patches
reject without mutating page content. The browser Save below is the same preparation and commit with a different front door.

The opaque `revision` is `v1:` plus lowercase hex SHA-256 of framed domain
`tmt-colab-page-revision-v1`, space, page, decimal page-head revision, page-head hash,
decimal epoch and serialized ordered namespace-cut payloads. It fences content
appends as well as epoch/checkpoint changes and the membership changes that can concern the page;
it is not the membership revision alone, and a page created elsewhere leaves it as it is. With an expected token, a mismatch returns `COLAB_STALE_BASE`.
Without one, the write captures its base when it starts. Commit rechecks that
same base in a writer transaction, never silently rebasing a replacement.
All failures exit 1. JSON errors use the extension's `{error:{code,message}}` shape.

Keyring derives a root-local device using independent labels
`tmt-colab-cli-device-id-v1`, `tmt-colab-cli-signing-seed-v1` and
`tmt-colab-cli-encryption-seed-v1`, under the existing management HKDF framing.
The ID uses the first 16 bytes with UUIDv4 version/variant bits. The revision-1
management member certifies its keys for 365 days. Existing keys/certificates
must match. An expired, verified non-revoked chain is renewed for the same derived
device; replacement commits atomically with the append and receipt. Revoked devices
fail closed, including receipt replay; a frozen expired request must be prepared again.
This device is not a Remote registration and grants no browser session or agent
operation authority. Private material stays in Keyring.

After preparation releases the read snapshot, the caller tries the serve lifecycle
lock. Holding it selects the offline existing-state writer: `page::commit_publication`,
then a best-effort combine of this device's own tail. A held lock selects the running
serve through the existing owned 0600 Unix socket. When no serve answers there, another command holds
the lock for its own write, and this one waits for it, at most 20 seconds. A creation follows the same
rule, and it is not refused for what else changed in the space since the command read it. One device transaction checks the
pinned chain and the frozen base/head/epoch/positions, then commits the device chain,
every signed encrypted append of the batch and the scoped terminal outcome together, or
records a terminal rejection and no content; a commit never splits a batch. Exact frozen
retries return the original outcome bytes without re-signing, re-appending or overwriting
later content; changed bytes conflict. JSON success is
`{spaceId,pageId,epoch,membershipHead,revision,sourceSha256,memoryLimit,changed,update,warnings}`
and `usage` (the page's usage after the write, omitted when the page cannot be read back
right after it) plus, when `changed` is true, `{operationId,streamId,count,seq,envelopeHash}`. `update` is
`{count,bytes}`, plus `minimal:true` when `changed` is true: the number of updates in the
committed batch (equal to `count`) and the total bytes of their sealed envelopes (the signed
manifest's `packetBytes`), so what an edit cost is measurable. `minimal` says the batch came from
the text diff, which every write does today; it stays so a future whole-replace path can say
`false`. `changed:false` reports `update:{count:0,bytes:0}` with no `minimal`, since no batch
exists. The numbers come from the frozen job, so a reply lost to doubt and answered from the
retained outcome reports the original batch. The human output adds one `update` line
(`1 update, 214 bytes`, or `none`). A normal edit says nothing more. When a patch published
something and went off-guidance, the JSON result adds `read: ["tmt page skill editing"]` and the
human result one `hint:` line on stderr naming that command: the markup check left a warning,
`update.minimal` is `false`, or the patch replaced more than half of the existing source
(the removed bytes of all changed regions are summed; an append replaces none). `revision` is the
page revision read, after the write and its best-effort combine, by the writer while no
other writer can run (the serve under its sync lock, or this process under the serve
lifecycle lock): the token a next `--expected-revision` carries. The retained outcome's
`committedRevision` is the one before the combine, and a reply lost to doubt reports it, so
a next write then refuses stale instead of losing an update. `seq` and `envelopeHash` are
the batch's last position. Hashes use
lowercase hex except the model envelope hash, which is canonical base64url. A rejected
outcome exits 1 with its code: `COLAB_STALE_BASE`, `COLAB_CAPACITY`, `COLAB_PAGE_INACTIVE`,
`COLAB_STATE_MISSING` or `COLAB_STREAM_GAP` (this device's stream moved on; read again).

### Capacity-triggered content history recovery

A local native `tmt page patch`, `block batch` or `block text` whose otherwise admitted edit
would exceed the 5,000,000-byte compressed page budget discards the page's old content
history once, then prepares the same edit again on the smaller page. The page must be
[eligible for collection](#content-collection-8101). A record of the retired cloud
publication holds no history.
Attachment and policy changes, browser edits, partial merges and every other limit use
ordinary refusal.

The isolated decoder rebuilds only the local writer's content, preserving Yjs clocks.
It verifies that the rebuilt page shows the same content before it replaces anything. The discard
is a transaction of its own that also records its time; the edit follows as an ordinary version 2
write. If that write is then refused, the history stays discarded and the edit is not written.
Recovery leaves the page identity, keys, membership and sharing/history policies intact.
If the page is not eligible or a discard would free nothing, the edit is refused with
`COLAB_CAPACITY` and nothing changes. The owner sees the date of the last discard in a page
notice. Dismissing it on this device leaves the dated record in About this page. The successful CLI
receipt carries `historyReclaimedAtMs`, and human output says the history was discarded.
Ordinary writes omit this field. Without a running serve the command takes the same two
steps itself; a running serve owns the discard and the write.

**Block batches of commands.** With the page store on, a command without `--expected-revision` hands its
batch to the running serve: POST `/.tmt/colab/local/page-edit`
`{version:1,pageId,ops,agent?,holder?,needsLock?}`. The commands that wait for one page, and
those that come while the first are stored, take one turn under the write lock. Each batch is checked, by itself and in the order they came, against the page and the edit
locks as they are then, and is stored by the page's owner under the agent's name. Then one write-back
signs them all, one publication releases the locks that these batches used, and each command gets its own
answer: `{taken:true,outcome,receipt,release?,released?}`. The outcome is that of the write-back, so receipts of one
turn share `revision`, `streamId`, `seq`, `count` and `envelopeHash`; `operationId`, `ops`, `blockIds` and
`droppedHunks` are each command's own. `revision` is the page's after the turn, and a next command can expect it.
`{taken:false}`, and any other status, says that nothing was done: the batch does not fit, a lock is missing, or the
page is not in the page store. The command then prepares it itself, as below and as beside an older serve,
and says there why it is refused. `unsigned:true` says that the change is stored and not written back
yet; the serve tries that again. A command whose serve stops before it answers says `COLAB_OUTCOME_UNKNOWN`: the change
may be on the page. The route has the admission of `page-publish`.

`block lock` hands its lock to a running serve in the same way: POST `/.tmt/colab/local/page-lock`
`{version:1,pageId,holder,name,blocks,seen?,release?}`. The command reads the page and judges the locks on it; `seen`
lists the live ones that are not in its way. The serve makes the locks of all commands that wait in one
publication, each after those before it, and answers `{taken:true,lockId,revision}`. It answers
`{taken:false}` when a block is gone or an unseen lock is on one of the blocks, and the command reads the page again.

A full listener answers any local request with 429 before a handler sees it. The command tries
again for up to 20 seconds, then says `COLAB_BUSY`: nothing was changed.

Other serving writes use POST `/.tmt/colab/local/page-publish` with the version-2 write DTO
`{version:2,action:"write",signedJob,packet,chain}` (publication section below), with an optional `agent`: the
name that the [page store](#the-trash) keeps with what the edit took away. A serve from before it answers 400 without any
effect, and the command sends the write again without the name. The
server verifies the job and every envelope against its own local writer key, never a
request-selected one, prepares one broadcast per entry before the transaction, commits
through `commit_publication` and replies 200 with `{outcome,revision}`: the exact retained
outcome JSON, committed or rejected, and for a committed outcome the page revision read
under the sync lock after the combine. A failure before any effect (denied, invalid, unavailable,
capacity) uses the `{error:{code,message}}` envelope with a 4xx/5xx status. Forwarded
device-context or event headers are DENIED; wrong methods/upgrades and unknown/duplicate
fields reject. The reserved router shares management's local-header denial. The route's
body cap is the standalone write bound (`LOCAL_WRITE_BYTES`); other HTTP routes keep
64 KiB. Acquisition, frame, queue and response bounds remain in force; the client bounds
its response and absolute read deadline. A publish reply waits up to `PUBLISH_REPLY` from the end of
the client's send: up to the acquisition bound before the serve has read the request, then
`PUBLISH_COMBINE` (four decoder deadlines) because the serve combines this device's own
tail before it answers, then a response interval. The serve publishes no combine later than
`PUBLISH_COMBINE` after it has read the request; a later combine is abandoned without
publishing. A reply is therefore never followed by a change to the page it reports, and an
immediately following write is prepared against the page it was told about.

An IPC failure never falls back to an offline writer, changes the operation identity or
resends. A failure before the request was fully written is a plain `COLAB_UNAVAILABLE`:
the server acts only on a complete body. A serve of another build is told apart from doubt
by the answers it gives before it reads the job: an untyped 404 (the route does not
exist, as on a serve older than CLI batches) or 413 (the body is over its cap), whether
it arrives after the body or while the CLI is still sending it (a reply that is complete by
its `Content-Length` stands even when the connection is reset or already closed after it, as
Linux does when the server closes with request bytes unread and macOS does at the writer's
half-close; an incomplete one is a failed read), and a typed
`COLAB_SERVER_MISMATCH`, which a serve answers (409) to a `LocalWrite` whose `version` is not
`LOCAL_WRITE_VERSION` (2), read before any other field. The CLI exits 1 with
`COLAB_SERVER_MISMATCH`, "Nothing was written", and the fix (stop and serve again so the
server runs the installed build, or upgrade the CLI if the server is newer); it neither
reports an unknown outcome nor resends. A wire change that an older serve cannot read bumps
`LOCAL_WRITE_VERSION` or takes a new route name. Typed refusals, a 404 included, keep their
own codes. After the request was fully sent, any other lost, malformed, mismatched or late
reply leaves the original operation in doubt, and the CLI reads one original-key status
(`page::publication_status`, read-only, with the frozen chain; no new route) from its own
store snapshot. A retained committed or rejected outcome resolves the write as above.
With none, the CLI exits 1 with `COLAB_OUTCOME_UNKNOWN` naming the original operation ID.
Unknown is observational absence, not proof that nothing was published. There is no
durable job file: a retry is a fresh preparation from a new snapshot. If the first batch
landed, an identical source is a no-op and `--expected-revision` refuses with
`COLAB_STALE_BASE`; a late commit of the first batch rechecks its own frozen base, so it
cannot double-apply over newer content.

Serving locks sync before Registration and prepares bounded transport before the
transaction. A new committed batch queues, per entry in sequence order, a `broadcast`
with the normal scoped position/envelope fields and `chains:[{deviceId,chain}]`; the chain
identifies the local author and is repeated to permit certificate renewal. The browser
admits chains on its serialized executor before envelope authentication and Worker
application. Larger envelopes use the existing reference and lazy chunk transfer, with the
chain retained on the completed broadcast. One bounded, immutable committed batch occupies
one send-queue slot per peer, with an independent lazy cursor over its entries and chunks.
Only one existing wire frame is emitted per poll; the unchanged `SEND_QUEUE_FRAMES`
unacknowledged-frame credits still pause delivery until ACK, and authority is rechecked
before every disclosure. Separate queued deliveries that overflow the queue and stalled
writes still end in `RESYNC_REQUIRED`. Exact replay and rejected outcomes broadcast nothing. Queue failure does not
undo a durable outcome. The service never receives or decodes plaintext source.

### Ranged read and anchored patch (#2836)

`tmt page read PAGE --lines A:B [--json]` reads the inclusive line range from the same
owner-admitted snapshot as the whole-page read, with the identical opaque `revision`.
Lines follow `page/lines.rs`: 1-based LF records include their terminating LF, CR remains
content, trailing LF adds no synthetic record, and an empty page is one empty record.
`rangeSha256` is lowercase SHA-256 of their exact concatenated UTF-8 bytes, with no
number prefixes, escaping, normalization or inserted newline. JSON retains the whole-read
metadata but its `source` is only those bytes, with `lineStart`, `lineEnd`, and
`rangeSha256`. Human output numbers each line and prints the range/hash; its verified
metadata remains on stderr. An out-of-page range refuses with `COLAB_READ_RANGE`.

`--grep TEXT [--context N]` finds non-overlapping occurrences of nonempty literal text,
including text across LF boundaries. Regex is not supported in v1. Context defaults to zero,
expands each match to surrounding lines, and overlapping or adjacent ranges merge. JSON
replaces the whole source with `matches` (occurrences) and `blocks`, each containing
`lineStart`, `lineEnd`, `source`, and `rangeSha256`; human output numbers those same blocks.
No match is a successful empty block list. `--lines` and `--grep` are exclusive, and
`--context` requires `--grep`. Pattern inputs are at most 4 KiB, context 0..1000 lines,
matches at most 1,000, and complete ranged/search output at most 8 MiB (including JSON
escaping or human number prefixes). Exceeding a result bound is `COLAB_READ_TOO_LARGE`
before any output or file publication, never a truncated result. The byte bound admits a
huge single line; it is not a line-length bound. Unflagged reads are unchanged.

`--out FILE [--lines A:B] [--json]` publishes only the exact whole-page or selected range
bytes to a new 0600 file, with no added newline, JSON, or display labels in the file. It
conflicts with `--grep`. JSON reports `path` (canonical parent), `bytes`, `sha256`,
`revision`, and `pageId`, plus the range fields when selected; human output reports the
path and the unencrypted-copy disclosure. The parent must exist; aliases are resolved once,
parent traversal, a non-UTF-8 destination, and an existing path (including a symlink) are
refused. File bytes also obey the 8 MiB output bound. Publication
uses the existing plaintext export's owned staging and exclusive no-follow file rules;
failed prepublication removes staging without replacing user data. This is a source-only
copy: `tmt page export` remains the full-fidelity page/conversation/attachment export.

`tmt page patch <page> <form> [--expected-revision <token>] [--strict] [--json]` changes
part of a page's source without moving the rest. Exactly one form names the change; each carries
the text the caller expects, so the change is anchored to that text and not to the page as a whole:

- `--find TEXT --replace TEXT` (or `--find-file PATH`, `--replace-file PATH`, `-` for stdin): the
  find text must occur exactly once, anywhere on the page, overlapping occurrences included; the
  replacement may be empty. Files are read byte for byte; only one input may read stdin. Repeat the pair to change several
  passages in one revision. Finds and replacements pair by occurrence order, with equal counts.
  All finds match the original source, must be nonempty and unique, and must not overlap;
  replacements cannot create anchors for later pairs. All pairs apply or none does.
- `--lines A:B --range-sha256 HASH --file PATH`: lines `A` through `B` (1-based, split on LF only,
  a CR is content, a final LF ends the last line instead of starting another, an empty page is one
  empty line) are replaced by the file's exact bytes, only while their `rangeSha256` is `HASH`. The
  range is the exact bytes from the first byte of line `A` through the LF that ends line `B`, or
  the end of the source when `B` is the last line and has none, so a replacement of whole lines
  ends with an LF. `page/lines.rs` is the one definition of these lines, shared with the ranged
  read (#2840) that reports each range's `rangeSha256`.
- `--diff PATH`: a unified diff. Anything before the first `@@` header is ignored; a hunk is read by
  the counts in its header, so a removed line that starts with `--` is content. A hunk's context
  and removed lines are matched exactly, with no fuzz and no whitespace tolerance, at the start
  of a line: it applies where that text occurs once, or, when it occurs more than once, where it
  starts at the hunk's stated old line. A hunk with no context or removed line (a pure insertion
  with no context) has nothing to anchor it and is refused. Hunks are placed against the page as
  read, may not overlap, and apply together or not at all.

The patch is evaluated, as a pure function of the source, against the exact source the page folds
to when the command reads it, and its result is written through the whole-source write
(the shared preparation, commit and receipt), which commits the minimal text diff of old to
new source. The publication guarantees hold unchanged: one atomic batch, the
source, tail and page limits (`COLAB_CAPACITY`), the markup check on the result (`--strict` refuses
findings in the result before anything is written), `changed:false` when the result equals the
source, the retained revision and the lost-reply behaviour, and the `update` field of the result.

A patch replacing more than half of the current source's UTF-8 bytes applies and adds a
`warnings` entry `{code:"large-patch",message}` recommending smaller anchored patches,
including the replaced and base byte counts. Human output prints the same advice as a
warning on stderr. This uses the changed regions of the minimal content diff, sums their
removed bytes and has no minimum page size. It is separate from markup findings and never
refuses under `--strict`. A no-op and a pure append have no large-patch warning.

A missing, ambiguous or changed anchor refuses with `COLAB_PATCH_CONFLICT`, naming the find text,
line range or hunk and, for an ambiguous match, how many there were; nothing is written. A
malformed diff, an empty find text, a `--find` without its replacement or a malformed line range
is `COLAB_INPUT_INVALID`. A concurrent edit elsewhere on the page does not refuse a patch: the
preparation refuses a page whose source is no longer the one the patch was evaluated against, and
the commit refuses a page that moved after preparation (`COLAB_STALE_BASE`), and the command then
evaluates the same patch against the page as it now is, preparing and committing again, at most 3
more times; an edit to the addressed text makes that evaluation fail with `COLAB_PATCH_CONFLICT`.
`--expected-revision` is the optional strict fence of the whole-source write: with it any change
to the page since that revision, anywhere, is `COLAB_STALE_BASE`, and nothing is retried.

### Agent edit locks (#5293)

`tmt page lock PAGE (--find TEXT | --whole)` and `tmt page unlock PAGE [LOCK] [--stale]`
publish signed own records without changing source. A lock is advisory: people
are never blocked. Browser overlays and agent CLI overlap refusal are described below.
`--find` must match exactly once and captures the shared quote
selector (`exact`, `prefix`, `suffix`); `--whole` captures `{whole:true}`.

The closed `edit-lock` v1 record is defined by the independent literal
[`edit-lock-v1.json`](vectors/edit-lock-v1.json): `version`, `kind`, `spaceId`,
`pageId`, `epoch`, `senderDevice`, `revision`, `lockId`, `holder:{id,name}`,
`target`, and `released`. It occupies `messages["<holder.id>:edit-lock"]`.
Scope, IDs, quote bounds and label bounds use the existing typed-record grammar;
`revision` is a positive canonical decimal no greater than `MAX_SEQUENCE`.
Only owner-member writer provenance contributes effective locks. Labels and the
asserted Core identity grant no dispatch authority.

Each writer retains one current cell per identity, including release tombstones,
with at most 1000 distinct holder cells. A typed same-key replacement must preserve
scope, writer and holder ID and strictly increase its revision; deletion and stale
replacement are refused. Other typed own records stay immutable. Effective state
across writers uses greatest numeric `(revision, senderDevice)`; a publisher
increments the greatest revision observed for that identity. A new lock gets a
fresh lock ID and replaces its previous target. A release preserves that lock ID.
Acquisition allows at most eight effective unreleased locks attributed to the local
writer. Normal compaction collects overwritten values in complete own documents;
steps with pending structs or delete sets retain the exact raw merge until their
dependencies arrive. Sealed update history is reclaimed by normal compaction;
repeated lock/unlock does not grow an action ledger.

On a page of blocks a lock's target is `{blocks:[ID, ...]}`: 1 to 256 different block IDs of the
page. The three target forms exclude each other. The record is closed, so an app that does not know
this form refuses the writer's whole own document: every reader admits it one release before a
command writes it. A named block that is no longer on the page is not drawn. HTML patches treat such a target
as overlapping any source change, as they do a whole-page one.

Locks belong to the Core identity UUID. A restarted identity can retain its lock.
Presence filtering is a read-only projection: a returning same-UUID holder may see
its old lock again. Durable release happens only through unlock, the holder's patch,
or acquisition cleanup of observed-gone holders on the local writer.
They have no timer. A successful public bounded `tmt ls --json` observation of
`offline` or activity `ended` hides a lock; active and unknown preserve it. A missing
row is Ended only when the lock belongs to this machine's local writer; an absent
foreign-writer holder stays Unknown. Failed or malformed
presence observations preserve locks. Normal unlock releases only the caller's
identity. `--stale` lets anyone release a holder not observed active, including
unknown, but requires a successful fresh observation. A selected active holder is
refused. LOCK is a unique lowercase UUID prefix of at least eight characters.

A successful agent `tmt page patch` captures every current lock ID held by its caller
identity on that page, independently of overlap, and releases only those captured
IDs in a follow-up own publication after confirmed content success. A successful
source no-op also completes the edit and releases them. Failed patches keep locks
held before the command; automatic acquisitions follow the failure cleanup below.
A later lock is never included in an earlier patch's cleanup. Non-agent
patches retain the overlapping-holder release behavior. If release fails,
the content stays saved. JSON includes `lockRelease:{confirmed:false,released:[],warning}`
and any uncertain release operation ID; the warning gives the exact unlock command
for the captured ID. Never replay the source patch to recover release. Successful
release reports `confirmed:true`, released IDs and its publication operation ID;
the receipt revision includes that follow-up publication.

An agent patch with no unreleased lock for its caller identity on the page first
publishes a signed acquisition through the existing own-publication path, before
evaluating the patch or checking its resulting markup.
Without a resolvable agent identity, a patch takes no automatic lock.
A single `--find` or `--find-file` uses that exact text as a quote with empty context; text over the
existing quote byte limit uses `{whole:true}`. Multiple find/replace pairs,
`--lines` and `--diff` also use `{whole:true}`.
The acquisition is independently observable before content commits. Failure or
uncertainty in acquisition stops evaluation and never replays the publication.
If evaluation, markup checks or content publication fail, the command makes one
best-effort release of only the automatic lock IDs it acquired and confirmed.
Explicit locks held before the command remain in place. Cleanup uses the same
own-publication path and cannot release a later replacement lock. A cleanup
failure preserves the original error code and details, adds `lockRelease` with
`confirmed:false`, and includes the exact unlock command and any uncertain release
operation ID. Human errors include the same recovery warning. Neither source nor
release publications are replayed to recover cleanup. A confirmed source success
uses only the normal post-commit release path, even if printing its result fails.

An explicit `--expected-revision` is checked before acquisition. The confirmed
acquisition's revision replaces that fence for this command only, so its own lock
does not invalidate the caller's expected revision. Later changes still refuse
without retry. Unfenced stale-base retries remain bounded, reread locks and reuse
the holder's current lock. No uncertain operation is retried.

### Block locks by agents (#8722)

`block lock PAGE BLOCK... [--as NAME]` publishes a `{blocks}` lock and `block unlock PAGE [LOCK] [--stale] [--as NAME]`
is `tmt page unlock` under the block commands. `tmt page lock` refuses a page of blocks and names `block lock`.
A lock takes 1 to 256 existing blocks in at most 8 places (`COLAB_CAPACITY` above that); a place is a run
of neighbours in one container. Its receipt has `lockId`, `blocks`, `places`, `holder` and `revision`.

An agent (nonempty `TMT_AGENT`, or `--as`) has to hold the lock on every block a `block` command
changes. The lock on a block covers all blocks inside it; a `{whole:true}` lock covers the page. An
insert or move needs the block it goes after, else its parent; an insert with neither needs the page's
last block, and one that goes first the first block. Blocks inserted earlier in the same batch need no
lock, and neither does an insert into an empty page. Removing an attachment needs the blocks that use it.
The check reads the same view the change is prepared from, again on each stale retry, so a lock that
went away meanwhile refuses the change.

| Code                        | When                                                                                                                                                        | Written                   |
| --------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------- |
| `COLAB_LOCK_REQUIRED`       | A needed block is not locked by the caller. The message ends with the exact `block lock` command, which names every block of the change and repeats `--as`. | Nothing; locks held stay. |
| `COLAB_REGION_LOCKED`       | `block lock` names a block, or one inside or around it, that another live holder has locked.                                                                | Nothing.                  |
| `COLAB_IDENTITY_REQUIRED`   | The agent has no identity. `--as NAME` names a saved identity for one command.                                                                              | Nothing.                  |
| `COLAB_IDENTITY_UNVERIFIED` | The agent could not be checked in time, or the check failed. The same command can be run again.                                                             | Nothing.                  |

A successful change releases every lock its caller held on the page, in the follow-up publication and with
the `lockRelease` receipt that `tmt page patch` has. A failed change keeps them. There is no automatic lock:
it would appear together with the change. A person's command needs no lock and releases none, and no lock
holds back a person's edit. The refusal is guidance for agents that work together, not a permission:
`TMT_AGENT` and `--as` are claims of the local caller. Changes that are not `block` commands (page state,
question replies, subpages, conversion) need no lock.

### Browser edit-lock overlay (#5294)

The mounted browser and shared readers paint an admitted range with CSS Custom Highlights and put
an identity chip in the parent overlay above the range. At the top edge, where
that chip would cover the text, the label floats instead. Whole-page locks use a
floating chip at the page's upper right. Neither operation inserts a node into the
authored document, reserves a lane, moves blocks or changes the page's header,
navigation, dimensions or scroll position. Chips are read-only hints; people keep
editing normally. Released locks disappear; public offline or active-ended
observations hide a holder, while unknown, missing and failed observations keep it.

The renderer receives only closed bounded `{id,target}` entries, not identity
labels or application authority. Source selectors are mapped in an inert copy
through comment boundaries and the existing canonical text/quote owner. Only
recognized text boundaries whose normalized source agrees with the live canonical
text and yields one quote range are tinted. Attribute/raw-text matches, missing
or ambiguous ranges and exhausted matching budgets use the floating chip instead;
the renderer never substitutes a different passage. Geometry reports are cosmetic,
bound to the current frame and lock request, restricted to admitted lock IDs and
validated rectangles. Range chips follow internal frame scrolling; teardown clears
paint and listeners. The shared identity chip stays in the trusted parent. Reader
projections use the same owner-member provenance filter; readers with no public
directory observation keep holder presence unknown.

#### Frames on a page of blocks (#8722)

The mounted page draws a `{blocks}` lock itself, in a layer over the block column; the renderer gets
no such target. A page that does not draw frames, such as a shared reader, shows the floating chip.
The layer is part of the page's own lazy chunk. It changes no block, takes no room and moves nothing.
Without a frame to draw it watches nothing on the page.

- An agent's locked blocks are one region when at most two free blocks of the same container are between
  them (#8818), and one frame goes around it. Blocks further apart are separate regions. A frame takes no
  room between blocks. Its tint leaves out blocks that show a picture (images, mockups, diagrams), so their
  colours stay as they are.
- An agent's name shows once: at its first region in sight. When that region's top has scrolled away the
  name stays in view, beside the column where that is free, else at the column's end. All names stop under
  the page's bar, so they never meet its title or its document tabs. Two agents have different tones, and
  an agent keeps its tone while the page is open.
- A label names the agents at work of whom no region is in sight, and how many blocks are locked; each
  click goes to the next region. It too stands beside the column where there is room.
- The outline marks the sections in which an agent is at work, and those it changed just now.
- A lock shows once it has lasted 1 second. A quicker change shows only its result.
- When a lock ends with a change, the same region turns to "Updated just now" with the holder's name, in
  place of the page's own update mark, for 3 seconds, and then fades. Changes that follow each other within
  that time stay one mark. A lock that ends without a change stays 1 second, fades and never says it
  updated. The name is the lock holder's: if another person changed a locked block, it is still named.
- A click in a locked block asks once per visit whether to wait or edit anyway. Typing is never held back.
  Whoever waits is told when the holder has held no lock for 1 second.

### Agent patch overlap refusal (#5295)

Only `tmt page patch` running under an agent (nonempty `TMT_AGENT`) refuses a change
that overlaps another holder's effective lock. The shared precise source-hunk and
quote overlap helper handles all patch forms; whole-page and missing/ambiguous
quote anchors conservatively overlap any source change. Unrelated patches and
source no-ops proceed. The caller UUID identifies its own locks; an unavailable
caller observation cannot claim another holder's lock. People and browser Save
are never blocked by a lock.

Public presence uses the same lifecycle projection as reads: offline/ended and a
successfully observed missing local-writer identity hide the lock; unknown,
foreign-writer absence and failed observations keep it. A refusal writes no source
and returns `COLAB_REGION_LOCKED` after attempting automatic-lock cleanup, naming
the holder and locked quote (or whole page), with directions to wait for its save, patch another part, or explicitly
`unlock --stale` when the holder is gone before retrying.

The CLI carries the checked lock snapshot's complete revision into content
preparation, including when there are no locks. An intervening own publication
therefore conflicts and uses the existing bounded patch retry to reread source
and locks; `--expected-revision` preserves its no-retry behavior. The existing
content publication owner and post-confirmation own-lock release remain unchanged.

### Page usage and requested compaction (#2846)

`tmt page read --json` reports `usage`, the accounting a write is refused against:

| Field                              | Meaning                                                                                                                                                                                                      |
| ---------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `updates`, `updateLimit` (200)     | Changes after the checkpoints, over every device's stream.                                                                                                                                                   |
| `tailBytes`, `tailBytesLimit`      | Their plaintext bytes (4 MiB).                                                                                                                                                                               |
| `checkpointBytes`                  | Plaintext bytes of the checkpoints.                                                                                                                                                                          |
| `otherDeviceUpdates`               | Of `updates`, those on other devices' streams. Those devices can combine them, or an owner device's [fold](#owner-fold-3983).                                                                                |
| `stateBytes`                       | The whole state, uncompressed: baseline, checkpoints and tail.                                                                                                                                               |
| `gzipBytes`, `gzipLimit` (5000000) | The state gzipped as a browser loads it. Measured from a `stateBytes` of 256 KiB; absent below, where `stateBytes` bounds it by 5% of the limit.                                                             |
| `limiting`                         | Which of the three `percent` is: `changes`, `recent-data` (the tail's bytes) or `stored-size` (the gzipped state); the first of the fullest wins a tie. Combining changes makes room only for the first two. |
| `percent`                          | The fullest of `updates`/`updateLimit`, `tailBytes`/`tailBytesLimit` and (`gzipBytes`, else `stateBytes`)/`gzipLimit`, rounded down; above 100 for a reader that holds more than a write accepts.            |

`tmt page patch` reports `usage` in its JSON receipt, and its human output
adds a `usage` line only from 80%, saying how full the page is and, when this device has changes of
its own to combine, naming `tmt page compact`.

The numbers are the write path's own: the tail count and bytes `admit_deltas` refuses at, and the
gzipped state `admit_gzip` refuses at. A refusal caused by the tail (`COLAB_CAPACITY`: more than
200 changes or 4 MiB since the checkpoints) comes only after combining could not make room, and
names `tmt page compact <page>` before the export-and-recreate way out; one caused by the source size or the gzipped state does not, because
combining changes does not make those smaller.

`tmt page compact <page> [--json]` combines the root-local device's own stream, then folds the
other owner-member devices' streams ([owner fold](#owner-fold-3983)), with the
automatic combine's rules and a trigger of one change (`page/compact.rs`: the stream's own
verified updates, merged inside the isolated decoder, one checkpoint per namespace at the
stream's head). While `tmt page serve` runs it asks the serve over the owner-only socket route
`POST /.tmt/colab/local/page-compact` with `{"version":1,"page":ID}`; otherwise it runs under the
serve lifecycle lock. The route answers local callers only: a forwarded device context or device
event is `COLAB_DENIED`, another body version `COLAB_SERVER_MISMATCH`, a malformed body
`COLAB_INPUT_INVALID`; it runs under the sync mutex that excludes every write, so a combine
never races a write through the serve. The reply is a `Report`: `pageId`, `compacted`,
`skipped` (`nothing-to-combine` when this device has no change after its checkpoints,
`not-combined` when it has but the merge could not be published, for example because it would be
over one checkpoint's size or did not finish in time), `by` (the device whose stream was combined),
`through` (the checkpoints now cover that stream's changes `1..=through`; 0 when nothing was
combined), `mergedObjects`, `sourceSha256` (the folded source after) and `before` / `after`
usage; `purgedBlocks` counts the [blocks purged first](#tombstones) and is absent when none were;
`folded`, `left` and `unfolded` are described under the owner fold, and `compacted` is true when
either this device's stream or another's was combined. The folded source is the same before and after: the merge is compared with the page's own
projections before its first checkpoint is published, or nothing is. A second request finds no
change after the checkpoints and writes nothing (`compacted:false`, the stored state
byte-identical). Archived and deleted pages refuse as a write does.

A combine moves the page revision, so a revision read before it is `COLAB_STALE_BASE` for the
next write. The merged changes' per-edit attribution is replaced by the checkpoint, which is
signed by the device and covers `1..=through`; no ledger or schema is added. Only a device can
combine its own stream (the [owner fold](#owner-fold-3983) is the one exception). A browser device combines its own `own` stream by sealing a `checkpoint` at
its head and sending it as an `append` (the browser's Compact asks the serve to combine the
root-local stream, then does this); it counts its own changes as its own, so only the changes of
other devices are `otherDeviceUpdates` to it. Where a stream is rewritten, the state encoding a
browser publishes is far smaller than a merge, which keeps deleted content (bytes, Yjs 13.6.32):

| An own stream of                       | The updates | `mergeUpdates` | State encoding |
| -------------------------------------- | ----------- | -------------- | -------------- |
| 200 comments of 1 KiB, each once       | 215,052     | 213,787        | 213,787        |
| one 2 KiB reply record, rewritten 100x | 210,744     | 209,660        | 2,122          |
| one 20 KiB record, rewritten 300x      | 6,157,418   | 6,153,793      | 20,540         |

A merge of the last two would not fit the 256 KiB one update may hold, so only the state encoding
can be published as a checkpoint.

Merging keeps the text each rewrite deleted, so combining ends the tail, not the growth of the
checkpoint. Measured with `cargo test --release -p tmt-colab --test page churn -- --ignored
--nocapture` (a 20 KiB page of random words replaced whole each time, combined every 10
rewrites), the checkpoint grows by about the page's own size per rewrite and the gzipped state by
about 42% of that:

| Rewrites | Checkpoint | Gzipped state | `percent` |
| -------- | ---------- | ------------- | --------- |
| 100      | 2.05 MB    | 0.87 MB       | 17        |
| 200      | 4.11 MB    | 1.73 MB       | 34        |
| 300      | 6.16 MB    | 2.60 MB       | 51        |
| 400      | 8.21 MB    | 3.46 MB       | 69        |

These measurements describe the merge-only path. A page that is
[eligible for collection](#content-collection-8101) GC-encodes its content at a new checkpoint instead, so its
size follows what it shows; every other page retains merge-only bytes. `percent` still includes the gzipped state.

### Local storage and reclaim (#5283)

`tmt page storage [--json]` reads the owner's local page catalog and reports retained payload bytes.
`tmt page reclaim PAGE [--dry-run] [--json]` handles one page; `storage reclaim [--dry-run] [--json]`
visits the non-deleted pages of the space. An active serve owns writes; stopped commands hold its
lifecycle lock. The serve exposes strict version-1 page requests on `POST /.tmt/colab/local/storage`
and `POST /.tmt/colab/local/reclaim`, denying forwarded device context and device events. Mounted
owner devices use `POST /api/storage` and `POST /api/storage/reclaim`; the active owner device and
page policy are rechecked under the sync lock before an effect. Link, public, unpaired and revoked
contexts cannot request either route. Bodies are `{version:1,page,dryRun?}`; unknown fields and
malformed page IDs refuse. No route starts another service or changes sharing.

The owner CLI's `tmt page reclaim PAGE --dry-run [--source FILE]` also builds a
hypothetical reduced content checkpoint in memory for an HTML page
[eligible for collection](#content-collection-8101). It compares the current source, metadata and discussion
with the rebuilt projection before reporting compressed bytes before and after,
remaining headroom, and an estimated number of similarly compressible whole
rewrites. A named dependency or page restriction explains an unavailable
preview. The estimate assumes future sources compress like the current one.
Without the proposed HTML the fit of a specific write is unknown. With
`--source FILE` (or `--source -` for stdin), the CLI measures that write against
the candidate. Neither source nor checkpoint is published. The CLI returns the
measurement in `historyPreview`; ordinary reclaim still follows the page's
existing history policy.

The owner can run `tmt page reclaim PAGE --discard-content-history --yes [--json]` on
one eligible local page through the running serve or with the serve stopped. The
command also supports block pages and refuses an ineffective or
oversized rebuild. A rebuild that is no smaller than the content already stored, as on a page the
automatic cleanup has just compacted, is refused as `COLAB_NO_HISTORY` and changes nothing.
The preview reports compressed before and candidate figures, discarded checkpoint and
update counts and bytes, and irreversible loss. It reports `changesHistoryPolicy: false`
and `affectedRecipients: 0`. No sharing recipient or device wrap is changed. Later
recipients start from the new cut. It does not request deletion of a previously
published copy. The browser points to the dry run.

The owner transaction verifies the captured page cut and write generation,
commits a fresh signed stream anchor and the replacement checkpoint pair, and prunes
only the covered content payloads in the same transaction. The original signed
receipt identities and hashes remain. Current source, metadata including attachment
descriptors, and own discussion records must match byte for byte. Attachment
objects and own-namespace payloads are preserved. After commit, the CLI measures
the recovered local page. JSON returns `page`, `discarded` (checkpoint and update
counts and bytes), `beforeGzipBytes`, `afterGzipBytes`, `freedGzipBytes`, and
`measurementError`. The after and freed values are null if that read fails. None
of these figures measures cloud or physical disk space.

Known JSON byte quantities are integers; an unavailable measurement is null. A page row has `pageId`, `title`, `contentBytes`, `historyBytes`,
`commentsBytes`, `attachmentsBytes`, `unusedAttachmentBytes`, `unusedAttachmentsRemoveAtMs`, `totalBytes`, `freeable`,
`lastCleanedAutomaticallyAtMs` and `skipped`. Page content is the current baseline plus each
stream's latest paired content checkpoint, any required fold anchor, and active tail after that cut;
other retained content payloads and earlier baselines are history. Every counted payload appears
in exactly one row. Own-namespace payloads are comments, including status records.
SQLite receipt/hash ledgers, indexes, and physical overhead are outside these row counts; `dbBytes`
and `dbFreeBytes` separately report physical DB size and SQLite free pages. The `space` response
includes `version`, `space`, those DB values and `pages`. When the active local object channel
supports namespace usage, `attachmentsBytes` is its per-page `chargedBytes`: a conservative
allocation that can include uploading and retained object identities, not an exact filesystem
measurement. Unsupported, unavailable or timed-out usage is null. `unusedAttachmentBytes` sums the
listed objects this machine currently records as not in use, and `unusedAttachmentsRemoveAtMs` is
when the earliest of them is removed; both are null when the active channel cannot list objects (a
Remote before object channel version 4, or no serve), and the time is null when none waits. `totalBytes`
sums known page payload bytes and the attachment allocation and is null when that allocation is unknown.
Storage reads use a short bounded object-channel deadline without holding the sync lock. Reclaim
never waits for object usage. Reclaim removes no attachments; [Unreferenced attachments](#unreferenced-attachments-5284) does.

`freeable:{history,files}` estimates the bytes the next cleanup is expected to remove; the result
reports what was actually freed. It selects current prune candidates using the same paired,
confirmed and unpinned predicates and the existing owner-fold admission for active-tail streams;
non-owner and refused streams are excluded. History never exceeds `historyBytes`, speculative GC
savings are zero, and `files` is zero. It does not estimate signed-cut, pinned or shared payloads
and does not guarantee physical file shrink. A preview does not
create the serve lock, write checkpoints, metadata, timestamps, attachments or run vacuum. An actual reclaim reuses the
existing isolated rebuild and source/metadata/own equality fence, then runs incremental vacuum
best effort; vacuum failure does not roll back a committed prune. Current-history/public-policy
and archive decisions are checked at effect time; shared-history, public and archived pages are
skipped. A paired page with no active tail returns the `no-tail` skip reason and zero freeable
history; retained bytes remain until a new edit and checkpoint; signed old-epoch
cuts and committed tails, latest pairs, receipt ledger, comments and revisions remain retained.

The page reclaim result is `{version,page,dryRun,freeable,freed,kept,skipped,error?}` with integer
byte objects for `freeable` and `freed`; `kept` names comments, threads and archive. Space reclaim
returns `{version,dryRun,pages,freeable,freed}`. `freed.history` measures the reduction in retained
content payload bytes rather than filesystem shrink; `freed.files` is zero. Reclaim commits verified
streams separately. If a later stream fails, the result includes an error and the measured bytes
freed by earlier commits; the page projection remains unchanged. If the subsequent accounting read
fails, `freed.history` is null and the original error is retained. The owner socket returns that
result with HTTP 503, and the CLI exits unsuccessfully with the result and error. Space reclaim stops
at the first error and includes the committed pages and measured total in its error result; the
total is null if any included measurement is unknown. An interrupted socket exchange has an
uncertain outcome and is not retried: the batch total is null and `freedBeforeUnknown` records
the measured subtotal from completed pages.
The owner Manage page displays Page content, Edit history, Attachments and Comments for this
machine. Cleanup is the only storage action and requires confirmation; its completion reports
measured freed bytes and that the page is unchanged. On partial failure the error reports any
known positive savings; unknown savings are not presented as zero. Unavailable attachment
inventory is shown as unknown. When files wait for removal the Attachments row adds
`(<size> not in use, removed on <Mon D>)`, the earliest removal day in local time; human `storage`
output adds `<title>: <size> not in use, removed in <interval>`. Nothing else in the section changes.

`lastCleanedAutomaticallyAtMs` is a local Unix-millisecond timestamp recorded best-effort only
after an automatic pass actually compacts the page; scans, no-ops, dry-runs and manual requests do
not update it. Legacy and unrecorded results are null.

#### Count of stored files (#9652)

`tmt page storage files [--json]` counts each page's stored files. It writes and removes nothing, and
reads through a read-only connection: text that is not written back yet stays so. It needs the
running serve, which asks Remote for the page's usage (`POST /.tmt/colab/local/storage/files` with
`{version:1,page}`, local only). The answer is `{version,space,pages}`; a page has `pageId`, `title`
(null where neither the page nor the list of pages gives one), `files` and `notChecked`, and exactly one of the last two is null. `files` has:

- `stored` and `storedBytes`: Remote's entries and `chargedBytes`, which rounds each file up and adds
  a little for each record.
- `inUse` and `inUseBytes`: stored objects, by object ID, that the page's current list names, or any
  revision of a message under the newest or an earlier key.
- `takenOff`: files that left the page's list since its newest key, from their publication records.
  An earlier version of the page can still name them. A file that a browser is adding to the list is
  here between its record and the list.
- `unused`: the rest. A file's copy under an earlier key is here once it has a new one. A file that is
  named and missing makes this number too small. A file that a browser is adding, to the
  page or to a message, is here from when Remote has it until its record or the message is published: the
  serve does not see that attach. So no file may be removed because of this number.

`notChecked` is `remote-away`, `shared-online`, `public` (also a page with a link mode), `changing` (an upload
or attach is under way, or the page changed meanwhile), `files-missing` (more objects are named than stored) or `unreadable`: a
record of a kind this version does not know, a file entry it cannot read, more than 64 keys, an earlier
key that is not kept, or 20 seconds spent. A page is never counted in part.

### Unreferenced attachments (#5284)

**This clean-up does not run today (#9652):** no object is removed and no clock is recorded, so an
`unusedAttachmentBytes` of 0 in the storage report is not a measurement. The rules below are what it
has to keep once it runs.

The serve's object-maintenance worker removes attachment objects that no retained reference reaches.
It visits one page per minute, rotating through every page, and needs an established object channel
at version 4 (`objects.list` and `objects.remove`); on an older Remote it records and removes nothing.

- **Eligible pages.** Only writable pages in `current` history mode that are not public. Pages in the
  default `shared` history mode, public pages, archived pages and deleted pages keep every object, and
  a visit forgets their clocks, so the wait starts over if a page becomes eligible. A deleted page's
  namespace is removed whole: at the deletion, or within minutes of Remote being connected again.
  A removal that fails is tried again after an hour and delays no other page's.
- **Reference set.** Every descriptor in the current page source (on a page of blocks, the ones a block
  on the page still references, [live or deleted and not yet purged](#attachments-on-a-page-of-blocks);
  all of them while the page holds a frozen legacy HTML source), every message revision of every
  readable epoch (an earlier revision of a deleted message still holds its files), and the objects of
  unfinished native attaches. Superseded
  old-epoch document lists are not references: no reader can address them, so a rekeyed object's old
  copy is removed and its exposure window ends. A page with more than 64 epochs, an epoch that cannot
  be read, a listing over 1,024 objects or a spent budget decides nothing that visit.
- **Clock.** Each listed committed object outside the reference set gets a local
  `attachment_unreferenced` row (space.db schema 21, never synced) holding its size and the time this
  machine first saw it unreferenced. A visit that finds it referenced again, or no longer listed,
  deletes the row; a new reference therefore restarts the full wait. A row whose time is in the future
  is not due. Losing the table only restarts the wait.
- **Removal.** An object is due 30 days after its row's time (`ATTACHMENT_UNREFERENCED_GRACE_MS`). At
  most 16 are removed per visit, each its own request with a 5 s deadline. Before the listing, the
  visit records a fence over the membership head, the page epoch and every stream's highest receipt
  and checkpoint; each removal runs under the serve's write exclusion, rechecks the fence and the
  page's eligibility, and the admission callbacks recheck them again. A moved fence refuses the
  removal before its effect, and the next visit recomputes. Only `removed` deletes the row; `unknown`
  keeps it and the next visit sees whether the object is still listed. Remote releases the charge
  before it answers `removed`, so `attachmentsBytes` drops only after removal is confirmed. A removed
  object keeps Remote's small retained record. Removal deletes the stored ciphertext; it is not secure
  erasure.

### Content publication (#1908, #1928, #1934)

`publication.rs` exports pure native content-job, original-ID outcome and proposed local IPC
codecs. They have no Store, keyring, registration, route or transport capability.
The #1928 `page::commit_publication` adapter authenticates the current root-local writer and commits a sealed
content batch and its original terminal outcome in one immediate SQLite transaction.
`page::publication_status` uses a caller-supplied current writer chain in a read-only snapshot;
it never issues or repairs a certificate. Both return exact retained terminal JSON bytes. A complete
original-key replay ignores stale effect epoch/head/base but still requires current authority.
New effects reserve outcome capacity and use a content savepoint; admitted domain rejection
rolls back all content/stream/receipt/device/time changes before recording rejection, while unexpected errors
roll back the enclosing transaction. UNKNOWN is genuine absence and is never persisted.
The #1934 `page::prepare_publication` library captures one authenticated snapshot
for its genesis issuer, owner head, epoch, cuts, devices and complete content/own projections.
It reuses isolated causal preparation and returns explicit Noop with captured base and memory
profile, or a frozen Write with one signed job, exact ordered sealed envelope packet and chain.
Noop precedes operation ID, sequence, encryption and certificate issuance; publisher-only changes
are writes. Write preparation preserves foreign state and metadata, admits combined retained tail
and new deltas, and signs through the existing private local Keyring writer. Native evidence binds
source digest, actual decoder memory profile and the exact chain hash. Preparation has no durable
effect or authority promotion; later commit rechecks current authority and the frozen base.
`page::prepare_own_publication` freezes the same job for the status action's one
own-namespace update (`kind:"own"`, see the manifest below): the commit appends each entry
to the stream namespace its kind names, and a serve broadcasts each entry as any other.
For an own job `nativeEvidence.sourceSha256` is the digest of the page's current source at
preparation: evidence only, since the job carries no source edit; `memoryLimit` is the
decoder profile of the own preparation and `chainHash` binds the writer chain as for content.
Both native single-edit and batch preparation include all own bytes in the checked whole-state
raw fastpath and use one gzip stream at the unchanged 5,000,000-byte budget. `tmt page patch`
and the serving route above are its production callers. Browser Save still publishes through
its single-update path and does not use these types; `tmt page threads resolve|reopen`
publish an own-kind job; there is no durable caller recovery.
Syntax and signature success neither authorizes effects nor proves a retained terminal outcome.

All new DTOs use camelCase, reject unknown/duplicate fields at every nested boundary, and
reject explicit null for optional `nativeEvidence`. IDs/counters/hashes reuse the model's
canonical UUIDv4, space ID, positive-u64 decimal, lowercase hex32 and base64url rules.
The manifest is `{version:1,operationId,spaceId,pageId,epoch,streamId,kind:"content"|"own",
membershipHead:{revision,statementHash},baseRevision,entries,packetBytes,packetHash}` plus
optional `{sourceSha256,memoryLimit,chainHash}` native evidence. `membershipHead` is the revision the
writer cites and its statement hash (see Page head), and the commit refuses any other as
`COLAB_STALE_BASE`.
`baseRevision` is `v1:` plus
lowercase hex32. Each entry is `{namespace,seq,envelopeHash,envelopeBytes}` with
`namespace` equal to the manifest `kind`; a job never mixes namespaces;
byte/count fields are positive unsigned JSON integers. `SignedJob` is `{manifest,signature}`.
The packet is the exact concatenation of original envelope JSON slices in entry order,
without re-encoding. SHA256 of those raw bytes is `packetHash`; `envelopeHash` is the model's
separate envelope hash domain. Every strict envelope must be an update in the namespace named
by `kind` ("content" or "own") and match the
manifest space/page/epoch/device/membership revision/sequence/length/hash. Sequences are
contiguous with checked overflow; later `prevHash` values match the previous envelope hash.
The first previous hash retains model syntax; the native publication transaction uses the
shared append owner to compare it with the actual admitted device head.

The signature input is the existing four-byte-big-endian LP frame over, in order:
`tmt-colab-publication-v1`, ASCII `1`, operationId, spaceId, pageId, epoch, streamId,
ASCII `kind` (`content` or `own`), membership revision, statementHash ASCII, baseRevision ASCII, entries blob,
packetBytes decimal ASCII, decoded packetHash32, native evidence blob. Entries blob starts
with u32-BE count then concatenates each entry's LP `[namespace (equal to `kind`),seq,decoded envelopeHash32,
envelopeBytes decimal ASCII]`. Native blob is byte0 when absent, or byte1 followed by LP
`[sourceSha256 ASCII,exact decoder memoryLimit spelling,decoded chainHash32]` when present.
`jobDigest` is canonical base64url32 of SHA256(signature input). Job and every envelope
signature are verified with the caller-supplied admitted public key using the strict model
helpers; manifest data never selects an authority key.

Entries are 1..decoder::WRITE_TAIL_UPDATES; each envelope JSON is at most limits::UPDATE_BYTES,
each decoded ciphertext minus its 16-byte tag is at most decoder::UPDATE_BYTES, and their
sum is at most decoder::WRITE_TAIL_BYTES. For N entries the packet cap is
`min(N*limits::UPDATE_BYTES,((WRITE_TAIL_BYTES+N*2048)*4/3)+N*2048)` with checked arithmetic.
Entry lengths sum to packetBytes and the complete actual packet length; trailing bytes reject.
SignedJob and outcome JSON are at most 64 KiB; chain bytes at most 16 KiB. The standalone local
write JSON bound is `4*ceil(MAX_PACKET_BYTES/3)+65536+4*ceil(16384/3)+2048`, where
MAX_PACKET_BYTES uses N=WRITE_TAIL_UPDATES. These are codec bounds, not increased runtime
acquisition/route/source limits or final whole-state gzip acceptance.

`JobKey` is exactly `{operationId,jobDigest,spaceId,pageId,originalEpoch,streamId}`.
Outcomes always bind that complete original key: `{status:"unknown",key}`;
`{status:"rejected",key,code}` where code is exactly COLAB_STALE_BASE, COLAB_CAPACITY,
COLAB_PAGE_INACTIVE, COLAB_STATE_MISSING or COLAB_STREAM_GAP; or
`{status:"committed",key,count,finalPosition:{seq,envelopeHash},committedRevision}` plus
optional complete nativeEvidence. A supplied expected job pins count/finalPosition/evidence;
committedRevision uses the same v1 token grammar. Variant-inappropriate fields reject.
Unknown is observational absence of a retained terminal outcome, never proof of no effect.

The local write DTO `{version:2,action:"write",signedJob,packet,chain}` is served at
`/.tmt/colab/local/page-publish`; `{version:2,action:"status",key}` stays reserved and
uninstalled, because the CLI reads status from its own store snapshot. Write packet/chain are canonical base64url exact bytes;
write requires complete native evidence with chainHash equal to SHA256(raw chain), plus job
and envelope signatures under the supplied key. Chain issuer/certificate/local-keyring
admission is performed by the native library adapter. Status is bounded 64 KiB original-ID lookup,
with no write fields or new effect. Version 1 is rejected by these codecs alone.
No-op creates no job/ID/sequence; own/checkpoint/HTML/asset jobs are unsupported. Schema 6 scopes
content outcomes in the existing globally unique owner_operations ledger without changing
legacy rows. Terminal identities and exact outcome/digest/scope/identity bytes share the
existing page count/byte budgets across epochs; exact replay adds no charge or page time.
There is no expiry, eviction or pending UNKNOWN row. Browser Save/Writer adoption,
recovery/fold barriers and gzip parity remain unintegrated.

## Page markup check (#2753)

`tmt page check <file|-> [--page <page>] [--json]` reports what is wrong with an
agent-written page source before anyone opens it. It reads one file (or bounded stdin, with the page-write reader's 2 MiB UTF-8 limit and
five-second EOF deadline). Ordinary markup and the shipped built-in component catalog are checked offline.
A space design pin uses the local owner read path while serve is running. Following pins use current
component pages; locked pins require the recorded version and verified bundle hash. When the rules
are unavailable, `space-design-unchecked` reports the skipped check once. `--page` additionally resolves `colab-attachment:` references against that page's current
document attachments in the local store (read only; it starts nothing).

The source is parsed with the HTML tree-construction algorithm in a `template` fragment
context with scripting off, which is what `template.innerHTML` does, so every verdict is on
the browser's tree: implied end tags, formatting-element reconstruction, foster parenting,
foreign content and entity decoding land where the browser puts them. A source nested deeper
than 512 elements stops the parse with one `page-too-deep` finding, because a browser stops
nesting there and nothing past it can be judged.

A finding is `{code, severity, element, ordinal, id, line, message, fix?}`. Registry comparisons add a runnable `fix` command. `element` is the
lowercase tag name and `ordinal` the element's 1-based index among elements with that tag in
document order, counting ignored and nested ones. `id` is the authored `data-id` or `null`.
`line` is the 1-based line of the end of the element's start tag. `severity` is `ignored`
(the browser drops the block today), `warning` (the block is admitted, or the problem is not
about a block), or `blocking` (a registry comparison refuses publication even without `--strict`). `message` is wording that may change; `code` is the stable part. A finding on a
skipped group adds `questionsSkipped`, the number of `tmt-question` elements inside it. Findings
are ordered by line, element, ordinal and code.

Success is `{format:"tmt-colab-page-check",version:1,ok,bytes,questions:{admitted,ignored},
reviews:{admitted,ignored},readings:{admitted,ignored},findings,hints}`. With no finding it exits 0. With any finding the command exits 1 with
`COLAB_PAGE_CHECK`, and `--json` prints the same report with `ok:false` and the usual
`{error:{code,message}}` attached; human output lists each finding with its line first.

`tmt page create` and `tmt page patch` run the same check on the source before any state changes. The
ordinary markup findings are warnings: on stderr in human mode and a `warnings` array (the finding objects,
`[]` when clean) in the JSON result, also for a write that changes nothing. A page being
created has no attachments, so every well-formed reference in its first source is
`attachment-ref-unresolved`. `--strict` turns any finding into a `COLAB_PAGE_CHECK` refusal
before anything is committed; the JSON error carries the report. Question registration refusals are mandatory independently of this flag; see [question metadata](#question-metadata-5052).

A hint is advice about how the page was started, not a defect in it: `{code, message}` (no line,
no severity; `message` may change, `code` is stable). `tmt page check` reports them as `hints` (`[]`
when none) and prints each as a `hint:` line on stderr; `tmt page create` reports the same array as
`hints` in its JSON result and prints the lines after its warnings. A hint never changes the exit
code, never counts as a finding and `--strict` ignores it. For a JSON block batch, `tmt page check` returns the `block-ops-input` hint explaining that it checks HTML.
`tmt page check` on a JSON block batch and a successful `block insert` or `block batch` report
`list-marker-paragraph` when an inserted paragraph starts with a typed list marker. The hint
recommends a list block and leaves the written text intact.
`question-description-missing` means an admitted `tmt-question` has no
`data-question-description` child; it is one hint per page and names no element. A successful
block write gives `block-question-description-missing` for the question blocks it touched that have
no description ([question description](#question-description-7436)).
The `own-style-only` hint means the
page styles itself (a `<style>` element or a `style` attribute) and carries neither the page-style
starter (`tmt-starter`, or both `--ink:` and `--paper:` of its earlier form) nor a design-system
marker (`tmt-ui-`, `<tmt-icon`). Its message points at `tmt page template ls`, the starter
(`tmt page skill page-style`) and `tmt-question` (`tmt page skill questions`); it names the
commands, not the templates they list, which `template ls` may grow. A bare page and a template page
get none. Decision wording alone does not show a question asked in prose (it matched 28 of 67
local pages without a question and 25 of the 30 that already had one), so the check reads only
the question mark (#7452): `prose-question`, once per page, when a `p` or `li` of the page's own
prose ends in `?` or `？` (past trailing whitespace), outside a `tmt-question`, a quote, `pre`,
`code` and anything hidden; and `block-prose-question` from `tmt page check` on a JSON block batch and
a successful block write when an inserted `paragraph` or `list` block's text does. Both point at
asking with a question (`tmt page skill questions`) and leave the text as written.

Reason codes (a block fails every rule listed; title rules wait for exactly one heading and
the choice-shape rules for a valid kind, so one defect is not reported twice):

| Code                                                              | Severity | When                                                                                                                                                                                              |
| ----------------------------------------------------------------- | -------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `page-too-deep`                                                   | warning  | an element nests past 512 levels; nothing after it is checked                                                                                                                                     |
| `question-page-limit`                                             | ignored  | more than 50 `tmt-question` on the page; the browser shows none of them, and this is the only finding (on the 51st)                                                                               |
| `question-id-invalid`                                             | ignored  | `data-id` missing, or not a canonical lowercase UUID                                                                                                                                              |
| `question-id-duplicate`                                           | ignored  | a well-formed `data-id` shared with another question or a group (one namespace, below); every holder is ignored                                                                                   |
| `question-nested`                                                 | ignored  | inside another `tmt-question`                                                                                                                                                                     |
| `question-group-child-invalid`                                    | ignored  | a `tmt-question` inside a `tmt-questions` group but not its direct child (inside another `tmt-question` it is `question-nested`); it never becomes a lone question                                |
| `question-heading-missing` / `-multiple`                          | ignored  | not exactly one direct child with `data-question`                                                                                                                                                 |
| `question-title-empty` / `-too-long` / `-control`                 | ignored  | the heading text, whitespace-normalized, is empty, over 200 code points, or has a control character (below U+0020 or U+007F)                                                                      |
| `question-kind-invalid`                                           | ignored  | `data-kind` is not `single`, `multiple`, `short` or `long`                                                                                                                                        |
| `question-choices-too-many`                                       | ignored  | more than 20 direct `data-choice` children                                                                                                                                                        |
| `question-choice-empty` / `-too-long` / `-control` / `-duplicate` | ignored  | a choice fails the same text bounds (200 code points), or two are equal after normalization                                                                                                       |
| `question-choice-description-invalid`                             | warning  | an admitted question has an invalid immediate choice description: not one span, not plain non-empty text, over 200 code points or containing a control; only the description is dropped           |
| `question-choices-missing`                                        | ignored  | `single` or `multiple` without a choice                                                                                                                                                           |
| `question-choices-unexpected` / `question-other-unexpected`       | ignored  | `short` or `long` with a choice, or with `data-other`                                                                                                                                             |
| `question-group-id-invalid`                                       | ignored  | explicit `data-group` is not a canonical lowercase UUID                                                                                                                                           |
| `question-group-conflict`                                         | ignored  | `data-group` appears inside a wrapper or its ID collides in the shared control namespace                                                                                                          |
| `question-group-limit`                                            | ignored  | more than 12 raw standalone questions share a logical group; none of its members supplies controls                                                                                                |
| `question-agent-invalid`                                          | ignored  | `data-agent` over 64 code points or with a control character                                                                                                                                      |
| `question-description-invalid`                                    | warning  | a `data-question-description` child that is not exactly one immediate `p` of non-empty plain text within 2000 code points and without a control character: the description is dropped             |
| `question-marker-misplaced`                                       | warning  | an element with `data-question` or `data-choice` whose parent is not a `tmt-question`: plain content to the browser                                                                               |
| `group-id-invalid` / `-duplicate`                                 | ignored  | a group `data-id` missing or not a canonical lowercase UUID, or shared (see the namespace below); every holder is ignored                                                                         |
| `group-nested`                                                    | ignored  | a group inside another group or inside a `tmt-question`                                                                                                                                           |
| `group-title-missing` / `-multiple`                               | ignored  | not exactly one direct `<p data-title>` child                                                                                                                                                     |
| `group-title-empty` / `-too-long` / `-control`                    | ignored  | the title text fails the question heading bounds (non-empty, 200 code points, no control character)                                                                                               |
| `group-questions-too-many`                                        | ignored  | more than 12 direct `tmt-question` children                                                                                                                                                       |
| `group-empty`                                                     | ignored  | the group passed its rules but none of its questions is shown                                                                                                                                     |
| `group-label-too-long` / `-control`                               | warning  | a shown question's `data-label` is over 24 code points or has a control character; its tab shows `Q<n>`; the finding is on the question                                                           |
| `group-form-invalid` / `question-form-invalid`                    | warning  | `data-form` on a shown group or lone question has any value but `chip` (exact, lowercase); the invalid presentation hint is ignored                                                               |
| `question-form-member`                                            | warning  | a shown question inside a group carries `data-form`; it is ignored because the group decides; the finding is on the question                                                                      |
| `reading-page-limit`                                              | ignored  | more than 50 reading anchors; none supplies reading controls                                                                                                                                      |
| `reading-id-invalid` / `-duplicate`                               | ignored  | missing/noncanonical UUID, or an ID shared with a reading, review, question or group                                                                                                              |
| `reading-nested`                                                  | ignored  | contains, or sits inside, a reading, review, question or question group                                                                                                                           |
| `reading-heading-missing` / `-multiple`                           | ignored  | not exactly one immediate `data-title` child                                                                                                                                                      |
| `reading-title-empty` / `-too-long` / `-control`                  | ignored  | normalized title empty, over 200 code points or with a control character                                                                                                                          |
| `reading-agent-invalid`                                           | ignored  | missing/blank, over 64 code points or with a control character                                                                                                                                    |
| `reading-why-invalid`                                             | ignored  | missing/blank, over 200 code points or with a control character                                                                                                                                   |
| `review-page-limit`                                               | ignored  | more than 50 `tmt-review` on the page; no section is shown (its questions are unaffected), and this is the only section finding (on the 51st)                                                     |
| `review-id-invalid` / `-duplicate`                                | ignored  | a section `data-id` missing or not a canonical lowercase UUID, or shared with another section, a question or a group; every holder is ignored                                                     |
| `review-nested`                                                   | ignored  | inside another `tmt-review`, a `tmt-question` or a `tmt-questions` group                                                                                                                          |
| `review-heading-missing` / `-multiple`                            | ignored  | not exactly one direct child with `data-title`                                                                                                                                                    |
| `review-title-empty` / `-too-long` / `-control`                   | ignored  | the heading text fails the question heading bounds (non-empty, 200 code points, no control character)                                                                                             |
| `review-agent-invalid`                                            | ignored  | `data-agent` over 64 code points or with a control character                                                                                                                                      |
| `image-data-oversized`                                            | warning  | an `<img>` whose `src` is a `data:image/` URL over 32 KiB                                                                                                                                         |
| `image-data-total`                                                | warning  | all `data:image/` sources together over 256 KiB; one finding, on the image that crosses it                                                                                                        |
| `attachment-ref-invalid`                                          | warning  | an `<img>` `src` starting `colab-attachment:` that is not the scheme plus 8 lowercase hex digits or a full lowercase UUID                                                                         |
| `attachment-ref-too-many`                                         | warning  | more than 128 distinct well-formed references; one finding, on the 129th                                                                                                                          |
| `attachment-ref-unresolved` / `-ambiguous`                        | warning  | with `--page`, `tmt page patch` or `tmt page create`: no, or more than one, current document attachment of the page matches the reference (an 8-digit token is a prefix, a full ID must be equal) |
| `unknown-ui-class`                                                | warning  | an element whose `class` holds a `tmt-ui-*` token the page frame's design system does not define (it styles nothing); one finding per element                                                     |
| `unknown-icon`                                                    | warning  | a `<tmt-icon>` whose `name` is missing, not lowercase kebab-case or not in the frame's icon set (it draws nothing)                                                                                |

Groups (`tmt-questions`, a `<p data-title>` and up to 12 direct `tmt-question` children). A group
reports the first structural rule it fails, in table order, and is then skipped whole: its
questions and any group inside it are silent, with no finding, and its finding carries
`questionsSkipped`. A group that passes shows its direct questions, each reporting its own
findings, and `group-empty` is added when none is shown. A lone `tmt-question` outside any group
stays a group of one. A tab label is the authored `data-label`, else `Q<n>` by the question's
order among the group's shown questions; a bad label only warns. The 50-question page limit
counts every `tmt-question`, grouped or not, and then reports nothing else, sections included.
A section that fails a rule is ignored alone: the questions inside it are judged as usual.

Question, group, section and lone-question IDs are one namespace and every holder of a shared ID
is ignored. Every group, and every section on a page within the 50-section cap, holds its own
`data-id` wherever it sits. A question holds its ID only as a
lone question or as a direct child of a group that passes the structural rules other than a
duplicate ID, so the questions of a group skipped for any other structural rule hold none, and
neither does a question wrapped in another element. Holders are counted once and never
retracted: the questions of a group skipped only for a duplicate ID still hold theirs.

Text is normalized as the browser client does: every run of JavaScript whitespace (`\s`,
which includes U+00A0 and U+FEFF and excludes U+0085) becomes one space and the ends are
trimmed; limits count code points.

One rule set, two implementations. The browser client's `inspectQuestions` and this checker
run the shared vectors `contracts/vectors/page-markup-v1.json`: each case gives a source, the
questions the page shows and the findings, with `scope:"parser"` cases run by both and
`scope:"checker"` cases (references, depth) by the checker alone. The browser's own
parser is the oracle, in headless Chromium; WebKit agrees on every parser case and Firefox
differs only on `<noscript>`, which Chromium and WebKit parse as markup. The vectors' `limits`
block must equal each side's named constants, and a test fails when a code in this table has
no case or a case names an unknown code. Four codes have checker unit tests instead: the two
image sizes need payloads of tens of KiB, and reference resolution needs a page's attachments.

## Plaintext page export (#1309)

Export v1 emits `page.html`, `conversations.json`, `conversations.md`, one
`attachments/<attachmentId>` file for each attachment it could read, and `manifest.json` (see
[Conversation export](#conversation-export-1574) and [Attachments in an export](#attachments-in-an-export-1867)).
Every ordinary page also gets `page.standalone.html` (#6077; see
[Standalone copy of a page that uses the runtime or the design system](#standalone-copy-of-a-page-that-uses-the-runtime-or-the-design-system-1693-5057)). Native captures one
owner-authenticated read snapshot through its isolated decoder; the mounted
browser captures one admitted committed projection through its connection executor.
HTML is the exact admitted UTF-8 source, including CR/LF, Unicode and NUL; export MUST NOT
inject renderer CSP/bootstrap into `page.html`, normalize source or execute it. The title, epoch
and verified membership head MUST belong to that same snapshot. A later write
cannot change an already captured bundle. This head is locally verified, not a
claim of globally current membership.

For a [dashboard](#dashboards-3648), `shell.json` replaces `page.html` and
contains the canonical shell value, including summary attribution. The manifest
also carries `pageType:"shell"`; ordinary HTML exports omit it. A [page of
blocks](#structured-pages-6004) exports `blocks.json`, its canonical `blocks` value, first and then
`page.html`, a deterministic rendering of its live blocks (deleted blocks left out, siblings in
`(pos, id)` order, adjacent list items nested, every authored string escaped, a mockup's markup as
stored, one `<div data-mockup>` per screen with its label as `data-label`, a [topic](#topics-7243) and the blocks under it as one `<section data-topic>` that opens with `<h2 data-topic>`); the manifest row of `page.html` carries `derivedFrom:"blocks.json"` and the manifest
`pageType:"blocks"`. The native `blocks::html` and the browser's `renderBlocks` produce the same
bytes and run [`blocks-html-v1.json`](vectors/blocks-html-v1.json); the rendering passes the page
check. A rendering starts with a `tmt-starter` layer `<style>` (the same marker a page's starter
carries, so Colab applies its editorial layer), uses the documented `tmt-ui-*` classes and writes a
question without `data-agent` (the registry routes it). No standalone copy is made for it. An ordinary page
that has [work](#work-4050) also exports `work.json` right after `page.html`: the
canonical `meta.work` value (sorted ASCII keys, compact separators, raw UTF-8), so
a copy never loses its sub-pages or summary; a page without work has no such file.
All other snapshot, privacy, file-publication and failure rules are unchanged.

The manifest is UTF-8 JSON with these fields:

| Field               | Value / meaning                                                                                                                                                                                                                                                                                                                                      |
| ------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `format`            | `tmt-colab-page-export`                                                                                                                                                                                                                                                                                                                              |
| `version`           | JSON integer `1`                                                                                                                                                                                                                                                                                                                                     |
| `spaceId`           | Pinned space ID                                                                                                                                                                                                                                                                                                                                      |
| `pageId`            | Exported page UUID                                                                                                                                                                                                                                                                                                                                   |
| `title`             | Exact admitted title                                                                                                                                                                                                                                                                                                                                 |
| `pageType`          | `"shell"` for a shell export, `"blocks"` for a page of blocks; omitted for ordinary HTML pages                                                                                                                                                                                                                                                       |
| `originalAuthor`    | Optional bounded creation display label, omitted when unknown; never identity proof                                                                                                                                                                                                                                                                  |
| `creator`           | The creator value of a page from before #9439, as captured                                                                                                                                                                                                                                                                                           |
| `questions`         | Optional editor-owned raw registry from the captured view; answered state remains derived from conversations                                                                                                                                                                                                                                         |
| `publisherAgent`    | Optional latest CLI publisher display label, omitted when unknown                                                                                                                                                                                                                                                                                    |
| `creationRecipient` | Optional complete `{machineId,agentId}` creation preference; omitted when absent                                                                                                                                                                                                                                                                     |
| `exportedAtMs`      | Safe-integer UTC milliseconds                                                                                                                                                                                                                                                                                                                        |
| `membershipHead`    | `{revision, statementHash}`; decimal revision, lowercase hex SHA-256                                                                                                                                                                                                                                                                                 |
| `epoch`             | Current snapshot epoch as canonical positive decimal text                                                                                                                                                                                                                                                                                            |
| `plaintext`         | `true`                                                                                                                                                                                                                                                                                                                                               |
| `discussions`       | `{included:true, scope:"current-epoch", format:"tmt-colab-conversations", version:1}`                                                                                                                                                                                                                                                                |
| `attachments`       | Always present, possibly empty: one row per attachment, see below                                                                                                                                                                                                                                                                                    |
| `files`             | `page.html` (or `shell.json`; a page of blocks has `blocks.json` then `page.html`), `work.json` when the page has work, `page.standalone.html` when it was made, `conversations.json`, `conversations.md` as `{name, sizeBytes, sha256}` (plus `derivedFrom` on the standalone copy and on the rendering of blocks); bytes and lowercase hex SHA-256 |

Export copies the optional creation preference from the same captured admitted view
before asynchronous work; it does not acquire or infer a new recipient.

The manifest MUST NOT list its own digest: that would be circular. The CLI result
names the resolved full `pageId` and lists all four files with their byte sizes and SHA-256. Export contains no roots,
wraps, bearer seeds, sessions or private keys. It is a readable copy, not an
import/backup format; retained history and snapshots are not promised as portable files. Raw own records, earlier revisions and other epochs are
not exported.

`tmt page export <page> [--dir <destination>] [--json]` reads existing local
state only. It MUST NOT initialize missing state or run migrations. The
current native fold refuses inactive pages, so archived pages fail
with `COLAB_EXPORT_INACTIVE` and the explanation "archived or deleted pages
cannot be exported yet"; deleted operands fail earlier with `COLAB_PAGE_DELETED`.
Archived exports are not supported; deleted pages remain denied.

The destination names an existing parent directory, defaulting to the current
directory. Export creates a fresh UUID-named 0700 subdirectory with regular
0600 files. The user-selected parent may contain symlink aliases: resolve it
once to a canonical directory, then use no-follow descriptors and report that
canonical path. Created entries MUST NOT follow symlinks or replace existing
entries; parent traversal is refused and source/title MUST NOT choose paths.
Private staging uses exclusive files, byte/digest checks and sync before
descriptor-relative, create-only
publication into an exclusively reserved directory. `manifest.json` publishes
last. Publication rechecks the canonical destination path and directory/file
identities and MUST NOT use a replacing rename or follow symlinks. On failure, clean only this invocation's
checked staging; preserve foreign entries and any partial output. Report the
original canonical partial destination in the human error and JSON
`error.partialDirectory`; if an ancestor moved, the reported path is where
publication began, not a claim that the files remain reachable there.
A returned success means all four files were published and staging was removed;
this is not a crash-recovery guarantee.

The CLI human disclosure and successful JSON `disclosure` say exactly:
"This creates an unencrypted copy of the page. Anyone with these files can read it."
The mounted browser uses a trusted-parent Export panel and the same disclosure.
Capture MUST copy committed source/title, pinned space/page, current epoch and
verified owner head together through the existing connection executor. Await a
ready connection and refuse closed/blocked bindings, missing admitted keys/heads
and inactive pages. A source textarea draft, sample adapter or renderer message
MUST NOT supply this bundle. Source changes after capture cannot alter either file.
Browser serialization MUST match native field for field and byte for byte for
identical inputs, including field order, lowercase hex hashes and decimal strings.
The shared `vectors/export-v1.json` fixture injects `exportedAtMs` and pins those
exact bytes, with intentional Unicode/control-byte source and title data.

Preparing exposes no download. A ready panel offers one explicit trusted-click
request per file; it identifies partial requests and allows repeated requests
of the same frozen bytes. A requested download is not confirmation that a file
was saved; the user checks browser downloads. Failure exposes no new download
request. Native create-only filesystem and permission guarantees do not apply
to browser-managed downloads. Parent-owned Blob URLs use attachment filenames
`page.html`, `page.standalone.html` (when the bundle has it), `conversations.json`, `conversations.md` and `manifest.json`, never source/title paths. Revoke each URL after
bounded download handoff and all outstanding URLs on close/navigation or blocked
binding cleanup. The renderer receives no export handler, URL or capability.
Archived browser export is not supported; deleted pages remain denied.

### Standalone copy of a page that uses the runtime or the design system (#1693, #5057, #6157)

`page.html` is the exact admitted source and never changes. For every ordinary page the export also
writes `page.standalone.html`, listed right after `page.html` (after `work.json` when the page has work)
and before `conversations.json`. It is the document the renderer frame builds for the page, with what the
page needs written into its head, so the page looks and works when the file is opened from disk with no
Colab and no network. Every copy carries the runtime's compiler (#6077): the copy has no parent to judge a
page's classes as it changes, and its bytes are written once. So every copy carries the runtime (`{script}`
and `{style}` below) unless it names a design system; what else it carries:

- It asks for React ([Page runtime](#renderer-and-live-anchors)): the first `<meta name="tmt-colab-runtime">`
  in document order, found by parsing, has a `react` token. The copy carries all of the runtime; any other
  copy carries its `base`.
- It uses the design system: its source contains `tmt-ui-`, `<tmt-icon` or `tmt-starter`, ignoring
  ASCII case, as plain text with no parsing (the test the renderer frame makes to paint the page,
  [Renderer and live anchors](#renderer-and-live-anchors)). The copy carries the design system and writes `data-colab-design` on
  the root.

- It names a design system: it has a `<meta name="tmt-ds">` element. The copy carries the page's
  pinned bundle, verified as the frame verifies it, and every runtime chunk, as inert data, with the
  build's binder that checks and runs them when the file opens (below).

A page can need several; it then carries each. The bytes are this template around the exact source,
in UTF-8, with the text between braces written verbatim, the parts in square brackets written only for
what the page needs, and nothing else added:

```text
<!doctype html><html[ data-colab-design]><head><meta http-equiv="Content-Security-Policy" content="{policy}"><meta charset="utf-8">[<style>{designStyle}</style>][<style type="text/tailwindcss">{style}</style>]<script>{themeSwitch}</script>[<script>{designScript}</script>][<script>{script}</script>][{designSystem}]</head><body>{source}</body></html>
```

A React page that uses nothing else gets exactly the bytes it got before the design system existed.

- `{policy}` is the renderer frame's response policy without its `sandbox allow-scripts` directive:
  a `<meta>` cannot carry `sandbox`, so the copy has the same no-network policy (nothing loads or
  leaves) but is not sandboxed; opened from disk it runs with the origin the browser gives a local
  file, like any HTML file.
- `{themeSwitch}` is one fixed script that sets `data-theme` on the root from the system colour
  scheme and follows its changes, because the runtime theme and the design tokens read `data-theme`.
- `{designSystem}`, for a page that names a design system, is
  `<script type="application/json" id="tmt-ds-bundle" data-pin="{pin}" data-lock="{lock}"[ data-prose]>{bundle}</script>`,
  then `<script type="text/plain" data-chunk="{name}">{chunk}</script>` for every runtime chunk of
  the build in vector order, then `<script>{binder}</script>`. The `ui` chunk includes `TerminalFrame`.
  `{bundle}` is the verified bundle as compact JSON in its written key
  order (what `JSON.stringify` writes) with every `<` written `\u003c`; `{pin}` is the page's pin
  (`<system>` or `<system>@<version>#<hash>`); `{lock}` is `<version>#<hash>` of the bundle the
  export verified, so a page that follows a draft is frozen to the draft its author saw;
  `data-prose` is written when the page carries no `tmt-colab-runtime` marker. Such a page gets no
  `{script}`: its `{style}` is the runtime theme and the binder runs the chunks. `{binder}` is the
  build's `assets/colab-standalone-binder.js`, recorded in `runtime-pin.json`; it carries the SHA-256
  of each chunk of its build. When the file opens, while its head parses, the binder checks each
  chunk's SHA-256 and leaves out one that differs (a component that needs it draws "Part
  unavailable"; without the base no component is defined), checks the bundle's own hash against
  `{lock}` and a locked page's pin against `{lock}`, matches each built-in library's
  version to the verified runtime and verifies each added library's stored script digest before
  execution, and then
  writes the chunks, the seal and the
  frame's own component definitions as inline scripts. A failed bundle check shows the frame's
  notice and defines no component. Once the body has parsed it adds the frame's page-check findings
  (an unknown component is refused as in the frame). The binder fetches nothing and needs no policy
  source beyond the frame's: the policy is unchanged.
- `{script}`, for a page that asks for React, is every runtime chunk of the same build in vector order,
  each followed by one LF, then `window.__colabRuntimeSeal?.();` (a copy has no parent to choose chunks, so
  it carries them all, #6085), and `{style}` is that build's `assets/colab-runtime.css`. For any other page
  `{script}` is the `base` chunk alone, one LF and the same seal, and `{style}` is the utilities-only prefix
  of [Page runtime](#renderer-and-live-anchors) then that theme (`standalonePlain.utilitiesOnly` in the vector). `{designScript}` and `{designStyle}` are the `script` and `style`
  strings of the same build's `assets/colab-page-ui.json` (one file, as the app's file count is bounded): the design system's CSS and the script that defines
  `<tmt-icon>` and measures the scheme the page paints (`data-colab-scheme`), written by the runtime
  build from the same sources the renderer frame inlines, so the file draws what the frame draws. A text
  that contains `<!--`, or `</script` / `</style` in any ASCII case, is not written (the build already
  refuses them).

The manifest row of the copy is `{name, sizeBytes, sha256, derivedFrom:"page.html"}`; `derivedFrom`
appears on no other row. A page that needs no copy, and every dashboard, exports byte for byte as
before: no file, no new field.

When a page needs a copy but none can be made, the export still succeeds without the file and says
why. The reasons are `runtime-unavailable` (the build carries no runtime, or the browser could not
load it), `runtime-unusable` (a runtime text could escape its element), `design-unavailable` and
`design-unusable` (the same for the design system's files) and, for native export only, `page-too-deep`
(the page nests past the parse depth, so its runtime marker cannot be judged). A page that names a
design system can also get the frame's failure for its pin: `design-unknown-release`,
`design-hash-mismatch`, `design-newer-runtime`, `design-newer-schema` or `design-draft-broken`, and
`design-release-unavailable` when the copy's page runtime does not match its build. Native export carries the
built-in system from the executable and a space system's locked release from its root page: it reads
that one page read-only at its current epoch for the release's attachment and the attachment's bytes
through the running serve, never starting one; any failure there is `design-release-unavailable`.
Native export cannot compile a space system's draft, so a page that follows one gets
`design-draft-unavailable`; the browser export carries it. The first part the page
needs that is missing names the reason, runtime before design. The CLI JSON result has
`standalone: {included, reason?}` (absent for a page that needs no copy) and the human output prints a
line naming the reason; the browser's Export panel does the same. Native export reads the runtime
marker with an HTML parser that has scripting off, as `DOMParser` does, and both sides pass the same
cases (`vectors/runtime-marker-v1.json`); the design test is the same text test in the frame, the
browser export and the native export, pinned by `vectors/design-marker-v1.json`. Native and browser
export write identical bytes: `vectors/export-v1.json` has `standalone` (the runtime), `standaloneDesign`,
`standaloneBoth` and `standaloneDesignSystem` sections with tiny stand-in files that pin each copy, its
policy, theme switch, hash and the manifest.

### Attachments in an export (#1867)

`attachments` lists, in order, the page's document attachments in list order and then the
live comments of the exported epoch (not deleted, written by the sender, of this page)
ordered by writer, message ID and numeric revision, each with its attachments in list order.
Each row has exactly these fields in this order: `attachmentId`, `source` (`document` or
`message`), `reference` (the exact selector, with its keys in the order the
[storage proposal](storage-v1-proposal.md) gives them: a document reference carries the page
revision the export captured), `filename` and `mediaType` (display only, never a path),
`plaintextBytes` (decimal text), `state`, then `reason`, `sha256` and `file` where they apply.

Each file is read at export time under the authority in force then, by its own `reference`,
so a page, sharing or epoch that moved leaves that row unavailable instead of reading another
version. `state` is `included` with the plaintext `sha256` and `file: "attachments/<id>"`
(names come from the ID, never the filename); `missing` when this page no longer holds the
reference; or `unavailable` with `reason` `denied` (access ended), `changed` (the disclosure
moved while it ran), `too-large` or `unavailable` (storage, the channel, no serve, or bytes
that disagree with the descriptor). A row that is not `included` has no `sha256` and no `file`
and nothing of the object is disclosed. One export includes at most 64 MiB of attachment
bytes and spends at most 120 s reading: later rows are `too-large` and `unavailable`
respectively, and are not requested.

Native export asks the running serve for each file over the `attachment-read` route; the CLI
never opens storage or a backend and an export starts no serve, so with none every row is
`unavailable`. The mounted
browser reads through its existing admitted read, then offers each included file as a download
under its own filename beside the page files, and lists the other rows with their outcome.
Both build the same rows and `manifest.json` bytes (`vectors/export-v1.json`); the file list
published is the page files, the included attachments in row order, then the manifest.
Archived and deleted pages stay denied as above.

### Attachment read command (#1867, #2464)

`tmt page attachment read <page> (<attachment> | --reference <file>) [--output <directory>] [--json]` writes one
attachment into a new private UUID-named subdirectory of `--output` (default: the system
temporary directory, never the current directory, so an agent's checkout stays untouched),
created the way export creates its directory: `attachment.<ext>` then
`manifest.json` last, regular 0600 files in a 0700 directory, no symlinks, no replacement,
only its own staging cleaned. The CLI re-derives the media type from the verified plaintext
using the byte rules above, including for older attachments with stale signed labels. The output
manifest records that derived type, and the extension is `png`, `jpg`, `webp`, `pdf` or `txt` for
the corresponding derived type; every other byte sequence is `bin`. Neither the descriptor label
nor the serve's `Content-Type` can select the output extension. The author's file name never
reaches the path. `--reference` is the exact `reference` of an export manifest row
(at most 2 KiB). `<attachment>` is an attachment ID or a prefix of at least 8 hex characters (an
Ask lists the first 8; `tmt page threads --json` the full ID). The CLI resolves it in the verified
local view to the exact reference, among the files of live comments in the verified discussion
projection (the one `conversations.json` is built from, so its revision-chain and deletion rules decide;
current epoch or the earlier-epoch window a message read searches) and, in the current epoch, the
page's document attachments; no match is `COLAB_STATE_MISSING`, a malformed or
too short prefix or one matching more than one file is `COLAB_INPUT_INVALID`, and it never guesses.
The read itself is then unchanged, so a revoked or ended access or a moved epoch reads as
unavailable and a deleted message no longer resolves; the manifest records the resolved reference. A
read stays valid against what binds its reference: a message attachment against the membership head,
epoch and author alone, so an unrelated record (a reply, a status or another writer's update) landing
while it reads never refuses it, and a document attachment against the page revision it was listed at. The manifest is `{format:"tmt-colab-attachment-read", version:1, pageId,
reference, file:{name,mediaType,sizeBytes,sha256}}`; the result lists the directory, files, `path`
(the written file), size and digest and never the bytes. Authority is the owner-only socket of this data root, not a
caller-named agent or device: the serve checks the reference against the current page, access
and epoch, reads the bytes through its established object channel and verifies them before
answering. With no serve, the command starts one; with no established channel, it refuses as
unavailable. With no established
channel the serve's message says so: "Colab attachments are unavailable until a Colab page is opened
in the browser or Remote restarts." Remote retries a failed startup activation and a lost channel with
backoff (1 s up to 30 s, [#6308](https://github.com/tmt-ninja/tmt/issues/6308),
[#6311](https://github.com/tmt-ninja/tmt/pull/6311)), so this refusal covers only the window before that
retry succeeds; it never names a page write ([#6307](https://github.com/tmt-ninja/tmt/issues/6307)).

The serve answers `POST /.tmt/colab/local/attachment-read` with body
`{version:1, page, selector}` (strict fields; the selector as in `--reference`). A request
carrying a Remote context or event header is denied. A success is the exact plaintext
(`application/octet-stream`, at most 8 MiB) read within 15 s of the request; a refusal is the
JSON error of the publish route with the page fault code (`COLAB_DENIED`, `COLAB_STALE_BASE`,
`COLAB_STATE_MISSING`, `COLAB_UNAVAILABLE`, `COLAB_INPUT_INVALID`, `COLAB_SERVER_MISMATCH`). A
read has no effect, so it is never retried and any doubt is unavailable.

### Native attach command (#2291)

`tmt page attachment attach <page> <file> [--json]` adds one file to a
page's document attachments, authored by this data root's local writer; `attach <page> --resume
<slot>` finishes an earlier attempt. Document attachments only: a message attachment needs a native
message author, which does not exist yet. The attachment commands start a serve in the background
when none runs, and only then: a request that was sent is never sent again. The serve waits up to
five seconds for the object channel that Remote opens. The command needs that channel and a page
the local writer may edit now; an archived or deleted page refuses `COLAB_PAGE_INACTIVE` and a revoked writer `COLAB_DENIED`, before anything is staged. The file is a regular file of the
caller opened without following a link, at most 8 MiB, checked before and while it streams. Its name
is a display label only. The serve derives the sealed descriptor's type from the staged plaintext
using the same raster/PDF/UTF-8 rules as the browser; no declared type or filename selects it.
`--type` is refused. An existing staging slot's type label does not override byte detection when
it is resumed.

**Slot.** `POST /.tmt/colab/local/attachment-stage` with `{version:1,page,filename}`
opens a slot: a random 32-hex ID and a private 0700 directory under the serve's root, answered as
`{slot,path}`; no route accepts a path. The CLI prints the slot to stderr, copies the file into
`path` (create-new, 0600, bounded while streaming) and reports its SHA-256 to
`POST /.tmt/colab/local/attachment-attach` with `{version:1,page,slot,sha256?}`. The serve re-hashes
the copy, seals it under the page's current epoch as the local writer (the descriptor and object of
a browser upload), and writes the ciphertext, descriptor, base and a fresh transfer ID to the slot
before the first request leaves, removing the plaintext. A slot stores no media-type label; the
serve derives it when sealing. Existing version-1 slots still resume: the obsolete `mediaType`
key is accepted and ignored, never written again; other unknown keys are refused. Both routes
deny a Remote context or event header.

**Upload and publication.** The serve's native owner admits `LocalExtension` only, for the upload
methods of that one frozen original and the verify reads of its committed bytes: the creator is the
local writer, the source a document and the page writable at the captured base (a discard needs a
writable page, not the base). It asks `status` first, begins only an unobserved transfer, resumes at
`nextIndex`, reads the committed ciphertext back and authenticates it, publishes the creation proof
and then the `meta.attachments` change bound to the sealed source digest, each through the single
writer. Progress is read from the page and the backend, never remembered, so a retry never uploads
or publishes twice. The captured base is the page's content: its content streams, epoch and
page head. A comment or an agent's answer moves the page revision and not the base, so it
refuses nothing. A browser's upload to the document names the same base, computed from its own
admitted streams (`contentToken` in `vectors/attachment-v1.json`). A page edited after sealing, at any step before the list is
published, is a terminal `COLAB_STALE_BASE`: the serve discards the uploaded original, disposes the
slot and lists nothing. `--resume` of that slot is refused; the next attach opens a new slot and
never re-authors silently.

**Recovery.** A reply lost after the serve started is retried only by explicit `--resume <slot>`,
never by a new slot for the same file. One attach runs per slot at a time; a finished slot keeps its
descriptor, with no file or ciphertext, for 10 minutes so the retry returns the same attachment.
Slots that never recorded a transfer go after 10 minutes and started ones after 25 hours, after the
original is discarded; the serve looks once a minute, and a started one waits until Remote is
connected. One data root admits at most 16 unfinished slots, including finished rekey
slots whose reference repair is still pending. A full pool refuses staging with
`COLAB_ATTACHMENT_SLOTS_FULL` and `error.attachmentSlots` with `limit`, `unsealed`, `sealed`,
and `pendingRepairs` counts. Page publication and object storage retain their own capacity errors.

`tmt page attachment pending [--json]` lists that pool and its slots across pages without exposing
a path, transfer ID, or key. Each slot reports its ID, page, filename, creation time in milliseconds
and durable state. `tmt page attachment cancel SLOT [--json]` claims the named slot against attach
and resume. An unsealed slot is removed. A sealed slot is released after authoritative discard,
absence, or confirmation that its bytes are already committed and will follow ordinary retention.
A published attachment stays listed, a reference repair stays owned by rekey, and an uncertain or
refused backend outcome keeps the slot for retry. These are owner-only POST routes
`/.tmt/colab/local/attachment-pending` with `{version:1}` and
`/.tmt/colab/local/attachment-cancel` with `{version:1,slot}`. Cancel returns a status of
`cancelled`, `absent`, `alreadyPublished`, `pendingRepair`, or `retainedObject`.

Success is `{pageId,slot,attachment:{attachmentId,descriptorHash,filename,mediaType,plaintextBytes,
reference}}`; `reference` is the exact selector `attachment read` takes. A refusal is the JSON error
of the publish route with the page fault code.

### Rekey after an epoch advance (#2293)

`epoch.advance` always commits first and is unchanged: narrowing never waits for a re-seal, and no
failure of one reverts it. Its baseline still carries the document's descriptors, which name
objects sealed under the old epoch. The serve then re-seals each one under the current epoch, and
only a descriptor whose `epoch` differs from the page's waits for it, so the work is read from the
page and never remembered.

**Window.** Between the advance and the swap the document references old-epoch objects. A holder
of the revoked key can read those bytes only with raw access to the object store, and only until
the swap and until the old object is removed, 30 days after the swap left it unreferenced
([Unreferenced attachments](#unreferenced-attachments-5284)). Until then the old object stays and is
charged; removal deletes the stored ciphertext and makes no secure-erasure claim.

**Swap.** The serve reads the old attachment through the root-local read, stages the plaintext in
a slot that records the attachment it `replaces`, and runs the native attach pipeline: seal under
the current epoch as the local writer, a new `attachmentId`, upload, creation proof, then one Save
whose `DocumentChange` removes the old ID and sets the new descriptor, bound to the source digest.
Readers therefore see the old complete reference or the new complete one, never a half swap.
A second ordinary owner Save repairs complete `img src` values containing `colab-attachment:`
references to the old full ID or unique id8 with the new full ID, from the latest verified source and without an attachment delta.
Unrelated source bytes remain unchanged, including prose, examples, comments and other attributes;
ambiguous short references are left alone. If the editable values do not agree with the parsed
images, the source stays unchanged and the repair waits. A stale Save
is derived again, and an uncertain reply is settled by reading the current page before another
Save. Until that repair, an image reference shows the normal unavailable placeholder; it is
repaired on the next successful maintenance pass. A descriptor is swapped inside the baseline neither now nor later: its creation proof is an own
record of the new epoch and cannot exist before it.

**Triggers and bounds.** One worker runs at serve start, after any management change, when an
object channel is established, and after an unfinished pass on a backoff that starts at a minute, doubles to an hour and starts over on any of the other triggers. A pass takes pages whose epoch
is past 1, at most 4 attachments per page and 120 s per page; the rest wait for the next pass.
Before the swap, quota exhaustion, a lost channel, a crash or a serve stop leave the old attachment
reference, and the next pass
resumes the slot's frozen transfer ID without a second upload. A page that moved meanwhile, an edit
or a further advance, is a terminal stale base for that attempt: the original is discarded and the
swap is derived again from the new page, at most three times per pass, never over the edit. An
attachment removed meanwhile is left removed. Finished replacement slots retain their small
old-to-new mapping until a verified no-op, successful reference Save, or removal settles it.
They count toward the existing 16-slot bound; when full, another replacement waits. Restart
reconciles committed swaps before age cleanup, including swaps committed before the slot
finished, and repairs earlier mappings before a further key change replaces their target again.
Plaintext and ciphertext cleanup is unchanged.

**Status.** Each Files row of a page whose epoch is newer than its file says `Securing after a key
change. Still available.`; the line is derived from the page and has no state of its own.

### Browser page title hints (#1564)

The paired owner browser takes a page's title from the owner's local title projection when
`GET /api/pages` carries one (Schema 16), and otherwise from accepted Live folds. Home
rows and the share/manage dialog show the last known title; the current page also
updates the parent tab title. UUIDs remain routing identities and appear under
Details. Without a usable title, chrome shows “Untitled page”. Opening the page replaces a stale or missing hint with its verified folded
title. A projected title is current for the page and is shown instead of a browser hint
without opening the page or writing the hint. Home opens a page's content only to fill a missing
title hint for a page the owner has no title for, bounded and
cancellable; it never replaces a cached hint without opening the page. For such a page a title
changed elsewhere can remain stale in this browser until that page is opened.

Home admits only visible uncached rows: one read at a time, at most 24 attempted
pages and 16 MiB of admitted incoming sync frames per Home generation, including failed
reads. It uses the existing verified read catch-up and isolated fold, never an editor,
Ask or a write. Each connection closes and joins before its successor; leaving Home or
replacing the mounted session cancels its reads. A failure or exhausted budget keeps
the existing fallback; Home adds no plaintext title endpoint of its own.

The paired mounted app may show a display-only Remote session snapshot in the shared
header status slot. The existing signed SDK device list is read sequentially at mount,
visible-tab return and details opening, at most 20 pages of 50 devices with one read in
flight. Only a completed traversal supplies a total; refusal, timeout or the page bound
shows unconfirmed, never a partial sum or zero. Revoked/expired zero-session rows are omitted, the
current browser sorts first, and details show only positive-session rows, retaining nullable
activity and read time. Counts are live Sessions, not tabs; a closed tab can remain counted for about a minute. Successful
reads expose only same-origin `/settings`; hosted/detached apps or an absent admitted
Session hide the control. Session replacement fences late results and starts one read after
the stale read settles; close fences results and prevents that successor. This adds no
Remote operation, authority, subscription or periodic polling.

Only foreground page views (paired and shared-reader) send explicit `subscribe` after
catch-up. A valid Subscribe selects the active cloud page, and every successful store still
selects it. Existing early write wakes are unchanged; Hello and ACK, including Home title
reads, leave that page unchanged.

These are browser-local display hints, not membership, policy or access evidence.
The Colab keyring owns a non-extractable AES-GCM-256 key per device in its existing
IndexedDB store. Title records contain only a fresh 12-byte nonce and ciphertext;
AAD is the JSON array `["tmt-colab-title-cache-v1", space, device, page]`. Record
lookup is likewise scoped to space/device/page. The title shares the existing
fold projection bound. Cached title plaintext and this local key never enter discovery,
routes, logs, the renderer, or the decoder Worker. The cache adds no native schema, title
endpoint, Remote certification or network protocol.

Cache absence, corruption, scope mismatch or storage failure falls back to the
unopened label without denying page reading or management. Only an accepted foreground fold or an admitted missing-title Home fold may update
the cache, through the current mounted registration and tab lifetime. Home's fill is
serialized with foreground writes and cannot overwrite a usable cached hint. Reload can read the persisted encrypted hint; a different paired
device or browser profile has its own cache. Leaving a page restores the home tab
label. Local samples retain their existing source and title behavior.

### Conversation export (#1574)

The two companion files are frozen from the same captured snapshot as `page.html` and
hashed in the manifest; the manifest is published last. They carry the page's authorized
discussion for the **current epoch only**: verified threads, comments and Ask
conversations, no raw own records and no earlier revisions. Native capture retains each
authenticated writer's decoded `own` projection and that writer's historical signing key
from its cut-admitted envelopes while folding; the browser reuses its committed `own`
state and `ownSigningKey` inside the existing connection-executor capture. Both then apply
the same rules; no new decoder, parser or Remote fetch is involved. The vector
`vectors/export-v1.json` (generated by `vectors/export-reference.py`, an independent Python
oracle) pins the exact bytes of both files and the manifest for native and browser tests.

**Projection.** A writer without a historical key contributes nothing. A record joins only
inside the stream that carried it: `senderDevice` must equal that writer, and `spaceId`,
`pageId` and `epoch` must equal the capture's. A logical thread or comment is the newest
record of consecutive revisions starting at 1; a gap, a changed thread reference or a
resurrection after a tombstone yields nothing. Tombstones are exported (`deleted:true`,
empty comment body, null anchor). A comment appears under the thread it references only
when that thread was exported. An Ask is exported only when its signature verifies under
its writer's key and its operation, sender, space and page match; its state records, in
revision order, must follow the allowed ledger transitions with one request ID, and its
reply must belong to an `accepted` state with the same request and agent. Any
disagreement drops that whole Ask. An Ask with no state records is exported as `uncertain`.
Names (`deviceName`, `agentName`) and `at` times are labels asserted by the writer; stored
replies are writer-authenticated reports, not agent signatures.

**`conversations.json`** is compact UTF-8 JSON in exactly this field order (no trailing
newline):

```text
{format:"tmt-colab-conversations", version:1, spaceId, pageId, title, epoch,
 membershipHead:{revision, statementHash},
 threads:[{writer, id, revision, anchor:null|{exact,prefix,suffix}|{block,quote?}, resolved, deleted,
           deviceName[, guest], at,
           comments:[{writer, id, revision, sequence, deleted, body, deviceName[, guest], at[, attachments]}]}],
 asks:[{writer, operationId, deviceName, agentName, agent, machine, thread, messageIds,
        issuedAt, expiresAt, message, state, reason, requestId,
        reply:null|{requestId, agentId, body}}]}
```

A question-bound comment carries optional `questionId` before `writer`; absent bindings leave
the existing bytes unchanged. The binding is immutable across revisions, including a tombstone.

`guest:true` marks a thread or comment whose writer is known and is not the owner, and
`conversations.md` adds ` (guest, not the owner)` after the name. The owner's own have neither.

A live comment with files carries `attachments:[{id, name, mediaType, sizeBytes}]` (full attachment
ID, the descriptor's label and media type, plaintext size as a JSON integer) in its descriptor order, and
`conversations.md` lists each as `- Attachment: <id> <name as a code span> (<type>, <n> bytes)` after
`Revision`; a comment without files has neither, so its bytes are unchanged.

`membershipHead.statementHash` is lowercase hex, like the manifest. `at` is the stored
decimal string; `issuedAt` and `expiresAt` are JSON integers. A thread with an effective
status action also includes `status`, the immutable action fields plus `ref:{writer,id}`
and causal `depth`, in the same declared field order as the native/browser status
vectors. It is omitted for legacy-only state. The effective action's admitted
pre-ledger failure records, when present, are included as `notifications` in
operation-ID byte order. Failures with a missing/unauthorized action or an
operation outside its frozen recipient list are inert. Normal delivery outcomes
remain in the existing Ask ledger. The Markdown reading includes the status
actor/time labels and these failure reasons from the same frozen view. Threads are ordered by
`writer + ":" + id`, comments inside a thread by the sequence order of the discussion records
(ascending `sequence`, then writer, then ID; a comment without one is `"0"`), asks by `writer + ":" +
operationId`, all by byte order (never a locale comparison). Bodies and messages are exact
UTF-8, including controls. Order never depends on `at`.

**`conversations.md`** is a plain reading of the same data and is deterministic: a
`# Conversations` heading, a header list (page title, page ID, space, epoch, head), one
line stating that names and times are writer-asserted labels, then `## Threads (n)` and
`## Asks (n)`. For reading, threads are ordered by their `at`, comments by the sequence order
above, asks by `issuedAt`, each `at` or `issuedAt` order with ties broken by the `writer:id`
key; the number of the thread, comment or ask follows that order. A time renders as `YYYY-MM-DD HH:MM:SS UTC` before
year 10000 and as `unix ms N` after. Display text is untrusted, so: a label (page title,
device or agent name) renders as an inline code span whose delimiter is longer than any
backtick run inside it (padded with one space when it starts or ends with a backtick or
space; an empty label renders `(none)`); a body, quote, message or reply renders in a
fenced block whose fence is at least three backticks and longer than any backtick run
inside. In both, controls other than LF and TAB (for labels, LF and TAB too), DEL, C1
controls, U+2028/2029, U+200E/200F, U+202A-202E, U+2066-2069 and U+FEFF render as
`\u{hex}` (lowercase, no padding), so display text cannot forge a heading, a fence or an
attribution. The JSON keeps exact bytes; the Markdown is for reading.

A bundle whose two conversation files together exceed 8 MiB fails with
`COLAB_EXPORT_TOO_LARGE` (browser: `EXPORT_TOO_LARGE`) instead of truncating. Archived
pages stay denied with the other export denials, because the fold has no archive-readable
path yet (see above); deleted pages stay denied. A failed capture or publication exposes
no download and follows the create-only rules above.

### Trusted browser space management (#1308)

The paired owner app exposes sharing/history, link
create/remove/Reset and epoch advance in parent chrome. Home and page chrome open
the same dialog; local samples remain read-only. Home offers the tabs All, Needs you (the
active pages waiting on the viewer, `needs=true`), Discussion, In progress and Done (from each row's `summary.status` when present: `needs-you`
and `blocked` are in Needs you; `working`, `possibly-stalled`, `waiting-ci` and `waiting-release`
are In progress; `done` is Done; `discussing`, `unknown` and `unchecked` are Discussion. Without a status, the
stage of `summary.work`, a fresh summary without work being in discussion) and Archived, and
opens on All (a link with `stage=in-progress` opens on In progress; a mounted address is the list and no more, so a reload,
Back and Forward return to the tab the entry was left on); an
archived page counts only under Archived, and a page whose summary has not arrived is in no stage
tab. An empty In progress says so and points to Discussion and All, and never opens another tab by
itself. Its rows offer archive and delete, each behind a confirmation that
names the page, and a selection of rows takes them together (one signed statement per page, in
order, stopping at the first refusal), and the dialog provides retention days/forever, archive and explicit
delete confirmation. An archived row offers `Restore…` with a named confirmation, using the
same read/prepare/send/verify flow for `page.unarchive`. Policy and complete recipient
assignments derive from the contiguous verified owner log, never discovery labels.

Metadata catchup reuses bounded frame/chunk assembly and owner-log admission,
then closes before content decoding. Baseline ciphertext can be consumed as part
of wire framing but is never decrypted or materialized for management. A failed
preview does not remove home management access. Retention defaults to 30 days.
The list menu and About show the configured period in dim text, such as
`30-day retention` or `kept forever`. The dialog's retention form and the CLI footer
explain that expiry preserves the local copy. Details includes the local last-edit date.
Local expiry never automatically deletes data or ends access.

Confirmation discloses shared/current history scope, the 64-epoch limit, editors'
script power, renderer self-navigation limits and separate Remote device/agent
grants. Narrowing and Reset identify affected pages and explain revocation and
rotation; previously public content cannot be made private again. Requests freeze
exact selections, initiating context, ID, revision, expiry, signature and any new
seed before send. Only explicit, unexpired byte-identical retry is offered after
uncertainty; stale/expired requests require fresh review. No reload, reconnect,
timer or tab close submits a management request.

The mounted tab lifetime fences preparation and POST. Current registration owns
each prepared request; a replacement session refuses old views and mutation
retries but may verify an earlier acknowledgment read-only. Management does not
open a separate Remote session. Closing one tab closes only its metadata sockets
and prevents new work; already-started effects retain their existing outcome.
An acknowledged or uncertain policy change closes stale Live/writer/Ask state; subsequent
refresh never dispatches an Ask again.

A transport acknowledgment is followed by verification of its exact signed-log
revision/hash and requested change, tolerating later commits. Failed refresh stays
acknowledged/awaiting verification. Archive verifies through the same owner-readable
page. Delete verifies discovery absence plus the signed delete change through
another readable page; the frozen initiating context survives removal. Last-page
deletion stays acknowledged/awaiting verification when no readable context supplies
signed evidence. A post-delete DENIED/1008 close is neither a rejection of the
acknowledged change nor completion evidence. Verification retries only read.

New link IDs/seeds appear only after verification with an explicit copy action;
they are never persisted or logged. The reader browser flow is separate, so this
dialog does not fabricate a reader URL. Lost seeds require Reset. Delete confirmation
identifies the page, cessation of access and removal of backend ciphertext, and
states that copies already made cannot be recalled.

## Conformance and acceptance gates

C0 needs squad-lead, Remote security and core-lead review before implementation;
baseline review and #830 hostile-corpus/containment evidence cannot be silently
treated as complete implementation acceptance.
L1 MUST supply strict typed decoders, chain/payload schemas and independently
frozen vectors in Rust, browser and a third implementation, reusing #693's oracle
approach. A test-time Python requirement must be justified in L1. Spikes are
read-only input, not production modules.

Required L1 gates include:

- Owner-device registration proofs, management bytes, typed payloads and expected-revision fencing.
  L2 proves expiry, replay handling, wrong-device signature rejection, atomic enrollment and
  device-revocation denial. Owner-only management rejects editor substitution,
  stale/offline requests and unverified baseline signing.
- Namespace field bytes and single-field negatives; relabeling, mixed roots,
  content-as-own checkpoints, demoted-editor checkpoints and cut-namespace
  substitution/mismatch. The namespace addition changes #829 cut bytes as well
  as object headers; both require new vectors.
- Purpose-separated link X25519 derivation, signed link encryption key and
  surviving-link rewrap after rotation, plus baseline and snapshot descriptor
  vectors and no-old-key bootstrap negatives.
- A documented limitation vector proves retained-seed access and fresh device
  certification while a link survives individual device revocation. Exclusion
  vectors prove denial after link reset/removal plus rotation, with wraps only
  to intended remaining recipients. Retained-link-seed vectors cover both
  link-to-private and public-to-private when links are present: no private wraps
  for link principals/devices, no reactivation of old links.
- All #829 domains, wraps, transcript/recovery, cut envelope hashes and strict
  malformed encoding mutations; ciphertext interoperability both ways.
- The complete 148-vector Ed25519 corpus in Chromium, Firefox and WebKit, including
  nine accepted positives, mixed-order positives and raw-verifier bypass controls.
  The harness MUST fail nonzero for missing/skipped engines, unavailable/error
  results, wrong row counts or missing controls; deliberately test that failure.
- Independent review of production browser HPKE/admission glue, immutable async
  byte snapshots, non-extractable recipient-key API, object ceilings and fork
  arbitration. No deterministic fixture seeds/intermediate secrets in product APIs.

L2 proves real temporary SQLite transactions, rollback/fork persistence, current
epoch admission, owner-only socket admission, unauthenticated-upgrade denial and
bounded socket cleanup; Host/Origin/rebinding denial is remote's door.
L3/L4 prove two browsers and CLI concurrently edit/annotate, persist/reopen,
namespace/role isolation, decoder hostile-corpus containment, dependency/delete-set
compaction, concurrent tails, revoked checkpoint replacement, baseline resets,
`shared` history joins, `current` baseline joins and snapshot restore after compaction/demotion/public transition.
L3 also proves retained-seed access while a link survives (the documented
limitation), denial after Reset link plus rotation, and atomic link-to-private /
public-to-private transitions with links present: removed link-device admission,
terminated subscriptions and no private-epoch decrypt through retained seeds.
Renderer attacks need external request capture and positive controls for resource
loads, nested frames, forms/popups, self/top navigation, refresh, document
replacement, stale frame/port/source, forged selections and live anchor mapping.

L5 proves atomic pairing/receipt recovery, revoked/expired held grants, cross-page/
machine substitution, operation conflicts, restart uncertainty, confirmed-child
retry and no duplicate wake. Use an injected core port plus a real built TMT,
isolated home/private tmux and deterministic agent; observe durable core reply in
the page. L6 proves management, expiry, archive/delete, loopback public disclosure
and public-to-private subscriptions. Acceptance browser suites run
twice with child, socket and state leak checks.

Each slice has its own issue and reviewable PR below 1,500 changed lines;
dependents wait for merge. Workspace/lockfile/component changes require the two
lead rule. Architecture guard and runtime CI-scope registration land with first
code; private documentation ownership in the component map creates no release.
Local implementation/developer command guidance lands in L2/L3. Official
packaging and cloud deployment remain separate decisions; no gate authorizes them.
