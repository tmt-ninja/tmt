# Native PR channels

The native installer owns `pr<N>` channel selection, acquisition and receipts.
`N` is canonical positive decimal, without leading zeroes, at most 2147483647.
`tmt upgrade --channel pr234` explicitly selects that channel; subsequent upgrades
retain it. Stable/alpha discovery never selects a PR. Existing exact-version pins,
ordinary pinned no-network behavior, unpinning and SemVer downgrade guards apply.
Leaving a PR channel for an explicitly selected published channel is not ordered by the candidate's synthetic version.
The executable keeps its archived version. PR identity is `(pr, headSha, runId)`;
a changed candidate on the same PR requires a newer run. A different candidate
at the same archived version refuses, even for a newer run. Equal-version bytes
may change only on an explicit transition to a different channel. No synthetic
PR version or build-metadata ordering is introduced.

Target-aware online installation uses this same resolver. Published-release
metadata discovery refuses a PR channel instead of searching ordinary tags.
An unknown compiled producer authority reports `NATIVE_PR_CHANNEL_UNAVAILABLE`;
missing credentials report `NATIVE_PR_AUTH_REQUIRED`. Unknown schema, schema
ahead without consent and older-than-local schema at parent admission report
`NATIVE_SCHEMA_UNKNOWN`, `NATIVE_SCHEMA_AHEAD` and `NATIVE_SCHEMA_DOWNGRADE`,
respectively. A later child refusal retains its bounded protocol error message.
Repair refuses
a PR source until authenticated reacquisition is available; it cannot substitute
a published release or unproven local archive.

## Acquisition and eligibility

Only same-repository, open PRs in `tmt-ninja/tmt` are eligible. The exact `rc-build`
label must be present with the same numerical label ID as the catalog. A complete
one-page issue timeline, at most 100 events, must prove a unique latest UTC-second
`labeled` transition for that label; its ID/time must match the catalog's enable
epoch. Latest removal, remove/re-add, label recreation, ties, missing evidence,
denied requests or pagination refuse. Manual dispatch produces one generation
only after the operator explicitly adds the label; the producer never adds it.
Disabling means removing the label. The installer never dispatches or edits labels.
A catalog or receipt written before the organization rename names `pj-tmt/tmt` and is still
accepted; the live pull request must report `tmt-ninja/tmt`.

Authenticated Actions acquisition uses only nonempty `GH_TOKEN`, then `GITHUB_TOKEN`,
from the invocation environment; never `gh auth token`, a keychain or a prompt.
No credential or signed download URL enters a receipt, log or diagnostic. Fixed official API routes select the exact named
`tmt-pr-rc-catalog-v2-pr<N>` inventory. Discovery is bounded to 32 metadata
requests, 2 MiB cumulative metadata, eight producer generations, and the existing
60-second acquisition deadline. Incomplete or ambiguous discovery refuses.

Producer trust is protected main: the fixed official repository and the reader's
named `pr-rc.yml` workflow ID must identify a main workflow_dispatch run, completed
successfully at its current attempt. Authenticated workflow metadata binds the ID
to that path. Tooling SHA and workflow digest are captured diagnostics, not approval
pins or a rotation list. Existing catalog, payload, schema, current PR head and epoch
checks still bind the acquired bytes to that run. The newest trusted generation alone
is considered; invalid, expired, pending or missing current-head data never falls
back to an older one. Candidate JSON and unrelated successful CI cannot grant trust.

Catalog JSON rejects duplicate/unknown keys, nulls and wrong scalar types, with
a 1 MiB raw limit and depth 12. A catalog ZIP contains one root regular file,
catalog.json, and is at most 2 MiB. Each payload ZIP is at most 69 MiB and has
exactly two root regular files: dist-manifest.json and the native tar.gz. Exact
API ZIP size/digest, raw member size/digest, and existing cargo-dist
product/target/version/inventory rules all agree. No generic ZIP extraction,
links, duplicate names, special entries or extra files are admitted. Native
manifest/archive/expanded bounds remain 4/64/128 MiB.

## Application-schema authority

The candidate catalog and its manifest's `tmt_application_schema` must contain
the same application-schema v1 record: schema_version, product, source_sha,
sorted unique databases (`domain`, `version`) and sorted unique source_files
(`path`, `sha256`). Records contain at most eight known domains and 256 source
files. Paths are canonical repository-relative ASCII components, at most 256
bytes; digests are lowercase SHA-256. This is application schema, independent
of executable SemVer and the receipt format version.

