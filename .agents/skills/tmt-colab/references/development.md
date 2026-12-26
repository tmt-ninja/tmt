# Colab commands

Run from the repository root unless a command gives another directory.

## Shipped agent skill

`extensions/tmt-colab/skills/tmt-colab/SKILL.md` is the canonical user-facing agent
skill, short rules that the archive installs alone; this development skill remains the
repository guide. The executable embeds the root and `extensions/tmt-colab/guides`, which nothing installs. `tmt colab skill` prints the exact root bytes;
`tmt colab skill <name>` reads a compile-time key, never a path (an unknown name lists them). Both work without core, state or a checkout.
The Page look starter in `guides/page-style.md` is generated from `design/tokens/tokens.json`. After changing
those tokens or the starter generator, run
`node extensions/tmt-colab/scripts/generate-page-style.mjs --write`, then `--check`.
The generator replaces only the marked style block; the surrounding prose stays
handwritten. It is a development command, never a Cargo, serve or install hook.
The app's `page-style.test.ts` checks token equality, forbidden chrome and effects,
non-writing failures, and budgets of 3,000 bytes for the starter and 12,000 bytes / 500 lines for its reference.
The native skill checks are in `go/internal/colabcmd/skill_test.go`. The app's
`e2e/skill-samples.spec.ts` renders the guide's samples and the frozen template
inputs, and checks their blocks against the admitted page width.

The component map declares `skills: true`; `go/scripts/build-colab.sh` embeds them.
The existing consented `tmt extension install colab --skills` path owns provider
links, update receipts and unmanaged conflicts. Archive verification must supply
the expected canonical tree via `--skills extensions/tmt-colab/skills`; a raw
executable smoke does not establish that the tree ships. Archive proof compares
each shipped reference with relocated `skill <name>` output after the whole tree
equals its source; missing, extra and drifted reference bytes refuse. Shared release prepare
verification derives this argument from `shipsSkills(product)`.

## Browser runtime build

The mounted distribution carries the bundled
page runtime (build mode `runtime`) as content-hashed chunks, `assets/colab-runtime-<name>-<hash>.js`,
listed by `extensions/tmt-colab/contracts/vectors/page-runtime-chunks-v1.json`: the `build` and `build:bundles` scripts run it, print each chunk's raw and gzip size, and fail when it differs from
`typescript/app/runtime-pin.json` or exceeds a chunk's gzip cap or the total budget. Which chunk owns a module is
set in `extensions/tmt-colab/scripts/runtime-chunks.mjs` (first match wins, the rest is `base`); each chunk entry
under `typescript/app/src/runtime/chunks/` registers exactly its vector names, and the build refuses a module that
imports from a chunk its own chunk does not come after. To add a runtime 4 part, list it in the vector chunk that
should carry it, register it in that chunk's entry, and update the pin. The
Colab module (`assets/colab-module.js`, build mode `module`, in `build` and `build:bundles` only)
must be built after the app in the same `dist`: it carries that build's entry for the update row,
and `node ../../scripts/verify-module-build.mjs dist` fails when it carries another. After a
deliberate change of React, htm, `@tailwindcss/browser`, `lucide-react`, the icon list in
`typescript/app/src/runtime/icons.ts` or a chunk's contents (including a dependency bump, and a Vite or
rolldown bump, which changes the output bytes), run
`node ../../scripts/verify-runtime.mjs dist --update` in the app directory and review the pin diff. The runtime
also carries `assets/colab-runtime.css`, the Tailwind theme generated from `design/tokens/tokens.json`: after a
token change run `node ../../scripts/generate-runtime-theme.mjs --write` (the build and `check` run `--check`),
then rebuild and `--update` the pin.

## Package gates

```sh
(cd go && go test ./internal/colabcmd ./internal/colabmodel ./internal/colabschema ./internal/adapters/colab/... ./internal/adapters/colabdecoder ./internal/adapters/storage/colabstore/... ./internal/archtest)
(cd typescript && corepack pnpm exec vp test run --config vitest.config.ts test/tooling/ci-scope.test.ts)
```

Run native fixtures with a private data root and an opener guard. The
[acceptance harness](acceptance.md) owns the private tmux socket and process
cleanup. For decoder changes run its child-process, canonical output and hostile
input tests. For save, attach or recovery changes include the owning serve
package and the affected acceptance scenario.

Check independent vectors with Python and `cryptography`. Use `--write` only for
a reviewed regeneration:

```sh
python3 extensions/tmt-colab/contracts/vectors/model-reference.py
python3 extensions/tmt-colab/contracts/vectors/authority-reference.py
python3 extensions/tmt-colab/contracts/vectors/baseline-reference.py
python3 extensions/tmt-colab/contracts/vectors/send-preview-reference.py
```

