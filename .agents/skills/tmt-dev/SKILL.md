---
name: tmt-dev
description: Implement, review, or maintain TMT repository changes with the project's issue, architecture, verification, and review gates.
---

# TMT development

Developer workflow, not end-user CLI guidance. [AGENTS](../../../AGENTS.md) owns
required reading, conventions, delivery/review, safety and evidence rules.
[ARCHITECTURE](../../../ARCHITECTURE.md) owns cross-cutting seams; area skills own
their architecture. Follow those owners rather than repeating policy here.

## Procedure routing

Read the relevant reference sections before running checks:

- [Coding and verification patterns](references/coding-conventions.md): language
  conventions, command/effect patterns, transaction rules and detailed test techniques.
- [Development procedures](references/development.md): setup, disk/worktrees,
  Go builds for the CLI, extensions and Herdr, tooling checks, Project tracking and CI wake.
- [Focused checks](references/focused-checks.md): driver/runtime, request-ID,
  caller lifecycle, output style and executable-fixture publication checks.
- [Host slots](references/browser-slot.md): every heavy local job, Playwright or Chromium run.
- [tmt-layout](../tmt-layout/SKILL.md): additions, moves and the tracked-file guard.
- [tmt-e2e](../tmt-e2e/SKILL.md): native fixtures, Docker/tmux scenarios, isolation
  and cleanup; its evidence is separate from tooling tests.
- [tmt-model-eval](../tmt-model-eval/SKILL.md): evaluations of shorter prompts, skills or guides, and
  comparisons of models and effort levels.
- [tmt-release](../tmt-release/SKILL.md): archive, installer, upgrade, publication,
  release-line and CI selection work. A raw-binary smoke is not archive evidence.

## Implementation checks

Identify affected inputs/outputs, transitions, ownership and failure paths before
choosing checks. Reuse existing ports/helpers; map observable assertions across
replacements, not just test totals. When a workflow spans PRs, inspect its integrated
ownership, transitions, retries and partial-failure cleanup.

For Core changes, use the [Go checks](references/development.md#go-checks) and
[architecture guard](references/development.md#architecture-guard). Follow the
[publication controls](references/focused-checks.md#executable-fixtures-and-snapshots)
for executable fixtures.
For installed-agent guidance, use [installed guidance verification](../tmt-core-runtime/references/install-architecture.md#installed-guidance-verification):
matching bytes alone do not prove invocation behavior. Process/archive producers
must supply CLI and independently owned companions; the [fixture contract](../tmt-release/references/installation-fixtures.md#process-fixture-builds)
defines the inputs.

## Hosted affected tests

When the Mac's heavy slots are busy, or a run would be heavy, push and use
`scripts/hosted-test.sh` instead of testing locally. It prints pass or fail for
that head; [its header](../../../scripts/hosted-test.sh) owns arguments and exit
codes, and exit 75 means busy runners, not a result. It runs no native, Docker,
race, browser or macOS tests and never replaces PR CI or the merge group.

## Repeat runs

A new or changed test that starts real programs runs ten times, some under load,
before merge. The advisory `Repeat runs` job does this on the pull request, and
a green job replaces the ten runs by hand. Its selection job names the tests, and
any helper it could not follow to a test: run those yourself. When the job was
skipped for busy runners it has proved nothing: start the workflow again later,
or make the runs with `scripts/hosted-test.sh` or a heavy place.
The job runs on Linux only: macOS-only tests still need runs on a Mac.

## Architecture maintenance

Apply the [maintenance contract](../../../ARCHITECTURE.md#maintenance-contract)
and report the actual boundary impact. Area skills link to contracts, which stay
the definition owners. Do not copy global working rules into references.
