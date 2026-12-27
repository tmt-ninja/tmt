# Docker E2E scenarios and harness

Run-count requirements and isolation are in
[development procedures](../../tmt-dev/references/development.md#docker-e2e).

## Selection and sharding

`TMT_E2E_FILES="ops.e2e.test.ts"` (space-separated plain file names) limits the
run; the image anchors each name as `test/e2e/<name>` because vitest filters by
substring. `TMT_E2E_ADAPTER_TESTS=0` skips compiling and running the Go adapter
tests. By default Docker compiles `go/internal/adapters/runtime` with
`-tags nativecompat,pinnedprocps`. On shard 1, `e2e-adapter-tests.mjs` compares
native process observations and ancestry with pinned procps (2:4.0.2-3).
It checks the exact names and requires one pass per case. Docker scenarios
exercise tmux 3.3a-3 through the Go tmux probe. CI
runs three shards behind the required `Docker E2E` gate, balanced by
`typescript/test/e2e/shard-weights.json` through `typescript/scripts/e2e-shards.mjs`
(refresh weights from a full run when shards drift; a guard fails if a scenario is
missing or assigned more than once).

## Scenario ownership

Name scenarios for the behavior or adapter they verify. Native-process tests inspect
public contracts and independent stored state; Docker adds real tmux and process
ordering. Consolidate only after mapping setup, causal action, assertions and
failure/cleanup observations; the basic badge case belongs to `pane_badge`.

A name with `_` is the Go process test `go/internal/cli/<name>_process_test.go`; the
others are `typescript/test/e2e/<name>.e2e.test.ts`.

| Test file(s)                                                   | Distinct evidence                                                                                                                                                                                                                                                 |
| -------------------------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `binding_reconciliation`                                       | Publication races, uncertain endpoint evidence, scoped/global discovery, binding transitions, live listing                                                                                                                                                        |
| `marked_binding`                                               | Explicit marked-pane selection, frozen target evidence, server isolation, mark preservation                                                                                                                                                                       |
| `durable_identity`, `identity_lifecycle`, `identity_retention` | Stored identity/profile continuity, pane/server lifecycle, retirement                                                                                                                                                                                             |
| `check_routing` vs `capture_limits`                            | Real target/server resolution and capture failures vs numeric/configuration bounds                                                                                                                                                                                |
| `profile_binding` vs `role_lifecycle`, `profile`               | Verified caller/retired-name ownership vs restart, file input, validation, concurrent writes                                                                                                                                                                      |
| `talk_completion` vs `durable_talk`                            | Observer interruption, attribution, uncertain delivery vs inline input, size bounds, concurrency, retries                                                                                                                                                         |
| `exchange_watermarks` vs `exchange_attention`                  | Gated revision/watermark state, late finals vs config isolation, redaction, rebind access                                                                                                                                                                         |
| `tmux-adapter`, `transport-adapter`                            | Explicit adapter-probe evidence (caller/inventory/markers; delivery/capture stages), not public CLI success                                                                                                                                                       |
| `pane_badge`, `pane-badge`                                     | Pane-only badge composition, user ownership, shared theme preservation, rendering, conflicts, cleanup                                                                                                                                                             |
| `executable-selection`, `smoke`                                | Harness selection, causal nested replies, startup and cleanup controls                                                                                                                                                                                            |
| `claude-channel`, `claude_channel`, `codex_channel`            | Channel delivery against a mock `claude` or model-free `codex-channel-fixture`: no paste to an opted-in pane, crash cleanup, plain paste kept                                                                                                                     |
| `hand_resume` (private tmux), `hand-resume` (external hosts)   | Claude/Codex lifecycle and explicit-bind session admission on private tmux and external hosts; live/stopped, nested, pane-process and different-driver refusals; stored unbound diagnostics, working activity and retained final text                             |
| `reply_batching`, `reply-batching` (attached PTY)              | Fixed pane windows, disabled grouping, binding-replacement fencing, real attached PTY key debounce, worker/log cleanup; its Python fixture owns and reaps a tmux client so real key bytes reach `client_activity` (control-mode `send-keys` is not user activity) |

## Harness rules

The harness builds its pinned image, then runs it with `--network none`, private
tmux sockets and deterministic mock agents. The wrapper's `--init` is part of
orphan-child cleanup evidence. The image leaves the selector unset to exercise the
default Go CLI at `/workspace/go/bin/tmt`.

Hosted CI Docker jobs use a best-effort mirror for unchanged digest-pinned base images. Local `pnpm test:e2e` is unchanged.

- `typescript/test/e2e/cli-assertions.ts` owns `expectJsonResult` (success envelope
  only); scenarios keep their exact payload assertions and independent SQL oracles.
  Do not build a permissive shared schema or import product types to manufacture
  expected results.
- Scenario imports use the `typescript/test/e2e/harness.ts` facade; fixture,
  readiness, cleanup and types live under `typescript/test/e2e/harness/`
  ([ownership](test-boundaries.md#evidence-boundaries)).
  Synchronous fixture tmux calls fail after five seconds and kill the client;
  scenario timeouts stay required. Install a fixture's tmux trace once and reuse
  `clear()`.
  A scenario with several slow stages divides its own timeout with `StageBudget`
  (`typescript/test/e2e/stage-budget.ts`): each wait gets the time left minus a
  cleanup reserve, and a stalled stage fails by name before the framework's timeout.
  Private-server pane borders are visible by default; the badge hint case opts out.
- Shared cross-suite utilities go in `typescript/test/support/`; helper tests go in
  `typescript/test/tooling/` and must prove rejection as well as positive behavior.
  The import-direction guard checks these boundaries without Docker.
- The E2E image builds the shipped Go `tmt` and the Go `codex-channel-fixture`
  for channel scenarios; explicit `--channel` sessions wait for the private Ready
  record matched to the foreground, and plain controls keep their foreground-only gate.
- A performance probe never gates on latency; see
  [performance probes](performance-probes.md).
