# Attachment descriptors and manifests

This is the bounded Colab byte grammar introduced by #1853's grammar and admission slices.
The model/client codecs verify syntax and exact asset cryptography; callers still
own authenticated reference, current membership, historical-key and publication
admission. The [Storage proposal](storage-v1-proposal.md) owns planned activation,
consumer UI and persistence. This grammar does not activate Remote,
upload UI, snapshot creation or a new filesystem command.

## Descriptor

A descriptor is strict UTF-8 JSON, at most 2,048 encoded bytes. Missing, duplicate
or unknown fields are rejected. Canonical serialization uses compact JSON with
this field order, Unicode encoded as UTF-8 and ordinary JSON string escaping:

`version,attachmentId,space,page,epoch,namespace,objectId,authorDevice,membershipRevision,source,envelopeHash,signature,payloadSha256,payloadBytes,plaintextBytes,filename,mediaType`.

- `version` is integer 1. IDs, space, positive decimal epochs/revisions and
  namespaces use existing Colab validators. Object IDs and both hashes are
  lowercase 64-character hex. `signature` is canonical base64url of 64 bytes.
- `source` retains original provenance, with exactly `{kind:"document",sourceDigest}`
  (lowercase SHA-256 of original source bytes, namespace `content`) or
  `{kind:"message",writerId,messageId,messageRevision}` (canonical UUIDs and
  positive decimal revision, namespace `own`). Final references authenticate the
  descriptor hash; a containing envelope is not hashed into its own descriptor.
- `envelopeHash` is the existing framed Colab envelope hash. `payloadSha256`
  hashes the exact serialized encrypted envelope bytes, including the encoding.
  These are distinct commitments. `payloadBytes` is positive decimal text at
  most 12 MiB; `plaintextBytes` is nonnegative decimal text at most 8 MiB.
- `filename` is nonempty UTF-8, at most 255 bytes, without control characters.
  `mediaType` is at most 128 bytes: two nonempty lowercase ASCII tokens separated
  by `/`; token characters are letters, digits and `!#$&^_.+-`. These are inert
  display labels, not MIME handlers, paths or permissions.

The canonical descriptor commitment is SHA-256 of existing
u32-length framing with domain `tmt-colab-attachment-v1`, `"1"`, then the fields
above after `version`, in order. All fields are UTF-8 text except `source`, which
is itself length-framed: `"document",sourceDigest` or
`"message",writerId,messageId,messageRevision`. The descriptor carries the
existing asset signature; it introduces no signer or authority root.

Asset opening checks the exact caller-admitted asset context, object ID, framed
hash/signature, raw serialized digest/length, existing AES-GCM/Ed25519 verification
and resulting plaintext length. Its header remains `kind:asset`, zero sequence
and zero previous hash. The caller must supply an independently admitted creator
key, eligible epoch secret and authenticated descriptor/reference; knowing an
object ID or possessing a server epoch secret establishes none of those.

