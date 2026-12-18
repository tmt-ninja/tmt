# Release index v1

This contract owns release discovery documents for #2371. Publication tooling emits
and verifies release records and advances channel pointers after verification.
The writer runs after verification in native-release.yml; bootstrap execution requires owner authorization. The native
client consumes fixed-origin channel pointers and verified records without an API fallback.

## Origins and identity

The fixed index base is
`https://raw.githubusercontent.com/tmt-ninja/tmt/release-index/`.
A channel pointer lives at `channels/<product>/<alpha|stable>.json`. A new release's
record is its `tmt-release-record.json` asset at
`https://github.com/tmt-ninja/tmt/releases/download/<tag>/tmt-release-record.json`.
The client reads every pointer, record and asset from `tmt-ninja/tmt`. Pointers and
records published before the organization rename name the same files under `pj-tmt/tmt`;
the client accepts either prefix in a record URL and still fetches from `tmt-ninja/tmt`,
checking the bytes against the record's size and SHA-256. The index writer likewise
validates either prefix in what it reads and writes only `tmt-ninja/tmt`. The `pj-tmt`
acceptance is dropped after a stable release that postdates the rename.
An explicitly reviewed bootstrap may instead place a record at the index base's
`records/<tag>.json`; it never adds assets to immutable historical releases.
Only the newest published release per product/channel is backfilled. An older
exact `--to` without a release record refuses clearly, without an API fallback.

Product keys and tag prefixes come from native release policy. Versions are
canonical `X.Y.Z` or `X.Y.Z-alpha.N`, with nonnegative safe integer parts and no
leading zeroes. Alpha selection follows version, not GitHub's prerelease flag.
Every document requires `schemaVersion: 1`; unknown additive fields are ignored.
A higher schema version refuses without partial interpretation and tells the user
to rerun `install.sh`. Product, version and tag must agree.

## Documents

A record has these required fields:

- `schemaVersion`, `product`, `version`, `tag`.
- `releaseId`: the real positive safe-integer GitHub release ID, retained in receipts
  and handoff protocol 1; never synthesized from a tag.
- `sourceSha`: the lowercase 40-character release commit SHA.
- `manifest`: `{name, url, size, sha256}` for `dist-manifest.json`.
- `archives`: an object keyed by the supported native target triples, each with
  `{name, url, size, sha256}` for the product's canonical archive.

