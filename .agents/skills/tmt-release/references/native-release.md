# Native release verification

Commands and gotchas for archive, installer, upgrade and bootstrap work. Cut, version
injection, exact-tag pipeline selection, publication gates and readback are in
[main-cuts.md](main-cuts.md); fixture builds for installation and upgrade proofs are in
[installation-fixtures.md](installation-fixtures.md). Policy and authorization live in
[SKILL.md](../SKILL.md): verification is never publication authorization, and ordinary
changes use the focused checks in
[development procedures](../../tmt-dev/references/development.md). Run from the repository root unless
stated. Raw runtime proof is in the
[smoke matrix](../../tmt-e2e/references/runtime-smoke-matrix.md); raw executables do not
prove archives or public installation.
Archive, installer, upgrade and public smoke verifiers share `native-runtime-proof.mjs`
for linkage, exact embedded skills and SQLite reopen behavior; each caller retains
its independent inventory/checksum/notices and failure/cleanup checks. Pages release
builds embed the freshly built app with `go/scripts/build-colab.sh`. The release proof checks the embedded
app over the local socket against the expected inventory and verifies its notices.
Historical archives declaring a plain hosted tree still undergo archive inventory
and extraction validation.

## Native pipeline

[Release-index v1](../../../../contracts/release-index-v1.md) owns record identity and
bounds. Draft assembly reads back the record before the completeness marker;
publication verifies it against release identity and downloaded bytes. The top-level
`native-release.yml` release-index job re-verifies in its own directory before
obtaining the release environment App token and rechecking those bytes for a
non-force pointer update. Smoke and the Project reconcile dispatch precede indexing;
an index failure keeps the release published and the run red. An empty or invalid answer
to the ref update means unknown: the writer reads the branch back, goes on when the pointer is
there, and otherwise takes the next of its five non-force attempts (signature backfill does the
same). A failed readback fails the run. API-free client consumption remains pending.

