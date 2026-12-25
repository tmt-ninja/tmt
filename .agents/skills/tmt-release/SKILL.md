---
name: tmt-release
description: Maintain and promote TMT release lines, versions, and prerelease readiness without assuming publish authorization.
---

# TMT release management

Use this skill for release-line maintenance, version synchronization, CI selection,
native archives, installer/upgrade proofs, prerelease readiness or release tracking.
Follow [AGENTS.md](../../../AGENTS.md) for development and review;
[development procedures](../tmt-dev/references/development.md) owns shared checks and the
[architecture](../../../ARCHITECTURE.md#main-release-cuts) owns the release model.

See [Core CI](references/ci-selection.md#core-workflow) for Go gates. The release pipeline
builds `go/cmd/tmt` with `-tags nativecompat` and injects the allocated version
into the Go CLI. Use the existing CLI archive, manifest, installer and upgrade
proofs. All six products use Go. The CLI archive includes Herdr. Cargo producers
serve historical cuts only.

## Main cut authorization

Ben alone authorizes stable releases, major/minor or version-line changes, breaking
releases, manual publication and releases from another branch line. An explicit
cut version requests a draft and verification; it overrides no publication gate.

A new product's first alpha needs its product owner's authorization and reviewed
component-map activation accepted by tmt-lead and its squad lead. Existing-product
authorization activates no new product. The [component map](../../../.github/components.json)
records current activation.

Ben also retains authorization for README installer promotion, release App
credential creation/rotation, changes to the main-only `release` Environment,
release immutability settings and changes to this standing authorization.
Verification, a downloadable CI bundle or a tracking dispatch grants none of it.

## Automated alpha publication

The pipeline has standing authorization to publish verified alpha cuts from `main`
for released native products on their existing core version. Every publication
gate must pass; `release:false` disables cuts and publication. Forward-only SQLite
migrations are reported without holding an alpha; breaking markers always hold it
for Ben's explicit authorization.

Agents share it for alpha publication: an agent may dispatch an alpha
cut, or `native-release.yml` with `prepare` off and `tag`, `retry` or `rerun` for an
existing alpha draft that failed only in the release pipeline, then report the run
and its outcome. `hold` skips a gate, so it still needs Ben's exact-tag words, as do
stable releases, explicit versions, deleting releases or tags, and hand-made tags
or releases.
Releasing a hold skips only its named gate and never `channel`; rerun re-proves
every gate. Read the marker and recovery procedure before either operation.

`native-release.yml` with `prepare` on, `release.yml` with `dry_run` on and the
upgrade proof do not publish. Never commit injected versions to main, create tags
early, replace public assets or replay publication to recover a smoke failure.
Published releases are immutable; a repair requires a new reviewed version.

## Merge queue and red main

`.github/merge-queue.json` on `main` is the one switch of the
[light merge queue](references/ci-selection.md#light-merge-queue). Only tmt-infra-lead changes it.

When main is red, no other work in that area comes first. Rerun a known unstable test once.
Otherwise find the pull request with the failed tests only, revert it, and repair it afterwards.
Its author does this, or the lead on duty when the author is away.

During the trial week a red main run gets an owner at once. Tell tmt-core-pm when a cut has found no
green commit for three hours.

## Story PRs

[Front of the merge queue for a story](../../../site/README.md#front-of-the-merge-queue-for-a-story)
owns when a site-only story may jump the queue.

## Incident rule

Every failed or held release answers one question in its tracking issue: which pre-merge check
should have caught this? Close that gap in `.github/release-parity.json` (an incident row naming
the release step and either a pre-merge counterpart or a concrete release-only reason, with the
guard's incident list and tests extended) in the same change as the fix. The fix alone is not
enough: a release must never be the first run of a check. See
[Release gate parity](references/ci-selection.md#release-gate-parity).

## Procedure routing

Read the relevant reference before acting; archive, installer, upgrade, bootstrap
and publication work requires the complete native verification reference.

| Task                                                                                                                                                                          | Reference                                                       |
| ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------- |
| Main/v4 branch policy; cut cadence/allocation; version injection; Remote/Colab packaging; exact-tag pipelines; publication gates, recovery, latest selection and public smoke | [main-cuts.md](references/main-cuts.md)                         |
| Four-host archive/notices/installer/bootstrap acceptance; CLI support-floor and product upgrade proofs; packed cleanup; PR titles; Project tracking; queue metrics            | [native-release.md](references/native-release.md)               |
| Component scope, cumulative queue diffs, required worker gates, shards, caches and advisory browser selection                                                                 | [ci-selection.md](references/ci-selection.md)                   |
| Non-publishing synthetic versions; installation-fixture preparation; development-version comparisons; native recording driver                                                 | [installation-fixtures.md](references/installation-fixtures.md) |

## Project release reconciliation

Use the [tracking procedure](references/native-release.md#project-release-tracking)
for delivery/publication evidence and its focused checks. Shared issue lifecycle
and Project status definitions stay in [development procedures](../tmt-dev/references/development.md#project-tracking).
