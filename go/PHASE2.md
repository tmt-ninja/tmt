# Phase 2 kit: review, align and fix tmt-go by area

Owner decision (2026-12-05): tmt-go pauses while TUI and GUI finish their current
phase. In Phase 2, tmt-go resumes, and the TUI, GUI and Core squads review, align
and fix the Go port in their own areas. This page is the starting kit. The backlog
itself stays in [PORTING.md](PORTING.md); this page only routes it.

## Build and run tmt-go privately

tmt-go never reads or writes the native root. Its root is `TMT_GO_HOME`; it ignores
`TMT_HOME` and refuses any root that overlaps the native one (see [README](README.md)).

```sh
cd go
GOWORK=off CGO_ENABLED=0 go build -trimpath -o "$PWD/.bin/tmt-go" ./cmd/tmt
export TMT_GO_HOME="$(mktemp -d)"   # a fresh private root per session
env -u TMUX -u TMUX_PANE ./.bin/tmt-go --version
```

- Any tmux use needs a private socket: `env -u TMUX -u TMUX_PANE` plus `-S <private dir>/tmux.sock`,
  asserted not to be the host default before any server command (AGENTS.md, Host tmux safety).
  In Go tests, use `test/tmuxtest`; every tmt-go or native subprocess goes through
  `test/clitest` with private `HOME`, `XDG_*`, `TMT_HOME` and `TMT_GO_HOME`.
- To compare with native, build native from this branch's `rust/` into a private target dir
  (`CARGO_TARGET_DIR=<dir> cargo build -p tmt-cli --bin tmt`) and set `TMT_GO_PARITY_NATIVE`.
  Pairs compare bytes and committed rows, not exit codes alone.
- `go/scripts/install-local.sh` installs `~/.local/bin/tmt-go` beside the native `tmt`. Use it only
  when the owner asks; it never replaces or aliases `tmt`.
- The trial flavor (`-tags nativecompat,trial`) opens a native root. It is lead-owned and is not used
  for Phase 2 work.

## Step 0 (lead): bring native up to date on poc/go

`poc/go`'s `rust/` and `typescript/` last merged `main` on 2026-11-29 (`59dbaf38b3`). On
2026-12-06 `main` is 197 commits ahead (52 of them after the pause; about 11,400 added lines in
`rust/crates` outside `tmt-tui`). Before the areas start, the lead merges `main` into `poc/go`, so
that the parity pairs and the TypeScript allowlist run against current native. The resulting red
pairs become area items. Native changes known to need a Go follow-up:

