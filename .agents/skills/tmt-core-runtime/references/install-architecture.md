# Managed skills and native installation

Code map and invariants for `go/internal/adapters/skills`, `install` and `release`.
The CLI composes them from `go/internal/cli`. The cross-cutting summary is in
[ARCHITECTURE.md](../../../../ARCHITECTURE.md#domain-and-state-ownership); the
handoff wire format is
[native-install-handoff-v1](../../../../contracts/native-install-handoff-v1.md); build,
publication and verification procedures are in the [tmt-release skill](../../tmt-release/SKILL.md).

## Ownership overview

### Managed skills ownership

Managed agent guidance is a filesystem concern separate from application state.
The skills adapter owns the bundled names and reference topics; the
bundle is embedded and materialized by digest through the install adapter (references are
embedded only, served by `tmt learn`, never installed), and the
Go architecture guard checks package and ownership boundaries. Core install exposes
only `tmt` and `tmt-inbox`.
Skill installation never opens configuration, SQLite or tmux. Retired bundles, catalog
publication, removal and refresh/uninstall preservation follow the [managed skills rules](#managed-skills).
Extension-owned skills arrive as bytes through `skills.install`/`skills.remove`
(explicit consent) and link into the same roots; core names are reserved, and an API
name or owner alone cannot authorize catalog replacement. Name ownership, force
backups and post-activation skill warnings follow the same installer owner.

### Native installation ownership

Native executable installation belongs to the install adapter.
Its cosmetic pane-option cutover performs host CAS outside SQLite, between short row checks.
`Product` owns installable products; archive data adds none. Every product uses one acquisition,
receipt and atomic-publication path with independent links, lock and current
release, and the active executable is the authority for a managed update: receipts
anchor to the installation prefix, not to configuration roots. Verification precedes
execution, publication runs the release verifier before the receipt so a rejection
keeps the previous release, and failure or cancellation never leaves a half-published
current release. CLI self-upgrade delegates to the verified candidate under the
[handoff contract](../../../../contracts/native-install-handoff-v1.md); PR channel trust,
compiled schema export and admission are owned by the [PR channel contract](../../../../contracts/native-pr-channel.md). The candidate then lets that CLI
run the consented extension phase; there is no rollback or second installer.
`install_guidance` projects setup's verified inventory as public
[`guidance.actions`](../../../../contracts/extension-api.md#installation-guidance-through-the-ordinary-cli);
PATH only resolves commands.
Receipt-frozen [CLI minima](../../../../contracts/extension-api.md#optional-cross-extension-uses) gate activation; listing compares locally.
The sections below own retention,
discovery, receipts, skills, repair and handoff; [release procedures](../../tmt-release/SKILL.md) own verification and publication.

## Managed skills

- `skill_installation::catalog` pairs each name in the skills catalogue with its embedded
  bytes and the earlier bundle layouts upgrades still verify; `Catalog::new` joins owner-held
  skills and never lets an owner shadow a core name. Skills install as one versioned bundle
  materialized by digest. Skill installation never opens configuration, SQLite or tmux.
- A bundled skill's `references/<topic>.md` files are embedded beside its entry, in the order
  of the topics the skills catalogue spells, and only `tmt learn --skill <name> <topic>`
  serves them (`--topics` lists them). They are not part of the materialized bundle: the
  installed directory, its digest, refresh and release receipts carry the entry alone, so an
  agent reads a reference from the binary, offline, without a checkout. The catalog tests keep
  every reference file embedded, the main entry under 40,000 bytes and its retained gates.
- Core publication selects bundled catalog names; official release publication verifies its
  installed product receipt before selecting names. These operations replace
  existing leaf entries at those names without prompt or flag. An extension release removes nothing
  that a person wrote: a real directory at the name moves to `.tmt-skill-backups`, a changed store
  copy stays where it is, and the publication's `backup` names either one. Core publication makes
  no backup. Other names and symlink destinations are untouched. Immutable source validation and
  source-overlap guards remain; missing recorded targets stay missing during refresh.
- Extension-owned skills arrive through `skills.install`/`skills.remove` (explicit
  `consent: true`). `skill_installation::owned` validates them, stores each under
  `skill-assets/owners/<owner>/<digest>/<name>` (digest recomputed) and links it into the same
  roots; `skill-owners.json`, separate from the target intents core refresh reads, records each
  name's owner, digest and targets. The first owner of a name keeps it until an explicit force.
  The same-user API cannot authenticate its caller, so install and remove refuse targets another
  owner holds. API publication refuses unmanaged targets; explicit force backs them up outside
  discovery before replacement. API names/owners cannot authorize catalog replacement.
  Name claims are checked before publication;
  removal deletes only links into the owner's store.
- Historical bundle inventories remain verification metadata only; retired guidance is no longer embedded or published by the bundled installer. The generic owner-supplied JSON API is unchanged. Refresh and default uninstall preserve existing retired links, owner records and immutable sources, regardless of the recorded owner. Full inventory and digest admission still fences old Core-name replacement. Explicit generic owner removal retains its existing authority, and explicit `--purge` retains its existing semantics.

## Installed-guidance verification

Verify exact embedded
bytes, managed links, repeat no-op, catalog replacement, API conflict/backup and partial warnings,
lock ownership and no effects on SQLite or tmux. `test/native/legacy-extension-skills.test.ts`
owns the legacy-bundle regressions, `skill_installation::owned_tests` the
extension-owned skills, and every fixture uses the isolated HOME/config sandbox.

Review semantic changes and provider invocation behavior; matching installed bytes
alone does not prove instruction correctness. Canonical ownership stays in
[Development](../../tmt-dev/references/development.md#installed-guidance-source-ownership).
Provider and custom-root skill installation is documented in [Installed agent skills](../../../../skills/README.md).

## Native installation

`tmt extension install <name> --to <version>` selects and pins the exact release through the
same fixed release-record acquisition as upgrade, without reading a channel pointer.
It retains install consent, rejects local archive/repair combinations, and uses the
existing exact-upgrade policy (including downgrade refusal) when already installed.

[Release-index v1](../../../../contracts/release-index-v1.md) owns the publication-side
record contract and the fixed-origin API-free native resolver.

After successful publication, the native installer retains the active release and
its exact predecessor. It best-effort removes only older
generations whose complete receipt and payload still verify; unknown, damaged,
foreign and legacy content stays intact. Cleanup never fails activation, and
repair does not prune.

The one-release Core-name cutover is owned by `skill_installation::retired` and
`native_upgrade_command::rename`. Install and the upgrade skill-refresh child
replace the former main skill only after checking the entire digest-tracked
source inventory; edited or unmanaged entries remain conflicts even with force.
Former-name conflicts refuse ordinary main skill publication, avoiding a newly
published duplicate in that root.
Publication and new target registration precede exact old-link revalidation and
removal. Recorded custom roots participate; missing integrations stay missing.
After the default directory moves, a dangling absolute source coordinate may be
republished only from a present, fully digest-verified relocated generation,
including owner-held skills. This is installer recovery, never a runtime path alias.

Only the CLI upgrade's successful, unpinned finish attempts the pane-option
cutover. The owner runs the first rename-A upgrade and an immediate second
unpinned upgrade from newly active A: the prior executable owns the first finish,
so only the second executes the new pane converter. The first refresh runs after
activation; its ConfigPaths move uses active-release admission and a silent
report callback to retain the prior updater's JSON/empty-stderr contract. Managed
refresh dispatch bypasses generic driver registration and observers so they cannot
discover configuration before this protocol owner. Install and setup never gain
host effects. It selects the caller's
explicit server socket and existing stored bindings, captures exact old metadata
and native server/pane incarnations, then compares the full binding record and
conflicting reservations in a short transaction. Tmux's exact-value command-queue
fence and readback run outside the writer; a postcheck counts only unchanged rows.
A detach during the CAS can leave only the exact-old marker, which a later bind reclaims. Changed
rows, occupied new keys, unknown evidence and edited pane formats remain intact.
Only an unchanged owned pane border prefix is rewritten; inherited formats and
other host presentation are untouched. The former server key remains recovery
evidence for unverifiable panes; ordinary adapters read only the new keys.
Storage opening has its own 3-second budget; each selected pane gets a fresh
3-second deadline within an overall 3-minute native-effect cap. A failed pane
keeps its metadata and cannot consume a later pane's allocation. A summary reports
converted and unchanged counts only after a conversion; panes without retired markers
stay quiet. A newer schema silently skips this cosmetic pass before host work;
invalid or incomplete histories retain the unavailable hint. Partial failure is a human hint
or optional `paneRenameHints` JSON array, never upgrade failure, retirement, re-launch or automatic rebind.

- `native_install::Product` is fixed policy with no filesystem or network effect: identity,
  inventory, namespace and links for the CLI and the official extensions (Ops with the sole `tmt-ops`
  link, Remote, Page and Digest). Archive data never adds a product. Every product uses one
  acquisition, receipt and atomic-publication path with independent links, lock and current
  release. Manifest selection uses product and target together and rejects ambiguous or multiply
  owned artifacts.
- Normal discovery reads one fixed raw index pointer per product/channel, then its size/hash-bound
  record. Exact versions read the record from the tag's release assets; historical exact tags without
  a record refuse, without API fallback. The pointer or exact record must carry a valid
  [signature](../../../../contracts/release-index-v1.md#signature-format-and-verification). Bootstrap pointers may name a raw index record. The
  [release-index contract](../../../../contracts/release-index-v1.md) owns identities and bounds;
  The published manifest and verified archive define the inventory and application schema. Missing or unreadable
  pointers fail without changing installations; a stale pointer cannot authorize a downgrade.
- An archive installed from a local path (`__native-install --archive`, `extension install --archive`
  and `--repair`) must pass `release.AuthenticateLocalRelease`, called only from
  `verifyLocalCLIArchive` and `verifyLocalExtensionArchive` through `install.VerifyLocalRelease`.
  A signed `tmt-release-record.json` and its sidecar beside the archive must name the manifest and
  the archive; the [contract](../../../../contracts/release-index-v1.md#signature-format-and-verification)
  owns the rules and codes. Only `_test.go` files assign that variable (archtest). A build with tag
  `releaserehearsal` additionally trusts one throwaway key for proofs of unpublished candidates; it
  is never shipped, and the archtest limits who may name the tag.
- `upgrade_preview` prepares a release without acquiring its native payload or running a
  candidate. Ordinary channels authenticate the selected manifest; PR channels authenticate the
  catalog and recheck the current head, eligibility, producer and artifact metadata without fetching
  the payload ZIP. Pinned selection stays offline. Applying a prepared selection rechecks the
  captured installation and intent, then matches the acquired release identity before publication;
  a lagging ordinary pointer remains a no-op. Migration preview compares verified candidate schema
  with the existing read-only store observation and reports unknown for incomplete evidence.
- `nativeActionsToken` in `go/internal/adapters/release/native_http.go` selects
  nonempty `GH_TOKEN`, then `GITHUB_TOKEN`, with no
  credential command or prompt. Only authenticated PR-mode API hops receive Authorization;
  normal raw/download hops and redirects never receive tokens or follow an API redirect. The
  existing API-only 403/429 bounded retry and absolute acquisition deadlines remain unchanged.
  Binaries published before this resolver still use the API for their first upgrade.
- Publication runs the caller's release verifier on the written candidate before the receipt, so
  a rejection keeps the previous release current; a product whose row requires a verifier is
  refused without one before anything is written.
- `go/internal/adapters/release` validates release metadata and archives.
  `go/internal/adapters/install` owns managed installs, upgrades and repair.
  Stage under the invocation-owned prefix and publish the receipt, current
  release and links atomically under the installer lock. Keep old releases
  until ownership and integrity checks permit cleanup.
- `native_managed.go` accepts release receipts from `tmt-ninja/tmt`, the previous
  `pj-tmt/tmt` and the read-only historical `wkh237/tmt`. PR receipts accept
  only the first two. New receipts use `tmt-ninja/tmt`. Use the release adapter's
  repository constant for fetch URLs and messages. Keep prerelease flag support
  aligned with `native-release-policy.mjs`.
- Receipts anchor to the installation prefix and current executable, not `ConfigPaths.global_dir`.
  Failed validation or cancellation keeps the previous release and receipt; a post-activation
  skill failure reports partial completion, not an atomic transaction.
- `go/internal/adapters/install/extension_remote_status.go` handles Remote's
  post-replacement lifecycle check. The CLI
  captures one read-only running observation through the verified existing executable before
  replacement and passes it through success/partial failure. Only an actual replacement of a
  previously observed running Remote calls the captured replacement's `restart --json --no-open`,
  outside the install lock with captured Core context and stripped secrets. Core never signals
  or starts a stopped Remote. Remote owns safety, cutover and typed outcomes in the
  [lifecycle contract](../../../../contracts/remote-channel-v1.md#local-cli-discovery). Success
  and existing deferred/failed hints retain the notice through skills settlement; stopped,
  initial and unchanged installs stay quiet. The parent keeps its JSON child silent and adds
  the one adapter-owned restart bound to its apply deadline only for a pending Remote replacement.

## Retired Squad installation

Ops is an ordinary product with no former identity. TMT no longer upgrades, replaces or
uninstalls a Squad installation (`lib/tmt-squad`, links `tmt-squad` and `tmt-sq`), switches its
boards, withdraws its hook consent, renames its skills or touches its configuration and data
(#3836). `native_install::retired_squad` names a leftover by its directory and the links that
still exist; it reads and verifies nothing, so a damaged leftover is reported too.
`tmt extension install` and `tmt upgrade` print it as `retiredSquadHint` (text, and JSON on
`extension install` and `upgrade`): the directory is left as it is, `tmt extension install ops --yes`
when Ops is absent, that Ops moves the Squad config and data on first use (a running former
board defers that until it exits), `tmt extension hooks disable squad` when hook consent for
`squad` is recorded (the consent is never withdrawn for the user), and the leftover links and
directory to remove by hand. `native_install::release_prefix` is the one place that maps a release's
executable to its installation prefix; the hint and the managed inspection both use it.
Squad-only prefixes are not an installed Ops: `tmt extension ls` and `tmt upgrade` list no Ops row.

## CLI prefix move

The CLI's prefix is `lib/tmt`. `lib/tmux-team` is its former layout through the same
`Product::Cli.former()` mechanism as above: same product and commands, `pr_channel` true so a
PR-channel installation moves with its provenance. Links stay `tmt` and `tmux-team` for fresh and
moved installations until the separate alias decision.

- **Move.** A current caller (bootstrap, offline `__native-install`, handoff protocol 3 or 4) on an
  installation whose only activation is in `lib/tmux-team` publishes under `lib/tmt`, locking new
  then former, and retargets `bin/tmt` and `bin/tmux-team` with a temporary symlink and rename, only
  when a link equals exactly the former target. `lib/tmux-team` is not touched; it stays the rollback
  source. An interruption after activation leaves `lib/tmt/current` with the former links; the next
  installation completes the link move. Once `lib/tmt` has an activation it is authoritative and a
  caller that observed the former current is refused with "changed while downloading". The first
  activation in `lib/tmt` publishes even when its release equals the former one (a bootstrap of the
  installed version), so the links never point into an empty prefix.
- **Refusals** happen before any write and leave the installation usable: a `lib/tmt` that holds
  entries the publisher did not write, a foreign command at a link name, an activation in either
  layout that fails receipt verification.
- **Rollback** has no command. The previous release stays current in `lib/tmux-team`, verified
  through the former-layout read path and runnable by its own path; the next installer run moves forward again.
- **Retirement.** The first activation by a current caller that finds `lib/tmt` already active (not the
  move itself) removes `lib/tmux-team` when the new release is receipt-verified, no `bin/` symlink and
  no provider hook settings file names the former prefix, and the former directory holds only what the
  publisher writes. Otherwise it stays and `tmt upgrade` that ran from `lib/tmt` prints one hint
  (`formerPrefixHint` in JSON). A refusal never fails the upgrade; there is no timer.
- **Persisted paths.** Command links and `tmt setup` hook settings (launcher resolved from `PATH`, so
  `bin/tmt`) are the places that can name the prefix; the audit reads both. Receipts record only the
  installation prefix, skills are published as copies and extension records name extension paths.
  Core's `core_executable` selects the stable `<prefix>/bin/tmt` launcher for companion
  callbacks only after inspection identifies the invoking executable as the active managed CLI.
  It preserves that link through activation and pruning, without canonicalizing it into a release
  path. Unmanaged, stale or uncertain installations keep the exact invoking executable; embedded
  processes pass an inherited absolute `TMT_EXECUTABLE` through unchanged.
- **Handoff protocols** (frozen; wire details in the [handoff contract](../../../../contracts/native-install-handoff-v1.md)):

| Protocol | Request                                 | Updater validates | Candidate publishes                            |
| -------- | --------------------------------------- | ----------------- | ---------------------------------------------- |
| 1        | release transfer (transfer protocol 1)  | `lib/tmux-team`   | `lib/tmux-team` while the CLI is active there  |
| 2        | PR wrapper around transfer protocol 1   | `lib/tmux-team`   | same as 1                                      |
| 3        | release transfer (transfer protocol 3)  | `lib/tmt`         | `lib/tmt`, moving the installation when needed |
| 4        | PR wrapper 4 around transfer protocol 3 | `lib/tmt`         | `lib/tmt`, moving the installation when needed |

Updaters of this generation speak 3 and 4 only; the candidate serves all four. A candidate older than
protocol 3 fails the probe with the existing "needs a newer installer" message, so a downgrade across
the move is a bootstrap reinstall.

## Companions and skills trees

- A release may carry a companion beside its executable (`Product::companions()`; the CLI carries
  `tmt-driver-herdr`); `typescript/scripts/native-artifact-policy.mjs` mirrors the list. An
  archive under release must declare and carry every companion, while older archives still read.
  The manifest declares a companion at most once and the archive must hold it as an executable
  regular file. Publication writes it 0755; the receipt records its digest exactly when present;
  inspection fails closed on a missing digest, missing file, changed bytes or lost execute bit.
- `Product::optional_files()` lists plain non-executable files an extension release may carry
  (`TMT-USES.json`): declared in the manifest at most once, mode without execute bits, published 0644,
  recorded in the receipt exactly when present and re-verified by inspection like a companion. Its content
  is parsed at acquisition (`native_install::uses`), so a malformed file rejects the release. An older
  installer rejects the unknown path, so the supporting CLI must publish first.
  Its optional `requiresCli` minimum is frozen in receipt `requires_cli`; optional
  `messageProtocols` is read from the verified release file only. Activation refuses an
  incompatible candidate before layout creation; listing compares the verified receipt with the
  running CLI without acquisition. The [extension contract](../../../../contracts/extension-api.md#optional-cross-extension-uses)
  owns grammar, precedence, errors, JSON and publication ordering.
- An extension release (never the CLI) may carry `skills/<name>/<path>`
  (`native_install::skills_tree`): the manifest declares the single asset `skills`, the inventory
  comes only from the archive (SHA-256 verified before parsing), only regular files under
  `skills/` are extracted, paths follow `valid_skill_name`/`valid_skill_file`, and bounds are 16
  skills of at most 64 files, 1 MiB each, with a `SKILL.md` per skill. Any violation rejects the
  release before publication; an unrecorded file, link or special entry fails with "Installed
  release inventory has changed". Extension receipts are bounded by a limit derived from the skill
  bounds; the CLI bound is owned by the [PR-channel contract](../../../../contracts/native-pr-channel.md#admission-receipt-and-activation).
- After activation `native_install::release_skills` re-reads the tree under the installation lock
  against the receipt. `install --skills` and the flows that ask first (the missing-extension
  offer, `setup`) publish; a plain install or repair reports `skipped`; an upgrade refreshes only
  an owner that already holds links. Publication is refused unless the store is inside HOME
  (`ensure_publication_roots`): `--skills` refuses before activation, the others warn. Each
  refreshes the owner's tree skills and removes by name the ones a new release dropped; `uninstall` removes every skill the owner holds, with one consent
  prompt naming skills and targets.

## Extensions through `tmt extension`

- The Go CLI's guided setup inventory is the one official
  installed/missing/dependency read. Listing adds existing verification, shadowing and
  compatibility diagnostics; `install_guidance` projects it for listing, bare-root help,
  setup and root upgrade. The [public guidance contract](../../../../contracts/extension-api.md#installation-guidance-through-the-ordinary-cli)
  owns action JSON, limits and version evidence. No onboarding state or capability probe.

- The facade `extension_install_command` keeps dispatch, consent, errors, interruption, rendering
  and uninstall; private modules own install, repair, list/upgrade and skills settlement. Names
  come from the fixed product table. Ops, Remote, Page and Digest are registered for installation;
  an unavailable channel pointer is an acquisition failure, never confirmation that no release exists,
  and changes nothing.
- Guided setup composes this owner through `extension_install_command::setup`: verify
  installed releases read-only, skip healthy binaries without upgrade, and retry missing
  bundled skills from that verified release. Missing installations reuse the consented
  install composition and progress. The setup owner controls the visible fixed selection,
  Remote-before-Page order and independent outcomes; it adds no archive or receipt policy.
  This planner owns the official inventory consumed by setup and `extension ls --json`: each
  row retains `name`, `installed` and active `version`, and adds `official: true`, `missing`
  and `dependencies` (Page lists `remote`; the others list none). `missing` means no command
  or activation exists in the selected prefix; damaged, unmanaged and partially removed entries remain non-missing
  with their existing recovery diagnostics. Inventory reads neither settle skills nor run
  extensions, probe services, acquire releases or change provider settings. Third-party PATH
  discovery remains with the existing help/completion owner.
- Missing-command offers reuse the explicit install composition after one human consent.
  A three-second read-only metadata preview may fail soft to unknown version/size.
  `native_install::ProgressEvent` observes acquisition, actual HTTP byte counts, verification
  and publication; `native_progress` shares the install/upgrade mapping into the
  application-neutral `go/internal/clistyle`.
  Observer output failure cannot affect activation. Successful publication precedes skill
  settlement; skill warnings retain the active release and remain visible in the final result.
- Install, upgrade and uninstall need consent (`--yes` or a prompt) and refuse non-interactive
  runs without it. `ls` inspects local state only: receipts plus the current activation,
  payload, command links and PATH shadowing. Only `--check` adds one bounded metadata
  lookup, and it reports `unknown` on failure. The listing installs and repairs nothing;
  like any full invocation, it may still record verified caller-session evidence through
  the generic session observer.
- Removal validates ownership of every command link, refuses a foreign same-named command and
  deactivates links without deleting releases or data. It is recoverable, not atomic: a missing
  link with a retained activation lists as `partiallyRemoved` with an exact removal command.
- `ls` degrades per entry: a command link with no TMT activation behind it lists as `unmanaged`,
  damage `install --repair` can restore as `repairRequired` (carrying that exact command) and any
  other unreadable activation as `invalid`, each with its path and a repair that never points back
  at `ls`. One bad entry never fails the listing or changes its exit status; install and upgrade
  still refuse on it.
- Remote and Page use the same manifest and receipt under independent `lib/tmt-remote` and
  `lib/tmt-page` namespaces; installation/removal never run `serve` or open private data roots.
  Remote’s separate post-upgrade lifecycle command owns any replacement serve.
- While Page is absent, `extension ls` shows the verified Colab command in its slot.
  Before the first Page release on that channel, `ls --check`, upgrade and guided setup report
  [`unpublished`](../../../../contracts/native-install-handoff-v1.md#whole-upgrade-plan-v2) and leave Colab in place. With no predecessor, selecting Page reports
  the same availability without claiming an installation. Setup leaves replacement to upgrade.
- With consent, root upgrade replaces a verified unpinned Colab installation with Page on
  its existing channel. It verifies Page under its lock before moving recorded managed skills
  and deactivating Colab. A retry with both installed reuses Page. Edited skills, foreign
  links and the data directory stay in place. Root upgrade leaves pinned Colab in place.
  While Colab is installed, `extension install page` refuses a second installation.
  `tmt extension upgrade page --to VERSION --yes` replaces Colab in place and pins Page
  to that version. Use `--unpin` instead of `--to VERSION` to follow the existing channel.
  Both commands recheck the Colab pin before activation and under the removal lock.
  Repeat the same command to finish an interrupted transfer.
- `install --repair` (`native_install::repair`) admits only safe owned layouts with no-follow
  regular files, re-acquires the exact recorded artifact with matching provenance and digests and
  keeps version, channel and pin; `RepairRequired` carries the single quoted hint to the CLI.
  Acquisition holds no installation lock; the stable lock and a current/receipt revalidation
  fence publication. The damaged release stays untouched at its path, is never an execution
  candidate and is not cleaned up automatically. Local receipts are installation evidence, not
  signatures.

## CLI self-upgrade

- Parameterized `pr<N>` channels, current-head resolver, eligibility epoch, application-schema
  admission, protected-main producer trust and protocol 2 are defined once in [the PR channel contract](../../../../contracts/native-pr-channel.md).
  `pr_catalog`, `pr_json`, `pr_zip`, `pr_resolver` and `pr_receipt` are acquisition/receipt
  modules within the existing native installer; they do not create another publisher. Ordinary
  release provenance and protocol 1 remain readable. The [PR-channel contract](../../../../contracts/native-pr-channel.md#admission-receipt-and-activation) owns the derived CLI receipt bound, including
  both schema source closures and captured admission evidence.

- The running binary verifies release metadata, product/tag/target identity, manifest and archive
  digests and bounded archive safety (canonical relative paths, regular files, no links,
  duplicates or special permissions, bounded sizes and entry count) before executing any
  candidate, materialized in a private invocation-owned directory. SHA-256 does not protect
  against a compromised release origin.
- The candidate's `__native-install` owns inventory, companion policy, receipt creation and the
  atomic publisher. Candidate handoff, post-upgrade status and bootstrap CLI children
  omit `GH_TOKEN` and `GITHUB_TOKEN`; the parent retains them. Neither acquisition nor the parent holds the installation lock across the
  child, and the parent never reads the candidate's inventory. Pre-activation failures keep the
  previous release; a reported post-activation failure keeps the active result; a missing report
  is uncertain and asks the user to inspect before retrying.
- Root upgrade freezes CLI/extension targets and setup's missing inventory before one
  human approval (`[Y/n]`: Enter agrees, EOF declines). Missing extensions and detected new
  provider scopes are selectable; Remote precedes Page. Declines are invocation-local.
  `--yes` installs missing official extensions/bundled skills but never a new provider's
  hooks or Core skill scope, even at a human terminal. JSON/pipes/agents never prompt;
  without `--yes` they retain CLI update and recorded refresh but only report missing items.
  The activated CLI rechecks approved versions, pins, absence and provider scope/input hashes.
  Changed scope refuses reapproval rather than expanding consent. The setup owner publishes
  new scopes only after interactive consent; recorded refresh keeps its narrower authority.
- `upgrade_all::complete` composes the existing upgrade, setup and installer owners under the
  [whole-plan handoff](../../../../contracts/native-install-handoff-v1.md#whole-upgrade-plan-v2).
  The upgrading CLI's verified prefix is authoritative. New products select the displayed alpha
  release without creating a pin; the activation lock requires continued absence. A concurrent
  activation or foreign link is preserved. Skills-only retry uses the captured immutable release.
  Legacy installed-only callers retain their protocol; capability fallback never applies missing
  items, retries an apply, or runs the old updater. Independent failures retain completed results;
  root Ctrl-C forwards SIGINT through the bounded process owner to the apply group. Child
  checkpoints stop later items, retain completed results and exit 130. A repeat expires the
  wait early; deadline/forced group cleanup is uncertain and never replays apply. Older
  installed-only targets keep their own checkpoint capabilities. CLI failure stops the phase;
  a pinned CLI permits it.
- After a completed unpinned upgrade, the activated CLI's bounded
  `__native-refresh-integrations --json` phase refreshes only previously recorded setup scopes;
  the [setup owner](identity-bindings.md#hooks-setup-and-uninstall) retains file and consent
  authority. The additive `integrations` result reports each provider as unchanged, updated,
  needsApproval or skipped with a fixed reason and a setup command when action is needed.
  Child failure or an invalid report is an advisory warning, never an apply retry or rollback.
- `NATIVE_UPGRADE_FAILED` carries a diagnostic `cause`; HTTPS failures never echo URI or proxy
  credentials. After binary activation, skill failures become `skills.status: "warning"` with
  path/cause and partial publication; they never turn that product into a failed upgrade or stop
  later products. Human and JSON output retain each product's activation and skill summary.
  Human output (the Go upgrade renderer) is a table of the components that changed,
  are pinned, wait for approval or failed (`from → to`, installed versions read before the
  upgrade), one muted `Up to date` line, one summary and one `Next:` list, required lines first and
  optional ones muted and each said once; the JSON document is built apart from it.
  Changed products link to their release notes (PR candidates to their PR). Pending Ops/Page
  rows show a conditional restart-needed notice, retained in the result only if they changed;
  there is no public liveness claim, private-state read or automatic Ops/Page restart.
  Remote retains its existing observed restart owner.