Index signing (#8009) follows the contract's [signatures](../../../../contracts/release-index-v1.md#signatures).
Environment secrets reach only top-level jobs of the triggering workflow: a job of the
reusable bundle reads them empty even when it declares `environment: release` (#2496,
#8057). So the bundle ends at `decide`, and `native-release.yml` owns everything after
it as top-level jobs: `publish` (sign, then publish), `published`, `smoke`,
`project-release` and `release-index`. Exactly four steps receive
`TMT_RELEASE_SIGNING_KEY`, each through `env:` in a top-level `release` job and each
starting with the presence check: `Sign the release record` in `publish`
(`release-draft-assets.mjs sign-record`, before publication), `Advance the verified
release index`, and the preflight and backfill below. `checkSigningKeyPlacement` in
`release-rehearsal.mjs` owns that list; `release-workflow.test.ts` and the rehearsal's
`signing` job both run it. Node removes the key from its environment before any child
process, holds it only as a key object, and refuses unless it is the active pinned key
and its own signature verifies.

`release-signing-preflight.yml` is the owner's main-only `workflow_dispatch` proof of
the real key: it signs a fixed message under the `preflight` kind, which Core never
accepts, verifies it against the pinned list and prints only `<keyId> ok`. `sign-record`
refuses until the latest completed preflight run on main succeeded, so dispatch the
preflight again after any change to the secret or the pinned keys. Tests and the
`release-rehearsal.yml` `signing` job use throwaway keys only; `--index-keys FILE` is
the tests' fixture key list and no workflow passes it. Dispatch the rehearsal
(`gh workflow run release-rehearsal.yml --ref <branch> -f product=<p>`) for dry
evidence. Agents never dispatch the preflight or any workflow that reads the real key.

`release-signature-backfill.yml` is the one-time, main-only dispatch that signs the records
published before index signing. Their releases are immutable, so it writes only
`records/<tag>.json.sig` to `release-index`: one product per run, in one non-force commit. It
re-derives every record from its release's metadata and stored digests and refuses the whole run on
one mismatch. A repeated run keeps sidecars that verify and refuses on one that does not. `dry_run`
(the default) checks and lists the tags without the key or the App token. The same check runs
locally, read-only:
`GITHUB_REPOSITORY=tmt-ninja/tmt node typescript/scripts/release-signature-backfill.mjs --product <p> --dry-run`.
Verify changes with `test/tooling/release-signature-backfill.test.ts`.

Digest releases additionally carry `tmt-digest-pricing-v2.json`, copied from
`extensions/tmt-digest/pricing/pricing-v2.json` at the captured cut, never current main.
Draft attachment verifies its stored digest before the completeness marker is uploaded last.
Pricing-source changes select Digest's rehearsal; its draft-less dry gate requires the source
file within 64 KiB. The mandatory final publish guard requires one pricing asset with exactly
those bytes, outside hold-skip selection.
Source reads retry command/JSON failures at most three times with 1/2 s backoff; invalid,
missing, oversized or differing evidence prevents publication. Post-publication verification
compares against the resolved tagged commit and includes the asset in GitHub attestation checks;
failure is reported without rollback. Published historical assets are never backfilled.

The packaging stages (build, assemble, final verification on the three matching hosts) live in the
read-only reusable `.github/workflows/native-release-prepare.yml`, called with an exact source SHA
by `native-release-bundle.yml` for a draft and by the rehearsal before merge, so a release is never
the first run of a packaging check. The rehearsal has no secrets, Environment, repository write
access, tags or draft access. One `ubuntu-24.04` job builds every target with `GOOS`/`GOARCH`
(#8028): all products are pure Go (`CGO_ENABLED=0`, `-trimpath`, the same tags and ldflags), and
`go-native-artifact.sh` archives them with that host's one tar. It saves no cache and refuses a cut
without a Go build, which only per-target Cargo hosts could package. Steps that execute a target
binary run in the per-target `verify` matrix on its own host: the version or Herdr capabilities
check against the final manifest, the CLI schema export, and the executable format checks
(`file`; on macOS `lipo -archs`, `otool -hv`, `codesign --verify --strict` and the Go linker's
ad-hoc signature).

Build, assembly, verification and upgrade use independent source checkouts. For a
depth-one cut at the tooling SHA, `checkout-release-source` clones the local Git
objects without hard links and detaches at the exact cut. Other commits and
full-history declaration reads use GitHub checkout with credential persistence disabled.

**Release rehearsal.** `release-rehearsal.yml` runs it on each main push, never for a pull
request or merge group, and apart from `ci.yml` so main verification never waits on macOS
(#2547). A push rehearses over its `before..sha` diff:
`typescript/scripts/release-rehearsal.mjs select <base> <head>` rehearses every active product
(released components with a package, from the component map and native release policy) when a
shared release input changes (lockfiles, workspace/toolchain/notice/dist configuration, the
component map and parity manifest, packaging and verification scripts, the prepare, bundle,
upgrade and rehearsal workflows and their local actions, and release metadata). The archive note and bundled license policy select all products.
The historical Cargo toolchain fixture selects none. Native-install and managed-skill
installation modules, plus the CLI native-upgrade command and its tests, select CLI only for the
existing real-archive upgrade proof. Other ordinary source and bundled-frontend edits never
select it; their own jobs cover them, and a frontend-only change that needs packaging proof uses
`release-rehearsal.yml` by dispatch. A started push rehearsal finishes; a push replaced while
pending is covered by the nightly run, which rehearses every active product on main (as does
dispatch). A red run is the triage evidence, and a break it finds is fixed forward on main. Draft admission stays in `native-release-bundle.yml` (`check`, the `prepare` call,
`attach`, the gates and `decide`), whose `attach` and `record-failure` depend on the `prepare` call;
signing, publication and the published-release checks are `native-release.yml` jobs.
Verify with `test/tooling/release-rehearsal.test.ts` and `test/tooling/release-workflow.test.ts`.
The CLI comes from `go/cmd/tmt` with `nativecompat` and the cut version injected at link time.
The matching-host pipeline is `.github/workflows/native-release-bundle.yml`; exact-tag
dispatch, failed-draft recovery, publication gates and manual readback are owned by
[main-cuts.md](main-cuts.md). For every current product, `go/scripts/go-dist-plan.py` describes the
complete target set and `go/scripts/go-dist-manifest.py` assembles the Go archives against it.
The Linux job builds in `build-source`, rechecks version-only changes and retains the target
artifact. Assembly uses a separate `release-source` checkout of the same cut with its own
injection and recheck. It stages archives, checksums, target manifests, notices and the CLI
schema locally. The matching hosts still download and verify the final bundle. Never hand-merge artifact JSON. Pass the complete CLI plan
to bootstrap `--plan` so a missing matrix target cannot shrink the release.
Only historical cuts with a Rust producer use the cached cargo-dist global build.

## Archive inventory and install facts

Every native product archive carries its executable, `LICENSE`, `NATIVE-INSTALL.md`
and `THIRD-PARTY-NOTICES.txt`. The CLI may also carry optional companion executables;
A component declaring `skills: true` in `.github/components.json` additionally carries its
skills tree. The installer enforces inventory in
`go/internal/adapters/install`: adding, renaming or dropping an entry
changes the installer contract and needs upgrade proof.
Extension archives carry generated `TMT-USES.json`; Core owns its format and installer
validation in [`extension-api.md`](../../../../contracts/extension-api.md#optional-cross-extension-uses).
Historical archives without it remain valid. The single authored feature source is each
product's `uses` array in `.github/components.json` (absent means `[]`); never commit a
`TMT-USES.json` or hand-write `requiresCli`. A component's optional `messageProtocols` is copied
into the generated file and adds `MESSAGE_PROTOCOLS_SUPPORT` (the installer's admission commit)
as a CLI floor.

The first delivery of #3552 covers **product registration and declaration-format support
only**, not every API operation an extension calls. `release-declaration.mjs` selects the
oldest published CLI whose tag contains both the product's `requiresCliSha`
and declaration-support commit `cb5ca3d09c584dc78d333b548208a2ca90498cb0`. Drafts, bare
tags and divergent ancestry cannot supply that floor. A missing publication blocks the
cut as `minimum-cli-unpublished`, before draft creation or dispatch. A feature's exact
`uses[].requires` minimum must likewise already have a published extension release.

The selection's CLI tag, version and resolved commit are frozen in the existing draft
cut metadata (`tmt-release-cli` body marker), then carried in the existing version-injection
snapshot. Assemble runs the trusted resolver against the cut checkout before injection.
It rechecks frozen publications and ancestry through the API and sends the same record to
the build, assembly and each matching-host verifier. Tagless extension preparation fetches
full history, filters Git tags by the ancestry floors, then checks
exact release identities oldest-version first until a published CLI is found; bare
tags and drafts do not supply it. It resolves once for the whole host matrix. Later publication
of another CLI does not rewrite a captured cut. Preparation writes only ignored
`rust/target/native-declaration/TMT-USES.json`; each Go extension archive includes that file. The unchanged tracked-source allowlist admits only version/lock edits: source
copies and hand edits are rejected. The build checks regenerated bytes before packaging;
the final verifier checks the same bytes inside every checksummed archive, using the
bounded regular-file reader and Core's 4 KiB limit. Core remains the declaration parser;
release tooling checks its authored inputs and generated bytes. Authored `uses.requires` and generated CLI minima share the published-version validator: numeric prerelease identifiers cannot have leading zeros. The worst-case admitted declaration (eight uses with maximum UTF-8 labels and version bounds, plus eight message protocols) must fit within 4 KiB.

The existing dry/live publication preflight and the mandatory `publishDraft` guard
recheck the **frozen** CLI publication and ancestry plus authored use minima against fresh
release evidence. Frozen capture and the final guard read only the exact CLI/use
publications named by the record/source, using the bounded exact-release reader;
neither lists history or reselects the CLI. The final guard runs before the publish
mutation and outside hold-skip selection. A hold recovery grants no compatibility bypass or new publication authority.
Focused release-cut/publication and archive fixtures exercise generation, tampering and
unpublished refusals; fake API mutation logs prove blocked candidates are not published.

`go/scripts/archive/NATIVE-INSTALL.md` supplies the archive note through
`dist-workspace.toml` and the Go archive builder. Keep it short, product-neutral and
version-free; the handbook owns user guidance, and onboarding tests execute its
PATH block in Bash and Zsh.

Targets are macOS arm64 (deployment target 11.0) and static-musl Linux x64/arm64.
See the [runtime smoke matrix](../../tmt-e2e/references/runtime-smoke-matrix.md) for
matching-host proof. Historical release records may also contain an Intel macOS archive.
A deployment target is not evidence of testing every macOS version; report tested hosts.

Manifest SHA-256 checksums detect corruption, not a compromised origin. Local
checksums are not signatures; only published immutable releases carry GitHub
attestations. The generated `install.sh` fixes the initial version/channel, checks
manifest/archive sizes and digests before temporary execution, then delegates
permanent writes to the native installer. It requires POSIX shell, curl, tar/gzip,
standard utilities and `sha256sum` or `shasum`, edits no shell profile and touches
no SQLite. Receipts record local archive verification, not independent attestation.
Human success names `<requested-prefix>/bin/tmt` even through a symlinked prefix
ancestor; validation, receipts and JSON retain canonical paths.

## Building and verifying archives

PR and merge-group CI checks dependency notices when the locked dependencies, clarification,
license inputs or notice machinery change. `Native package matrix` requires the selected notice job.
`node typescript/scripts/verify-native-notices.mjs` runs the builder's `--rust-notices-only` mode
for every active native product in `components.json` and every target in `dist-workspace.toml`,
then applies the archive verifier's empty/placeholder rejection. It needs Python 3.11+ and the pinned Go toolchain.
This mode checks target-specific Go dependencies without frontend installation or builds. The ordinary notice/archive modes retain combined frontend notices.
Inventories, diagnostics and timings remain under `rust/target/native-notices/verified/` and
are uploaded as CI evidence. This performs no native compilation and proves notices only.

Pages’ Vite notice output retains private JSON under
`rust/target/bundled-notices/`, outside the served and embedded app inventories.
Code quality evaluates the default build's JSON after `build:bundles` with
`bundled-license-policy.mjs`; failure names the package at that step, not inside Vite.
The SPDX allowlist is `typescript/scripts/bundled-license-policy.toml`. The one version/integrity/hash-bound npm
text clarification lives in `bundled-license-clarification.mjs`; no network fallback exists.
Other build modes and final release npm-policy enforcement remain pending under #2991.

For a local CLI archive use the same target, version and source throughout.
Keep each target's notices and manifest before building the next one.

```sh
version=$(cat go/VERSION)
go/scripts/go-native-artifact.sh aarch64-apple-darwin "$version" target/distrib
python3 -I go/scripts/go-dist-plan.py "v$version" aarch64-apple-darwin > target/plan.json
python3 -I go/scripts/go-dist-manifest.py target/plan.json target/distrib
native_manifest=target/distrib/dist-manifest.json
node typescript/scripts/verify-native-artifact.mjs --manifest "$native_manifest" \
  --archive target/distrib/tmt-cli-aarch64-apple-darwin.tar.gz --target aarch64-apple-darwin \
  --skill skills/tmt/SKILL.md --notices target/distrib/aarch64-apple-darwin-notices.txt --license LICENSE
```

The verifier bounds inputs (64 MiB compressed, 128 MiB expanded), enforces the product
inventory above, runs the extracted executable with no Node/Rust/tmux on `PATH` and checks
SQLite persistence; macOS needs `otool` and `lipo` through `xcrun` (10 s bound), so every
workflow job that runs it on macOS first runs `.github/actions/warm-xcrun` (a guard test
fails otherwise); Linux needs `readelf`. A generated notice file is not legal certification.
`typescript/test/native/artifact.Dockerfile` builds a matching-architecture Linux musl image
(`TARGET_TRIPLE`, optional `--build-arg PRODUCT=<product>`, task-owned name, run with
`--rm --init --network none`); remove that image afterwards. For extension proofs,
build from the same version-injected checkout and pass its existing captured snapshot
with `--secret id=release-version-state,src=<snapshot>`. The builder uses that snapshot
to regenerate the declaration, checks it before packaging, and carries the snapshot
inside the local proof image for final archive verification; no GitHub credentials or
second CLI selection enter the image. CLI/driver proofs need no declaration snapshot.

Negative archive tests use real tar fixtures: exercise checksum corruption, truncation,
missing executable/notices, links, unexpected paths, duplicates, bounds and cleanup, never
accepting an arbitrary process error as proof. The hard-link fixture uses synchronous tar
construction (the async packer's link queue can hang) and must assert a real `Link` entry.
Compare large executable buffers with `Buffer.equals`, not structural matchers (heap
exhaustion), and verify the comparator detects a changed byte. Installation cases use an
explicit 15 s subprocess budget for debug archive hashing.

### Pages archives

Go Pages uses the `tmt-page-v` tag and `go/internal/colabcmd/VERSION`.
Build the frozen Pages app before passing `--page` to `go-native-artifact.sh`
and `go-dist-plan.py`. The builder embeds the app and skills, injects the version,
and appends the browser notices to the target's Go notices. Verify the complete
skills tree and `TMT-USES.json`, then compare the mounted app with an independent
build. A historical cut without the Pages Go version file keeps its Cargo producer.

The first Pages proof installs the signed last Colab archive with `--skills` using
the newest published CLI before registration. The supporting rehearsal CLI must
refuse a separate Pages install while Colab is active. To exercise an interrupted
upgrade, `go/scripts/page-upgrade.go` uses Core's signed `InstallLocalExtension`
to activate the staged candidate without publishing skills. It is built from the
release source with the same throwaway public key as the rehearsal CLI.
It runs `PageReplacement.Apply` in resume mode on both real installations.
It checks the managed links, ownership and contents of `tmt-page` and
`tmt-design-system`. The verifier checks the old activation
is gone and the old executable remains available by release path.
The old manifest cannot install as `page` and the supporting CLI refuses the
retired name. Later cuts use one CLI and test same-product downgrade refusal.

The pre-publication proof covers replacement after activation. Verify discovery
through `tmt upgrade` after the Pages channel is published. For a pinned Colab
installation, `tmt extension upgrade page --to VERSION --yes` selects a published
release explicitly and `--unpin` follows the channel. Those paths require Remote
and are separate from this offline archive proof.

On each upgrade host, the installed predecessor writes a block page. The candidate
reads it and appends a block. Run the retained predecessor directly to read both
edits and append a third, then reopen with the candidate. Check exact revisions,
block IDs and text at each handoff. The candidate stays selected throughout.

### Remote archives

Go Remote uses the `tmt-remote-v` tag, `go/internal/remotecmd/VERSION` and
the nativecompat closure of `./cmd/tmt-remote`. Use `--remote` with both
`go-dist-plan.py` and `go-native-artifact.sh`. Verify the generated `TMT-USES.json`,
linked Go notices, version and command help in the installed archive. Remote
ships no skills. A historical source cut without the Remote Go producer uses
its original Cargo manifest and archive build.

### Digest archives

Go Digest uses the independent `tmt-digest-v` tag, `go/internal/digestcmd/VERSION` and
the `./cmd/tmt-digest` nativecompat closure. Use `--digest` for both the plan and archive
commands in [Ops archives](#ops-archives), with the Digest version and tag. Verify the digest product with
`extensions/tmt-digest/skills` and compare `tmt-digest skill` to the archived `SKILL.md`.
The generated `TMT-USES.json` is required for both products. In the Linux proof image,
pass `--product digest --skills expected-digest-skills` to the verifier.

### Ops archives

Go Ops uses the independent `tmt-ops-v` tag, `go/internal/ops/VERSION` and
the `./cmd/tmt-ops` nativecompat closure. The archive includes
`extensions/tmt-ops/skills/` and the generated `TMT-USES.json`. Playbooks stay
outside the installed skill inventory. In an injected source checkout with
`TMT_RELEASE_VERSION_STATE` set, verify a local macOS archive with

```sh
target=aarch64-apple-darwin
version=$(cat go/internal/ops/VERSION)
python3 -I go/scripts/go-dist-plan.py --ops "tmt-ops-v$version" "$target" > "$RUNNER_TEMP/plan.json"
go/scripts/go-native-artifact.sh --ops "$target" "$version" target/distrib
python3 -I go/scripts/go-dist-manifest.py "$RUNNER_TEMP/plan.json" target/distrib
node typescript/scripts/verify-native-artifact.mjs --product ops --manifest target/distrib/dist-manifest.json \
  --archive "target/distrib/tmt-ops-$target.tar.gz" --target "$target" \
  --skills extensions/tmt-ops/skills --version-state "$TMT_RELEASE_VERSION_STATE" \
  --notices "target/distrib/$target-notices.txt" --license LICENSE
```

Runtime proof runs `tmt-ops --version` and checks `tmt-ops skill show` prints the archived
`SKILL.md`, leaving an empty HOME and config. Then `tmt extension install ops --archive
<archive> --manifest <manifest> --prefix <task-owned-prefix> --channel alpha --yes`, a repeat
install and `tmt extension uninstall ops`. Published historical archives declare skills through
their own verified manifest inventory; retired Squad needs no current component record and
is refused as a release candidate.

### Herdr driver archives

`driver-herdr` is activated for independent native alpha cuts (#1418), starting at `0.1.0-alpha.1`.
The CLI archive retains its companion until released-package acquisition (#1084) is delivered;
standalone archives use the existing explicit executable-path approval. Build independently (no `tmt` build):

```sh
target=aarch64-apple-darwin
version=$(cat go/cmd/tmt-driver-herdr/VERSION)
out=/absolute/new
sh go/scripts/go-native-artifact.sh --driver-herdr "$target" "$version" "$out"
python3 -I go/scripts/go-dist-plan.py --driver-herdr "tmt-driver-herdr-v$version" "$target" > "$out/plan.json"
python3 -I go/scripts/go-dist-manifest.py "$out/plan.json" "$out"
node typescript/scripts/verify-native-artifact.mjs --product driver-herdr --manifest "$out/dist-manifest.json" \
  --archive "$out/tmt-driver-herdr-$target.tar.gz" --target "$target" \
  --notices "$out/$target-notices.txt" --license LICENSE
node typescript/scripts/verify-native-driver-upgrade.mjs --product driver-herdr \
  --archive /absolute/new/tmt-driver-herdr-aarch64-apple-darwin.tar.gz --manifest /absolute/new/dist-manifest.json \
  --previous-archive /absolute/old/tmt-driver-herdr-aarch64-apple-darwin.tar.gz --previous-manifest /absolute/old/dist-manifest.json \
  --driver-archive /absolute/cli/tmt-cli-aarch64-apple-darwin.tar.gz --driver-manifest /absolute/cli/dist-manifest.json --target aarch64-apple-darwin
```

Build each version in task-owned source copies; never rewrite the implementation checkout or
share a target directory with another worktree. The standalone proof executes protocol capabilities with no
application state.

## Upgrade and installer verification

Installation and upgrade tests build their fixtures as described in
[installation-fixtures.md](installation-fixtures.md). Every released product must
upgrade from its newest lower published version, preserving candidate > previous,
downgrade rejection and readable old receipts. With no own prior publication, predecessor
selection and digest-checked staging retain the old product tag/archive identity; cross-product
installer and migration acceptance requires its separately reviewed Core/product contract. Standalone drivers use the current
published CLI's path approval surface. Keep ownership in the installation prefix,
not application-state selectors; verify pin policy, old executable preservation,
partial command-link finalization and unchanged data. The internal installer is
not permission to replace a user or package-manager installation.

`verify-native-bootstrap.mjs` keeps its 30 s pinned-upgrade command bound. A spawn
timeout reports `pinned upgrade did not finish within <timeout> ms; it must not need the network`,
followed by the bootstrapped executable's `upgrade --json` command in parentheses,
retaining the original error as its cause. The pinned path must not need network access;
a timeout does not establish whether it attempted network access or hung for another reason.
Other command failures retain their original diagnostics, and the proof does not retry.

For the one-release Core name cutover (#2270), the owner runs two back-to-back
unpinned `tmt upgrade` commands: the first activates rename A (the first release
that carries the tmt names) and refreshes managed skills with the new executable;
the second, from newly active A, converts verified pane options. The prior
executable owns the first finish and cannot run the new pane converter. Do not
release rename B (the later release that drops the former names) until this
second step completes; no install/setup or skill-refresh pane effects are added.
Remove this paragraph once rename B has shipped.

`tmt upgrade [--channel stable|alpha] [--to <version> | --unpin] [--json]` and `tmt update`
share one grammar. A normal channel pointer below the installed version reports unchanged
without activation; explicit `--to` below it still refuses. Use task-owned managed prefixes; an
unmanaged checkout binary fails before networking. Equal versions retain integrity checks and
ordinary retry repairs. Production has no test endpoint or TLS bypass: API fixtures inject only
the adapter's acquisition boundary and local TLS fixtures use test-only trust. Verify channel
discovery with injected responses only (more than 1,000 refs without a Link, complete
pagination, numeric alpha ordering, stable/alpha/beta/rc separation, tags without releases,
malformed or cross-endpoint pagination, page/byte/request exhaustion) and assert the
two-request common case and no release/asset request before complete ref discovery.
Incomplete discovery fails with `Release discovery exceeds its bound; select an exact version
with --to.` (`NATIVE_UPGRADE_FAILED`). Exercise rate limits, archive handling, handoff and typed grammar with the
Go tests in `internal/adapters/release`, `internal/adapters/install` and
`internal/cli`;
the [handoff contract](../../../../contracts/native-install-handoff-v1.md) owns the probe. A
timeout after installation starts is an uncertain outcome, never proof of rollback. Assert
active receipts and surviving executables, not only exit codes.

Actual-archive acceptance needs separately versioned matching-host artifacts
built in task-owned source copies. Use the nativecompat Go CLI release producer
and run the upgrade workflow's previous/candidate archive verifier. Keep
source versions and public releases out of the fixture.

Require the selected archive proof to pass. Identical embedded skill text prints a skipped
differential result; candidate-byte equality, conflict preservation and repair still run.
The installation verifier checks old/new versions with no runtime `PATH`, pinned rejection,
explicit `--unpin` advancement, retained executable, no-op, downgrade rejection, exact skill,
unchanged SQLite bytes and migration of state the previous release wrote.
CLI proofs follow the managed command's active namespace and preserve the captured old executable; the [installer owner](../../tmt-core-runtime/references/install-architecture.md) defines the transition. Source/bootstrap is not a released client's self-upgrade, and retirement needs a later changed release.
Database proofs observe `tmt.db` or the former `tmux-team.db` without creating a store; skill and driver checks require both names absent. Pre-publication observation is not rename acceptance: the first natural published Core cut must prove the candidate's second unpinned upgrade reports `databaseRename=renamed` and both the previous and candidate executables read through `tmux-team.db -> tmt.db`. Released former-name WAL/SHM are allowed before the fenced rename; stray new-name sidecars are not.

The `native-release-upgrade.yml` proof (also `workflow_dispatch` from `main` for any draft or
published tag) does this on three hosts through the shared proof stages in
`native-release-upgrade-prove.yml`; extension and driver releases use
`verify-native-extension-upgrade.mjs` and `verify-native-driver-upgrade.mjs`. A product with
neither own nor predecessor published history has nothing to upgrade from and says so; a commit
that predates the scripts fails the proof with that message and is proven by hand.
Retries of pre-rename tags use the tag's own tooling; current tooling expects `skills/tmt/SKILL.md` in the release source.
Asset acquisition by immutable GitHub id allows three attempts with 1/2 s backoff and the unchanged
300 s per-call bound, logging earlier failures; staged-byte verification and local file errors are never retried.
Paginated release listing GETs also allow three attempts with 1/2 s backoff for command or JSON parse failures,
retaining the 60 s per-call bound and final error; upload and DELETE calls are never retried.
Only x64-Apple verification dependency installs allow one extra attempt after the exact Node async-hook abort,
with a 5 s wait, owned partial-module cleanup and visible attempt logs; other failures stay immediate,
and the existing 600/780 s verification/proof job caps and failed-draft publication protections remain unchanged.

Extension-upgrade proofs (`test/native/extension-upgrade-proof.test.ts`) use one native
recording driver on macOS and Linux; build it first and publish the built bytes through
`writeExecutable` (never a shell driver, a compile during a scenario, a relaxed Mach-O
inspection or a longer deadline). Both native-process CI scopes build it. The synthetic
driver archive's `NATIVE-INSTALL.md` holds fixture JSON with absolute `executable` and `log`
paths; it is fixture configuration, not shipped installation guidance.

See [recording driver build and proof](installation-fixtures.md#native-recording-driver).

Offline composition (an internal entry point, not in help or completion), always with a
task-owned prefix and matching archive. Set `checkout_tmt` to the absolute path
to the checkout-built nativecompat Go executable:

```sh
native_prefix=$(mktemp -d)
"$checkout_tmt" __native-install --archive target/distrib/tmt-cli-aarch64-apple-darwin.tar.gz \
  --manifest "$native_manifest" --prefix "$native_prefix" --channel alpha --json
"$native_prefix/bin/tmt" --version
```

`--pin`/`--unpin` change pin state, omission preserves it, and neither authorizes a downgrade.
Receipt provenance accepts `tmt-ninja/tmt` and the former names `pj-tmt/tmt` and `wkh237/tmt`.

### Remote and Pages installer registration

Core recognizes `remote`, `page` and `digest` separately from archive publication.
From `go/`, run `go test -tags nativecompat ./internal/adapters/install ./internal/cli`.
Use the Go CLI with the independently built Ops, Remote and Pages extension
executables in the `extension-install.test.ts` process fixture. A channel-pointer
404 reports "No published <product> release in the <channel> channel yet. Nothing
was changed."

Other discovery failures (including record 404) retain
"Could not check for <product> updates on raw.githubusercontent.com: <cause>. Nothing was changed."
Both refuse before asset acquisition or prefix creation. Synthetic
archives prove installer behavior, not published linkage or runtime versioning. Publish the
supporting CLI alpha before testing a public install or upgrade.

## CLI upgrade proof

`native-release-policy.mjs::upgradeSupportFloor` declares the exact published CLI
floor (alpha.150). For candidates above it, `release-upgrade.mjs` stages both the
floor and newest published source below the candidate, deduplicating identical sources, and the candidate
`install.sh`; every archive, manifest and bootstrap must retain its recorded
GitHub digest. Candidates at or below the floor keep their historical single-source proof.

[`native-upgrade-proof.mjs`](../../../../typescript/scripts/native-upgrade-proof.mjs)
checks the candidate’s `go/internal/adapters/install/native_handoff.go` for
legacy protocol 1 and `NativeHandoffVersion` (3), and `native_pr_handoff_parent.go`
for PR version 4. Only candidates without `go/VERSION` use the historical
`native_install/handoff.rs` lookup. Protocol-1
sources require the exact successful candidate probe in
[the handoff contract](../../../../contracts/native-install-handoff-v1.md); malformed,
failed or unsupported probes cannot become legacy evidence. Each source creates
its own receipt and application state. An offline source installer that rejects
added inventory must emit its actual `NATIVE_INSTALL_FAILED` / `Unexpected native
archive asset inventory.` error and preserve the complete installation and SQLite.
The actual candidate bootstrap then recovers with only curl acquisition replaced
by the exact staged versioned assets, retaining old bytes and migrating state cleanly.
Offline installation remains strict and does not prove self-upgrade delegation.

Every distinct source also passes the existing managed lifecycle/migration checks
and actual-archive adapter acceptance. Compile the candidate's adapter lib tests
once per host. Match the rehearsal build’s `-trimpath` so Go can reuse compiled
packages on that host. Current CLI cuts use Go with `nativecompat,releaseproof` and
discover exactly one `TestRealArchiveUpgrade` in `internal/adapters/release`.
Older cuts retain their Rust ignored-test discovery. Require one passing execution
per source. Acquisition is injected; production candidate delegation and real
candidate execution are exercised by the candidate adapter. Public downloads and
`tmt upgrade` remain the separate post-publication smoke.

The shared runtime proof, the compiled CLI schema export and the extension, Herdr and managed
CLI upgrade proofs bound native commands at 60 seconds for cold process starts; timeout errors
still abort the proof.
Keep each prove job's thirteen-minute timeout and per-source bootstrap/adapter plus compile durations.
Historical Rust main-ref Darwin CLI proofs may seed the purpose-specific adapter dependency cache, reusing the existing compilation when applicable and its environment hash; PRs, Linux and non-CLI proofs only restore. Adapter stderr separately records compile, discovery and each source run's start plus returned/failed elapsed seconds; a returned command is not proof acceptance, and a start without a terminal line has no measured completion. Do not dispatch a publishing workflow to obtain proof.

**Signed record and rehearsal builds (#8127).** An archive install needs the release's signed record
next to the archive, and no unpublished candidate has one: the release key signs only after the
gates. Proofs that install a candidate therefore run a rehearsal build of the same source
(`release-rehearsal-build.mjs`, `go-native-artifact.sh --rehearsal-index-key`): it trusts the production
keys and one throwaway key generated in that proof's own process, never written, uploaded, logged or
named in an upload step, and it prints "(rehearsal build)" in `--version`. For a CLI candidate the
rehearsal archive, manifest, installer and a record signed by the throwaway key replace the candidate;
for an extension the real candidate keeps its bytes, gets a throwaway-signed record, and a rehearsal
CLI at the driver's published version installs it. The previous release, floor and their real
signed records (`stageRecord`: the release asset, else `records/<tag>.json.sig`) are staged
beside their archives and verify with the production key. Starting with CLI
`5.0.0-alpha.872`, the published source installer must refuse a rehearsal candidate
with `RELEASE_KEY_UNTRUSTED` naming its exact archive and sidecar key. The proof checks
that the installation and SQLite remain unchanged, then requires the rehearsal
bootstrap to authenticate and install that same candidate. Older published installers
keep their original acceptance or inventory rejection checks. A candidate source without
`go/internal/adapters/release/local_release.go` has no gate and proves as before. `go.yml`'s
`release-verify` runs the same rehearsal. Archive-byte checks (`verify-native-artifact.mjs`) stay on
the real bundle.

**Rehearsal upgrade proof.** The release rehearsal (`release-rehearsal.yml` on selected main
pushes, nightly and by dispatch, never a pull request or merge group) passes `upgrade: true` to
`native-release-prepare.yml`. Its read-only `upgrade-fetch` job stages the candidate from the
verified bundle of the same run (`release-upgrade.mjs fetch --candidate-directory`): the manifest's
announcement tag is the synthetic tag, and every archive must match both its published `.sha256`
file and the staged digest, so the candidate never vouches for itself. The previous release, declared
floor and driving CLI still come from published releases only, and a synthetic candidate must be
newer than the newest published release or the fetch fails. The same proof stages
(`native-release-upgrade-prove.yml`) then run on the three hosts, including the CLI adapter
acceptance. The write-token `fetch` of `native-release-upgrade.yml` is called only by the publication
bundle on main, so a pull request can only reach the local fetch. Both paths omit the diagnostic
job only when the fetch reports `proved` with an empty reason and the three-host matrix succeeds.
Otherwise it still reports failures and rejects `predates` unless the run was cancelled.

**Rehearsal publication gates.** The same rehearsal runs `gates-dry` in the prepare workflow:
`publication-gates.mjs dry --product P --tag <synthetic tag> --sha <candidate> [--on-main]` evaluates
`channel`, `immutability`, `monotonic` and `migration` for the candidate from published releases and
git history, plus `commit` on main (the nightly run; a pull request's merge commit is not on main
yet). It records no hold and writes nothing, and a gate that would hold fails the job with the gate
named. Only the draft-bound evidence (the allocated draft, its hold marker and the proof's result in
`finish`) stays release-only. The live `release.yml` `cut` job also stays release-only: it needs a
token that sees drafts.

Focused checks from the repository root:

```sh
(cd typescript && corepack pnpm exec vp test run --config vitest.config.ts test/tooling/release-upgrade.test.ts test/tooling/native-upgrade-proof.test.ts test/tooling/native-release-policy.test.ts test/tooling/native-bootstrap.test.ts test/tooling/xcrun-warmup.test.ts test/tooling/release-workflow.test.ts test/tooling/repository-layout.test.ts)
(cd typescript && corepack pnpm check:tooling)
actionlint .github/workflows/native-release-upgrade.yml .github/workflows/native-release-upgrade-prove.yml .github/workflows/native-release-prepare.yml
```

## Curl bootstrap

Generate the script only after final release archives and their independent runtime verification; use
the existing native publisher, never a competing stock installer. The
manifest, not a hand-kept version table, owns the facts:

```sh
node typescript/scripts/generate-native-bootstrap.mjs --manifest /abs/dist-manifest.json --archive-dir /abs/artifacts > /abs/artifacts/tmt-installer.sh
sh -n /abs/artifacts/tmt-installer.sh
node typescript/scripts/verify-native-bootstrap.mjs --manifest /abs/dist-manifest.json \
  --archive /abs/artifacts/tmt-cli-aarch64-apple-darwin.tar.gz --target aarch64-apple-darwin --skill skills/tmt/SKILL.md
```

The bootstrap prints a flat version/platform header, semantic step marks and up to
three safely quoted `Next:` commands (required first, optional dimmed). Only the
archive request uses curl's progress bar when stderr is a TTY outside CI; the
label uses the generator's verified embedded size and omits it if unavailable,
without another request. Set `NO_COLOR` or pipe the destination stream to disable
colour. The native step preserves `Installed` versus `already current`, based only
on the captured child status; unknown output stays unchanged. `Next:` uses bare
`tmt` when PATH selects the new commands, or a quoted absolute path otherwise.
Failed stdout/stderr and the full human skill report (including backup, warning
and picker guidance) stay visible. Setup approval, trust checks and PATH/partial-failure
guidance stay intact.

The verifier needs real matching-host artifacts and replaces only curl acquisition; it is not
live GitHub or cross-target evidence. The Dockerfile above carries it too (`--entrypoint node`).
`test/tooling/native-bootstrap.test.ts` covers negative paths with a stub that is never
publication evidence. An authorized release uploads the exact verified manifest, archives and
script and verifies the public download before the README advertises it.
Replacing npm/pnpm is a fresh installation without data-transfer machinery; never
delete old state or silently uninstall another manager.

## Compiled CLI schema preparation

New CLI preparation requires Core's accepted `__native-schema --source-sha <cut> --json`
exporter. A source predating it refuses explicitly; existing published schema-less archive
readers retain their compatibility. The schema carrier supplies no producer trust
tuple, RC catalog, cleanup qualification or publishing authorization. Exporter integration and
separately authorized three-host proof are delivery gates; tooling fixtures prove no native archive.

The linux x64 build host exports from its archived CLI, the one binary it can run, and each
`verify` target exports its own archived CLI on its matching host; no extra build runs. `native-application-schema.mjs` checks the strict compact v1 record
against the exact-cut snapshot. Go owns the SQL inventory and the eight sources embedded by
`go/internal/adapters/storage/schema.go`. Historical Rust archives retain their own closure.
Publication compares the ordered Go migration list with the previous cut, including Rust-only cuts.
Unknown/omitted/extra closure inputs refuse; changing that declared closure requires Core review.
Core owns domain/version semantics; SQL counts and the descriptive caller SHA prove neither.
Version-only manifest/lock edits remain with the existing injection owner. Export runs with an
empty PATH and isolated HOME/cwd/config, no credentials, and refuses observed state writes;
this observation is not an OS sandbox or proof of no external effects. Red roots are retained.

Target evidence binds captured source, binary/output and unchanged archive hashes. After the
ordinary release-manifest merge, every captured record (release preparation: linux x64; the Go
CI mirror: all three) must agree before the carrier adds
`tmt_application_schema`, still within the 4 MiB final manifest bound. Each `verify` target's own
capture must equal the build host's byte for byte where both ran (linux x64) and becomes that
target's evidence otherwise. Bootstrap generation and
final upload follow; final matching-host archive verification independently exports the extracted
CLI and compares the whole field and target evidence. It refuses a changed manifest through the
end of runtime verification. Sidecars remain preparation evidence, not a new release asset policy.
No extension schema is inferred, published manifest rewritten or PR binary executed with writer
credentials. Source/tooling proof and actual integrated native preparation remain separate gates.

## Opt-in PR release candidates

`pr-rc.yml` runs reviewed main tooling for an open same-repository PR carrying
`rc-build`; dispatch supplies the exact head and its first twelve hex characters.
The label opts into CLI preparation on all three native targets and its runner cost;
per-PR concurrency cancels superseded runs. Existing `native-release-prepare.yml`
receives the guarded PR head as source data, uses its ordinary verification gates,
and captures a report after each matching-host final archive/source check.
No PR executable runs with artifact-deletion or repository-write authority.

`pr-rc-coordinator.mjs` reads authenticated current pull, label timeline and main
workflow-run identity before staging unchanged archive/manifest bytes. Its guard checks
the exact PR head for main tooling's required preparation layout before native builds,
naming missing paths and requiring a merge of main; incomplete tree evidence is a
guard capacity failure rather than a PR defect. Four final
reports bind the same run/attempt, source, version, schema, archive and notices.
Each three-day payload contains only the root manifest and target archive. Returned
Actions IDs, ZIP sizes/digests and bounded regular-root member bytes are read back
before the revision-2 catalog is uploaded last as the sole `catalog.json` member;
its returned ID and bytes are checked again with fresh current-head/opt-in evidence.
Missing, ambiguous, incomplete or changed observations fail visibly without retry.
Core owns catalog admission, compiled schema semantics and installer trust; the
producer's workflow/tooling hashes remain diagnostics, not a rotation allow-list.

`pr-rc-cleanup.yml` uses one no-checkout implementation for close, daily reconciliation,
manual dispatch and post-publication retirement. It has only `actions:write` and
identifies its artifacts through the authenticated `pr-rc.yml` main run and exact
`pr-rc #<PR> <head12>` run-name, then records exact artifact IDs before deletion.
At most two current successful catalog-bearing generations remain live per PR.
Without `keep-run`, reconciliation also leaves eligible current-head in-flight
generations untouched; the producer handles its own post-publication retirement.
Close, missing label, changed head or three-day expiry retires catalog discovery
first; an owned pending run is cancelled and observed settled before payload cleanup.
A cancel HTTP 409 is already settled only when one identity-checked readback proves completion.
A fresh inventory catches late uploads, and each deletion requires authenticated
absence. Unknown ownership, incomplete inventories, unsettled cancellation or late
uploads fail visibly; retention is the backstop, not proof of physical reclamation.
Ordinary preparation artifacts, caches, releases and local installations are untouched.

The `pr-rc-selftest.yml` qualification is dispatch-only on main and installs
Linux x86_64 with an environment-only read token. Separate main-tooling jobs mutate
only the standing qualification PR; candidate code never receives write authority.
Its required `run` input binds the fixture to a successful main producer catalog,
matching live PR head and label epoch. Before baseline, preflight compares candidate
schemas with the published CLI alpha pointer/record/manifest and names both schema
versions when a candidate is ahead, requiring an alpha carrying it first. It checks receipt provenance and
bounded `NATIVE_UPGRADE_FAILED` refusals with exact per-stage messages,
unchanged application data and alpha return without a second producer dispatch.
An eligible active-candidate re-run must preserve the receipt, prefix and application data.
Mutation readbacks poll the PR object at most 20 times, three seconds apart.
The chain checks disabled and fresh-head new-epoch refusals before advancing the head
for stale and closed refusals. A fixture is retained only while the PR is open at its
captured head with rc-build present in the original label epoch; a failure before
label removal retains the five verified artifacts for a rerun until expiry. Once
consumed, cleanup records their exact-ID absence, preserving ordinary artifacts. Token-generated close events do not exercise the automatic close workflow.
Run before the captured artifacts expire, outside 04:41Z daily cleanup by ten minutes.
Only the standing same-repository PR2715 and its qualification branch may be mutated.

Focused controls in `test/tooling/pr-rc-coordinator.test.ts` cover catalog bytes,
final verification binding, bounded ZIP readback and exact-ID cleanup; workflow
controls pin trusted preparation and catalog-last ordering. Native preparation,
representative installs and the Core reader's protected-main trust seam remain
separate qualification evidence; source controls do not claim a live acceptance run.

## Packed verifier cleanup

Packed verifiers use bounded synchronous subprocesses and own their isolated process
groups. A terminated `spawnSync` result establishes direct-child termination. Cleanup
signals the owned group before temporary-state deletion. A teardown `EPERM` is tolerable
only after direct termination and a subsequent group probe reports `ESRCH`; a live or
unknown group or another signal error preserves the original failure. Never relax status,
signal, stream or deadline assertions. Negative fixtures own and clean their descendants;
this policy remains separate from the native sandbox's asynchronous cleanup protocol.

For `typescript/scripts/packed-command.mjs` changes run
`test/tooling/packed-command.test.ts` and `test/tooling/release-cut-live.test.ts` through
`vp test run --config vitest.config.ts`, then `pnpm check:tooling`. Keep the negative
controls, confirmed-absence proof and original subprocess deadlines.

## PR Agent attribution

Every PR body needs visible `Agent: <seat> <preset>` lines for its contributors,
or `Agent: ben` for human-only work. Seat is `[a-z0-9][a-z0-9-]*`; the parser and
approved presets are owned by `typescript/scripts/pr-agent-check.mjs`.

| Preset              | Model and effort         |
| ------------------- | ------------------------ |
| codex-sol-high      | GPT-6.1-Sol high         |
| codex-sol-med       | GPT-6.1-Sol medium       |
| codex-terra-xhigh   | GPT-6.1-Terra xhigh      |
| codex-terra-high    | GPT-6.1-Terra high       |
| codex-terra-med     | GPT-6.1-Terra medium     |
| codex-luna-med      | GPT-6-Luna medium        |
| codex-luna-low      | GPT-6-Luna low           |
| claude-opus-med     | Opus 5.5 medium          |
| claude-sonnet-high  | Sonnet 5.5 high          |
| claude-sonnet-xhigh | Sonnet 5.5 xhigh         |
| agy-hydrogen-med    | Gemini 4 Hydrogen medium |

New models may use `Agent: <seat> <provider> <model> <effort>` with three
`[A-Za-z0-9._-]+` value tokens. An unknown single preset or malformed claimed line
fails even beside a valid line. Fenced examples and HTML comments do not count;
replace the visible template placeholder. The provider co-author trailer stays.
Only the exact REST author `tmt-ci-bot[bot]` together with a `chore(main):` title
is exempt. The maintainer's account and other bots are not exempt.

Code quality reads the current PR body through REST, including on reruns. The
small Conventional PR title job also checks attribution on body edits; correcting
that feedback does not replace an earlier failed Code quality result, which needs
an authorized rerun. Merge-group checks also fail on invalid attribution or
unavailable evidence. No required-check name or workflow permission changes.

## PR commit emails

`Code quality` fails a pull request whose own commits (`base..head` from the event) carry an
author or committer address ending in `.local`, the hostname git guesses when no identity is
configured; squashing would otherwise add it to main as a `Co-authored-by` trailer. The
failure names each commit and the fix, `git rebase --exec 'git commit --amend --reset-author
--no-edit' <base>` followed by a lease-protected force push. The step runs first after tooling
setup, only on `pull_request` events (queued and merged commits are not judged), uses no REST
and fails closed when the event or range is unavailable. The owner is
`typescript/scripts/pr-commit-email-check.mjs`; existing green results stay until a PR's next push.

## Conventional PR titles

`typescript/scripts/pr-title-check.mjs` owns the exported `CONVENTIONAL_PR_TYPES` policy and
`type(scope)?: subject` syntax (optional nonempty scope and `!`). It is syntax feedback;
the cut planner owns release attribution.

- **Pull request: enforcing.** Both `Code quality` and the small `pr-title.yml` workflow read
  the current title through `gh api` (a rerun's event title may be stale) and changed paths
  from the event's `base...head`. Every PR title must follow the same approved syntax as
  queued squash subjects, including PRs confined to unreleased roots. Released-component
  attribution from `releasedComponentNamesOfPath` (owned roots plus declared consumers,
  without Cargo closure) is diagnostic only; it never exempts a title. Missing evidence fails closed.
  The separate read-only Node job runs on opened/edited/reopened/synchronize with independent
  concurrency, no dependency install or product build. Editing a title triggers that check;
  rerun `Code quality` if its previous title step failed. Full CI has no `edited` trigger.
- **Merge group: enforcing.** `Code quality` checks every pending cumulative squash subject
  after removing GitHub's final `(#PR)`, not only the queue tip or fresh REST title. Invalid
  titles and unavailable queue evidence fail the required job; PR/SHA/exact escaped title
  findings and expected syntax/types are retained in stdout and `GITHUB_STEP_SUMMARY`.
  Summary I/O cannot change the decision. Explicit `--report-only` retains the former
  observation command's zero exit on findings/unavailable evidence; required CI never uses it.

The planner is the fail-safe behind the gate: a non-conventional or capitalized top-level
subject on a released component's paths is releasable and listed under `Other changes`, never
dropped (#1643). Conventional `docs`, `chore`, `test` and similar types stay hidden.

Verify with
`pnpm exec vp test run --config vitest.config.ts test/tooling/pr-title-check.test.ts test/tooling/release-cut.test.ts`,
`pnpm check:tooling` and `actionlint .github/workflows/ci.yml .github/workflows/pr-title.yml`.

## Project release tracking

`project-release.mjs` owns delivery evidence separately from publication. Epic trackers
retain their owning lead's acceptance/dogfood gate and appear as skipped in the summary.

Each sweep executes trusted main tooling, exports current main once and reads its component
map and Go command dependencies. Full-history closing merges supply changed paths and containing-tag
ancestry, not historical attribution rules. Native release policy/version helpers own
product identities; notes, commit types and recency windows are not release evidence.
For unresolved issues, intersect the tags that contain every relevant closing merge for each
product. Query exact candidates in ascending version order until one is published. Tags fetched
after the checkout snapshot are considered on the next sweep. Publication is assumed to follow
version order per product, with tag-name order breaking publication-time ties. A contradiction
among the publications read during a sweep fails before writes. A recorded publication is final
under the repository's retention policy. A completed `Released` item needs no closing-PR or release
lookup. Partial records keep their published products and resolve the remaining ones. Only complete
product coverage permits `Released`; otherwise retain available
publication evidence and `Merged`. Private components await their consumers' releases.
Only never-shipped work or waits confined to parked products reconcile to `Done`, with
`ships with the first <product> release` for each parked wait. `release:false` alone never
proves that work needs no release; an absent status marker retains activation waits.
The map's `releaseStatus` is valid only with `release:false` (`never`: test support contained
in no release; `parked`: the private browser-addon demo). Private consumers cannot
name a never-shipped product. Browser-addon publication remains deferred by the v1 freeze
(#1056 / v1-later), with no release consumer. Released products require published containing tags;
[The component map](../../../../.github/components.json) assigns
`go/internal/tui` and `go/internal/tuicomponents` to Ops. For each declared
platform, `readGoTmtSources` checks the mapped commands with
`go list -deps -tags nativecompat`, including embedded inputs. A missing command
or a project package reported outside the module fails the check.
Pages lists the release input `go/scripts/build-colab.sh` in `go.files`
and the command package `./cmd/tmt-colab` in `go.commands`.

`neverShippedPaths` excludes only the declared roots from Project attribution.
The map parser checks ownership and rejects overlapping roots. Other changed
paths still count. These declarations do not change cuts, versions or CI
selection.
The parser still validates `generatedInputs` for historical maps. Update the
map and its proofs together when packaging changes.

Leave open issues, PR items, other repositories and project membership unchanged.
Recompute both owned fields for unresolved items, including stale status or malformed evidence. Complete
discovery and the dry-run plan precede bounded batched mutations and a Project readback.
Each mismatching issue reports expected and observed `Status` and `Released in` fields in
the log and step summary. A mismatch triggers one correction planned from that fresh
readback against the sweep's frozen delivery/publication evidence, with request budget
reserved before correction writes. A second mismatching readback fails the gate; there
is no polling or transport retry. Reopened, missing or newly epic issues fail before
correction writes. Dry runs do not write, read back or retry.
Correct false terminal status before replacing evidence; write valid release evidence before
promoting to `Released`. Partial writes converge on the next authoritative full sweep,
including recovery from built-in close/merge workflow writes. Runs serialize project-wide
but do not claim atomic exclusion of external writers. Discovery caps fail before writes,
never silently truncate. The daily sweep recovers missed dispatches and genuine smoke
failures without authorizing publication or a publishing-workflow replay.

`project-release.yml` sweeps closed issue items (except `epic`) of
[tmt-ninja project 1](https://github.com/orgs/tmt-ninja/projects/1) and owns `Status` and
`Released in` for them; it needs **Organization projects: read and write** on the release App
token (main-only `release` Environment) and no PAT. The daily cron is 04:23 UTC, and
`native-release.yml` dispatches a full sweep after publication read-back and
successful smoke. After changing component eligibility or production dependencies run
the cut, component-scope and workflow tests. Product attribution uses the command
closures from `readGoTmtSources` on the exported source ref. Historical Cargo
cuts still read their locked workspace metadata. Keep CI scope separate from release
attribution and avoid manual field edits during a live run.
Bounds per run:
200 GraphQL attempts, including at most 30 exact-release batches of 25 tags, 30 pages
per closing-PR batch, and 2,000 merged closing PRs. Project discovery derives its page
allowance from `totalCount` with two pages of headroom, up to 4,000 items. It checks
the remaining budget before page two. Every GraphQL read reports `rateLimit`, and
insufficient reserve aborts before any write. For
activation or a change, dry-run first and review the per-item table against the first live run:

```bash
gh api repos/tmt-ninja/tmt/actions/workflows/project-release.yml/dispatches --method POST --input - <<'JSON'
{"ref":"main","inputs":{"dry_run":"true"}}
JSON
# After reviewing the table, repeat with dry_run=false.
(cd typescript && corepack pnpm exec vp test run --config vitest.config.ts test/tooling/project-release.test.ts test/tooling/cargo-workspace.test.ts test/tooling/release-attribution.test.ts test/tooling/release-cut.test.ts test/tooling/ci-scope.test.ts test/tooling/release-workflow.test.ts test/tooling/release-publish.test.ts)
actionlint .github/workflows/project-release.yml .github/workflows/native-release.yml .github/workflows/native-release-bundle.yml .github/workflows/native-release-prepare.yml .github/workflows/release-rehearsal.yml .github/workflows/native-release-smoke.yml
```

## Merge queue metrics

Read-only REST evidence (no GraphQL) on queue throughput, group duration, enqueue latency and
per-job failures: `node typescript/scripts/merge-queue-metrics.mjs --repo tmt-ninja/tmt --since <UTC>
--until <UTC> [--boundary <UTC>] --cache <dir> --output <md> --json <json>`. Bounds are UTC, start
inclusive and end exclusive; `--boundary` compares cohorts, `--details` prints all cost rows,
`--offline` requires cached evidence. The default 500-request budget can be exhausted on windows
near 12 hours; narrow the window or pass `--max-requests N`. `--workflow FILE` defaults to `ci.yml`
and `--tag-pr N` (repeatable) marks
confounder PRs. Terminal job pages refresh once through complete acquisition before cache reuse;
unqualified offline pages cannot prove completion. API source SHA/tree stay separate from each
worker's checkout-log and immutable Git-tree proof; missing or ambiguous checkout evidence and
legacy source-only snapshots are excluded from same-tested-tree candidates. Failed workers acquire
bounded logs within the REST budget; a later success does only while a same-worker failure with a
proven tree is unpaired and the success reruns that run or carries that API head tree. The script and
report state their methodology limits. Verify with
`pnpm exec vp test run --config vitest.config.ts test/tooling/merge-queue-metrics.test.ts` from
`typescript/`.
