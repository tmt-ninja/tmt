# Native checks for providers, Herdr and load

Shared native selection, isolation and fixture-build rules are in
[development procedures](../../tmt-dev/references/development.md#native-process-and-shared-tests).

## Provider contracts (opt-in, developer only)

With the supported Claude Code and Codex CLI executables already installed:

```bash
(cd go && env -u TMUX -u TMUX_PANE go test -count=1 -tags nativecompat,providercontract ./internal/adapters/drivers -run '^TestProviderResumeContract$' -args -claude /absolute/claude -codex /absolute/codex)
(cd go && env -u TMUX -u TMUX_PANE go test -count=1 -tags nativecompat,providercontract ./internal/adapters/drivers -run '^TestProviderChannelContract$' -args -claude /absolute/claude)
```

They run only `--version` and the generated resume or `--help` arguments, fail outside
the pinned range and never start a model. Review provider behavior before changing a
pin. Help-parser acceptance does not prove a session can resume. Normal `tmt run` does
not run these checks.

### Evaluator proof

```bash
(cd go && env -u TMUX -u TMUX_PANE go test -count=1 -tags providercontract ./internal/adapters/drivers/codex -run '^TestEvaluatorRequestHoldsNothingElse$' -args -codex /absolute/codex)
```

It runs the installed Codex with the evaluator's exact arguments against a server in
the test, with a private home and no account. The server answers with a hostile tool
call. Run it before raising the evaluator's `MinVersion`, and after a Codex release
that changes its tools. A failure means that the evaluator must become unsupported
until its arguments are fixed.

## Provider setup and lifecycle

`test/native/setup.test.ts` owns CLI consent, stable-launcher repair/removal, the
always-zero bounded hook failure contract and custom `CODEX_HOME` without trust/config
mutation. Setup planning tests use disposable settings files and must preserve user
hook/permission bytes, exact reruns, recovery copies and changed-input refusal,
including symlinked settings (dangling or replaced after planning) and unset, empty,
absolute and relative `CLAUDE_CONFIG_DIR`. Backups are compared byte-for-byte with
private modes; publication continues with a warning above 32 backups in
`.tmt-setup-backups`. Unknown Claude `SessionEnd` reasons yield no lifecycle
observation (a known terminal reason is the positive control). Runtime adapter tests own
payload mapping and stale-end rejection, core/storage tests own session CAS, Docker
owns real pane/process integration. Manual provider acceptance uses a disposable
identity/window and isolated provider settings; no test runs setup against the user's
real provider directory.

## Herdr

`test/native/herdr.test.ts` is skipped unless `TMT_TEST_HERDR` names the pinned
`herdr` 0.9.1. Download it to a scratch directory, never an install path, and compare
its digest:

```bash
gh release download v0.9.1 -R herdrdev/herdr -p herdr-macos-aarch64 -D /tmp/hdrbin
gh api repos/herdrdev/herdr/releases/tags/v0.9.1 -q '.assets[]|select(.name=="herdr-macos-aarch64")|.digest'   # compare:
shasum -a 256 /tmp/hdrbin/herdr-macos-aarch64
mv /tmp/hdrbin/herdr-macos-aarch64 /tmp/hdrbin/herdr && chmod 755 /tmp/hdrbin/herdr
TMT_TEST_HERDR=/tmp/hdrbin/herdr pnpm exec vp test run --config test/native/vitest.config.ts test/native/herdr.test.ts
```

It starts a headless server on a short private socket and fails if any server process
remains. Its carry-over case also needs `TMT_TEST_PREVIOUS_TMT`: an absolute `tmt`
built from a revision before #1082 in its own worktree and target directory.

Driver checks (`tmt-driver-herdr`, independently versioned):

```bash
(cd go && go test -tags nativecompat ./cmd/tmt-driver-herdr ./internal/archtest)
(cd go && go vet -tags nativecompat ./cmd/tmt-driver-herdr ./internal/adapters/herdr)
(cd go && env -u TMUX -u TMUX_PANE go test -tags nativecompat ./internal/adapters/host ./internal/driverprotocol ./internal/hostgrammar)
(cd go && env -u TMUX -u TMUX_PANE go test -tags nativecompat ./internal/cli -run 'Test(FixedPathDriverInstall|ShippedHerdrApproval|ShippedHostApproval)')
```

Without `TMT_TEST_HERDR` use the stand-in conformance cases. The host adapter
owns approval in `go/internal/adapters/host/driver_approval.go`.

## Context and inbox

`TestOutsideContextReadOnly` in `go/internal/cli/preflight_process_test.go` owns the unbound/missing-configuration no-side-effect
checks for `tmt whoami --context`; `identity_context_process_test.go` and
`identity_context_requests_process_test.go` beside it own bound acceptance (independent SQLite snapshots must not change on a
context read). `inbox_command_process_test.go` owns the no-tmux queue, bounded listen, receipt
and reply path; fake-clock unit tests own debounce timing.