New browser and native attachments store the binary v2 object envelope described in
[colab-v1](colab-v1.md#canonical-values-and-cryptographic-suite). The descriptor remains version 1.
Readers select the binary parser when the bytes begin with `TCOB`, require
version 2, and otherwise use the strict v1 JSON parser. Existing JSON objects
and descriptors remain valid as stored. A descriptor's digest and length cover
its own representation, so transcoding the same signed envelope changes those
commitments. Older JSON-only clients refuse binary attachments as invalid.

## Containing projections and manifest

Document `meta.attachments` is an optional ordered list of at most 128 descriptors.
Chat and annotation comment records share optional `attachments`, at most 16;
each descriptor must match the record's space/page. Attachment IDs cannot repeat
within a list. An undeleted comment may have empty text when attachments exist;
a deleted comment has empty text and no attachments. Absent fields retain the
existing no-attachment grammar. Source edits, checkpoints and epoch baselines
preserve admitted document descriptors without embedding any binary bodies.

A strict snapshot manifest is
`{version,space,page,snapshotId,authorDevice,membershipRevision,sourceDigest,attachments}`,
with integer version 1, existing canonical scope/IDs/revision, lowercase source
SHA-256 and at most 128 unique descriptors of the exact same space/page. Its JSON
ceiling is `128 * 2048 + 1024` bytes. It retains original source bytes/digest and
original descriptor provenance; no latest-content substitution is allowed.

The manifest commitment is SHA-256 of u32-length framing of
`"tmt-colab-attachment-manifest-v1","1",space,page,snapshotId,authorDevice,membershipRevision,sourceDigest,list`.
`list` is a four-byte big-endian count followed by length-framed canonical
**descriptor inputs**, in their exact manifest order. Snapshot/retained-reference persistence is deferred to #2299, which must bind
this hash to its authenticated snapshot record; no snapshot store is added here. Parsing a
manifest alone never creates a snapshot or permits a historical read.

`vectors/attachment-reference.py` independently frames, encrypts and signs public
fixtures, freezing `attachment-v1.json`. Native model/decoder and browser
client/Worker tests consume that one corpus; the client differential gate also
executes its codec/crypto cases in Chromium, Firefox and WebKit. The corpus does
not stand in for the later live callback, committed-publication or reader-policy
controls.

## Exact selectors and creation proof

Local-v1 selectors are strict JSON within 2,048 bytes:

- `document-current {attachmentId,descriptorHash,contentRevision}` resolves the exact descriptor in the current authenticated metadata. `contentRevision` is the existing `v1:` page token over the owner head, current epoch and ordered source cuts; an earlier revision never resolves from newer content.
- `message {writerId,messageId,messageRevision,attachmentId,descriptorHash}` resolves that exact immutable, non-deleted Chat/annotation revision. Historical reads retain the original descriptor/source and creator, including after a creator's admitted revocation cut.

Creation is witnessed by an immutable `own.intents` record keyed by attachment ID, with compact field order `version,kind,spaceId,pageId,epoch,senderDevice,membershipRevision,attachmentId,descriptorHash,source,baseRevision`. Version is integer 1 and kind is `attachment-publication`. The creator, asset epoch, membership revision, original source and descriptor digest must match the descriptor exactly; `baseRevision` retains the original frozen publication base (the page revision for a document source, the message fence below for a message source). Grammar alone grants no authority: the record must come from the original creator's owner-member, positive-sequence own stream/checkpoint, authenticated by the existing membership/certificate and every later cut owner. Asset sequence zero is never treated as a positive-stream creation proof. Checkpoints and epoch cuts preserve this record through the existing own owner.

## Internal admission and publication

Native `capture_root_local` admits the actual management keyring; `capture_session` additionally uses the existing owner/reader registration Session and its exact addressed historical wraps or owner-signed public keys. Reader-ticket admission takes precedence, stays read-only, and rechecks active scope, expiry and current policy. The read-purpose fold allows archive, refuses delete and keeps frozen history read-only. Decode children use their existing deadline clipped to the request's immutable absolute budget, outside owner-store/registration locks.

A mounted block page that offers both `colab-sync-v2` and
`colab-sync-v2-mint-batch` can prepare visible document-image reads together if the serve
selects the latter. The sync framing and authority remain those of v2. An unselected offer
keeps the ordinary single mint path. The `httpreadbatch` request takes 1 to 16 ordered
document-current selectors of the same page. It issues ordered `object-result` frames
with the same request ID and a zero-based `index`, then a terminal `mint-end` result without
an index. The indexed result is the ordinary single-mint success or refusal. An indexed
reply does not settle the request; the terminal reply does. Colab shares the verified current fold and independently
checks each descriptor, creation proof, epoch and held authority. Each Remote mint still
uses the existing v5 operation and produces its own lease, receipt and proof. Each result
is released as soon as its own mint completes, with its own disclosure recheck. An explicit `http-unavailable`
means the Remote carrier has no HTTP mint capability and leaves the existing range path
available. The browser still verifies every individual GET and discards permits and image
bytes on scope loss.

Browser capture consumes the connection's authenticated Objects/Worker projection, using non-extractable key handles from actual addressed wraps. The connection executor freezes current cuts/projection; historical fetch pages retained ciphertext through the same sync codec under current entitlement, then folds it in a detached Worker outside that executor. Close/replacement invalidates the old capture. Both implementations join the creation proof and original creator before opening the exact committed asset, and recheck head, reference cuts, current policy and caller/key context after I/O and before disclosure. Historical browser creator-chain and envelope verification ignores the original certificate’s current expiry, matching native folds for content, comments and attachments; issuedAt, signed issuer, membership revision and every revocation cut remain checked. Fresh author admission and the actual caller’s read retain expiry checks. Missing proof/key/object is an explicit refusal, never empty success or a newer reference substitution.

On a mounted Local page, the trusted browser requests an HTTP object capability for each
verified document-current or message attachment selector. The normal attachment read capture
binds its exact descriptor, creation proof, document or message revision, epoch and caller.
Only explicit `http-unavailable` from the carrier selects the existing bounded range path.
A refusal, failed GET or invalid response ends the read. The browser fetches encrypted bytes
through the [Remote door](../../../contracts/remote-channel-v1.md#local-http-object-reads-6970)
and verifies the same digest, length, author and authenticated envelope before decoding.
The resolver still checks its live scope before publishing and revokes page-session image URLs
on access loss and teardown. The page and the renderer never carry a fetch capability or
receive a new origin permission.

The publication base depends on the descriptor's source kind. A `document` source binds the source it was written against, so its base is the `v1:` page revision. A `message` source binds only its writer and message, so its base is the **message fence**: `v1:` plus lowercase SHA-256 over LP(`tmt-colab-attachment-fence-v1`, `1`, space, page, decimal epoch, decimal page-head revision, 32-byte page-head hash, author device). It covers no stream cut: a foreign content or own-namespace write while the upload runs leaves it valid, while an epoch change, another author or a membership change that moves the page head (colab-v1, "Page head") invalidates it, and a page created elsewhere does not. The descriptor's `membershipRevision` is the page head's. The distinct label means a page revision never satisfies a fence or the reverse. Native `message_fence` and browser `messageFence` consume [`attachment-fence-v1.json`](vectors/attachment-fence-v1.json) (stdlib oracle `attachment-fence-reference.py`); every upload admission, `verify` and publication preparation recheck the base by source kind.

The narrow internal `CommittedObjectVerifier` accepts only complete committed bytes for the exact derived namespace/object key; unknown or pending evidence refuses. Publication preparation validates raw digest/length and signed asset crypto, then rechecks the original target/base before preparing its immutable own record through the existing publication owner. It does not submit a mutation or resend an original. The mount-owned adapter refreshes public Remote discovery at each handshake (`tmt remote status --machine --json`, which only asks the running serve, because Remote's setup budget covers it; #6274) and owns per-generation callbacks, correlations and joined workers. A captured actual peer and exact input are rechecked at each admission and before delivery; status observes only its frozen original, and uncertain mutations never retry or release their charge. Root-local reads require an established channel; they do not activate storage or open another backend. Production Remote declares Colab Local; the routed lifecycle gate uses the three shipped binaries. Effectful upload remains owner-device-only; native LocalExtension and reader/ticket sessions cannot upload, including through an owner mount. Snapshot creation, retained-reference persistence (#2299), consumer UI and filesystem commands remain their existing follow-ups.

A native attach (#2291) creates a `document` attachment authored by the root-local writer under the same descriptor, base and creation proof, then lists it with the ordinary document change; the [colab-v1 contract](colab-v1.md#native-attach-command-2291) owns its command, slot and recovery. After an `epoch.advance` the serve re-seals each document attachment under the new epoch and swaps its list entry in one write; the [colab-v1 contract](colab-v1.md#rekey-after-an-epoch-advance-2293) owns the exposure window and when the superseded object is removed ([Unreferenced attachments](colab-v1.md#unreferenced-attachments-5284)).
