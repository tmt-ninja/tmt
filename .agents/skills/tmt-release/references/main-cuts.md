# Main release cuts

The [architecture](../../../../ARCHITECTURE.md#main-release-cuts) owns the release
model; this reference owns the cut/source tooling contract and procedures; the [release skill](../SKILL.md#main-cut-authorization)
owns authorization.

## Branch lines and versions

`main` is the active v5 line; `v4` is the maintenance line rooted at
`7056679dfa816a1acef8e7c978cf1733a578115b`. If remote `v4` is absent, create it
at that anchor only on an explicit maintenance-line request, then verify the
remote ref. Before branch mutations verify remote refs and ancestry; never
force-push or repoint a long-lived line. Keep v4 fixes on that line unless an
explicitly scoped backport is requested. Use its available checks and record
coverage gaps rather than requiring contexts that branch cannot produce.

The CLI reads the version injected into the Go binary by the release workflow.
Development builds read `go/VERSION`, the Go CLI's only version source, and a `cli`
injection edits only that file. Keep metadata, packaged `tmt --version` and
public guidance consistent.
The embedded native skill has no separate plugin version. The nested v5 TypeScript
package is private tooling; npm publishing or a download wrapper needs a separately
scoped distribution decision. Historical v4 publishing follows that branch's rules.

## Cut allocation

`release.yml` runs when a full main run ends green, on the hourly backup schedule (minute 17 UTC)
and on manual dispatch. A push starts no cut, because its commit is not verified yet; nor does a CI
run of another event, branch, repository or result. Under the serialized `release-cut` group, a cut
after a main run proceeds only when no admitted live cut started within the preceding 55 minutes. The gate reads
`release.yml` runs created within the preceding three hours through bounded,
paginated REST requests, so accumulated older history does not grow request cost.
Within that window, schedule and live owner dispatch runs count, as do main-run cuts with the successful
`Admit live release cut` step and deferred cuts at their actual admission time.
Dry dispatches and cadence-skipped runs do not count. A cancelled run
with a complete zero-job attempt never reached admission and does not count;
other missing or ambiguous job evidence still fails closed. Dispatch run names
record dry/live mode because the runs API does not expose dispatch inputs. A
recent legacy dispatch without mode evidence blocks admission until it ages out.
The current run and pending runs that have not started are excluded. API errors,
missing evidence or incomplete pagination fail the run closed with a clear
message; no draft or native dispatch follows. A recent live cut instead exits
successfully as `cadence`, reports the skip in the summary and skips cut work.
Only a successful cadence skip on main enqueues a deferred run. Its summary
links the run and the `release-cut-deferred-main` key. A second skip joins the
existing pending run with its original timer. The protected `release-deferred`
environment waits 55 minutes outside the cut lock, without holding a runner.
After the wait the run acquires `release-cut` and checks out live main once for
both tooling and source. It verifies the environment and the origin's exact
successful skip attempt, and independently checks 55 elapsed minutes.
A newer live admission supersedes it. Otherwise it verifies the checkout remains
on main's history and uses the usual allocation path, including the no-change exit. Missing protection or
incomplete history fails closed.
Schedule and owner dispatch keep their existing behavior and bypass the cadence.

An admitted run reads main HEAD and cuts the newest commit up to it that has its own green
[full main run](ci-selection.md#trusted-main-verification), also when HEAD is red, waiting or
unverified (#9238). Without one in reach the run ends without a change and says why; a product whose
newest cut is a later commit is `not-newer`. The run captures complete draft/tag allocation metadata,
the component map and Go dependencies at that cut. Inspect
its summary and `release-cut-plan` artifact for proposed tag, notes, linked SHAs,
cut and skip reason. Missing draft visibility, pagination or history is a
blocked plan. Allocation is serialized; inspect each tag-specific native pipeline
independently. Allocate only when the component has releasable commits after its
newest allocated ancestor cut (in flight or published). All drafts reserve their numbers.
A `verification-failed.json` draft allows a replacement even at the same SHA. A bundled
`publication-held.json` draft at commit, main, immutability, monotonic, page or upgrade
allows a replacement only at a strictly newer verified main commit, even if that commit
changed another product. Run every gate again on the new version. Pending channel, migration
and unknown gates wait for the owner. Never change or redispatch the held draft during a cut.
Notes, migrations and breaking authorization still cover
the newest published ancestor through the captured main commit. A packaged product may declare
`predecessor` as an exact registered retired or released product key (no self edges or cycles):
until its own first publication, it inherits the predecessor boundary and advances beyond every
allocation in both lines. Its own published history then takes over; `requiresCliSha` still gates
the first successor cut. Registry `retired: true` preserves old tag/archive identity but admits
no new cut, preparation or publication; retaining a retired map record requires `release: false`.
Immutable source readers preserve historical activation fields, while cut planning still excludes retired products.

For an owner-authorized explicit version, dispatch `release.yml` on main with
`product=cli|ops|remote|page`, `version=<canonical stable or alpha version>` and
`dry_run=true` first. Review the exact cut, notes, tag and native holds before the
owner chooses `dry_run=false`. Without a version, released alpha products advance
their current prerelease number. The draft starts tagless at the captured main
commit; native-release creates the immutable tag only after all publication gates.
A stable, breaking or held release still needs the owner's existing authorization.
Parked products and their first alphas require separately reviewed activation; this procedure activates none.

Keep the `release` Environment restricted to main. The cut job uses its scoped
workflow token for draft visibility, creation and native dispatch; it requires no
release-PR App token. Normal primary review, pinned-head checks and queue protection remain required.

The native build planner and host safety hook share a byte-oriented stdin reader
(#4443): 64 KiB reads, one UTF-8 decode at EOF, and a 90 s deadline for retrying
`EAGAIN` on non-blocking pipes. EOF ends input; other descriptor errors propagate
through each caller's existing error path. Planning uses the shared Node pin.

The persistent `release-version-injection.yml` check uses Linux on PRs and all three
native hosts on main pushes and scheduled runs. Callers provide pinned Node through
`setup-tooling`; the injection action uses that Node as provided. The proof checks the
source snapshot, archive plan, build manifest and extracted binary. Tagless
preparation uses the shared synthetic version and retains the same gates.
The injection matrix captures one verified selection per extension. If no published
CLI meets an extension's minimum, every host for that product fails with
`minimum-cli-unpublished`. Other products still run every selected host.
Git or API errors, invalid metadata and unknown products fail the shared capture.
Single-product preparation still requires its verified declaration before injection.
The CLI producer injects the selected version as Go linker metadata.
The TOML helper for historical cuts reads stdin through a temporary file
descriptor and logs each call’s input bytes and duration
([pipe-stall evidence](https://github.com/tmt-ninja/tmt/issues/1646#issuecomment-7899464189)).

Review `release-injection-<product>-<target>` artifacts and job summaries. No release
secrets or publication privileges enter PR jobs. The runtime producer transfers
the private TOML binary separately for ordinary tooling fixtures.

```bash
(cd go && go build -mod=readonly -trimpath -o bin/release-version ./cmd/release-version && go test -mod=readonly ./cmd/release-version)
(cd typescript && corepack pnpm exec vp test run --config vitest.config.ts test/tooling/release-mode.test.ts test/tooling/release-cut.test.ts test/tooling/release-cut-live.test.ts test/tooling/release-version-injection.test.ts test/tooling/ci-scope.test.ts test/tooling/release-workflow.test.ts test/tooling/repository-layout.test.ts)
(cd typescript && corepack pnpm check:tooling)
actionlint .github/workflows/release.yml .github/workflows/release-version-injection.yml .github/workflows/native-release.yml .github/workflows/native-release-bundle.yml .github/workflows/native-release-prepare.yml .github/workflows/release-rehearsal.yml .github/workflows/native-release-upgrade.yml
```

Historical notes comparisons in `test/fixtures/release-cut-history.json` are
immutable inputs from public REST releases and Git objects. They retain historical
release PR parent cuts for CLI alpha.44→45/45→46 and Squad alpha.12→13; production
never maps tags through those parents.

For authorized local proof, follow the shared-host build and disk rules.
Only historical Cargo cuts need one Cargo target and the reviewed tooling
checkout’s `go/bin/release-version` helper. Build it before preparation.
Its 60-second timeout, signals and nonzero exits fail the source gate.

Run `release-version-injection.mjs prepare <checkout> <snapshot-outside-checkout>
<product> <tag>`. An empty tag selects the shared non-publishing preparation version.
For a changed historical Cargo version,
prove stale-lock rejection with full `cargo metadata --offline --locked` before
`cargo update --offline --workspace`. Never rewrite an already-versioned lock.
`--no-deps` is for discovery only. Run `verify <checkout> <snapshot>` for every
product. After assembly, `manifests <checkout> <snapshot> <plan.json> <build.json>`
checks the metadata. After
archive extraction, `artifact <checkout> <snapshot> <plan.json> <build.json>
<binary>` additionally checks the binary. Herdr reports its compiled version through
`__tmt-driver 1 capabilities`; the other products retain their `--version` query.
Both routes require exact tag/plan/build/binary equality. Recheck `verify` after each stage.
Keep the checkout at its captured cut. Never broaden the allowed diff after failure.

## Remote and Pages products

Pages continues the retired `tmt-colab-v*` line as `tmt-page-v*`. Published tags, records,
signatures and archives keep their original identity. Main keeps `0.1.0-dev`. The component map
owns the supporting CLI registration (`requiresCliSha`) for each product. Remote
has its own `bootstrapSha` and `initialVersion`. Pages inherits the predecessor's
number and history boundary and has no bootstrap version. Its first proof needs
the signed predecessor, a published CLI from before the registration to install it
and a published CLI containing the registration to drive the candidate. Missing or older supporting releases produce a
non-failing blocked row with a clear reason and no product draft; CLI and Ops
cuts continue independently. The hourly minute-17 cut allocates both products
automatically once a supporting CLI is published; retain its public-smoke
acceptance before product publication. No manual dispatch is needed.

Use the same three-host archive, installation, upgrade and public-smoke gates as
other extensions. The first Pages proof uses the last published predecessor. Later
cuts use the newest lower published Pages version. Both remain prereleases
with `latest=false`. Remote archives carry its executable and the three shared
files, with embedded pairing HTML, SDK and wordlist. Pages carries its executable
and the same files, embedding the frozen Vite app and its used client code.
The builder requires an absolute `TMT_COLAB_APP_DIR`, keeps it through compilation
and appends frontend notices. The final Pages verifier installs `@tmt/colab-app`
dependencies with the pinned pnpm, frozen lockfile and disabled lifecycle scripts
in the tooling checkout, then builds and moves the complete `dist` outside that
checkout for independent byte comparison. Public smoke uses its installed CLI and
proves representative assets, notices and foreground cleanup. Tiny fixture assets
prove verifier sensitivity rather than actual product delivery. Cleanup requires direct
child close, drained stdio and confirmed process-group absence before deleting state;
unconfirmed absence retains it. Accepted fixture HTTP sockets use blocking I/O with
bounded read/write timeouts, including Darwin. Only Pages loads the app proof,
keeping the minimal CLI verifier image independent. Preserve complete readiness JSON
publication and fixture-owned GitHub output/summary destinations.

For wiring changes, build the nativecompat Go CLI and the Go helper above.
Stage the Go Herdr driver at `rust/target/debug/tmt-driver-herdr` as in CI and
build the [Pages verifier peer](installation-fixtures.md#process-fixture-builds). Then run:

```sh
(cd typescript && corepack pnpm@10.33.0 exec vp test run --config vitest.config.ts test/tooling/native-release-policy.test.ts test/tooling/release-cut.test.ts test/tooling/release-cut-live.test.ts test/tooling/release-version-injection.test.ts test/tooling/project-release.test.ts test/tooling/native-artifact-stdout.test.ts test/tooling/native-artifact-policy.test.ts test/tooling/native-runtime-proof.test.ts test/tooling/colab-runtime-proof.test.ts test/tooling/native-cargo.test.ts test/tooling/plan-release-builds.test.ts test/tooling/verify-public-install.test.ts test/tooling/release-workflow.test.ts)
(cd typescript && corepack pnpm@10.33.0 --filter @tmt/colab-app --fail-if-no-match build)
(cd typescript && corepack pnpm@10.33.0 check:tooling)
sh -n scripts/build-native-artifact.sh
sh -n scripts/native-cargo.sh
```

For an actual Pages archive, pass an independent expected app directory:

```sh
node typescript/scripts/verify-native-artifact.mjs --product page \
  --manifest /absolute/page-manifest.json \
  --archive /absolute/tmt-page-aarch64-apple-darwin.tar.gz \
  --target aarch64-apple-darwin --app-dir /absolute/expected-page-app \
  --skills extensions/tmt-page/skills --version-state /absolute/release-version-state.json \
  --notices /absolute/combined-notices.txt --license LICENSE
```

Run the actionlint and injection checks above for workflow changes. Reserve the
shared host's heavy slot before a local release archive build; fixture proofs do
not authorize Docker, release dispatch, publication or hosted deployment.

## Cut and source tooling

`release-cut.mjs` is the pure planner; `release-cut-live.mjs` owns bounded REST
catalog acquisition, draft creation and native dispatch. Capture main and one
consistent complete catalogue once, export the tracked tree, fetch its locked Go
modules, then read the map and Go import closure at that cut. The workflow's single-flight `release-cut` concurrency group serializes
allocators. One full initial plan is followed by current-product revalidation against
the captured view plus returned draft creations; the original proposal must match
exactly. Each history check reads tag names, object types and IDs together from Git.
Direct commit tags supply their own boundary SHA. Annotated tags and other objects
still require a verified commit peel, as do published tags absent from the listing.
No per-row catalogue read occurs. An exact-ID read still verifies each created draft's
persisted identity, target and body before dispatch. Incomplete metadata or history
fails closed. First releases need a map-owned reviewed bootstrap boundary and seed. Cut, injection and Project evidence share native policy's component-to-product mapping. Notes link exactly the releasable first-parent commits in the published
ancestor range through the shared component attribution (a non-conventional subject on a
released component is releasable under `Other changes`; see
[PR titles](native-release.md#conventional-pr-titles)); parser/renderer pins
are developer dependencies, not runtime owners.

An undisturbed P-page catalogue costs P+2 requests, plus one exact asset GET per pending
hold above its product's latest published version at a different SHA. Check the bundle,
tag and target before using its gate. These reads and the three catalogue attempts share
one request allowance and a 150-second reader deadline. The
first page freezes `min(180, max(60, 3*(P+2)))` calls; retries do not reset it.
The size allowance admits at most 100 pages (10,000 releases), but does not
promise they fit the time budget. The live caller also counts every catalogue
call against its normal-work limit; exhaustion never returns a partial view.
The live coordinator shares 180 requests / 360 seconds, reserving the last three
reads / 30 seconds for dispatch reconciliation (normal work stops at 177 calls /
330 seconds). MEASURED in #4098: 67 seconds to the first draft, then 29/28/28/27
seconds between drafts; total step wall 181 seconds. MODELED six-row provision:
67 + 5×5.6 for the verified-main reads, earlier-run lookup, browser dispatch and readback + 6×28 = 263 seconds, plus 67 seconds margin and 30 seconds read-back reserve.
These are sizing inputs, not measured planner time or a demonstrated speedup.
Structured stderr lines report command/phase durations and every row outcome; no
wall-time saving is claimed until a real cut emits those timings. Create and
dispatch are never retried inside the cut. An empty or invalid answer to the draft
POST means unknown: the cut reads that exact tag once through the shared reader and continues with
the draft only when its tag, target and body match; with no draft, or a failed read, the row is
`failed` and the next cut decides. After the Pages dispatch POST, up to eight GETs of the returned run ID
within 15 seconds allow the title and other identity fields to settle. The
[Pages gate](#publication-gates-and-recovery) binds the captured cut even if
main advances during dispatch. A native dispatch transport timeout, HTTP
5xx or unreadable answer remains uncertain: bounded GETs must prove the unchanged exact draft and
exactly one native workflow-dispatch run on main for that tag created between
the POST start floored to the second and the run read; creation may finish after
the client aborts, and GitHub timestamps have whole-second precision. Reconciled
uncertainty records the run ID and exits zero; missing, ambiguous, truncated or
changed evidence exits nonzero for owner-authorized recovery, preserving the
draft. The shared three-read reserve covers one full reconciliation (draft and
run listing) plus one read; after those two reads, a second uncertain dispatch
stays unreconciled and exits nonzero.
**File the allocation-index work before the catalogue reaches 5,800 releases: above it, three
complete cut reads exceed the 180-call budget, and above 10,000 (100 pages) the cut reader fails.**
The extension listing (`ghApi().listReleases`) allows 60 seconds per attempt, about 6,300 releases
at the measured page rate, and 64 MiB of output.
No recent-window truncation is safe yet: old held/tagless drafts still reserve
versions. A future early-terminating scan must prove equivalence for allocated
ancestor selection, including non-main cuts and failed drafts, or use a reviewed index.

Plan, Check, attachment, signing, failure and hold markers, the final gate decision
and the publish guard resolve only the requested tag's database ID
through GraphQL, because the REST tag endpoint excludes tagless drafts, then GET
that ID through REST. The shared reader checks identity/tag and record shape, rejects
GraphQL errors, and bounds all exact discovery/reads to 60 requests / 90 seconds.
Missing, inaccessible or changed evidence never becomes a partial catalogue or a
publication permission. Attachment and signing re-resolve the draft after uploads
and compare its ID and target commit before accepting stored digests. Early publication
history gates, CLI latest convergence and upgrade-history discovery still read full history.

Check and Sign and publish use a depth-one tooling checkout for CLI, Herdr and
extension cuts at the workflow SHA. Older extension drafts retain full Git history
so both steps can read the cut tree. Frozen CLI ancestry is verified through REST.

`cargo-workspace.mjs::readCargoWorkspace(root, {runner})` owns offline locked
format-version-1 metadata acquisition, with no Git logic or handwritten manifest
parser. It exposes resolved versions, manifest paths/directories, binary targets,
dist metadata and normal/build/dev workspace edges with cycle-safe closure.
Only historical cuts with Cargo inputs need this reader. Its `--quiet` invocation
suppresses informational package-cache lock waits.
Command failures and unexpected diagnostics still reject incomplete evidence.
The private Infra command `go/cmd/release-version` owns TOML parsing and
format-preserving version edits with `go-toml/v2`. It is neither
published nor distributed, and no product may depend on it in any dependency
kind. Runtime fixture producers transfer it separately.

[`release-version-injection.mjs`](../../../../typescript/scripts/release-version-injection.mjs)
captures tracked hashes. Only the selected Go version file may change. Use
`go/VERSION` for CLI, `go/cmd/tmt-driver-herdr/VERSION` for Herdr and
`go/internal/<package>/VERSION` for `ops`, `digestcmd`, `remotecmd` and `pagecmd`.
Historical Cargo snapshots allow only the selected manifest version and implied
local lock entries. Already-versioned reruns require byte-identical inputs.
Build, assembly, archive and upgrade proofs recheck the contract, including CLI
adapter acceptance. Plan, build manifest and extracted binary must agree.
Preparation uses the [fixture reference's non-publishing
synthetic version](installation-fixtures.md#synthetic-preparation-version) and keeps the same source/artifact/installation gates.

## Alpha release retention

Ben decided that alpha releases are kept for one week (#3663). `release-retention.mjs plan`
freezes one UTC cutoff (default now minus seven days) and plans deletion of release records
and assets only for published alpha versions published before it; tags are never deleted,
because they keep reserving their versions. It keeps every draft (live, held, failed), every
non-alpha release, each product's newest publication, the repository's newest publication,
the CLI upgrade support floor and every boundary that `releaseCutHistory`, `resolveDeclaration`,
frozen `tmt-release-cli` markers, component `uses` and the drafts' `selectPrevious` read, for
main and for each draft's captured commit. Every selector must return the same result after the
deletions, with all tags kept. Before planning from the live catalogue, fetch missing published
product tags once by exact ref and verify each fetched ref against GitHub. A mismatch refuses
the plan. File-based catalogue replay uses only local tags. An unknown product, duplicate row, malformed marker, missing tag,
unresolved reference or incomplete catalogue refuses the whole plan with zero deletions.
The reviewed exceptions are the prefixes in the module's kept list: `tmt-office-v` (retired in #3003) is kept as `retired-product`, and `go-v` (the separate tmt-go prerelease channel, #6938) as `separate-channel`; neither is ever a candidate.

Only the dry run exists: `release-retention.yml` (daily, main only, `contents: read`) uploads
the `release-retention-plan` artifact. That token cannot list drafts, so its plan is
`advisory`; only a plan read with draft-visible credentials (`--draft-visibility trusted`)
can be reviewed for live mode. Live deletion is a later change, after Infra reviews a trusted
list. Once it runs, an alpha older than one week can no longer be installed by its exact
version; `tmt upgrade --channel alpha` is unaffected, since the newest publications are kept.

```sh
node typescript/scripts/release-retention.mjs plan --draft-visibility trusted [--cutoff <iso>] [--cut <sha>] [--catalogue <file>]
```

## Native pipeline selection

`native-release.yml` selects one exact allocated tag with `prepare` off and
`tag=<tag>`. Its pipeline concurrency group includes that tag. A tagless `prepare`
run builds the selected main commit without a draft and publishes nothing.

Plan resolves one tag through the shared exact reader. Only an explicit absent identity for
a newly allocated tag triggers up to five rechecks at three-second intervals within the
reader’s 90-second budget. Recovery dispatches read once. Read errors fail immediately.
A persistent allocation miss fails the run and records the failure marker only after an
independent exact read confirms an unbundled draft.
The failed allocation still reserves its version and no longer covers its
commits in later cuts.

The draft's `release-publication.json` marks a complete bundle: archives, the final
manifest and CLI installers are uploaded first, their digests compared with local
bytes, then `tmt-release-record.json` uploaded and read back before the marker is
uploaded last after every final verifier passes. A draft
with `verification-failed.json` stays unpublished. After diagnosis, an agent may
dispatch that exact tag with `retry=<tag>` and `prepare` off. A cancelled run
records no failure marker; a dispatch of the same tag retries it.
A failed draft never holds later allocations or another tag's pipeline.

## Publication gates and recovery

Before dry or live preflight, `release-tag-refs.mjs` reconciles the captured published
metadata with local tags: batch-check, one exact-ref fetch of validated missing tags
from `origin` (30 s), then revalidate. It never forces or discovers unrelated tags.
Unresolved/non-commit refs or changed existing commits fail closed; the catalogue is
not reread and no publication, ancestry or migration gate is skipped.

Once a draft's bundle is attached, the run evaluates the publication gates in order:
`channel` (the version is an alpha, `X.Y.Z-alpha.N`; a stable version or any other pre-release
label such as `beta` or `rc` is held, and releasing that hold is refused: the owner publishes it
by hand), `commit` (the release's commit is on `main` and the pull request that produced it passed
`Code quality`, `Unit tests`, `Docker E2E` and `Native package matrix`, with
scope-unselected `Unit tests` skips admitted only by the [CI aggregate proof](ci-selection.md)), `main` (the release commit's own
[full main run](ci-selection.md#trusted-main-verification) finished green; a rehearsal only reports it),
`immutability` (the
repository's newest published release is immutable, which shows that the setting was on; the
workflow token cannot read the setting itself), `monotonic` (an alpha has a unique unpublished tag and version; stable
publication remains newer than every published release of its product), `migration` (no commit of the release carries `!` or a
`BREAKING CHANGE:` footer; outside the alpha channel the component's migration list, named in
`.github/components.json`, also has no more entries than at the product's last published
release, while an alpha publishes new entries and the gate's summary only reports them),
`page` (the newest pinned run for the draft and any newer red
[full run of main](ci-selection.md#batch-runs-on-main) must clear this product) and
`upgrade` (three-host installation and real-archive acceptance, including CLI adapter
state migration under #575; only a new product without a predecessor has no upgrade source).

Both browser decisions require attempt one or two. A green cut needs every
[required job](ci-selection.md#advisory-browser-selection) present once and successful.
Only failed acceptance shards with complete, named cases can narrow a hold. Require
Playwright status `failed` and one error located in the case's own file. For a harness
helper the worker requires the stack to match the throw site, name only that spec
and show its caller inside the world scenario. It records the first spec frame.
A locator wait may print a timeout. A `timedOut` test, interrupted run, setup or cleanup
failure, or ambiguous helper stack holds every product. The decision gives the first
reason it refused an exemption in fixed words. Raw errors and stacks stay private.
[The file map](../../../../typescript/scripts/publication-colab.mjs) assigns the whole spec
to Pages and normally Remote. Add CLI only where the file uniquely proves a contract
across programs. Review every case when changing an entry. All failed cases count.
A CLI defect visible only outside that short list can leave CLI eligible.
The share service runs in the separate native served job, which holds every product.
Judge a later red from its own evidence. Other failures, timeout, cancellation of a
required job, missing or unknown evidence and unmapped specs hold every product.

For a failed shard, trusted tooling verifies the attempt's job steps, the run's exact
artifact ID, size and digest, then reads only the tested head and public outcomes from
the bounded ZIP with isolated Python 3. It checks the cut SHA separately from the
workflow SHA, run, attempt, shard, file set and Playwright counts. Old reports without
these bindings cannot narrow a hold. No code from an archive runs.
A live cut with proposed products dispatches one shared Linux browser run on main
before drafting; a cut without component specs reuses a
running or green (attempt one or two) full run of its commit instead. Both returned-ID readback and publication require the exact
`Pages pinned release cut <draft SHA>` title, workflow path, dispatch event and main
branch. The run's `head_sha` identifies the workflow revision. When it differs,
the workflow verifies that the cut is its ancestor. Every release build and test
checks out `release_cut` and verifies HEAD before using it. Publication searches
the latest 100 main dispatches and fails closed without matching evidence.
Early and dry migration checks load the release-cut parser from the frozen workspace.
Decide uses pinned Node and checked-in scripts without a workspace install.
Upgrade proof overlaps the browser run. Decide always reads the Pages verdict, even
after a long upgrade. Only pending waits are bounded to 30 minutes from early-gate
completion. Pending evidence at the deadline holds the draft.
Rehearsals only report that lookup. A failed gate does
not make the draft a failed build. The draft gets `publication-held.json` (`tag`, `sha`,
`gate`, `reason`, `runUrl`, `recordedAt`), and later runs list it as held and leave it alone.
The jobs that evaluate the gates hold the write token, so they run `main`'s code and only read
the release commit's data through git and the API. To release a hold once its cause is dealt
with, publish the draft by hand as below, or dispatch `native-release.yml` on `main` with the
product, `prepare` off and `hold` set to the tag: the run evaluates the gates again without
the one gate the marker names (never another, and never `channel`), removes the marker when
they pass and then publishes the draft as below.

A `rerun=<tag>` dispatch on main with `prepare` off instead re-proves
all gates, including the gate named in `publication-held.json`; it skips none. `retry`,
`hold` and `rerun` are mutually exclusive. The selected tag must be a bundled, held
product draft with a commit target. The gates validate the marker's tag, SHA and known
gate, and finish refuses a changed gate. Any failed gate leaves the original marker
unchanged; only after all gates pass is it removed, followed by normal publication,
attestation and public-install smoke checks. The
[release skill](../SKILL.md#automated-alpha-publication) owns rerun authorization.

For a complete draft held at `commit` because a docs-only or scoped-component PR
intentionally skipped `Unit tests`, merge the reviewed gate repair first. Leave the
draft, captured commit, bundle and hold marker unchanged. Then use `rerun=<tag>` on
main with `prepare` off and its product to re-prove every gate using repaired main tooling. Do not use `hold` to
bypass the commit gate, recut the version, rebuild or replace assets. A failed
rerun preserves the original marker; successful recovery performs the normal
upgrade, publication readback and public-install smoke proofs.

For commit-gate tooling changes, run from `typescript/`:

```sh
CARGO_TARGET_DIR=<worktree-target> corepack pnpm exec vp test run --config vitest.config.ts test/tooling/publication-gates.test.ts test/tooling/publication-gates-script.test.ts test/tooling/ci-scope.test.ts test/tooling/release-workflow.test.ts test/tooling/guide-budget.test.ts
corepack pnpm check:tooling
```

Build `go/bin/release-version` as shown above for the
source-gate fixtures. These tests exercise scope-skip evidence and durable hold
markers without dispatching a release workflow; they grant no recovery authorization.

For release parsing, publication gates and native verification, scope the frozen,
script-disabled pnpm install to the `tmt` tooling package with `--fail-if-no-match`.
Keep the full workspace install in source checkouts at a different SHA and in
Pages’ final verification checkout for its independent app build.

Within one upgrade fetch, targets sharing a digest-bearing GitHub asset get separate
copies from one download. Each copy is checked against the recorded digest during
staging and the proof checks staged bytes again on its matching host.

Rerun uses the main commit selected by the dispatch for Node verifier scripts and
their locked dependencies. Archives, manifest, version and digests come from the
draft. Expected CLI skill bytes, migration counts and the applicable
archive acceptance fixtures come from a separate checkout of its release SHA (`release-source`).
The read-only proof uses the release source's pinned toolchain and dependencies
for source-specific checks. Node verifier scripts come from the dispatch checkout.
Every checkout-dependent stage applies the reviewed version injection and verifies
the version-only source/lock contract before using candidate bytes. Ordinary
upgrade proof retains release-commit tooling. This separates repaired tooling
from the unchanged candidate under test without rebuilding or replacing its assets.

## Publication readback and public smoke

When every gate passes, the `publish` job publishes the draft. `release-publish.mjs publish`
reads the draft again and refuses unless its version is an alpha, its component is released
(`release: false` in `.github/components.json` disables release for a component: the cut planner creates nothing
for it and the native planner leaves its drafts alone and this command refuses them, so a draft that
predates the flag cannot publish), and it carries the bundle and neither
`publication-held.json` nor `verification-failed.json`; then publication applies the bundle's `release-publication.json` flags. Both flags
are explicit because draft flags are not publication policy. CLI alphas are normal
releases (`prerelease=false`), initially published with `latest=false`. Bounded
read/correct/readback rounds converge latest to the highest published CLI version;
a stale publisher corrects again to the current maximum, and disagreement after
the bound fails visibly. Extensions and drivers remain prereleases with
`latest=false`. Managed alpha discovery must choose the highest eligible version. The `published` job
then reads the release back: it is public and `immutable: true`, its flags are the policy's (a
CLI latest names the highest published CLI version, an extension release never is), its tag is on
the release commit, it carries `release-publication.json`, and GitHub's attestation verifies
(`gh release verify`, and `gh release verify-asset` for every asset downloaded from the
published release). Only the exact missing-attestation lookup for the requested tag is retried: release
and asset lookups share at most seven 15-second waits and a 300-second extra-time allowance, reserving
the full existing lookup bound before each retry. Earlier errors and admitted delays go to stderr;
other verification failures fail immediately. Immutable/latest reads retain their own bounded waits.
A failed check opens an issue and fails the run; nothing is
rolled back, because a published release is immutable and a repair needs a new reviewed
version. Convergence listings keep the shared three-attempt acquisition owner; latest
reads retry HTTP 5xx at most three times with 1/2 s backoff. A correction 5xx spends one
of the existing three convergence rounds and re-reads published versions and the latest
pointer before another write, so an uncertain PATCH is not blindly replayed with a stale
tag. Persistent failures remain loud; publication itself is never repeated or rolled back. A `smoke` job then installs the published release as a user does
(`.github/workflows/native-release-smoke.yml`, also run by hand with `product` and `tag`, for
the newest published CLI/extension release or an exact published driver tag: CLI and
extension acquisition uses current public entry points, while a driver uses its versioned
archive URLs. A failed run reports on the issue like any other). On the three hosts of the upgrade proof, in an isolated home, state directory
and prefix, the highest CLI alpha goes through the public
`releases/latest/download/install.sh`; an older independent cut uses its versioned
installer: the installer names the tag's version, the installed `tmt`
is the one PATH selects and reports that version, the installed shared skills are the tag's
`skills/*` (same names, same `SKILL.md`), and `tmt upgrade --channel alpha --to <version> --json`
verifies the exact published version. Adding its pin may report changed; an existing pin may report
unchanged. An extension alpha uses the newest published CLI's `tmt extension install <extension>
--yes --json --channel alpha --to <version> --prefix P` into a separate prefix. The exact release
record selects the published cut without a channel pointer, including a product's first release.
Product and version must match that cut exactly; a newer alpha stays red. The extension list and
Pages app proof use that exact version, and no CLI link may appear. Other product/version and
installation failures stay red.
A Herdr driver alpha downloads its exact tag’s
`dist-manifest.json` and matching standalone archive through public versioned URLs,
checks the bounded manifest, digest and inventory, verifies the bootstrapped CLI with
`upgrade --channel alpha --to <cliVersion> --json`, then uses its supported `driver install <extracted-path> --yes --json` and `driver ls` surfaces
to verify capabilities and durable approval. Named released-driver acquisition belongs to #1084.
The tag is checked out only so its skills can be read; none of its code runs.
The shared `.github/actions/public-install-smoke` action supplies the workflow's
`contents: read` `GITHUB_TOKEN` only through the verifier's process environment.
The verifier forwards it to the shell bootstrap and native acquisition commands,
never argv, disk, inspection commands or asset fetches. Redact output and verify
isolated installed state contains no credential. The native HTTPS client sends it
only to `api.github.com`, rebuilding authorization per redirect hop; public bootstrap
and archive downloads remain unauthenticated. Native bounded HTTPS retries are unchanged.

The CLI latest-installer read retries only an older alpha than the highest just-published
tag, every 15 seconds until a 5-minute deadline (GitHub's latest pointer can lag publication by
minutes, #1745), and the check's result reports the lag; lag past the deadline fails, while malformed versions and download errors fail immediately. A newer valid
alpha selects the candidate's versioned installer for its exact installation proof. Install jobs have a 25-minute bound and
read-only contents permissions; a separate issue writer reports failures with all three
host artifacts. Exhausted rate limits fail smoke; there is no deferred rate-limit retry
workflow. Use PR-only three-host proof against published releases for tooling changes,
never a publishing dispatch. Historical anonymous rate-limit issues remain visible
to the release monitor and are not automatically closed.

## Manual publication readback

After an owner-authorized manual publication, use the pipeline's readback command
with an empty download directory outside the checkout:

```bash
node typescript/scripts/release-publish.mjs verify --product <product> --tag <tag> --directory <empty-directory>
```

The full verifier requires `tmt-release-record.json`; pre-record tags fail distinctly,
and historical bootstrap needs separate owner-authorized verification without mutating
old assets.

The top-level `release-index` job in `native-release.yml` uses the release
environment: reusable workflows cannot read its App secrets. After the bundle,
smoke and Project reconcile dispatch succeed, it re-verifies into its own download
directory, then obtains the Release App token and advances the protected pointer
from those same bytes. It uses at most five non-force attempts for concurrent
product writes. A failed index job leaves the release published and the overall
run red; when index alone fails, owner-authorized failed-job recovery reruns only it;
lower/equal-identical versions are no-ops. An ambiguous readback is reported,
without claiming rollback of a possibly completed pointer write.

Historical bootstrap is a separate owner-authorized execution. First review
`release-publish.mjs backfill-inventory --product <product> --channel <alpha|stable>`.
Then run `backfill` with that exact `--tag`, `--release-id`, `--source-sha`, channel,
product and an empty `--directory` outside the checkout. It reuses the historical
immutable/tag/attestation/digest gates and writes a branch record and pointer,
never old release assets. The writer requires an owner-initialized `release-index`
branch protected so that only the Release App can advance it, without force push
or deletion, and runs only from the main-only release environment.

It verifies public immutable state, the exact tag commit, product flags, latest
CLI selection, the completeness marker, release attestation and every downloaded
asset's attestation. A failed readback needs diagnosis; never republish immutable
assets or move a public tag.

See [packed-verifier cleanup](native-release.md#packed-verifier-cleanup) and
[Project release tracking](native-release.md#project-release-tracking).