| Change | Go follow-up | Area |
| --- | --- | --- |
| Schema 102 (#7128 Agy capture-only replies) and 103 (#7302 `terminal_sends`) | Go stops at 101; the trial refuses a newer native root, so port both first | Core (storage) |
| #7185 `tmt terminal` and reading an extra terminal's screen | new command and API | Core |
| #7302 an agent asks to type a line into another member's terminal (Allow card) | request kind, storage, API | Core |
| #7316 global provider launch overrides (`providers.toml`, `tmt providers show`) | new command and launch input | Core |
| #7248, #7255, #7259, #7268, #7358 run/stop: late session start, graceful stop and quit, multi-line script, stop deadline | align run and stop | Core |
| #7363 caller ancestry from native reads (no `ps`); #7359 Codex npm interpreter handoff | align caller and Codex launch | Core |
| #7071 `keptReplies.add`; #7010 Digest one-line wake; #7097 orch legacy jobs import removed; #7179 ASCII state marks | align | Core |
| #7263, #7285 Firestore, Cloudflare and hosted providers removed from native | remove any Go remnants (never ported) | lead |
| #7275, #7277 Intel Mac dropped from installer and release | drop `x86_64-apple-darwin` from `go.yml` dist and installer handoff | lead |
| Ops board changes (#7012, #7175, #7222, #7272, #7278, #7271, #7315, #7329, #7356) | Ops is a Rust extension; Go serves the APIs it calls | TUI |

## State at the pause (2026-12-05 15:xx JST)

Nothing below is on `poc/go` yet; each needs one green run in Phase 2.

- go-1 `go-1/check-combined` (`ada9ee37e5`): afternoon stack (prompt batches, ownerless Codex,
  CLI-13 budget, SQLite oracle, CLI-14 non-tmux idle flush and follow-ups), GO1-03, CLI-20 PATH
  lookup and bound selectors. Run 47481014699 fails only `TestExternalHostPaneReadsMatchNative`
  (`check_host_test.go:205`, "pi advisory was not sent", on both arms): the fixture's Pi advisory
  listener still does not accept the send. The Claude half was fixed (0600 socket mode). Fix the Pi
  fixture first. Then `go-1/cli20-server-id` (`c0a0ebeff5`) stacks on it.
- go-3 `go-3/day` (`123faa0e6e`): `4a3c2823de` adds the Ops live-screen case. Run 47480366071 fails
  on the Go arm only with "Build tmt-ops first: /parity-bin/tmt-ops": the `typescript-parity` job
  does not give the Go arm the `tmt-ops` companion. That is a lead `go.yml` fix, and it blocks every
  Ops suite on Go (TUI area). The next commits (55 resume consumer rows, the driver-switch 'foreign'
  pair) have not run.
- Decided (Ben, 2026-12-05): GO1-11 wake-turn usage-row prune follows native, merged build only.
  When landing `go-1/check-combined`, change its PORTING line "pending Ben authorization" to this decision.
- Decided (Ben, 2026-12-05): Ops `hotkeys install` and `rm` delegate as native in every build.
- Decided (Ben, 2026-12-06): Go must match native tmux call counts in a large session.
  `performance-baseline` and `large-session` e2e become required allowlist cases (Core; the
  baseline needs `TMT_PERFORMANCE_BASELINE=1` in the `typescript-parity` job).

## Per-area parity lists

After the CLI switch (#7594), both TypeScript suites in `go.yml` run the Go CLI.
`native` means process tests. The image collects expanded Vitest cases before
sharding whole files. The gate checks each file/title occurrence and both mixed
SQLite witnesses against the same run. Add scenarios to the suites directly.
The six unavailable or disabled native cases are checked in `go/scripts/typescript-cases.mjs`.
The area estimates below are historical.

- **Core**: storage, `run`/`talk`/`reply`/`result`/`x`/`inbox`, binding and resume, hooks,
  channels, Digest, drivers, extensions, install/setup/upgrade/uninstall, `api`, `orch`,
  `workspace`, `tick` (`go/internal/core`, `adapters/*`, `cli`). PORTING sections go-1 and
  CLI-xx hold the open items.
- **TUI**: the Ops board and the TUI port (`go/internal/tui`, `tuicomponents`, vt100, board paths),
  and the API calls the board makes (`pane.screen`, `terminal.*`; their byte pairs are already
  green, see PORTING CLI-30). Open: the Ops suites below, and PORTING "Isolated Ops hotkeys delegation".
- **GUI**: Colab, Digest web and Remote without the relay, driven through tmt-go's `api`.
  The Colab and Remote extension suites live under `extensions/`; none runs against tmt-go yet.
  Wiring one of them to tmt-go is the GUI area's first item.

### TUI: about 100 cases, about 1 on Go

| Suite | Cases (approx.) | On Go |
| --- | --- | --- |
| `test/native/ops.test.ts` | 77 | 0 |
| `test/e2e/ops.e2e.test.ts` | 21 | 0 |
| `test/e2e/ops-reminder.e2e.test.ts` | 1 | 0 |
| `test/e2e/pane-screen.e2e.test.ts` | 1 | 1 |

### GUI: about 8 cases, about 0 on Go

| Suite | Cases (approx.) | On Go |
| --- | --- | --- |
| `test/e2e/remote-operations.e2e.test.ts` | 7 | 0 |
| `test/e2e/remote-recovery.e2e.test.ts` | 1 | 0 |

### Core: about 647 cases, about 225 on Go

| Suite | Cases (approx.) | On Go |
| --- | --- | --- |
| `test/native/config.test.ts` | 28 | 0 |
| `test/e2e/claude-channel.e2e.test.ts` | 31 | 5 |
| `test/e2e/codex-channel.e2e.test.ts` | 23 | 1 |
| `test/native/extension-install.test.ts` | 18 | 0 |
| `test/native/digest-delivery.test.ts` | 17 | 1 |
| `test/native/identity.test.ts` | 17 | 1 |
| `test/e2e/pane-badge.e2e.test.ts` | 15 | 0 |
| `test/native/cli.test.ts` | 14 | 0 |
| `test/native/response.test.ts` | 14 | 0 |
| `test/native/storage.test.ts` | 14 | 0 |
| `test/native/reply-batching.test.ts` | 12 | 0 |
| `test/native/native-installation.test.ts` | 11 | 0 |
| `test/e2e/identity-lifecycle.e2e.test.ts` | 9 | 0 |
| `test/e2e/run-harness.e2e.test.ts` | 10 | 1 |
| `test/e2e/talk-completion.e2e.test.ts` | 9 | 0 |
| `test/e2e/check-routing.e2e.test.ts` | 8 | 0 |
| `test/native/profile.test.ts` | 8 | 0 |
| `test/native/setup-guided.test.ts` | 8 | 0 |
| `test/e2e/durable-talk.e2e.test.ts` | 11 | 4 |
| `test/e2e/exchange-attention.e2e.test.ts` | 7 | 0 |
| `test/e2e/tmux-adapter.e2e.test.ts` | 7 | 0 |
| `test/native/notes.test.ts` | 7 | 0 |
| `test/e2e/discovery.e2e.test.ts` | 6 | 0 |
| `test/native/uninstall.test.ts` | 7 | 1 |
| `test/e2e/focus.e2e.test.ts` | 5 | 0 |
| `test/e2e/hand-resume.e2e.test.ts` | 5 | 0 |
| `test/e2e/binding-reconciliation.e2e.test.ts` | 13 | 9 |
| `test/e2e/profile-binding.e2e.test.ts` | 4 | 0 |
| `test/e2e/role-lifecycle.e2e.test.ts` | 4 | 0 |
| `test/native/storage-denial.test.ts` | 4 | 0 |
| `test/e2e/activity-hooks.e2e.test.ts` | 3 | 0 |
| `test/e2e/cli-errors.e2e.test.ts` | 4 | 1 |
| `test/e2e/codex-hooks.e2e.test.ts` | 3 | 0 |
| `test/e2e/direct-session.e2e.test.ts` | 3 | 0 |
| `test/e2e/request-context.e2e.test.ts` | 3 | 0 |
| `test/e2e/request-state.e2e.test.ts` | 3 | 0 |
| `test/e2e/retired-commands.e2e.test.ts` | 3 | 0 |
| `test/e2e/routing.e2e.test.ts` | 3 | 0 |
| `test/e2e/runtime-caller.e2e.test.ts` | 3 | 0 |
| `test/e2e/transport-adapter.e2e.test.ts` | 3 | 0 |
| `test/e2e/usage-hooks.e2e.test.ts` | 3 | 0 |
| `test/native/binding.test.ts` | 9 | 6 |
| `test/native/discovery.test.ts` | 4 | 1 |
| `test/native/herdr.test.ts` | 3 | 0 |
| `test/native/inbox.test.ts` | 6 | 3 |
| `test/e2e/claude-hooks.e2e.test.ts` | 2 | 0 |
| `test/e2e/command-options.e2e.test.ts` | 2 | 0 |
| `test/e2e/driver-consent.e2e.test.ts` | 2 | 0 |
| `test/e2e/extension-upgrade-notice.e2e.test.ts` | 2 | 0 |
| `test/e2e/grouped-session.e2e.test.ts` | 2 | 0 |
| `test/e2e/identity-rename.e2e.test.ts` | 2 | 0 |
| `test/e2e/nested-host-hooks.e2e.test.ts` | 2 | 0 |
| `test/e2e/notes-path.e2e.test.ts` | 3 | 1 |
| `test/e2e/session-routing.e2e.test.ts` | 8 | 6 |
| `test/e2e/transport-safety.e2e.test.ts` | 4 | 2 |
| `test/native/caller-pane-budget.test.ts` | 2 | 0 |
| `test/native/focus.test.ts` | 2 | 0 |
| `test/native/identity-context.test.ts` | 2 | 0 |
| `test/native/identity-status.test.ts` | 2 | 0 |
| `test/native/storage-fixture.test.ts` | 2 | 0 |
| `test/native/talk-interruption.test.ts` | 2 | 0 |
| `test/e2e/change-cursor.e2e.test.ts` | 1 | 0 |
| `test/e2e/completion.e2e.test.ts` | 1 | 0 |
| `test/e2e/driver-switch.e2e.test.ts` | 1 | 0 |
| `test/e2e/durable-identity.e2e.test.ts` | 1 | 0 |
| `test/e2e/extension-context.e2e.test.ts` | 2 | 1 |
| `test/e2e/identity-context-requests.e2e.test.ts` | 2 | 1 |
| `test/e2e/identity-retention.e2e.test.ts` | 1 | 0 |
| `test/e2e/identity-status.e2e.test.ts` | 1 | 0 |
| `test/e2e/large-session.e2e.test.ts` | 1 | 0 |
| `test/e2e/multi-server.e2e.test.ts` | 6 | 5 |
| `test/e2e/performance-baseline.e2e.test.ts` | 1 | 0 |
| `test/e2e/preamble-lifecycle.e2e.test.ts` | 2 | 1 |
| `test/e2e/recent-responses.e2e.test.ts` | 1 | 0 |
| `test/e2e/reply-child-lifecycle.e2e.test.ts` | 1 | 0 |
| `test/e2e/response-integrity.e2e.test.ts` | 1 | 0 |
| `test/e2e/skill-reminder.e2e.test.ts` | 1 | 0 |
| `test/e2e/tmux-trace.e2e.test.ts` | 3 | 2 |
| `test/native/answer.test.ts` | 1 | 0 |
| `test/native/caller-isolation.test.ts` | 1 | 0 |
| `test/native/check.test.ts` | 4 | 3 |
| `test/native/extension-upgrade-proof.test.ts` | 2 | 1 |
| `test/native/skill-refresh.test.ts` | 2 | 1 |

Core suites already fully on Go are omitted from this table.


## Go CI/CD (Ben 2026-12-07: part of the port, not after)

Owner: tmt-go-lead (go.yml). Implementer: core-codex, reviewed by the lead.
Second reviewer and design discussion partner (Ben 2026-12-07): core-agy, for
the measurement and plan and for every go.yml change. core-agy reviews and
comments only: it makes no commits and no edits.
Runs alongside the remaining port; it does not wait for PORTING to empty.

Measured 2026-12-07 on `poc/go` `dea4487b03`: eight comparable
dispatches had a 43.6-minute median wall (47.0 p90) and 234 median
job-minutes. Median race was 20.0 minutes, native-pairs 16.2, TypeScript
native/e2e 30.7/27.6, and the longest Colab shard 36.8. This sample
supersedes the earlier Go timing estimate. The linked measurement
includes the full cohort and per-step costs.
[Measurement and plan](https://github.com/tmt-ninja/tmt/issues/6938#issuecomment-7476401416)

Job timings in seconds from the eight-run baseline (six dist jobs
completed). Stage medians are independent, so their sum can differ from
the median job wall time.

| Job | Wall median / p90 | Setup | Build and fixtures | Test |
| --- | ---: | ---: | ---: | ---: |
| Go test (Linux) | 554 / 609 | 11 | 88 | 452 |
| Race | 1,198 / 1,567 | 10 | 41 | 1,141 |
| Native pairs | 973 / 1,101 | 9 | 110 | 852 |
| Dist | 140 / 185 | 11 | 122 | — |
| TypeScript native | 1,842 / 2,075 | 21 | 512 | 1,293 |
| TypeScript E2E | 1,656 / 2,032 | 23 | 510 | 1,120 |
| Colab shard 1 | 1,314 / 1,680 | 80 | 156 | 1,073 |
| Colab shard 2 | 2,047 / 2,615 | 69 | 159 | 1,819 |
| Colab shard 3 | 2,207 / 2,813 | 79 | 171 | 1,966 |
| Colab shard 4 | 1,995 / 2,422 | 87 | 160 | 1,747 |

The split-cache pilot is parked. Only 20 of 40 recent workflow runs
had a previous run on the same ref, an upper bound on branch-local
reuse. Existing setup-go archives account for about 7.7 GB of the
shared repository quota. The active proposal disables setup-go caching
and records per-stage timings. Next come race shards, then TypeScript
and Colab parallelism, then same-run reuse of parity preparation.
[Cache decision](https://github.com/tmt-ninja/tmt/issues/6938#issuecomment-7476713591)

The nine standalone race shards run every identity in an independently
discovered inventory exactly once. The gate compares their top-level
skips with the ordinary Ubuntu and workspace-budget results from the
same run. The detector instruments in-process Go code. Executables
built by child fixtures use their normal build without the detector.
The merged `nativecompat` race job derives its selection from the
standalone runtime skips in the same run. It races the discovered
complement with the native oracle unset and checks exact execution.
The gate reports identities absent from the merged build and prints
residual runtime skips with any diagnostic emitted by the test.
Neither category counts as executed coverage.

Download the run's `go-race-*` artifacts into one directory, keeping
the per-artifact folders, and check out the tested revision. Replay the
gate without tmux from the repository root:

```sh
python3 go/scripts/race-shards.py verify <receipt-dir>
```

If it fails, inspect the named package and test in the ordinary and
race logs. For a missing receipt, check the named producer job and its
artifact upload. Fix a selection or fixture discrepancy at its source.
If a test deliberately differs under the detector, bring that identity
and both outcomes to review before changing the comparison.

Done condition:

- A full dispatch has no job over 8 minutes and a median wall under 10.
- The race job is sharded or scoped by package with the same tests in total
  (no test dropped or newly skipped; the union equals the live inventory).
- Measure the value and quota cost of any cross-run cache before enabling it.
- Path filters skip jobs a change cannot affect, with the rule written here.
- A table names each parity job (typescript-parity, native-pairs,
  colab-parity) as "retires at the switch" or "stays", with what replaces it.
- The dist and release path for the Go binary is written and exercised once
  on `poc/go` without publishing.

- The plan follows current practice, checked on the web (Ben 2026-12-07):
  core-codex's measurement and plan and core-agy's review each check current
  sources (Go release notes and the go command's build and test cache
  behaviour, setup-go and GitHub Actions cache guidance, race-detector cost
  and sharding approaches, test splitting tools, runner sizing, release
  tooling), and the pinned Go version against the latest stable. Each
  practice is listed below with its link, the date read, and "adopt" or
  "decline" with the reason. The full cited list is a comment on #6938.

Never loosen a bound or an assertion to meet a time, and never count a
skipped test as coverage.

When main changes Colab acceptance cases, inspect Playwright discovery before updating
the pinned counts in `go/scripts/colab-parity-identities.mjs`.

Current practices reviewed **2026-12-07**:

| Practice | Decision and reason | Source |
| --- | --- | --- |
| Go version | Adopt the tested 1.27.4 pin, also the latest stable on the read date. Evaluate security updates separately. | [Go releases](https://go.dev/doc/devel/release#go1.27.0), [Go 1.27 notes](https://go.dev/doc/go1.27) |
| Go cache behavior | Keep same-job compiler reuse and `-count=1` so commands run the actual tests. | [Go build and test caching](https://pkg.go.dev/cmd/go#hdr-Build_and_test_caching) |
| Actions caches | Disable the setup-go composite cache. Decline the split-cache pilot because the measured reuse and expected savings do not justify its shared quota cost. Consider same-run artifacts for repeated builds. | [setup-go v5](https://github.com/actions/setup-go/blob/v5/src/cache-restore.ts), [GitHub caching](https://docs.github.com/en/actions/reference/workflows-and-actions/dependency-caching), [Rust cache](https://github.com/Swatinem/rust-cache), [BuildKit cache](https://docs.docker.com/build/cache/backends/gha/) |
| Race and test splitting | Adopt duration-weighted exact-identity sharding without dropping tests. Decline external splitting tools and automatic retries. Go supplies test identities and JSON timings. | [Race overhead](https://go.dev/doc/articles/race_detector#Runtime_Overhead), [Go test flags](https://pkg.go.dev/cmd/go#hdr-Testing_flags), [Timing-based splitting](https://circleci.com/docs/guides/optimize/parallelism-faster-jobs/), [gotestsum](https://github.com/gotestyourself/gotestsum) |
| Runner size | Adopt existing standard Linux runners for like-for-like measurement. Decline larger runners for the pilot. | [Hosted runner specs](https://docs.github.com/en/actions/reference/runners/github-hosted-runners#standard-runners-for-public-repositories) |
| Changed-path dispatch | Adopt conservative opt-in filtering with an explicit full-run fallback. Decline trigger-only selection as proof of coverage. | [GitHub diff comparisons](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-syntax#git-diff-comparisons) |
| Packaging | Decline GoReleaser adoption. Reuse existing archive, notice, index and verification contracts and rehearse without publishing. | [GoReleaser builds](https://goreleaser.com/customization/builds/builders/go/), [Archives](https://goreleaser.com/customization/package/archives/) |

## Fix-PR rule on poc/go

1. Branch `<squad>/<topic>` off `poc/go`, in your own worktree. Never edit `main`, open a PR
   into `main`, or change `.github` on `main`. The `go.yml` on `poc/go` is lead-owned.
2. Port native exactly. Read the native code first and cite it in the commit. Never fit native
   to a test, loosen a bound or an assertion, or add a silent filter. A known divergence gets an
   explicit assertion and a PORTING line.
3. Dispatch `gh workflow run go.yml -R tmt-ninja/tmt --ref <branch>` yourself, and watch it with
   one background watcher. Read failed logs and fix them. A tracked flake gets one rerun.
4. When it is all green, open a PR with base `poc/go`, or send the SHA and run id to tmt-go-lead.
   The owning squad lead reviews the Go diff against its native code. tmt-go-lead reviews
   cross-area seams, CI and these rules, then fast-forwards `poc/go` to keep it linear.
5. One owner per Go package at a time: claim it in your PORTING section before editing. Changes
   to `internal/ports`, `internal/home`, `archtest`, `go.mod` or `go.yml` go through tmt-go-lead.
6. Hosted CI is the shared bottleneck while the infra host rule forbids local suites. Push a stack
   as one tip branch and one run, and cancel only your own superseded runs.