The target keys are `aarch64-apple-darwin`, `aarch64-unknown-linux-musl` and
`x86_64-unknown-linux-musl`; all three are required. Intel Mac
(`x86_64-apple-darwin`) is no longer supported (#7273). Records published before
then may also list it: readers check that entry like any other and never select
it, and any other key refuses. An Intel Mac client refuses to install or upgrade
before fetching anything. Each archive is `<archive-prefix>-<target>.tar.gz`. Asset names and URLs must match the fixed
repository, exact tag and native publication policy, with no aliases or redirects
encoded in the documents. SHA-256 is 64 lowercase hex characters without a prefix.
Sizes are positive safe integers: manifest at most 4 MiB, compressed archive at
most 64 MiB. These are the existing native artifact bounds.

A pointer has `schemaVersion`, `product`, `channel`, `version`, `tag`, `sequence`
and `record: {url, size, sha256}`. Its channel must match the version. `sequence`
is a positive safe integer, the previous pointer's value plus one (1 after a
pointer without one); pointers written before signing (#8009) have none. The record URL
must be one of the two exact locations above for that tag. The pointer digest
binds the selected record; the record binds the manifest and archives.
The cargo-dist manifest remains application-schema, version, checksum and
inventory authority; the record does not replace those checks.

Pointer bodies are capped at 16 KiB and record bodies at 256 KiB. A client checks
these bounds while streaming, before parsing. It checks declared size and digest
before using each fetched document or asset, then retains the existing manifest
checksum, archive safety and receipt checks. Exact `--to` obtains the record
from the release asset directly; channel selection obtains it from the pointer.

## Signatures

Every record and pointer written from #8009 on has a detached Ed25519 signature in a
sidecar at the same location plus `.sig`: `records/<tag>.json.sig` and
`channels/<product>/<channel>.json.sig` on `release-index`, and a
`tmt-release-record.json.sig` release asset. The sidecar is one JSON object of at
most 1 KiB, `{"schemaVersion":1,"keyId":"<16 hex>","signature":"<base64url>"}`,
with unpadded base64url. The signed message is `"tmt-release-index-v1\0" + kind +
"\0" + exact document bytes`, where `kind` is `record` or `pointer`. `keyId` is
the first 16 hex digits of SHA-256 of the 32 raw public-key bytes. The pinned key
set has one owner, `go/internal/adapters/release/index_keys.go`; the workflow reads
it through `go run ./cmd/release-index-keys` from `go/`. The signing key is the
`TMT_RELEASE_SIGNING_KEY` secret of the `release` Environment; only the two signing
steps below, the preflight and the one-time backfill receive it, all in top-level jobs (a
reusable workflow never receives an Environment secret), and they sign only with the active
pinned key after verifying their own signature against the pinned set and after the
owner's main-only signing preflight passed. There is no unsigned write.

Releases published before signing are immutable and keep an unsigned record asset. The
one-time, main-only `release-signature-backfill.yml` signs those exact asset bytes as kind
`record`, under the same key, preflight and self-verification rules, and writes only
`records/<tag>.json.sig` to `release-index`, without a record copy. It first re-derives each
record from its release's identity and stored asset digests; one mismatch, or one existing
sidecar that does not verify, refuses the whole run. Releases without a record get none.

## Publication ordering

Draft assembly uploads and digest-checks the archives, manifest and installers,
then constructs the record from the actual release ID, captured source SHA and
those bytes. It uploads the record, checks its stored digest and reads back exact
bytes before uploading `release-publication.json` last. A record upload or
readback failure leaves the completeness marker absent. Existing failure, hold
and owner-authorized retry policy is unchanged. Because a published immutable
release takes no assets, the top-level publish job's signing step signs the stored record
before publication, after checking its digest, its release identity and every
asset it names against the draft, and attaches `tmt-release-record.json.sig`;
publication refuses a draft without it, so a signing failure leaves the draft
unpublished.

Publication readback requires a record and compares its identity with the actual
release and resolved tag commit, and its manifest/archive fields with downloaded
bytes and cargo-dist metadata. Existing immutable state, flags, tag, release and
asset attestation checks stay required. A missing record fails distinctly;
pre-record tags are expected to fail this full verifier. Published assets are
never amended, and a failed readback cannot roll back immutable publication.

The index writer may advance a pointer only after every publication
check succeeds and the published record's `.sig` verifies against the pinned
keys. It writes the pointer and its `.sig` (and a bootstrap record and its
`.sig`) in one commit, reading `sequence` from the same captured tip, so a raced
update re-reads and re-signs. It executes trusted main tooling under the minimum contents-write
Release App token, never release-tag or PR code under writer credentials.
The writer requires an owner-initialized `release-index` branch protected so that
only the Release App can advance it, without force push or deletion, and runs only
from the main-only release environment. Non-force races re-read
and re-apply against the latest tip, preserving unrelated products and monotonic
version selection, with at most five non-force update attempts. Equal-version
differing identities refuse. Failure leaves the preceding pointer intact and is
reported visibly. An ambiguous readback does not claim rollback of a possibly
completed update. The top-level `release-index` job in `native-release.yml` re-verifies into its own
download directory before obtaining the App token, then the writer rechecks those
same bytes; no flag file substitutes for verification. Reusable workflows do not
read the release environment App secrets. Smoke and the Project reconcile dispatch
complete before this job; a failed index write leaves the release published and
the overall run red. When index alone fails, owner recovery reruns only that job: lower/equal-identical
versions are no-ops, while a higher verified version advances. Historical bootstrap
separately performs the existing immutable/tag/attestation/digest gates; it does not
pass a recordless release through the new full verifier or mutate old assets. It
also signs what it writes, so it refuses until the signing key reaches it with the
historical signature backfill (#8009).

## Client and trust boundary

The client uses one compile-time index base constant, with injection only
through its existing test fixture seam, never environment/configuration override.
Network and HTTP errors name the failing host; oversize, malformed, unsupported,
404/5xx and digest failures do not change installed state. Redirects remain within
the reviewed GitHub download hosts, including the index's raw host. Normal release
paths never fall back to `api.github.com`; PR channels are a separate contract.
A pointer below the installed version is stale and never installed; existing
explicit-version downgrade rules remain authoritative. One pointer read per
product per command suffices; this layout is not a shared aggregate index.

Trust remains HTTPS to GitHub origins plus mandatory sizes and SHA-256 until the
client verifies the signatures above; that verification, the `sequence` rollback
check and their refusal codes are Core's (#8009) and not part of this layout. Binaries published
before the client change still use the API for their first upgrade.

## Signatures (rollout in progress, #8009)

The client verifies these signatures in a transition release; the rollout order is on
#8009. It reads `<pointer>.sig` on the channel path, where the pointer's digest binds
the record, and `tmt-release-record.json.sig` for an exact `--to` record. A published
sidecar must verify, with no fallback. A sidecar the index does not serve (404) is
still tolerated, so releases from before signing install; the next phase refuses it
with `RELEASE_SIGNATURE_MISSING`. Offline archive installs are not verified until then.

**Sidecars.** Each pointer and record is signed over its exact served bytes. The
signature sits in a sidecar `<document>.sig` at the same location as the document.

- A record has two sidecars: the release asset `tmt-release-record.json.sig`, and
  `records/<tag>.json.sig` when that index copy exists.
- The sidecar is JSON `{"schemaVersion":1,"keyId":"<16 lowercase hex>","signature":"<base64url>"}`,
  at most 1 KiB, with no other members.
- `signature` is the 64-byte Ed25519 signature in base64url without padding.

**Signed message.** The message is `"tmt-release-index-v1" 0x00 kind 0x00 document`, where `kind`
is `pointer` or `record`. A signature for one kind never verifies as the other.

**Keys.** `keyId` is the first 16 hex digits of the SHA-256 of the 32 raw public-key
bytes. The pinned key set has one owner, `go/internal/adapters/release/index_keys.go`:

- Active and standby keys verify signatures.
- Revoked key IDs are always refused.

The private `go run ./cmd/release-index-keys` helper prints that set for the signing
workflow as `{"schemaVersion":1,"keys":[{"keyId","publicKey","state"}]}`. Its rules:

- `publicKey` is base64url without padding.
- `state` is `active`, `standby` or `revoked`.
- Revoked entries carry no `publicKey`.

**Refusals.** A verifying client refuses before it parses or trusts the document, with
one of these codes:

- `RELEASE_SIGNATURE_MISSING`: there is no readable sidecar.
- `RELEASE_SIGNATURE_INVALID`: the sidecar is malformed, or the signature or kind does
  not match.
- `RELEASE_KEY_UNTRUSTED`: the key ID is unknown or revoked.
- `RELEASE_INDEX_ROLLBACK`: a signed pointer's `sequence` is below the last one this
  installation accepted.

**Sequence.** A signed pointer must carry `sequence`. The client keeps the last
accepted value per product and channel under its data root, in
`release-index/<product>.<channel>.sequence`, and raises it only after the record
the pointer names has verified. An unsigned pointer never changes it.

These codes are the `code` of the upgrade, extension install and extension upgrade
failures.