Candidate evidence, the latest immutable published alpha manifest for the same
product, and the actual local database owner must all supply known values.
An absent database or metadata field is unknown, never assumed zero. A candidate
above alpha refuses unless this invocation explicitly supplies
`--allow-schema-ahead`, with a warning that alpha return may be unavailable until
alpha catches up. Consent never permits local data downgrade. Local schema above
the candidate always refuses; return to a published channel also requires known
manifest evidence at least as new as local data. Installation does not migrate,
initialize, checkpoint or delete application data.

CLI requires exactly `tmt-core-db`. Its local observer opens SQLite read-only and
validates the authoritative contiguous `_migrations` ledger and known prefix;
user_version is not its version. Unknown/future local versions remain observations
that can refuse an older candidate. Extension domain sets and local observers
require their owners' reviewed exports before live PR installs; unsupported
coverage refuses rather than inferring another product's schema.

### Compiled CLI exporter

The internal, model-free `__native-schema --source-sha <40 lowercase hex> --json`
prints one compact UTF-8 JSON application-schema v1 object followed by newline,
with empty stderr on success. It needs no database, configuration initialization,
network or credentials. The version comes from the compiled typed migration
owner. The complete declared source closure includes every migration SQL file, the
baseline SQL and each source file that owns the migration table, its names and
rebuilds, the baseline, the hook-queue schema or this closure. Paths and hashes
come from compiled bytes, not files beside the caller. Adding/changing migration
inputs must update this closure and its completeness controls together.

The source-sha argument is descriptive, never evidence of which commit compiled
the executable. The unprivileged preparation owner invokes the exact prepared
binary and checks every exported path/hash and domain/version against its captured
source cut. Version injection uses the existing exact tracked-source snapshot
contract: only the approved package version and implied local lock changes are
allowed. Retain prepared source, binary and output digests. Final matching-host
verification independently re-exports each extracted executable and compares the
entire record to the final manifest. The trusted publisher consumes verified
evidence; it must not execute PR code with catalog or cleanup write credentials.

## Admission, receipt and activation

After acquisition, take one fresh bounded admission snapshot: open/current-head
PR, current labels and complete enable timeline, complete named catalog inventory,
current producer run/attempt, exact catalog/payload metadata, latest-alpha manifest
and actual local schema. Changes refuse without retry or reselection. The receipt
retains exact PR/run/producer/catalog/payload identities, enable epoch, initial
pull/timeline hashes, fresh API-response hashes, alpha evidence, local domain
values and invocation schema consent. Tokens and redirect URLs are excluded.
The existing expected-current UUID fence and installation lock protect local
publication; local schema is checked again before publication. GitHub and SQLite
are not a distributed transaction. Later close, disable or expiry leaves installed
bytes and channel intent intact and makes further acquisition unavailable.
The CLI receipt byte cap is 275,456: the existing 64 KiB base plus two closures
of 256 entries, each with a 256-byte path, 64-hex digest and worst-case pretty-JSON
punctuation/indentation (90 bytes). The schema export cap stays 1 MiB.

Historical receipt reads judge the captured admission, not today's remote state.

CLI PR installation and return use separately probed handoff version 2. Probe
success is exactly `{"protocol":2}`, exit 0, empty stderr. Input/output are bounded
to 64 KiB; existing 5-second input, 10-second probe and 60-second child bounds
remain. The request has protocol=2, `transfer` (the protocol-1 byte-transfer
descriptor), typed `provenance` and Boolean `explicit_channel`. PR transfer has
release_id=0; a published release retains its positive ID. Provenance is a
strict tagged record (`kind`, `evidence`): github-actions carries PR evidence;
github-release carries release ID and manifest digest. The candidate verifies
the manifest schema against its own compiled export and uses the existing
inventory, publisher, rollback, skills and finalization owners. Protocol-1
requests, responses and normal release receipts remain unchanged. Unsupported
candidates refuse safely; no old-process installer fallback is used. Protocol 4
is protocol 2 for an updater that validates the CLI prefix `lib/tmt`; its inner
`transfer.protocol` is `3` and the
[handoff contract](native-install-handoff-v1.md) defines the difference.

The native protocol fixture archives its actual development executable under
its unchanged version on a PR channel. It tests the child, receipt and read-only
database fences; it grants no producer trust or released-archive qualification.
The existing synthetic-alpha fixture requirements still govern stable/alpha
installation proofs.

## Bootstrap dependencies

The reviewed main producer supplies CLI candidates. A published schema-bearing
alpha and verified preparation exports remain prerequisites; absent evidence refuses.
The channel reader never builds candidates, dispatches a producer, publishes an alpha,
mutates releases, installs globally or restarts live agents to manufacture inputs.
PR channels carry CLI candidates only.
