# Test infrastructure and evidence

[development procedures](../../tmt-dev/references/development.md#native-process-and-shared-tests)
owns basic setup; this reference owns the evidence boundaries every suite keeps, native
CLI selection, helper boundaries and failure behavior needed when changing native or
Docker fixtures.

## Evidence boundaries

Go tests stay owner-local. TypeScript suites share `test/support`, which imports
no suite. Native/E2E import neither each other nor tooling. Scenarios own assertions;
support owns fixtures and scripted loopback models, never provider launch.
Frozen inputs and independent SQL/schema oracles cannot derive expectations from
the implementation under test.

State, provider roots, prefixes, sockets and processes remain fixture-owned.
Adapters' default-off `test-isolation` feature admits private discovery paths in consumer test builds.
`typescript/scripts/private-world.mjs` runs suite commands in a private HOME/XDG/TMPDIR world
(under `/tmp` when the temporary directory is too long for sockets) and reports what they leave behind; Ops test builds resolve their cache to a process-private root.
Native fixtures isolate ancestry and tmux discovery; Docker owns isolated tmux
and peers. The E2E run lifecycle owns registered fixture cleanup at suite end
and on catchable main-process signals. Host tmux, provider installs and global environment
mutation are not evidence.

Cleanup confirms owned child/group absence before deleting fixture state;
unknown inspection, leaks and false positives fail. Signals target only verified
owned processes. Runtime tests prove CLI behavior, Docker proves transport and
lifecycle, and release tooling proves actual archives and public installation;
one layer's success cannot substitute for another's evidence.

## Native CLI selection

**Selecting the CLI.** The native selector resolves `go/bin/tmt` and
fails if it is absent. It probes the implicit binary in an isolated temporary
environment without `TMT_TEST_ROOT`, once per file identity, and refuses a
`TEST_ISOLATION` build with the command to rebuild the ordinary CLI. Explicit
descriptors are validated but never executed by the selector. An explicit descriptor
may select another absolute executable; neither an installed host command nor Node is a fallback, and paths
and argv are data, never shell fragments. From the repository root, for example,
build the same-checkout CLI and storage probe and run the storage suite:

```bash
sh go/scripts/build-cli.sh go/bin/tmt
(cd go && CGO_ENABLED=0 go build -trimpath -tags nativecompat,storageprobe -o bin/storage-probe ./test/storageprobe)
probe=$(node -p 'JSON.stringify({executable:require("node:path").resolve("go/bin/storage-probe"),args:[]})')
(cd typescript && env -u TMUX -u TMUX_PANE -u TMT_TEST_CLI TMT_TEST_STORAGE_PROBE="$probe" corepack pnpm test:native test/native/storage.test.ts)
```

Installation and upgrade tests build their fixtures per the
[release skill](../../tmt-release/references/installation-fixtures.md).
An archive install needs a signed release record beside the archive (#8127). A CLI that
runs such a test is built `sh go/scripts/build-cli.sh --rehearsal go/bin/rehearsal.test-only-seed
<out>`: a never-shipped rehearsal build that also trusts the fresh throwaway key of that seed file
(mode 0600, never printed; `TMT_TEST_REHEARSAL_SEED` overrides the path). `createArtifact`
signs a record and sidecar with it, so the gate itself runs in every fixture install; without the
seed no record is written and an archive install refuses. Its `--version` stays plain; its
refusals say "(rehearsal build)".
`test/support/workspace-version.ts` reads the CLI version from `go/VERSION`.
CI explicitly selects the same-checkout Go CLI with `TMT_TEST_CLI`.

## Owners and evidence

Go tests stay beside their owner. TypeScript suites live under
`typescript/test/{native,e2e,tooling}` and share only `test/support`.
The tooling architecture guard rejects support importing a suite, native/E2E
importing each other or tooling, harness helpers importing their fixture, and
scenarios bypassing `harness.ts`. Focused tooling tests may import suite-local
helpers. `test/support/source-imports.ts` extracts literal imports, including
no-substitution templates and dynamic imports with options; computed loaders are
outside that static guard. Module resolution uses the tooling compiler options.

Native process tests prove public CLI contracts through the selected real binary;
storage tests independently prove migrations, rollback, contention, retention
and late-final behavior. Docker adds private tmux, caller/lifecycle, transport
and cross-process ordering. Tooling tests prove verifiers and policy, not runtime
or release archives.

## Scripted model transport

`test/support/mock-model-server.mjs` owns dependency-free loopback Messages and
Responses text streams, not provider launch or scenario assertions. It binds
`127.0.0.1` on an allocated port. Model POSTs require the exported synthetic token;
health and declared GET/HEAD probes return only fixed fixture data.
Callers supply finite text-turn queues per protocol/model, with SSE and JSON replies,
and close the handle in fixture cleanup. An optional `inputText` expectation compares
the last user text exactly after removing only leading `<system-reminder>` blocks
and their separator whitespace; other prefixes refuse before consuming a turn.
Turns without an `inputText` expectation retain their transport-only behavior.
`closed` resolves after listener shutdown. The detached census contains no headers
or prompt bodies. Declared side routes/models have fixed replies and per-route
bounds, are counted separately, and never consume scenario turns; unknown requests
still refuse. Counts prove replies served, not provider completion. A named refusal
remains a fixture failure even if later requests arrive. The server never forwards traffic.

Hard ceilings are 16 turns, 16 side declarations (at most 16 calls each), 64 total
requests, 1 MiB per request, 8 KiB text per turn,
64 KiB encoded response, 5 s per request body and 120 s server lifetime; callers
may lower them. Four concurrent connections are admitted. Tooling wire tests use
synthetic HTTP clients only; they do not qualify real harnesses, hooks, usage
projection or readiness. Real-binary hosted qualification and its narrow skill
exception belong to the separately reviewed advisory lane; this helper grants
no exception to ordinary E2E's deterministic-peer rule.

## Executable fixtures

`test/support/executable-fixture.mjs` publishes executable and interpreted fixture
bytes for all TypeScript suites. A short-lived Node writer stages, fsyncs and
closes before chmod and atomic rename. The parent hands it the bytes as a file on
stdin and takes its output from files, never a pipe, and waits under a bound
(default 60 s): a writer that overruns is killed and the error carries its pid,
`ps` line and `lsof` listing. Synthetic installers use its `--write FILE MODE`
entry. Preserve caller-supplied bytes and explicit executable or deliberately
non-executable modes.

Follow the [executable fixture rules](../../tmt-dev/references/focused-checks.md#executable-fixtures-and-snapshots)
for the three publication cases. Keep readiness checks and assertions in the
scenario that owns them.

Core's `go/test/fixtures/provider-script-fixture` uses the managed launch decoder
in `go/test/fixtures/internal/launchopts`. Build it from `go/` with
`CGO_ENABLED=0 go build -trimpath -tags nativecompat -o bin/examples/provider-script-fixture ./test/fixtures/provider-script-fixture`.
Copy it under the provider basename and set `TMT_TEST_PROVIDER_INTERPRETER` to an
absolute interpreter path. Remaining argv is literal, stdio inherited, and child
exit status preserved (signal death is 128 + signal). The native parent forwards
TERM/INT/HUP and reaps its child; the acceptance world owns process-group/tmux
cleanup after uncatchable parent death and must assert no leftover child.
The E2E image builds the Go `claude-hook-fixture` from `go/test/fixtures`
and copies it under the Claude and Codex hook-runtime aliases.

The Go `colab-runtime-fixture` owns embedded tiny app bytes, selectable
defects and SIGTERM cleanup. Tooling scenarios own assertions. The Go
`recording-cli-fixture` delegates synthetic extension upgrades using JSON
configuration. Release TOML edits remain with the private release tool. Build and select them using the
[installation fixtures](../../tmt-release/references/installation-fixtures.md).
Tiny fixtures prove sensitivity, never actual archive delivery.

The Claude channel fixture publishes Digest control commands through
`test/e2e/claude-digest-step.ts`: complete a private same-directory staging write,
then rename to the watched path. Callers await consumption before the next command;
the mock keeps malformed published JSON a hard failure.
Its lifecycle mock treats only the exact zero-exit context-unavailable warning as
a counted diagnostic. Read-only committed session and Working activity checks
gate prompt submission/readiness; other stderr, malformed output and nonzero
exits remain failures. These checks share the existing launch deadline.

## Native sandbox lifecycle

`go/test/clitest` guards isolated Go process environments and direct-child
lifetime. `go/test/testend` ends what a Go test process starts, however that
process ends: a keeper process waits for it, ends the run's programs and removes
the run's folder, which is `TMPDIR` (`/tmp/tmt*`, short enough for sockets). A
test makes its folders with `t.TempDir()` or `os.MkdirTemp("", …)`. TypeScript `test/support/cli-process.ts` registers each sandbox run and
uses `go/bin/fixtures/runtime-caller-fixture` to reparent before CLI spawn,
without a product guard override. A PID-1-adopted supervisor starts a second CLI
group; its bootstrap reports the PID and waits for the harness's ownership
acknowledgment before exec. The selected CLI leads its own group. Direct
runtime-caller positive controls remain separate.

The harness owns short private per-run Unix socket directories under `/tmp`,
avoiding Darwin's socket-path bound. The exact acknowledgment connection becomes
stdin without protocol bytes; no-input uses `/dev/null`. Inherited stdout/stderr
preserve CLI output, and supervisor sockets close on exec except the stdin clone.
Reparenting/spawn use the original execution deadline; unknown adoption fails.
`TMUX_TMPDIR` stays sandbox-local so cleared caller variables cannot reach the
host default socket. Native process fixtures never start default-socket servers: a native
test that needs a real server starts it only through `test/support/private-tmux.ts`
(`privateTmux`), a Go test through `go/test/tmuxtest.Start`, and the E2E
fixture proves its socket private at construction. Each refuses, before any tmux command, a
socket outside the test root, a symlink, or one inside a host socket directory or the
socket `$TMUX` names; `test/tooling/tmux-server-boundary.test.ts` lists the only files that
may name `kill-server` or `kill-session`.

Setup close and socket drain are separate required events. CLI completion starts
both owned groups' cleanup even if descendants hold output pipes. Readiness
arriving during cleanup is still registered; closing acknowledgment cancels an
unstarted bootstrap. Success needs direct close and confirmed absence of both
groups before sockets, server, directory and fixture files are removed.

A SIGKILL or initial group-probe permission error is tolerated only after direct
close and a subsequent ESRCH group probe. Other errors, live groups or unknown
groups fail within the one-second cleanup bound. Never signal an unconfirmed
group. Disposal cancels outstanding runs first; failure retains fixture paths
and reports callback and cleanup failures together.

Linux deadline diagnostics optionally observe the registered CLI and at most eight admitted sandbox residents before termination, with bounded identity-checked facts and explicit unavailability that never supplies signalling or cleanup authority.
At a native deadline the harness requests a Go dump with SIGQUIT before forced
cleanup, within the same one-second cleanup budget. A traced Core stops all goroutines
before it prints them; the runtime's own SIGQUIT dump can end early (#8915). Separate Linux groups require
the fixture's pinned session and sandbox checks plus the selected Core executable
for a dump. The private per-run trace socket carries bounded storage markers and a
copy of fatal output from Core even when an extension captures stderr. Report only
phase names, numeric IDs and bounded Go symbols. Never use the trace for ownership,
retry eligibility or proof of exit.
A deadline where that observation shows the CLI in D state with zero CPU ticks and no output is a runner disk stall, not a result: `test/support/disk-stall.ts` prints one line naming the test and the evidence, and the native and e2e configs rerun that test once. A second stall, and every other deadline, fails. Deadlines and assertions are unchanged.

After callback cleanup, Linux's cwd guard checks inspectable same-user processes
under the canonical sandbox root (permission-denied discovery is skipped). It
reverifies each resident before signalling and confirms absence before deletion.
Inspection/cleanup failure retains files. Darwin and other platforms skip this
guard; descendants that leave the sandbox cwd are outside its claim.

## Docker harness lifecycle

`harness.ts` is the scenario facade. `harness/fixture.ts` owns resources and
process registries; `readiness.ts` observes caller-supplied events/panes/processes;
`cleanup.ts` stops/checks owned groups and clients; `lifecycle.ts` owns the
run-local registry and main-process teardown; `types.ts` owns suite-local values. Helpers never create a second fixture lifetime. Synchronous tmux calls
have a five-second SIGKILL bound. Install one trace per fixture, reuse `clear()`,
and refuse a second installation before changing its delegate.

Strip inherited `TMUX`/`TMUX_PANE` from child environments and verify the fixture's private socket before allowing binding writes; the tmux shim refuses unowned socket selectors. Explicit `-S` also admits exact peer sockets registered by live fixtures sharing the same canonical `globalDir`; fixture teardown revokes that peer entry. Every fixture invocation selects its
asserted absolute socket with `-S`; the wrapper refuses `-L`. The run registry
tracks only this run's fixtures and process groups; suite teardown and the
main-process SIGINT/SIGTERM handlers clean them, report survivors and retain
unconfirmed paths. Before stopping a private server, cleanup records each pane's
group and terminal foreground group with their leader start times; it signals a
group only if its leader still matches. Exited-process PGID sentinels (-1 or their
unsigned representation) are gone leader observations; cleanup waits within its
bound for a still-visible group to disappear without signalling it. A group that
still survives without a verifiable leader fails cleanup. An exact no-server response from the owned
private tmux socket permits removing its stale socket inode after reasserting
the private-root boundary. Other failures and changed file types remain errors.
SIGKILL supervision remains outside this boundary.

Readiness failures capture a bounded pane tail, process-group rows and environment key names before cleanup. Group cleanup failures retain bounded `ps` command/status/stderr and group-row snapshots; unavailable diagnostics preserve the original failure and never authorize signalling or deletion.

Unknown group inspection stays pending inside the one-second cleanup bound;
surviving or uninspectable groups fail cleanup. Preserve fixture cleanup order
and error precedence. Pane-launched foregrounds remain scenario-owned: request
shutdown and await the shell's post-exit status plus channel-server absence on both
success and callback failure before harness deletion. Killing the tmux server alone
does not confirm a foreground's final storage writes have settled. Mock providers
settle their hook/reply children and stdio channel server before exit.
`cli-assertions.ts` owns only the strict success envelope
(zero exit, empty stderr, parsed JSON); exact payload projections stay in each
scenario. A different stderr/parsing contract cannot use that helper.

Public-command scenarios select through `test/support/cli-executable.mjs` and
the harness, including explicit descriptors and nested replies. Adapter scenarios
deliberately select the tmux probe, so their results never stand in for public
command acceptance.

The development-only `tmux-probe caller` adds a bounded `diagnostic` only when
caller observation is absent or fails. It records the same command's typed
failure, deadline budget, elapsed time and retained output without another query
or a changed timeout. `outputAvailable: false` means output was not retained,
not that the command produced none. A later probe never explains an earlier
CLI naming failure by itself; keep their evidence separate.
