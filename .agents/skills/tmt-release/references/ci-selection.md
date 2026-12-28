# CI selection and workers

The [component-map contract](../../../../ARCHITECTURE.md#ci-selection-and-worker-model)
keeps path ownership, CI selection and release attribution distinct. Read
`typescript/scripts/ci-scope.mjs`, `.github/components.json` and the affected
workflow before changing selection or a gate. Required checks remain `Code quality`,
`Unit tests`, `Docker E2E` and `Native package matrix`; selected missing, failed,
cancelled or unexpectedly skipped jobs fail closed. Never accept empty test discovery.
The publication commit gate accepts scope-skipped `Unit tests` only with the latest
successful `Native package matrix` from the same GitHub Actions suite, completed
no earlier than that skip; the aggregate validates its selection. The other required
contexts must succeed. Held-draft recovery belongs to
[main cuts](main-cuts.md#publication-gates-and-recovery).

Code quality checks local relative-link targets in tracked Markdown outside `site/`,
excluding fences, inline code and HTML comments; it does not fetch URLs or validate anchors.

## Core workflow

[`ci.yml`](../../../../.github/workflows/ci.yml) gates pull requests and merge groups.
Its required Unit tests job enforces the selected Go checks, ordinary tests
(including `go/internal/archtest`) and race coverage. Full scope includes build
and vet. [`go.yml`](../../../../.github/workflows/go.yml) runs on manual dispatch,
nightly and on pushes to `poc/go` that change `go/**` or that workflow.
Process and archive jobs select the nativecompat Go command explicitly.
Cargo remains for historical release fixtures and independent peers built from pinned source.
Every workflow and composite action sets up Go through
[`setup-go-toolchain`](../../../../.github/actions/setup-go-toolchain/action.yml). It installs
the exact `toolchain` line of the named go.mod, which owns the version, on every runner image
(#8028). `go-toolchain-pin.test.ts` rejects a direct `actions/setup-go`.

The Go setup, `setup-tooling` and the direct Node.js setups in `ci.yml` first run
[`fill-tool-cache`](../../../../.github/actions/fill-tool-cache/action.yml), which fetches the
pinned release by digest, so the stock setup actions download nothing; their downloader can hang
a step until the job limit (#8185). A failing fetch ends within 210 s, or within 4 minutes while
GitHub rate-limits a release download (429, or 403 with rate-limit evidence; #8554); `download.sh` beside
[`fetch-pinned-archive`](../../../../.github/actions/fetch-pinned-archive/action.yml) owns these
bounds. A version bump in a go.mod `toolchain` line or of the Node.js pin needs four new rows
there (Linux and macOS, x64 and arm64), copied from `hashes.sha256` of the matching
`actions/go-versions` or `actions/node-versions` release.
`fill-tool-cache.test.ts` fails while a row is missing.

[`hosted-test.yml`](../../../../.github/workflows/hosted-test.yml) is a member's manual route to
affected Go and tooling tests on a pushed head, through
[`scripts/hosted-test.sh`](../../../../scripts/hosted-test.sh). It takes at most one Linux job each,
or five for a Go selection with `internal/cli`: its `race-shards.py` parts and one for the rest. It
does not dispatch while PR CI or the merge queue waits for runners, and gates nothing.
Its selection reads the CI component map; unlike PR CI it narrows Go to changed packages and their
importers, so a green result is not merge evidence.

## Tooling workspace and component map

The `typescript` pnpm workspace owns private Node tooling/tests and one lockfile,
with parent-relative packages for the parked browser-addon shell, Remote client SDK,
and Pages browser/client packages. Packages resolve declared dependencies, never
root-hoisted tooling; browser specs reach the tooling SQLite oracle through
`typescript/test/support`. Go Core, extension and driver sources, root launchers, contracts and canonical
skills stay outside this boundary; extension contracts stay with their product.

Vite+ supplies one Vitest runner, aliased Vite core and bundled Oxfmt/Oxlint.
Packages retain their separate configs, plugins, formatter selections and warning
policies. `typescript/scripts/format-workspace.mjs` owns root code/docs selections;
`lint-config.mjs` owns shared lint rules. Compiler commands retain their owners;
site and release tooling stay outside this lockfile.

[`.github/components.json`](../../../../.github/components.json) is the one component map:
`owns`/`excludes` define path roots, `selectedBy` overrides ownership for scattered
files, and ordered rules select CI consumers independently. `release:false`
excludes a component from automatic cuts/publication. Only non-released components
may declare `releaseStatus:never` (never shipped) or `releaseStatus:parked`
(explicitly deferred); absence means awaiting activation. `releaseConsumers` names
packaged consumers of private components. Registration alone never authorizes activation.

`typescript/scripts/ci-scope.mjs` owns map validation, path ownership, conservative
CI selection and final gate validation. Its `releasedComponentsForPath` is the
shared release-attribution owner. For each product, `readGoTmtSources` reads the
Go command closure on every declared platform and includes listed build inputs.
The `closureOnly` root restricts Go attribution to these inputs. Historical
cuts can also require normal and build edges from locked Cargo metadata.
CI scope, ownership, binary consumption and version inheritance are separate contracts.

## Diff and scope selection

- PRs use the merge-base diff. Merge groups use the common ancestor of fetched
  `origin/main` and `merge_group.head_sha` through the queue head, covering every
  pending change; the event's `base_sha` is insufficient. Include deletions and
  both sides of renames.
- Selector jobs and the PR title job check out one commit, then `ci-scope.mjs fetch-history` adds every
  commit and tree of main and the selected commits, plus the older `ci.yml` and
  lockfile. Never replace it with a fixed depth: a cut graph can name an older merge
  base. A failed fetch is tried three times, as `actions/checkout` does, and then fails
  the job; a PR diff that cannot be read fails it too, and an unreadable merge-group
  diff selects everything. Selection runs with `GIT_NO_LAZY_FETCH` and counts a file
  it cannot read as changed.
- Repeat runs compares a pull request's merge commit with that commit's first parent, so its
  checkout holds two levels; a start by hand needs the merge base with main and the full history.
- Ordered component-map rules select native work. Shared, unknown or unreadable
  inputs retain full verification; prose without build/runtime consumers selects
  only Code quality on PRs. Selection covers every path, recording owner, rule, selection
  and map digest; summaries detail the first 100 paths and group the rest by rule/count.
- Scope is `ops` only when every native-selecting path is Ops-owned. It runs
  Go board and architecture checks, Unit tests, the runtime
  build, native process tests and scoped E2E. Shared, CLI-owned or unknown
  native inputs require full scope.
- Pages browser source/test/spec trees select Code quality, browser lanes and the gating
  `colab-chrome` job without the full native gate.
  Native chrome CSS, release-build inputs, entry/build/config, public assets,
  vectors, native skills and unknown inputs retain full verification. Unconditional
  app quality/build checks the renderer-style generator; browser selectors are independent.
- Pages `contracts/colab-v1.md` prose selects Code quality, whose app unit tests
  check shipped-skill error codes; native jobs do not read it. Contract vectors
  and unknown contract paths retain full scope.
- Remote pairing requires explicit passes for both interop directions.

The required `Unit tests` context collects three Vitest projects from two jobs. On a fresh
full, tooling, Ops or queue-release run with both jobs selected, Code quality leaves
`ci-scope`, `architecture`, `release-workflow`, `release-cut-live` and `browser-ui-boundary`
to Unit tests. With partial, reused or uncertain selection it runs all five itself.
Both jobs install the locked browser leaf before its import guard. Code quality always
runs the leaf's own checks and tests.
Retained tooling uses three Vitest workers on the four-vCPU CI runner to leave room for
child processes. Local runs keep two. The second job runs
`publication-gates-script` and `release-cut-live` with two Vitest workers, then installs zsh
and exercises onboarding against the downloaded Linux executable. All three projects use one
source-file inventory. The collector requires their successful results and a
SHA/run-bound report whose file/test/status identities exactly equal the declarations
captured before each module executes, including expanded parameterized cases and
declared skips. The reporter uses the ordinary test run, without a second collection pass. Skips are
reported separately from passed coverage. Run-scoped artifacts are overwritten by
reruns, so successful unchanged-head consumers can be reused.

On full native scope `Go checks` runs formatting, vet, builds, the
`nativecompat,trial` tests, script tests and the pre-merge standalone smoke. It also compiles the CLI upgrade adapter tests
with `nativecompat,releaseproof` without running them. Release proofs still run
them against real archives. PRs and merge groups test the shipped
nativecompat flavour. Main also tests standalone. For each flavour,
[`race-shards.py`](../../../../go/scripts/race-shards.py) assigns the full
goroutine owners from `concurrentPackages` and targeted CLI, storage, Remote and Pages
tests to one `Go race` job with CGO enabled. Four CLI and two remaining-package
shards run the complement with CGO disabled, including `internal/archtest`. The last shard
isolates the workspace budget tests at `-p 1`. For nativecompat the first
remaining-package shard then runs the tests in files with the build tag `colabshare`, which no released build has,
in two halves at once. The required Unit tests
gate checks both modes on full scope and on any change under `go/`, including
Ops and TUI changes that keep the narrow native inventory. Narrow non-Go changes
skip both modes.

For nativecompat, selection resolves the newest published, unheld Pages alpha (its predecessor until the first publication)
once per run (up to ten REST pages of 100). All Linux x64 `ordinary-rest-*` shards
use that tag for `TMT_COLAB_RELEASED_BINARY`. The pinned fetch action checks
`dist-manifest.json` against its release digest, then the musl archive against
the manifest, including on tag-and-digest cache hits. Only main saves entries.
An unavailable or incomplete release fails CI without falling back to an older alpha.

Linux `go.yml` dispatches default to `race: concurrent` with the same split and
nativecompat coverage for standalone skips and tag-only tests. To reproduce the
nightly race matrix from a pushed fix branch, run
`gh workflow run go.yml --ref "$(git branch --show-current)" -f race=full`.
This keeps ordinary dispatch checks and never files a scheduled failure report.
A dispatch also runs the opt-in
[performance baseline](../../tmt-e2e/references/performance-probes.md) in one Docker job. It runs no
other native, Docker E2E or Pages acceptance file; `ci.yml` and `page-browser.yml` own those.
At 02:37 UTC on main, the full race matrix includes the workspace budget pass
and two shards each for the page and pagecmd packages, three for serve. Each selected Pages
test in these packages runs with the page store both off and on. The collector
verifies the exact shard union and nativecompat complement. One round of
`BenchmarkPageStore` shows that it still runs, with no limit on its times; no
pull request runs it, but a dispatch does. A failed nightly
run opens or updates one issue.

Linux Go CI workers restore the module and build caches by OS, architecture
and the hash of `go/go.mod` and `go/go.sum`. On pushes to main, Go race saves
the test and check cache once a UTC day, and workers restore the newest dated
entry, so they recompile only what changed. Native process build seeds a separate
Linux x64 cache for its `-trimpath` builds and the x64 runtime build, on a miss.
Both save only after successful steps. PRs, merge groups and dispatches are read-only.
All builds still run and tests retain `-count=1` on a hit.

## Worker gates

Scoped Ops changes retain the Go Ops, TUI and architecture suites in the process build.
The build supplies Go executables to both shards. Go architecture tests cover leaf
dependencies, and Code quality compiles the portable CLI style package for WebAssembly.
Full/Ops scopes require every selected worker; `none` skips the aggregate. Invalid
scope, missing/extra results, failure or unexpected skips fail closed; names stay stable.

The [apt action](../../../../.github/actions/apt-install/action.yml) allows three
attempts for each network phase (60 s update, 120 s `--download-only`) with 10 s
termination grace and 5/10 s backoff. It then unpacks and configures from the
downloaded files (`--no-download`) in two 240 s attempts; before the second, it runs
`dpkg --configure -a`, so the retry starts from a repaired dpkg state. After the first
timeout of either network phase, only Azure is removed from the verified runner-image
mirror list for remaining attempts; unexpected layouts are logged and unchanged.
Before the first attempt, an `ubuntu.sources` file without entries is rewritten with
the signed archive and security sources for the running Ubuntu release (x64 only),
after its size and modification time are logged, and a `::warning::` names it. A
symlink, another architecture or an unknown release fails at once and names the file.
Go test and native process shards use the [archive cache](../../../../.github/actions/apt-install/cached/action.yml)
for `tmux zsh`. Only standalone Go shard `ordinary-cli-0` on a main push seeds the
shell key. Shell and Chromium archives use separate keys and directories, with the
same validation and bounded apt fallback. Native-process contracts retain a 20-minute
job limit and unchanged test deadlines.

`Native package matrix` checks process results directly. Its process step gates one `Native process build` and three `Native process
shard` jobs (#3836). The extension process build compiles its selected process fixtures once, and uploads the executables as one zstd tar; the shards download it
and never compile. `typescript/scripts/native-shards.mjs` splits the serial suite
with the `e2e-shards.mjs` algorithm and `typescript/scripts/native-shard-weights.json`;
a guard rejects a native test file in no shard or two. Full scope requires all four,
a scoped component that names native tests requires the build and shard 1 with the others
skipped, and anything else fails (`ci-scope.mjs gate-process`).

The process build also runs seconds-scale source runtime contracts for changed Remote
and Pages paths (#6052). Remote checks the built debug executable's help with the
archive proof's command expectations; Pages checks source skills with the same
reference collector and name validation as the archive proof. These checks do not
select additional packaging rehearsals or replace matching-host archive verification.

`Docker E2E` gates shards from `typescript/scripts/e2e-shards.mjs` and committed
`test/e2e/shard-weights.json`: full scope requires all three shards. CI sets
`TMT_E2E_ADAPTER_TESTS=0` on all three. The splitter reserves no time for
the disabled Go adapter tests. Component scope requires shard 1 when
`scopedChecks.e2eFiles` names files and none for
an explicit empty list (the harness would read it as every file). Without
native selection, no shards are required.
The `developer-tooling` rule names member tools outside every product build. A diff whose
only selected paths are its own gets native scope `tooling`: the Linux runtime builds, the
retained tooling and shell/release tests, and the Go architecture guard in the latter job,
which walks `scripts`, `typescript/scripts` and `.github`. No Go suite, E2E, process, packed
or Pages browser job runs. Beside a full-scope or unmapped path the scope stays full. A path
joins the rule only while `ci-scope.test.ts` finds no reader of it outside those jobs.

A component scope applies only when every native path it changes matches a map rule; an
unmapped path keeps full scope. Its required `scopedChecks.unitTests` keeps the Linux
runtime builds and Unit tests when true; a missing or non-boolean value rejects the map.
Vitest and the splitter discover identical retained files; the guard rejects zero
or double membership. Pinned Node runs the built-in-only wrapper on the host;
pnpm activation/frozen install belong to the image.

`Native package matrix` requires every selected native result. Its event-derived
`macos` flag is false for pull requests and merge groups, where the macOS build
and packed install smoke results must both be skipped (#2547). Linux stays
required. Each Linux architecture checks its executable on the host and Alpine
in one job. On full native scope, main pushes, weekly runs and dispatches build
and smoke-test one macOS target, `aarch64-apple-darwin`.
Main pushes also trigger a separate `release-rehearsal.yml` for selected products.
The rehearsal verifies upgrades on that Darwin target without blocking main verification.
`release-version-injection.yml` adds it on main pushes and daily runs (Linux only
on PRs). Release preparation proves all three targets before publication.
Fix macOS-only failures forward after merge. The [runtime smoke matrix](../../tmt-e2e/references/runtime-smoke-matrix.md)
owns installed-byte architecture admission.

`Code quality` verifies the private browser leaf with frozen, lifecycle-script-free
installation and nonempty filtered CSS-equality/type/lint/format/package checks.
Its import guard confines production to the leaf and excludes React from the static
entry. The component rule keeps full native scope; this is not product adoption
or broader advisory browser coverage. E2E and archive checks verify the CSS inputs at their expected Docker destinations.

`colab-power-cut` runs `go/scripts/power-cut.sh` on hosted Ubuntu 24.04 for changes to
the Pages store (`storage/spacestore`), `colab/page`, `colab/pageowner`, the script,
`go/go.mod`, `go/go.sum`, `.github/workflows/ci.yml` or `.github/actions/setup-go-toolchain/`.
Selection failure keeps the proof. Every admitted main push
runs it again. Native package matrix requires success when selected. Missing sudo or
`dm-log-writes` fails the job. Replay checks distinct disk states at flushes, FUA writes
and confirmation marks without sampling.

`colab-worker` builds the hosted share Worker and runs
[`go/scripts/colab-worker-suite.sh`](../../../../go/scripts/colab-worker-suite.sh) against it on
a `workerd` pinned by digest. The script then runs the Worker's own `smoke.mjs`, `comments.mjs`
and `sign-in.mjs`.
`colab_worker` selects the Worker, the Pages Go packages, the suite
and their build inputs. A skipped or missing case fails the script; selection failure keeps the
job. Every admitted main push runs it again, and Native package matrix requires success when
selected. The ordinary Go shards run only the local half of the same suite.

`colab-container` runs the [single-user container recovery proof](../../../../extensions/tmt-page/contracts/colab-v1.md#single-user-container)
on hosted Linux x64. `colab_container` selects the Dockerfile, build and recovery scripts,
the embedded app and skills, workspace and setup inputs, and the Go imports and embedded
files of tmt, Remote and Pages. An unreadable merge-group diff selects recovery.
Every admitted main push runs it again. Native package matrix requires success when
selected and a skip otherwise. The job uses pinned images and a disposable local
volume without publishing images.

`colab-chrome` runs `e2e/chrome.spec.ts` against the private guidance of the current Pages executable. `colab_chrome`
selects app-suite inputs, `ci.yml`, and the Go chrome build, asset and IPC inputs.
The job builds the app bundles and the executable that embeds them with `build-colab.sh` from the
commit under test, sets `COLAB_CHROME_REQUIRED=1` (a missing fixture fails, never skips)
and applies the complete-listed-case guard (`colab-native-spec-report.mjs`) with one worker
and no retries. `Native package matrix` requires it: selected means success, unselected
means skipped; no required name changes. It restores caches without saving, except
Chromium on main. Chromium-only CI jobs use `install-chromium-deps` for one pinned
package list. It installs offline on Ubuntu 24.04 and 26.04 from an exact main-written
archive cache keyed by Ubuntu version, runner image version, architecture and package
list, or uses bounded apt on a miss. Both save and restore limit archives to 32 MiB each
and 48 MiB combined.
Browser downloads stay separate.
The Pages three-engine safety net installs the pinned Playwright package union through
`apt-install` with Ubuntu-specific library names. Playwright downloads the three binaries separately.

`browser-ui` runs the design gallery's six computed-style audits and overlay motion checks
in Chromium, with seeded negative controls. It is one matrix job under one gate: three gallery
shards and two TUI docs shards (`test:tui-docs`), each within the 15-minute limit,
with fail-fast off. The TUI docs shards split its single spec file by case, each across
two Playwright workers. Each case has an isolated page and distinct capture paths. Gallery shard 3
runs every case in `docs-previews.spec.ts`, including the width sweeps, across two
Playwright workers. Shards 1 and 2 exclude that spec with the same pattern and split
the remaining gallery tests in two.
`browser_ui` selects `design/browser-ui/**`,
`design/tokens/**`, the Ops oracle and CLI theme the TUI docs read at build time, and the
closed CI/tooling/workspace inputs in `ci-scope.mjs`; a tooling
guard follows the gallery's local import graph and refuses inputs outside that selector.
A `ci.yml` change selects it only when the workflow header, the `browser-ui` or `changes` job, or a
YAML anchor they use differs between base and head; anything unreadable counts as a difference.
PR and merge-group diffs select it independently of native scope; main-full and weekly/manual
full runs also select it. Unrelated product-only changes and cache seeds do not. It uses the
same pinned Chromium cache and `install-chromium-deps` action as `colab-chrome`.
The existing `Native package matrix` requires selected success (unselected means skipped),
and complete-main includes it; no required-check name changes. Only synthetic gallery
failure traces are retained, one artifact per matrix entry, for seven days. The leaf remains developer tooling, with no
product or tmux fixture.

## Docker E2E selection

Within the native scope, `docker_e2e` is `false` only when every native path is a Go `_test.go`
file or an existing Go source in `go/cmd` or `go/internal` outside the packages the E2E image
builds. Embedded, deleted, module, test-data and unknown paths run it, and so does an unreadable
source list. The selector job has no Go toolchain, so `readE2eImageSources` follows the imports
from the commands named in the E2E Dockerfile and `build-cli.sh`. Code quality runs
`ci-scope.mjs check-e2e-sources`, which fails unless an offline `go list` names the same packages.
The skip relies on CI's `TMT_E2E_ADAPTER_TESTS=0`. `Docker E2E` and `Native package matrix` accept
skipped shards only for an explicit `false`, and then require all three to be skipped. A main push
reruns E2E that its merge group skipped.

## Light merge queue

`{ "light": true }` in `.github/merge-queue.json` on `main` turns it on; any other content keeps the
full queue. The queue reads main's copy, never the group's. Pull requests keep their full checks.

A light merge group runs Code quality, `Go checks` without its tests, `Light queue app build` and
`Light queue guards` (repository layout, inventories, architecture, Ops and its board frames). The
required context names stay the same: `Unit tests` requires the extra jobs. Everything else moves to
main, which then reuses nothing from merge groups.

`queueRules` in the component map adds whole suites, chosen from every path of the group: all
Go tests with race for stores and security parts, and also the tooling and release tests for the
installer and signatures. A change in `adapters/workspace` runs that whole package in `Light queue
workspace tests`. The first matching rule counts, and a path without a rule selects everything.
A diff that cannot be read runs the full queue.

`merge-queue.mjs fresh` refuses a pull request whose newest green CI run is older than two days, or
began before a migration that main has since received. Rebase, push and queue it again.
`schema-numbers.mjs` checks on every event that each store's migration numbers are unique and
without a gap, and that no released migration changed.

When main fails, the notice on #3054 names the pull requests since the last green full run.
[Red main](../SKILL.md#merge-queue-and-red-main) owns what follows.

## Trusted main verification

Main verification runs share one concurrency group and are never cancelled by a push. A running one
finishes; GitHub keeps one more waiting and replaces it with the newest push, so a busy main still
gets a full result once per run time. Every run that starts verifies its own commit, also when main
has moved on: skipping a run because main has moved on could leave a busy main unverified (#9007).
Its result is evidence for that SHA only, never for the head.
[Cuts and publication](main-cuts.md#publication-gates-and-recovery) require it for the release commit,
through `main-verification.mjs`. Full means that `MAIN_FULL_JOBS` in `ci-scope.mjs` all passed on that
SHA, in the main run or, where reused, in its own merge group. A
replaced or manually cancelled run provides no verification evidence for its SHA. Collectors stop on
workflow cancellation. The failure watch names the commit of a failed run and ignores cancelled main
CI runs even if a collector failed during teardown. An individual job cancellation in an active run
still fails verification.
The selector checks for one successful
`ci.yml` merge group on the identical SHA and reads its completed attempt. Missing,
ambiguous or incomplete evidence runs the work again. Only successful matching
jobs qualify; `mergeGroupReuse` in `ci-scope.mjs` owns the groups. Jobs that do the
same work in any scope qualify after a scoped merge group too: notices, Code quality,
the Pages chrome spec, every design gallery entry, all six nativecompat `Go tests`
shards, nativecompat `Go race` and the unit consumers. Code quality also needs the
merge group's wire step skipped: its selector names every wire input, so they match
a main that verified them, and main runs the step when they changed. Work that depends
on native scope needs full scope proven by `Go checks`. Linux install proofs require both
architectures, the Linux runtime builds require all their install and unit consumers,
Docker requires all three shards and its gate, and process shards qualify individually.
Main still runs standalone Go tests and race, the native process build with its
runtime proofs, macOS, the unit and native collectors and failure reporting. A cache
save skipped by reuse runs on the next push whose merge group did not prove that job.

`Complete trusted-main verification` requires the exact worker inventory and flags.
Only jobs explicitly covered by that evidence must be skipped. All other jobs must
succeed. It grants no publication
or cut admission. Only the main-failure job has issue-write permission: it reports
bounded run/SHA/job evidence on #3054, checking the bot run/attempt marker before
one POST. Job read timeouts and inventories with no failed rows share three attempts
inside the shared API budget; persistent absence still posts the run/SHA and gate
dependency results with a job-rows-not-visible diagnostic under the same marker.
Cancelled jobs without an acquired runner remain reportable. Uncertain
writes never retry; malformed/incomplete inventories and capacity/API failures stay visible.
Seeds cannot supply complete-verification evidence.

The Pages chrome job always records root-disk availability before Playwright. When
less than 20 GiB is available, it removes only unused preinstalled Android, .NET
and Haskell toolchains; at or above that threshold it skips cleanup. The bounded
cleanup has a 60 s limit plus 5 s kill grace inside a 2-minute step. Before/after
mount usage, the available-space threshold, skip/run decision, elapsed seconds and
exit status stay in the step summary. A timeout reports partial cleanup and
continues; other cleanup errors fail the job. Node/Rust/browser caches and workspace
outputs are not cleanup targets. Traces are retained only for failures; video
recording remains disabled. Temporary traces still exist during a test.

## Cache ownership

Docker E2E images build cold from the reviewed working tree and share no cache.
`ci.yml` sets `SEGMENT_DOWNLOAD_TIMEOUT_MINS: '2'`, so a throttled or stalled restore
(Actions cache egress limit) becomes a miss within two minutes, and every
`setup-buildx-action` keeps `cache-binary: false` to avoid a stalled binary-cache
restore (#5708).
Artifact downloads in CI jobs and the release manifest step retry once after 45
seconds within a bounded step; a second failure fails the job (#5743).
CI disables dev debug info/incremental compilation; release profiles follow manifests.
[Native release verification](native-release.md#cli-upgrade-proof) owns release/adapter caches.

Pages chrome restores the Go module and trimpath build cache that `native-process-build` writes on
main, and never saves it. Every selected job runs the full build, including on a cache hit.

Tooling jobs warm the historical Cargo pin from `typescript/test/fixtures/cargo/`
before parallel tests copy it into synthetic workspaces. Pinned peers retain their own manifests.
The upgrade proof keeps its `RUSTUP_TOOLCHAIN` and source-scoped `CARGO_TARGET_DIR`.
`project-release.yml` and `native-release-bundle.yml` restore the shared `native-rust`
cache without saving. [Workflow definitions](../../../../.github/workflows) own these
settings. Keys bind compiler/platform/environment/manifests; exact hits do not prove
complete feature/profile population.

Weekly and manual seeds have no diff and select full scope. Feature-branch
dispatches restore only.

## Advisory browser selection

[Pages browser verification](../../../../.github/workflows/page-browser.yml) is
advisory on PRs and outside required aggregates. Its Linux release dispatch supplies the
[Pages publication gate](main-cuts.md#publication-gates-and-recovery). There is no push or merge-group trigger.
`colab_harness` selects client/model/contract vectors, its workflow, Go module
manifest/checksums and pnpm lockfile; empty/unknown PR diffs select nothing. PRs run
Chromium; weekly/manual runs require strict Chromium/Firefox and Linux WebKitGTK
refusal, plus separate strict macOS WebKit corpus/interop. macOS never runs on PR/MG.
Browser keys bind OS/architecture/pinned Playwright, and only
successful main-ref runs save. Reports prove primitives, not product acceptance.

`colab-app` uses `colab_app` for app/colab-client/browser-ui inputs, its workflow
and the shared Chromium dependency action, plus daily scheduled and manual events. An alpha release
cut does not run it: a cut proves the real executables, interop, served and acceptance suites, and
the component specs run on PRs and once a day on main (a cut with a non-alpha version still asks for
them with `component_specs`). The
selector skips an otherwise unrelated lockfile change only when the merge base,
PR base and head prove the same app importer and resolved package closure.
Unknown references, parser failures and resolution configuration changes keep
the suite selected. Standalone TUI docs tests stay in their gallery lane.
A change to a spec, test helper, acceptance or stress file, Pages skill text or contract vector
runs only the component specs whose import graph loads it (`colabSpecGraph`, #8089), and no other
browser job unless its own rule matches. A `test/` helper that neither a spec nor the acceptance
suite loads runs none, a vector the app imports runs all, and the harness and acceptance rules
still see every vector. The runtime pin is an ordinary served-page input; the app README selects
nothing. App source changes run every spec, except that `design-scenes` is
left out when only TypeScript outside its graph changed and none of its guarded inputs
(`COLAB_GUARDED_INPUTS`) did. A file that no graph explains, an
unreadable graph and every other input run the whole suite. `colab_component_specs` names a
subset (empty means all), and the shard script's `plan` sizes the matrix so its longest shard is
never longer than the full suite's. Daily runs run every spec, and so do manual dispatches, except
that one on a side branch is cancelled before any test while the runners are busy
(`typescript/scripts/runner-queue.mjs`; `ignore_queue` runs it anyway).
`@tmt/colab-app test:browser` runs Chromium with one
worker/no retries/no Rust; native-executable specs skip with a named reason, so
the run proves the browser components only. Bounded logs/failure traces last seven days. Whole-file weights in
`e2e/shard-weights.json` use `typescript/scripts/colab-acceptance-shards.mjs`;
the full suite uses fifteen whole-file shards under a 900-second modeled
wall guard (`colab-component-shards.test.ts`, run by Code quality on every PR and merge
group, so a spec-only change that skips Unit tests still runs it), assigning each spec exactly once, including
new default-weight files. Keep the 20-minute job/30-second test limits, one worker
and no retries. Component jobs restore the main-owned Chromium cache without saving,
and always install system dependencies. Dot/JSON reporters share the results artifact (`results.json`
per-test durations); refits record source runs/method/variance and verify full
test-ID equality before changing the split.

`colab-binaries` builds the app, Core, Remote, Pages and the provider fixture
once, using Pages’ own VERSION. Served and acceptance jobs download the same artifact.

`colab-served` runs `e2e/served.spec.ts` and the native suite of every spec importing
`e2e/isolated-door.ts`. The CI scope test checks the importer inventory and the
workflow's file and suite filters. The embedded proof uses a private
expected-byte copy of `dist` (checkout `dist` is hidden and restored by an exit trap) when
a release cut, weekly or manual run exercises the full app, or a PR changes an exact
serve/door/assets/reader-entry input or an input selected by `selectColabApp`. There
`COLAB_SERVE_REQUIRED=1` fails a missing binary, and the JSON report guard requires every
listed case to pass exactly once with zero skips; component-only runs keep the named
missing-native skip. The job also runs `test:share` against the share service, an
executable built with the tag `colabshare` for this test alone. On failure, the served job uploads its Playwright traces, JSON reports
and captures as `colab-served-results` for seven days.
Stop and report if the served step exceeds 90 seconds or the job 15 minutes
([rollout request](https://github.com/tmt-ninja/tmt/issues/3126#issuecomment-7899463861)).
Real-binary acceptance runs on release cuts, weekly/manual runs and selected PRs.
A PR selects it through the build closure of the Go programs the executables job builds and the
acceptance roots in `ci-scope.mjs`. The closure comes from an offline `go list` with online sharing's
build tag; one that does not resolve every package of this repository keeps acceptance selected, and
Code quality fails on it (`ci-scope.mjs check-acceptance-sources`). Extension contract Markdown
under `contracts/` and the Design leaf's two READMEs do not select it: no executable embeds them
and no acceptance spec reads them; skill Markdown is embedded and does. Go module files, the workspace manifest and unknown paths
select every Pages browser job. Inside `.github/`, `contracts/`, `scripts/`, `typescript/scripts/` and
`typescript/test/`, only `colabSharedInputs` paths do that (#8028): the workflow, the local
actions and workflows it uses, the scripts they run with their relative imports, and files Pages
sources read outside the extension. The selector's own `changes` job is not counted.
A Core-only PR runs one smoke job instead of the eight shards (`colab_smoke`): existing cases for
pair and open, edit and save, comment, Ask with its answer, and the page again after Pages restarts
(`SMOKE_CASES`, no retry). Core-only means it has a Go file under `COLAB_CORE_ONLY_GO` in
`ci-scope.mjs`, every other path could not select acceptance on its own, and nothing under
`design/`, the Pages, Remote or Digest extensions, the local actions or the Pages workflow changed;
no other Pages job is selected. Anything else runs all eight, as do release cuts, schedules and
dispatches. If a release cut fails because of a Core-only PR, its author fixes it and the package
leaves the list.
If the diff selects all eight, adding the label does not duplicate them. Otherwise
adding `colab-acceptance` starts the eight, including for a smoke head or a PR opened with the label.
New PR heads can cancel superseded work. Label edits never interrupt acceptance.
Release dispatches isolate evidence by run ID and pin the captured cut. Served and acceptance
restore the same versioned Chromium cache as component specs. Eight shards
use `fail-fast: false`, separate concurrency/artifacts and whole-file duration
weights (`colab-acceptance-shards.mjs`, `acceptance/shard-weights.json`), exactly once
per direct file. PRs test the default merge ref. Each shard records source SHAs in
`tested-head.txt` and hashes the downloaded binaries and assets. It runs Chromium
on Ubuntu x64 with one worker and a 30-minute job limit. Seven-day
evidence retains only source/build hashes/outcomes with bounded assertion
locations/timeouts, never raw errors/private traces/profiles. Unexpected outcomes
print the bounded private-JSON summary.

On main, `test:stress` runs large page compaction, idle tab and connection soak
with one Chromium worker. Monday shares the 05:23 UTC weekly build. The other
six days run stress and the component specs at 02:37 UTC without the rest of the weekly matrix. The stress job checks the
same binary digests as acceptance and keeps traces private. Only the scheduled
failure reporter can write the tracking issue; a failed or skipped daily component run reaches it
too.

### Batch runs on main

[Pages batch run](../../../../.github/workflows/page-batch.yml) starts one `release_cut` dispatch
of the newest main per batch of merges that select a Pages browser suite. Main's CI is the quiet
signal: main is quiet when the newest push run has finished (passed or failed) and is the head's, so
no merge came while it waited and ran. A finished run behind the head is not quiet. Otherwise the
batch waits, up to 60 minutes after the first untested such merge landed. It decides again when a
main CI run ends, so a busy main can add one CI run time to that limit, and daily; a full run that a
workflow token dispatched raises no event when it ends, so the next main CI run follows it up. It
stores nothing: the tested commits are read from the release-pinned runs, so a lost event loses no
merge, and no run starts while one is in progress. While the newest finished full run is red, one
issue names the pull requests since the last green one. The
[Pages gate](main-cuts.md#publication-gates-and-recovery) determines which products it holds.
[`colab-batch.mjs`](../../../../typescript/scripts/colab-batch.mjs) owns the decision.

## Gate-time budgets

`node typescript/scripts/ci-gate-time.mjs` uses read-only REST (~85 requests) for the
last 40 successful `ci.yml` PR/MG runs, ordered by creation then ID. It reports gate
wall (creation to last selected required context), per-job wall/queue, controlling
job and runner-minutes with median/nearest-rank p90. Split `Unit tests` wall spans
the earliest selected consumer start through collector completion; its short
collector wall is never credited as a budget improvement. Queue and runner-minutes
still use physical jobs, without charging that span twice. Skips and negative reused-copy
spans have no sample; the controlling worker is the last non-aggregate before gate
end. Over-budget values and budgeted jobs without samples stay visible; timing
never blocks PRs. [ci-gate-budgets.json](../../../../typescript/scripts/ci-gate-budgets.json)
owns figures/provenance: gate median/p90 and job p90. Exceeding a figure is over
budget; increases need Infra's written note on #3283.

`node typescript/scripts/ci-macos-demand.mjs --output PREFIX` measures one complete
run-created UTC window of at most six hours (default six; `--since`/`--until`).
Only source-traced macOS-capable workflows are hydrated. JSON/Markdown show
workflow/event, job and disjoint PR-association occupancy/queue samples, unavailable
and skipped jobs, exclusions and the shared REST-core ledger before/after.
Each invocation caps all GET attempts at 800, including retries/rate snapshots;
it refuses data reads below 2500 initial core remaining. Persistent 100-row jobs
HTTP 502s discard the partial run and restart at page one with 50 rows, requiring
unchanged count and exactly that many unique IDs. Exact earlier terminal copies,
including failures, count once. Unreadable runs name the run/count;
no partial census, sampling or resume. Collect 72 hours as twelve exact six-hour
windows, at most four windows/hour; sum occupancy/counts and recompute quantiles
from samples, never average percentiles. Seven-day extension needs Infra approval.
Required-check policy and estimated reductions remain separate; CI selection is unchanged.

Monday hygiene compares budgets: two consecutive over-budget weeks require an
issue to the dominating suite's squad for sharding/consumers/trimming. A PR expected
to add more than about 20 s to a required job must say so in its body and update
weights or assignment (`typescript/test/e2e/shard-weights.json`,
`typescript/scripts/native-shard-weights.json` or Pages `acceptance/shard-weights.json`) there.

## Verification

### Release gate parity

Infra's `.github/release-parity.json` inventories executable steps in `native-release.yml`,
`release.yml` and local reusables. Publication-policy/incident entries are narrower;
`coverage: policy` means regression tests, not publication or actual archives.
`releaseOnly` requires a concrete live-state reason no PR can reach and cannot
carry `followUp`; each gap needs a counterpart or that reason, never an open marker.

A `preMerge` counterpart names a `ci.yml` job selected by a ci-scope output for a pull
request or merge group; a `mainPush` counterpart names a job that runs on a main
push (here `release-rehearsal.yml:prepare`), and the guard requires a main push trigger, a path selection and no PR-only `verify`
condition. An entry may list both, or name a `releaseOnly` reason instead. The release
rehearsal is mainPush coverage: it rehearses the products the push's `before..sha` diff
selects. A push superseded while pending, or one whose selection missed an input, is
rehearsed by the nightly all-products `release-rehearsal.yml`, and no release skips the
three-target prepare proofs. Separate
selectors (such as
`release-rehearsal.mjs`) name `selection.source`, which must emit the output.
Always-selected verification uses `selection.kind: "always"` and the actual incident
step; the guard rejects path-dependent conditions or absent steps. The manifest
maps rehearsed prepare/packaging stages to `release-rehearsal` as mainPush; each incident names
the release failure step and counterpart/release-only reason. Extend guard incident
lists/tests when adding an incident.

For workflow changes review coverage and update executable-step inventory/admitted
job SHA-256. `node typescript/scripts/release-parity.mjs inventory` prints definitions
without updating the manifest. Changed commands/conditions/matrices/called workflows
need review even with unchanged names. The guard rejects stale/unmapped workflows,
jobs, steps, publication policies, invalid counterparts/selectors or unsupported
structure. Local reusables are followed; external reusables or alias/flow job/step
mappings need admission tests before use. Fingerprints require review and never
establish semantic equivalence.

Run `node typescript/scripts/release-parity.mjs check` and, from `typescript/`,
`corepack pnpm exec vp test run --config vitest.config.ts
test/tooling/release-parity.test.ts test/tooling/release-workflow.test.ts`.
Code quality runs parity for PR/MG, including prose-only changes; the manifest records existing coverage.
Selection/workflow changes also run:

```sh
corepack pnpm exec vp test run --config vitest.config.ts test/tooling/ci-scope.test.ts test/tooling/release-workflow.test.ts test/tooling/e2e-shards.test.ts test/tooling/native-shards.test.ts
corepack pnpm check:tooling
```

Run `actionlint` on changed workflows and the selected layer's checks. Review positive/
negative selections, cumulative queue diffs, shard membership and exact aggregates;
selection never substitutes for runtime/archive/browser proof.

## Prepared Infra tick summary

`typescript/scripts/infra-tick-summary.mjs` prepares read-only evidence for the
hourly Infra lead tick. Run it manually beside the existing tick before changing
its cron prompt; the lead compares the two reports after the script lands.
The script does not judge reviews, attribute causes, arm PRs or publish releases.
Release evidence reads at most the first two 100-record pages and states that older
releases were not read; it is not the cut allocator's consistent catalogue. A recent-page
refusal marks the release section `INCOMPLETE`, preserves the cursor and still collects
the other sections. Missing smoke-tag evidence remains an explicit anomaly.
Export the same `TMT_CI_WATCH_STATE` directory for watcher and tick: its local heartbeat adds timestamped anomalies for missing/stale (>2 h)/invalid/error evidence or coverage notes younger than 24 h, without API reads or changes to REST `INCOMPLETE` semantics.
A new output directory establishes a zero-call bootstrap boundary, not a health
report. Run the command again for evidence after that boundary:

```sh
node typescript/scripts/infra-tick-summary.mjs --output /tmp/tmt-infra-tick --review-map /tmp/infra-review-map.json
```

Retention lives inside `--output`. After a complete tick has written its cursor, it removes
cached `evidence/<sha256>.json` files that are older than 48 hours, not named in
`cursor.json` and not read by that tick, then the oldest unprotected ones while the rest
exceeds 50 MB. It touches only regular files with that name, never links. An
`INCOMPLETE` or refused tick prunes nothing, and a pruning failure is reported as
skipped without changing the complete tick. Each run first keeps `calls.jsonl` to the
invocations of the previous 24 hours (at most 20,000 lines). `summary.*` reports only
the counts of pruned and kept files.

`--bootstrap` can establish a boundary after historical refusal only without an
existing cursor or `--since`. It omits earlier failure/review history; changed old
runs remain eligible, observed active runs stay tracked, and recurrence begins at
observed post-boundary evidence. Older active runs completed before first observation
are outside coverage. The caller supplies a reviewed path-to-lead map with every
applicable shared path/lead and its #606 source line. For a lane's own `.github/`
changes, the author runs and verifies the checks and the lane lead confirms its
direction. Route by lane instead of requiring Infra review for every workflow.
Unmapped shared paths or missing exact-head statements are anomalies. JSON retains
exact comment/head/stated lead; statements (including NO-GO) never imply acceptance.
Guide-index changes are conservatively flagged at file level for lead inspection.

All calls share 80 requests/120 seconds, including failures and the bounded release
view. Budget refusals leave the cursor unchanged and name an exact `--until` prefix
and remaining interval, preferring an already-read run-created boundary (otherwise a
labeled computed midpoint). Retry that prefix with the same command; only after it
completes, retry the original `--until` using the resulting cursor. Never edit the
cursor or skip a refused prefix. Splitting does not guarantee a smaller live PR workload;
if it still refuses, choose a smaller prefix or escalate. No half is reported complete
before its own evidence is read. REST is GET-only, with two fixed read-only GraphQL exceptions:
queue positions and one <=100-PR review batch. Queue errors/failure/>100 entries print
`queue coverage unavailable`, never timestamp-derived positions. Review cost is
logged in `calls.jsonl`; missing/invalid cost, errors or >20 points refuses. The
batch binds listed heads to file counts/paths and comment bodies/URLs, reading
the first 100 files and last 100 comments. Pagination uses full REST/final
exact-head/file-count verification for that PR only.
Truncated/foreign/duplicate evidence or changed heads refuse, never empty healthy sweeps.
Draft visibility needs push permission; changing counts/identities, missing required
metadata or exhaustion refuses. Discovery, queue, releases, PR reviews and complete
terminal-job metadata precede optional logs. Select the first failed non-aggregate
worker per attempt, newest runs first (ties by run ID, jobs by ID), at most three
logs per tick. Each read has a 20 s maximum within a 60 s phase, reduced to retain
10 s and two API calls. Caps include cache reads; hits are not network calls.
Reports begin `logs read: k of n failed workers` (including retained samples),
and name every unread worker/reason. Unread logs are not retried automatically or
asserted healthy. Recurrence uses observed tokens/distinct PR/MG contexts only.
Missing/oversize/timed-out logs remain unavailable, not causes or successes. Full
logs retain their SHA-256/cache and the packed owner's 16 MiB ceiling; other reads
keep its default. Public-install failures join exact tag-bearing job
labels to unique published records; missing/draft/ambiguous joins are unavailable,
and multiple failed hosts count as one release.

Health counts use `per_page=1` for 24-hour/tick windows, including >1,000 totals.
Details enumerate created-window failure/timed-out/action-required/stale slices,
refusing at 1,000 matches before exceeding searchable evidence. Queued/in-progress
searches track older reruns without a created filter. A count/row or membership race
discards the whole live scan and restarts at page one, at most three scans in the shared
budget, waiting 3 s then 9 s between scans only if the wait fits the shared 120 s
deadline. If backoff cannot fit, a dedicated live-listing refusal asks for one retry
and never suggests a time-budget window split. It otherwise refuses with status/count/rows; created-window
queries stay strict and other active states stay within the window. A live-listing
`INCOMPLETE` already includes backoff; retry the lead invocation only once before
escalating a persistent refusal. Unobserved older reruns
starting/finishing between ticks and
workflow `startup_failure` are outside detail coverage, explicitly stated in reports.
Runs still active at the cursor are read from created-window listing pages (100 per call), and one by one only when no page holds them.
Only unseen failed attempts incur job/log reads; observed tokens remain for 24-hour recurrence.
Reviews cover open PRs updated since `since` plus PRs merged in the interval.
Exhaust open PR pages; discover closed candidates through `issues?state=closed&since=`
with a one-second overlap before the rounded-down boundary, filtered locally to inclusive
`since`, then hydrate only the PRs whose listed `merged_at` falls in the interval, for head and merge time. Neither walk stops on an old row.
Two fresh passes must agree on page count and identity membership, allowing reordered
members; duplicates, additions, drops or shrinking pages refuse. This checks observed
membership, not a transactional snapshot. Reserve all hydration calls plus the review
batch before reading any candidate; insufficient budget refuses without a partial set.

Quiet one-page acquisition costs `17 + min(P, 2) + H` calls (`P` release pages, `H` PRs
merged in the interval), plus tracked/new failure
details, extra list pages, one nonempty review query and per-PR REST fallbacks.
`H` grows with merges/closed-PR updates; split a long window with `--until`.
A call-budget refusal before PR hydration names no split, because those reads do not depend on the interval.
The shared limits are 80 calls and 120 seconds. If mandatory reads
exhaust either limit, the tick fails without advancing the cursor. See the
[observer tests](../../../../typescript/test/tooling/infra-tick-summary.test.ts)
and [timing examples](https://github.com/tmt-ninja/tmt/issues/3126#issuecomment-7899463861).
Bootstrap has no historical detail reads. Explicit `--since` without a cursor opts
into <=24-hour historical collection; terminal job/log cache can survive refusal,
but unbounded/heavily paginated windows may not converge. Bootstrap starts a new
observer, not a repair of an oversized incremental window. Split backlog with
`--since UTC --until UTC`, without resetting the cursor, then collect the remainder.
There is no pending-window checkpoint/automatic retry. Use at most two manual
invocations per window (<=160 calls); after two refusals stop, split or escalate.
A transient `Truncated REST evidence` may allow one retry in the same directory;
`--until` fixes its end and the cursor stays unchanged.

`calls.jsonl` records network endpoint/method/outcome/elapsed time and review query
cost; cache hits are not calls. It stores no credentials, response bodies or raw logs.
Refusals name the acquisition stage and cohort PR count. `summary.md` ranks up to 20 anomaly lines:
failed drafts/publication failures and unavailable queue/public-install evidence, failed runs/repeated tests, guide budgets, stuck queue entries,
then PR statements (one count with three example PRs). `summary.json` retains every anomaly and
evidence/cache path; coverage and host disk/load follow the printed anomalies. `cursor.json`
advances atomically when all required metadata is complete under the stated log
sample, including omitted/unavailable diagnostics. Only failed attempted downloads
add log anomalies; omissions remain in worker records and the tail list.
Required metadata unavailability/refusal returns nonzero with unchanged cursor; the first line
says `INCOMPLETE: <kinds>; cursor not advanced`. Queue failures retain a credential-redacted
reason. Entries enqueued after the fixed report boundary have age zero.
Core's #2268 tick prompt must say: "Logs are sampled; log not read is unknown
diagnostic detail, not a healthy worker." The prompt itself is not changed here.
Only complete reports can explicitly state no anomalies. Known GitHub
credentials are redacted; posted summaries contain no secrets/raw logs.
[guide-budgets.json](../../../../typescript/scripts/guide-budgets.json) owns shared
guide line/byte limits used by the summary and guard. Reports remain input for lead judgement.

## Local CI failure watcher

`typescript/scripts/ci-failure-watch.mjs` is an operator-started observer, not a
required gate. The Infra lead starts its `ci-watch` window after review; it adds
no host service or credentials. Example (the map is reviewed from #606):

```sh
node typescript/scripts/ci-failure-watch.mjs --dry-run --routing-map /tmp/ci-routing.json
export TMT_CI_WATCH_STATE=/tmp/tmt-ci-watch
node typescript/scripts/ci-failure-watch.mjs --routing-map /tmp/ci-routing.json --identity tmt-infra-lead
```

The map has `source:"https://github.com/pj-tmt/tmt/issues/606"` and `rules` containing
one `workflowPrefix` or `jobPrefix`, a `squad` and its `source` line in #606. Longest
workflow prefix wins before job prefix; unmapped says so. These are suggestions:
all messages go only to Infra, who attributes/forwards them. The watcher never
reads logs or claims a failing test name. It watches release cuts and failed completed main pushes,
merge groups, schedules and dispatches on `main` or a release tag; authors retain their CI.

Every 60 s, conditional completed/in-progress/queued reads retain ETags and cached
metadata. A start/restart catches up created-within-24-hour cohorts from its cursor;
tracked active ids/attempts get one direct read after leaving page one. Unobserved
older history is a once-only coverage alert; a full 100-row active page with more
behind it alerts once per overflow and re-arms after a clean pass. Short-page
count mismatches do not prove overflow.
Steady new runs and observed in-flight reruns target about two minutes; this is
not all-history coverage. A pass has 800 GET attempts, a 2,500 REST-core floor,
a 120 s cold-start bound and 20 s per read. Conditional/search/attempt reads count.
Heartbeat progress continues during catch-up; ordinary steady passes retain the
60 s interval. Reads or budgets that cannot prove a complete cohort fail closed.

One alert per failed run/attempt lists every failed job. Its signature is the
workflow plus sorted failed-job set; six-hour dedup re-arms after green on the
same event. Routing uses the earliest-started failed job (API order breaks ties
or missing times). Observed attempts are not replayed; version-1 history is kept.
Each re-arm searches open signature issues again: a matching issue is linked in the
notification; without a match, the notification carries the run URL only. The watcher
never creates issues; the Infra lead files one manually on a second sighting. At most
six `tmt talk` submissions per rolling hour are permitted; bursts fold by suggested
squad within a 24,000-byte notice bound, with excess alerts kept pending and no job names
dropped. A private exclusive lock prevents competing watchers. Persisted delivery intent
stops an uncertain submission from being blindly repeated; inspect TMT and the recorded
intent before operator repair. A budget-deferred known-unsent alert retries next pass.
`--dry-run` prints the last 24 h and proposed messages, makes GETs only, and never
reads/writes live state, sends messages or starts a loop.

`heartbeat.json` reports time, status, cursor, read count and pending alerts; stale
(over two hours), future, malformed or error status is unhealthy. The hourly-tick
integration reads the same state setting. No deployment/window or cron/prompt
change is performed by this script. Detection delay is measured from Actions `updated_at`
to the recorded submission time after merge, not inferred from queue timestamps.

## Old organization links

After the rename to tmt-ninja (#5137), `typescript/test/tooling/previous-repository-links.test.ts`
fails when a tracked file links to the old name `pj-tmt` (a github.com, raw.githubusercontent.com,
ghcr.io or `repos/` URL, or the old GitHub Pages host) more often than
[the ratchet](../../../../typescript/test/fixtures/previous-repository-links.json) allows for that
file. Existing links are listed there and may only shrink: after replacing links with `tmt-ninja`,
run `node scripts/previous-repository-links.mjs --write` from `typescript/` to lower the counts; it
refuses to raise them. The bare `pj-tmt/tmt` constants that deliberately accept the old name (the Rust
`PREVIOUS_REPOSITORY`, the release index writer) are not URL-shaped and need no entry. Redirects keep
old github.com links working, but pages on the old GitHub Pages host do not redirect.
