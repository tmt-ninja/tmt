# Development

The `go/` module owns the shipped CLI. The nested `typescript` pnpm
workspace owns private developer tooling for Vitest, fixtures and release
verification; it is not an npm product or a CLI fallback. Repository policy is in
[AGENTS.md](../../../../AGENTS.md), architecture ownership in [ARCHITECTURE.md](../../../../ARCHITECTURE.md)
and conventions in [coding patterns](coding-conventions.md). This guide holds the commands and
gates every change shares; per-area procedures live in the skills below.

| Working on                                                                                             | Load                                                                        |
| ------------------------------------------------------------------------------------------------------ | --------------------------------------------------------------------------- |
| Release workflows, CI selection, archives, installer, upgrade, release PRs, release tracking           | [tmt-release](../../tmt-release/SKILL.md) (`references/ci-selection.md`)    |
| Docker E2E, native process fixtures, test helpers and cleanup, smoke matrix, provider and Herdr checks | [tmt-e2e](../../tmt-e2e/SKILL.md) (`references/test-boundaries.md`)         |
| Core runtime internals: identity, bindings, requests, storage, hosts, drivers, channels, installer     | [tmt-core-runtime](../../tmt-core-runtime/SKILL.md)                         |
| Driver, runtime, completion, request-ID and CLI-style focused checks                                   | [tmt-dev](../SKILL.md) (`references/focused-checks.md`)                     |
| Ops extension and board                                                                                | [tmt-ops-dev](../../tmt-ops-dev/SKILL.md)                                   |
| Internal TUI markup (`tmt-tui`)                                                                        | [tmt-tui](../../tmt-tui/SKILL.md)                                           |
| Remote door and embedded browser client                                                                | [tmt-remote](../../tmt-remote/SKILL.md)                                     |
| Colab executable, app and browser client                                                               | [tmt-colab](../../tmt-colab/SKILL.md)                                       |
| Site shell/components                                                                                  | [tmt-design](../../tmt-design/SKILL.md)                                     |
| Blog/handbook prose/translations                                                                       | [site/README.md](../../../../site/README.md)                                |
| Browser UI leaf and design tokens                                                                      | [design/browser-ui](../../../../design/browser-ui/README.md) (tmt-gui-lead) |
| Adding or moving files                                                                                 | [tmt-layout](../../tmt-layout/SKILL.md)                                     |

## Setup

Use the Node/Corepack pins in `.github/actions/setup-tooling/action.yml` and pnpm
from `typescript/package.json`. The CLI, extensions and Herdr share the Go
toolchain pinned in `go/go.mod`. For historical releases follow the pinned
revision's toolchain and [release procedures](../../tmt-release/SKILL.md).
Remote-client tests need `python3` for the independent byte-fixture
oracle, shell completion needs Bash and Zsh, and runtime proof needs macOS
developer tools or Linux `readelf`.

```bash
(cd typescript && corepack pnpm install --frozen-lockfile)
(cd go && go version)
```

Run pnpm from `typescript/` and Go commands from `go/`. Use the
pinned pnpm lockfile, not another package manager. `better-sqlite3` is a
development-only independent SQLite oracle, never a reason to reopen native
schema state through Node.