## Run it

```bash
sh go/scripts/build-cli.sh go/bin/tmt
sh go/scripts/build-colab.sh extensions/tmt-colab/typescript/app/dist go/bin/tmt-colab
PATH="$PWD/go/bin:$PATH" tmt colab spaces --json
PATH="$PWD/go/bin:$PATH" tmt colab serve --json
```

`serve` listens on the owner-only `<dataRoot>/colab/door.sock`; the data root comes
from `tmt api storage.root` (no path guess or Colab root variable), and direct
invocation needs an absolute `TMT_EXECUTABLE`. A stale socket is replaced; any other
file at the path refuses with `COLAB_STATE_UNSAFE`, and a too-deep root with
`COLAB_SOCKET_PATH_TOO_LONG`. Browsers reach Colab at
`/r/<prefix>/x/colab/` through the Remote door, which `serve` attaches to or starts itself
(see the [colab-v1 contract](../../../../extensions/tmt-colab/contracts/colab-v1.md#serve-and-the-remote-door-1584)).
Page source and export:

```bash
tmt colab page read <page-uuid> --json
tmt colab page patch <page-uuid> --find 'old passage' --replace 'new passage' --expected-revision 'v1:<token-from-read>' --json
tmt colab export <page-uuid> --json          # or --dir /existing/export-parent
```

Use the exact revision from `read`; a stale base returns `COLAB_STALE_BASE` (exit 1)
and is never retried. Without that fence a patch retries against current source when an
unrelated edit lands; a changed anchor returns `COLAB_PATCH_CONFLICT`. Existing-page
`page write` refuses; use `page create --file` for new source. Serving publication never
falls back offline; uncertain outcomes retain their operation ID as defined by the contract. Export needs an existing parent, creates a new UUID
directory with `page.html` (plus `page.standalone.html`, which every ordinary page gets since it compiles Tailwind (#6077), or
the reason there is none), `conversations.json`, `conversations.md`, `manifest.json` and an
`attachments/` directory of the files it could read (never replacing output), and reports
`error.partialDirectory` on a failed publication. Attachments are read through the running serve,
so `tmt colab attachment read <page-uuid> --reference <manifest-row-reference.json> [--output <dir>]`
and the attachments of `export` need `tmt colab serve`; without it each is unavailable. `tmt colab attachment attach <page-uuid> <file>` also needs an established object channel (open the page once in a browser through `tmt remote`). The type is detected from bytes on native seal and read (matching browser uploads); `--type` is refused. Focused checks are the Go serve attachment tests, app `test/attachment-file.test.ts`, and acceptance `agent-attachments.spec.ts`.

For the real-binary door lifecycle use `acceptance/one-command.spec.ts`.
It resolves the Go CLI and extensions from the world's private PATH.
See [acceptance.md](acceptance.md) for fixture provenance and cleanup.

## Page markup check

The Go checker and browser both consume
`extensions/tmt-colab/contracts/vectors/page-markup-v1.json`. Run
`go test ./internal/adapters/colab/pagecheck ./internal/colabcmd` from `go/`,
and app `test:browser` with `e2e/question-vectors.spec.ts` selected. The app's
`test/question-vectors.test.ts` checks limits and code coverage. Update the native
and browser rule, a reason-code row in colab-v1 and the shared vectors together.

## App and browser client

### Live edits on a local service

Only the person who owns the service runs this command. Use a trusted worktree with
the app dependencies and Playwright Chromium installed. Start from the local tag of
the running Colab release and keep protocol and client code unchanged. Run from the
repository root with an optional work number and an optional absolute worktree path.

```sh
node extensions/tmt-colab/scripts/live-ui.mjs W-116
```

The command checks the existing Remote on 127.0.0.1 port 50711 and makes a private
backup before opening Chromium. Keep the terminal open. If pairing is needed, run
`tmt remote pair --no-open` separately and paste its link into the first tab.
After pairing, return to the printed page in that tab. Check for “development UI”
at bottom left. Edits, comments and agent requests are real.

Only the first tab uses the local Colab module. Other tabs load the released app.
Vite uses loopback port 5173 for assets and hot updates. No service restart, origin
change or new grant is needed beyond the normal pairing. Close the first tab to
stop Vite. The private profile and backups remain in `~/.tmt-live-ui`. A missing
release tag, a mismatch or a failed backup blocks the development UI.

Agents exercise this path only in the isolated `acceptance/live-ui.spec.ts` world.

### App checks

Editor metadata checks: app `test/link-metadata.test.ts` covers request identity, receipt provenance, uncertainty and replacement; `e2e/reader-metadata.spec.ts`
covers controls, focus, drafts and 1440/390 light/dark captures. Real owner state and reader
receipts are checked by the `editor metadata` case in `acceptance/reader.spec.ts`.
Reader Info changes require the `colab-acceptance` PR label. Capture-only before evidence can
select a frozen pre-change ReaderApp module with `COLAB_5195_BEFORE_MODULE`; behavior assertions
always run against the current component.

The opaque renderer's annotation paint roles come from the browser role tokens;
its number-circle CSS comes from the app's `src/annotation-number.css` and the page
frame of a framed layout from `src/page-frame.css`, without a network fetch. After any
input changes run
`node extensions/tmt-colab/scripts/generate-renderer-style.mjs --write`, then
`--check`; app check/build verify equality. The checked browser stylesheet retains
its separate shared generator. Never hand-edit the generated renderer token block.

Without `TMT_COLAB_APP_DIR` the executable serves the checkout's
`extensions/tmt-colab/typescript/app/dist` or a build hint. To embed a build:

```sh
corepack pnpm@10.33.0 --dir typescript --filter @tmt/colab-app install --frozen-lockfile --ignore-scripts
corepack pnpm@10.33.0 --dir typescript --filter @tmt/colab-app --fail-if-no-match check
corepack pnpm@10.33.0 --dir typescript --filter @tmt/colab-app --fail-if-no-match test
corepack pnpm@10.33.0 --dir typescript --filter @tmt/colab-app --fail-if-no-match build
sh go/scripts/build-colab.sh extensions/tmt-colab/typescript/app/dist go/bin/tmt-colab
corepack pnpm@10.33.0 --dir typescript --filter @tmt/colab-app exec playwright install chromium
corepack pnpm@10.33.0 --dir typescript --filter @tmt/colab-app --fail-if-no-match test:browser
```

`TMT_COLAB_APP_DIR` must be absolute; an invalid build fails compilation, and
`serve --app-dir <absolute dist>` overrides embedded assets (invalid input fails
`COLAB_APP_UNAVAILABLE` before creating state). Rebuild the binary to adopt new
embedded assets; restart serve to adopt disk builds.

- For a native `test:browser` run, build `go/bin/tmt-colab` or set
  `COLAB_SERVE_EXECUTABLE` to its absolute path. For an embedded relocation run set
  `COLAB_SERVE_EMBEDDED=1` and `COLAB_SERVE_APP_DIR` to a separate expected-byte copy,
  and make the checkout `dist` unavailable.
- Some browser cases require a separate native producer. Read the explicit
  fixture requirements in the selected spec and record named skips separately.
  Design-review screenshots go to `COLAB_CAPTURE_DIR` (default
  `<tmpdir>/colab-app-captures`); never hard-code a host path in a spec.
- `ci.yml`'s gating `colab-chrome` job runs `e2e/chrome.spec.ts` with the built socket fixture
  and `COLAB_CHROME_REQUIRED=1`, so there a missing fixture fails instead of skipping.
- The `colab-served` job runs `e2e/served.spec.ts` and the native “the door serving
  the TMT app” suite from `e2e/spa-links.spec.ts`. The embedded proof uses a
  task-owned expected-byte copy. `COLAB_SERVE_REQUIRED=1`
  makes missing-native a failure; the list/result JSON guard refuses empty, incomplete
  or skipped runs. The checkout `dist` is restored after the embedded relocation proof.
  It also runs `test:share`: the specs in `share/` against a real share service. Locally,
  `COLAB_SHARE_BIN` names an executable built with `-tags nativecompat,colabshare`,
  `COLAB_SHARE_APP` the built app and `TMT_ACCEPTANCE_BIN_DIR` the folder of the other executables.
- Dev server chrome carries no production CSP (hot reload needs inline scripts); only
  the real-socket built-app scenario proves parent inline blocking.
- The `@tmt/colab-app` lint and format config lives in its Vite configuration
  (single quotes, trailing commas, 100 columns, import/package-key sorting off).

Browser management checks are `test/management.test.ts` (real signatures,
policy/acknowledgment verification and metadata framing), `test/mounted.test.ts`
(tab/session fencing), `e2e/mounted.spec.ts` (parent chrome and screenshots), and
`acceptance/management.spec.ts` (real native management with paired Chromium).
Run app gates and the real-binary lifecycle acceptance after changing mounted
management/Ask lifetimes. Use a seat-owned `COLAB_APP_TEST_PORT`, not the default
4179 on a shared machine; the acceptance harness picks private free ports.

Browser title checks are `test/title-cache.test.ts` (WebCrypto encryption, scope
binding and fallback), `test/live.test.ts` / `test/mounted.test.ts` (accepted fold
and registration fencing), `e2e/live.spec.ts` (real browser storage/reload and plain
text rendering), and `acceptance/titles.spec.ts` (native page creation, title
propagation and separate paired profiles). Run app gates and real-binary acceptance
when changing the fold publication/cache wiring; capture home/dialog light/dark and
mobile screenshots.

Browser client (three engines):

```sh
corepack pnpm@10.33.0 --dir typescript --filter @tmt/colab-client install --frozen-lockfile --ignore-scripts
corepack pnpm@10.33.0 --dir typescript --filter @tmt/colab-client --fail-if-no-match check
corepack pnpm@10.33.0 --dir typescript --filter @tmt/colab-client --fail-if-no-match test
corepack pnpm@10.33.0 --dir typescript --filter @tmt/colab-client exec playwright install chromium firefox webkit
COLAB_REPORT=/tmp/colab-browser-results.json corepack pnpm@10.33.0 --dir typescript --filter @tmt/colab-client --fail-if-no-match test:browser
```

Add `--with-deps` to the Playwright install on Linux. The harness requires Chromium,
Firefox and WebKit, every strict Ed25519 row and the accepted controls; missing or
skipped engines fail. Use the Go toolchain from `go/go.mod`. The harness builds the
Colab model test binary from the checkout before any browser runs. Its conformance
and authority modes use separate call deadlines. A build or launch failure fails
the run. `COLAB_CHROMIUM_EXECUTABLE`, `COLAB_FIREFOX_EXECUTABLE` and
`COLAB_WEBKIT_EXECUTABLE` select the browser binaries.
`test:browser --engines chromium` (no extra `--`) is a scoped diagnostic, not a
three-engine pass. The report retains source/toolchain/browser identity, frozen input
hashes, lifecycle timings, last started/completed checks and failure stacks. Progress
markers are synchronous test-only console messages; they do not replace assertions.
Cleanup is bounded separately from crypto execution and its failure refuses the gate.
The standalone `node test/raw-ed25519.mjs` diagnostic runs raw Ed25519 import/verify
against the frozen authority certificate with its valid root and off-curve `02` key, in
fresh contexts. `COLAB_RAW_ED25519_REPORT` selects its report path. It retains operation
markers, input hashes and installed Linux libgcrypt identity; it is not the conformance
report or a substitute for the three-engine gate.

For an explicitly approved Linux closure diagnostic, retain `DEBUG=pw:browser` stderr
alongside the report and exact runner image; a later pass does not explain an older
closure. Do not retry automatically or infer crash/OOM from a generic target error.
The advisory `Colab browser verification` workflow runs Chromium
on scoped PRs; weekly/manual runs keep Linux Chromium/Firefox strict, require
WebKitGTK refusal, and run strict WebKit separately on macOS (never PRs or merge
groups). `COLAB_HARNESS_ROOTS` and
`COLAB_HARNESS_INPUTS` in `ci-scope.mjs` own its selection
([CI selection](../../../../ARCHITECTURE.md#ci-selection-and-worker-model)).

## Packaging and archives

Colab is prereleased under `tmt-colab-v<version>`. The component map owns its
CLI compatibility gate. Core registers Colab with the shared installer. Follow
the [release reference](../../tmt-release/references/native-release.md#remote-and-colab-installer-registration)
for packaging, notices and the historical release paths.

Build and verify the Colab browser distribution before embedding it with
`go/scripts/build-colab.sh`. The serve asset inventory and release proof own the
permitted app files. The packed proof compares exact HTML, assets and bundled
notices against the supplied expected app directory.

The fixture binary comes from `go/bin/fixtures/colab-runtime-fixture` or an
absolute `TMT_TEST_COLAB_FIXTURE`; tests select defects by `--fixture-variant` and
never compile during execution. The packed runtime proof checks the mounted fallback,
embedded assets and notices; packed commands keep the 2 MiB stdout bound.
Only the Colab verifier loads its app proof;
`native-runtime-proof.test.ts` checks that an eager Colab import fails in the raw
CLI verifier's minimal image. For an actual archive, reserve the heavy slot, build
the expected Vite app from the same frozen source and move its dist outside the
checkout, then:

```sh
node typescript/scripts/verify-native-artifact.mjs --product colab \
  --manifest /absolute/colab-manifest.json \
  --archive /absolute/tmt-colab-aarch64-apple-darwin.tar.gz \
  --target aarch64-apple-darwin --app-dir /absolute/expected-colab-app \
  --skills extensions/tmt-colab/skills \
  --notices /absolute/combined-notices.txt --license LICENSE
```

The extracted binary is copied to a fresh directory and must serve without
`--app-dir`, checkout output or pnpm on `PATH`; exact HTML, every asset and the expected
notices must match.