Never install the product globally while testing. Isolate application state,
provider directories, prefixes, sockets and child processes in a task-owned
temporary root. Register cleanup when creating it (`t.TempDir()`, `finally` or
a shell exit trap). On success or failure, stop and reap children before removing
the root. Follow [sandbox disposal](#native-process-and-shared-tests) if exit is uncertain.

## Keep local development from filling the disk

**Use one dedicated worktree for the life of a PR.** Before adding one, check
whether you already have the branch checked out. Resume edits, checks and review
fixes there after checking `git status --short --branch`. Preserve local changes.
Never reuse another seat's checkout. Only repurpose your own idle worktree if
it is clean and its previous branch is pushed or merged.

Do not recreate or rewrite the whole tree between steps. Inspect other revisions
with `git show <rev>:<path>` or `git diff`. Rebase in place when integrating a
changed base before review. Rerunning a check alone needs no checkout or rebase.

Before a Docker suite, run the read-only disk check. It prints free
space against `TMT_DISK_WARN_GB` (the script owns its default) and `docker system df`, and
deletes nothing:

```sh
scripts/dev-disk-check.sh
```

Below the threshold, stop and tell the maintainer. Delete only what you created,
and never restart Docker Desktop.

- **One image tag per worktree.** Name every local verification image after the
  worktree so a rerun replaces it; a tag never names a PR or issue:

  ```sh
  worktree=$(printf %s "$(basename "$(git rev-parse --show-toplevel)")" | tr 'A-Z' 'a-z' | tr -c 'a-z0-9_.-' '-')
  docker build -t "tmt-performance:$worktree" ...   # <purpose>:$worktree
  ```

  `pnpm test:e2e` already uses a per-run tag and removes it on exit.

- **Do not schedule Docker build-cache pruning.** No `docker ... prune` is
  part of this development workflow; follow the disk threshold above.

- **Reuse build caches across checks.** Keep the configured Go build cache.
  Do not clear it or set a fresh `GOCACHE` per step. Build before setting a
  private test `HOME` so the default Go cache stays warm. Keep product binaries
  in the worktree or its private fixture directory.
- **Remove a worktree when its PR merges**, in the same turn, following
  [AGENTS' delivery lifecycle](../../../../AGENTS.md#delivery-lifecycle) and
  [`scripts/dev-worktree-remove.sh`](../../../../scripts/dev-worktree-remove.sh):

  ```sh
  scripts/dev-worktree-remove.sh <worktree-path> [<pr-number>]
  ```

  Name its own merged PR. Omit it without a PR when HEAD is on `origin/main` or
  the pushed upstream.

  Its usage header explains what it proves. If it refuses, stop and ask the maintainer;
  never remove by hand, with `--force`, or by deleting the branch. Only after it
  succeeds, remove that worktree's images (`docker image rm "<purpose>:$worktree"`).

On the shared Mac, use [dev-cleanup.py](../../../../scripts/dev-cleanup.py)
for disposable files outside worktrees. Run `python3 scripts/dev-cleanup.py new <seat> scratch`
(or `evidence`) and keep the printed path. After merge and verified process cleanup,
run `python3 scripts/dev-cleanup.py release <seat> <path>` only for your own
finished directory. Keep durable evidence on GitHub. Released scratch waits at
least 48 hours and evidence 72 hours, including time since the last write.
Legacy paths and worktrees stay outside this sweep.

After merge, check existing Ops jobs and register once. Ops delivers the
instruction to the seat. The first local day is preview only for review.
Later daily runs apply the guards automatically.

```sh
tmt ops sq cron add tmt-infra infra-codex --at 04:30 --priority low --identity infra-codex \
  'Execute python3 scripts/dev-cleanup.py daily --apply from reviewed main now. Retain the JSONL manifest as evidence. Send the first preview to Infra for review and report errors or holds.'
```

The default sweep only reports. The Go build cache is disposable because Go
rebuilds missing entries. Above 40 GB allocated, trim oldest mtime first, only
after 6 hours untouched. Running builds are safe: Go refreshes an entry it
reuses. Leave the cache above the soft cap when candidates run out. Never wipe it.

## Run the workspace CLI

Build the shipped flavor by name into a task-owned directory. It uses the same
data paths as the installed CLI, so use a private HOME and `TMT_HOME` for tests.

```bash
(
  set -eu
  build_dir=$(mktemp -d)
  trap 'rm -rf -- "$build_dir"' EXIT
  (cd go && go build -trimpath -tags nativecompat -o "$build_dir/tmt" ./cmd/tmt)
  mkdir "$build_dir/home"
  HOME="$build_dir/home" TMT_HOME="$build_dir/state" "$build_dir/tmt" --version
)
```

The untagged build is the isolated `tmt-go` development and test flavor. Native
process tests and extension fixtures use the explicitly selected binary for the
current checkout. Extensions receive it as `TMT_EXECUTABLE` when invoked by Core.
Interfaces: [extension API](../../../../contracts/extension-api.md) and
[MCP](../../../../contracts/mcp-v1.md).

## Go checks

Run from `go/`. Local Go checks use `-trimpath` (Claude seats get it from
`.claude/settings.json`) so worktrees share compiler output. Keep tags, cgo and
instrumentation as required. Do not set user-wide `GOFLAGS`. Follow [host tmux safety](../../../../AGENTS.md#host-tmux-safety)
even with the caller variables removed. Use the shared `go/test/tmuxtest` harness
for a private `-S` socket and verify it differs from the host default before
any server command.

```bash
env -u TMUX -u TMUX_PANE go build -trimpath ./...
env -u TMUX -u TMUX_PANE go vet -trimpath ./...
env -u TMUX -u TMUX_PANE go test -trimpath ./...
env -u TMUX -u TMUX_PANE go build -trimpath -tags nativecompat ./...
env -u TMUX -u TMUX_PANE go vet -trimpath -tags nativecompat ./...
env -u TMUX -u TMUX_PANE go test -trimpath -tags nativecompat ./...
```

Run hosted checks for cases requiring private tmux or native-process fixtures
when the development host does not permit those tests. Follow
[Core CI](../../tmt-release/references/ci-selection.md#core-workflow) for the
required gates and supplemental runs. Format changed Go code with `gofmt`.

### Architecture guard

Run `env -u TMUX -u TMUX_PANE go test -trimpath ./internal/archtest` from `go/`.
These tests enforce import, effect and test execution boundaries.
Exercise positive and negative fixtures
when editing a guard and restore the checkout exactly.

## Native process and shared tests

Core unit tests live beside Go code and shared Go harnesses in `go/test/`.
JavaScript suites live under `typescript/test/{native,e2e,tooling,support}/`.
Use [testing boundaries](../../tmt-e2e/references/test-boundaries.md#evidence-boundaries)
for isolation. Fixtures inherit no caller, provider, recursion or color state.
Set `TMT_AGENT=1` and `BROWSER` to a no-op; pass `--no-open` or `--json` where
supported. Follow [`ci.yml`](../../../../.github/workflows/ci.yml) for the Core
descriptor and selected peers, or the [installation fixture procedure](../../tmt-release/references/installation-fixtures.md#process-fixture-builds).

**Rules.**

- Prove the missing-native negative control and the selected-native positive
  control. Child processes are finite, stopped and reaped before fixture deletion,
  and signalled only when task-owned. Never use host tmux, global provider state or
  process-wide environment mutation as setup.
- A settled or deleted batch is not process completion: retain each detached
  worker's exact process incarnation and confirm its exit in scenario cleanup.
- Use `withSandbox` for callback-owned fixtures. Disposal stops outstanding
  commands before deleting files; an unconfirmed process group is never signalled,
  and unconfirmed cleanup fails and reports the retained fixture path instead of
  deleting possibly live state. Lifecycle regressions live in
  `test/tooling/cli-process.test.ts`. On Linux a post-callback cwd guard fails on
  resident processes; it is skipped on macOS.
- `typescript/test/fixtures/storage-history/` is frozen evidence. For schema changes
  update `typescript/test/native/storage-fixture.ts` and the explicit
  migration/table assertions, then run the complete process suite; Go storage
  tests do not replace process-level migration and future-version rejection.
- Tooling tests: `(cd typescript && corepack pnpm exec vp test run --config vitest.config.ts test/tooling)`.

## Docker E2E

For lifecycle, transport, identity, talk or cleanup changes, run one focused
private tmux and caller lifecycle selection for the affected scenarios. Run it
twice only when a lifecycle or transport change needs repeat evidence for leaks,
cleanup ordering or non-idempotent teardown; record why.

```bash
(cd typescript && TMT_E2E_FILES="affected.e2e.test.ts" corepack pnpm test:e2e)
```

Replace the example with the affected plain file names, space-separated.

Docker selection knobs and shard balancing: [E2E scenarios](../../tmt-e2e/references/e2e-scenarios.md#selection-and-sharding).

The harness must not reach a host tmux server or a real agent; its image and
[harness rules](../../tmt-e2e/references/e2e-scenarios.md#harness-rules) are tmt-e2e's.

Ordinary developer checks:

```bash
(cd typescript && corepack pnpm check)
(cd typescript && corepack pnpm test:run)
```

`pnpm check` is the quality entrypoint for all retained tooling (`pnpm type:check`,
`pnpm lint`, `pnpm format:check` run its parts); `pnpm docs:format:check` covers
docs. Neither replaces the Go checks, the native process suite or Docker runs.

## Tooling migrations

Formatter migrations preserve per-owner options and code/docs selections; separate
mechanical output from configuration and record regeneration/equivalence evidence.
Lint migrations preserve owner file arguments, plugins, warnings and exit behavior.
Compare effective rules and diagnostic multisets; report newly enabled defaults.
`format-workspace.mjs` and `lint-config.mjs` own these selections; compiler checks
stay separate until an equivalence decision.

## Conventional PR title checks

The type policy is `CONVENTIONAL_PR_TYPES` in `typescript/scripts/pr-title-check.mjs`; the
[release reference](../../tmt-release/references/native-release.md#conventional-pr-titles) owns the rest.

## Installed guidance source ownership

`skills/tmt/SKILL.md` and `skills/tmt-inbox/SKILL.md` are the canonical
installed guidance, one versioned bundle; core install exposes only these. The
binary embeds its own copy in `go/internal/adapters/skills/guides`, where `{{binary}}` stands for
the command name: change both together; never add provider-specific copies. Follow the mandatory
[installed-guidance verification](../../tmt-core-runtime/references/install-architecture.md#installed-guidance-verification)
for byte, publication, isolation and provider-behavior checks.

## Project tracking

Read progress in [tmt-ninja project 1](https://github.com/orgs/tmt-ninja/projects/1), filtered
to `label:epic`. Trackers use `Epic: <name>` and label `epic`; only native direct
sub-issues count. Umbrella/findings-log issues stay outside. Never set, clear
or wait for the retired Project `Epic` field.

Project fields:

- `Squad`: the squad whose lead owns the issue.
- `Owner`: reserved; leave empty.
- `Status`: `Todo` (not started); `In Progress` (implementation started, including
  draft or stacked PRs); `In Review` (a PR is ready or queued; in a stacked chain
  while any PR is queued); `Merged` (the last required PR is on `main` and a
  release is pending; a `Fixes #N` merge sets it); `Released` (every affected
  product has a published tag containing the closing merge commits; release
  automation sets it and fills `Released in`); `Done` (closed without a delivering
  merged PR, delivery confined to never-shipped leaves, or only parked-product waits;
  release automation sets it). Automation skips trackers: their lead sets Status,
  keeps a parked tracker `Todo`, sets `Released` once it is in use and its gates pass
  (operating on `main` for CI/tooling/release machinery), and never reopens a
  delivered milestone for optional future children.
- `Agents`: comma-separated agents actively building or coordinating it now, lead
  first; reviewers who build nothing are not listed. Removing a member from
  `Agents` is part of its retirement checklist.
- `Priority`: `urgent`, `xhigh`, `high`, `med`, `low`; squads take work in this order.
  The maintainer ranks epics; empty means parked/unranked on epics.
  PM/leads triage other issues. The maintainer sets `urgent` for meteor feedback:
  a broken main flow, data loss or a regression in a fresh release.
- `Released in`: release automation records the containing product tags.

Tracker rules:

- One lead per tracker, recorded in `Squad`. That lead writes its Status
  and body; each child keeps the Status and Agents of the lead doing the work.
- The tracker body is a short `Now / Next / Blocked` summary
  ([tracker body procedure](../../tmt-pm/SKILL.md#tracker-body)).
- New epics require the maintainer's approval; leads propose them through tmt-lead.
  No agent creates one on its own. Epic work requires the maintainer's explicit go; until
  then its issues stay `Todo`. Leads/PM freely open children below approved epics:
  one outcome and acceptance criteria each; one PR may close several of them
  ([Delivery lifecycle](../../../../AGENTS.md#delivery-lifecycle)).
- [PM procedure and cadence](../../tmt-pm/SKILL.md#cadence) own scheduled checks,
  daily reports, event-driven lead updates and the GraphQL budget.

## Waiting on CI and the merge queue

```sh
scripts/ci-wake.sh <pr> --identity <self> [--until checks|merged] [--interval <s>] [--cap <s>]
```

Follow the [wait rule](../../../../AGENTS.md#delivery-lifecycle). In Claude Code, run it with
`--foreground` in a background Bash call: the finished task wakes the session and its output
carries the outcome, so no message follows. Other seats rely on one urgent TMT notification. In Codex and
`agy`, start `sh <repo-worktree>/scripts/ci-wake.sh <pr> --identity <self> --foreground`
as its own provider-native retained background task (in `agy`, use `run_command`
with `WaitMsBeforeAsync`, for example `500`). Keep the session identifier and
check startup output before ending the turn. A completed terminal command alone cannot
wake Codex. Sleep holds even urgent messages. Report a hold to the lead and keep
the log path. With jq installed the launcher checks current receiving. A hold at
send time leaves the outcome and request ID in the log. Do not resend.
Run the tracked script from a repository worktree. Never use
a copy, `nohup` or `&`. The [waiter header](../../../../scripts/ci-wake.sh) owns
provider launch details, failure confirmation, bounds, logs and exit codes.

The Codex [wait guard](../../../../scripts/hooks/codex-wait-guard.mjs) denies
waits and polls by default. Never disable or bypass it, or wait, sleep or poll
from the main session. Use `scripts/host-health.sh --gate` once only for host capacity.
Edit files with `apply_patch` and run each check as its own command.

## Review and evidence

Follow [AGENTS](../../../../AGENTS.md#ownership-and-review) for review and
[verification quality](../../../../AGENTS.md#verification-quality) for evidence.
