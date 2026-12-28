# Architecture

The CLI runtime is the Go module in `go/`. The shipped `tmt` is `./cmd/tmt` built
from that module with `-tags nativecompat`. The isolated `tmt-go` flavor is for
development and tests. [Core CI](.agents/skills/tmt-release/references/ci-selection.md#core-workflow)
covers build, vet, tests and architecture checks. The `typescript/` pnpm workspace owns
Vitest, fixtures and release verification. Source tests select a checkout-built
or explicitly supplied CLI executable and fail if it is missing. No test, script, or installer may silently execute an
installed host `tmt` or a retired TypeScript product implementation. Node may
run explicit developer fixtures and verifiers, never serve as a product fallback.

Published releases are immutable. Source changes do not publish replacements
or migrate application data.
TMT remains an invocation-owned local CLI, without a remote MCP server, identity
memory or a separate inbox service. The one MCP server it ships is the hidden
`__channel-server`, a stdio server that an opted-in Claude launch starts as its own
child; it listens on no network port.

`better-sqlite3` is a private tooling oracle, outside the product and never a native state owner.

## Repository layout

Infra reviews the [layout map/allowlist](.github/repository-layout.json).
[Component ownership](.github/components.json) is separate.

`go/` owns the shipped CLI. `typescript/` owns private tooling, tests and fixtures,
and `typescript/packages/wire` (`@tmt/wire`), the TypeScript generated from
`contracts/proto` that browser packages import.
Ops, Colab, Remote, Digest and the standalone Herdr driver ship separately.
Both Herdr builds use `go/cmd/tmt-driver-herdr` and its version. `tmt` serves the Rex driver itself. `contracts/` owns normative
interfaces. Root files are entry points/configuration; `.github/` owns automation
and maps, `scripts/` shared development helpers, `skills/` bundled guidance and
`.agents/` contributor skills. Provider workspace metadata belongs in its declared
root. `site/` owns publishing sources and `design/` shared visual sources, not Core
behavior. The layout allowlist admits homes, not dependency or release authority.

### Area architecture locations

| Area                                 | Owning skill or guide                                        |
| ------------------------------------ | ------------------------------------------------------------ |
| Core, identity, storage, drivers     | [tmt-core-runtime](.agents/skills/tmt-core-runtime/SKILL.md) |
| Native installation, release, CI     | [tmt-release](.agents/skills/tmt-release/SKILL.md)           |
| Test boundaries and fixtures         | [tmt-e2e](.agents/skills/tmt-e2e/SKILL.md)                   |
| Developer tooling and verification   | [tmt-dev](.agents/skills/tmt-dev/SKILL.md)                   |
| Remote transport and object backends | [tmt-remote](.agents/skills/tmt-remote/SKILL.md)             |
| Colab app, content and decoder       | [tmt-colab](.agents/skills/tmt-colab/SKILL.md)               |
| Ops board and workers                | [tmt-ops-dev](.agents/skills/tmt-ops-dev/SKILL.md)           |
| Terminal presentation                | [tmt-tui](.agents/skills/tmt-tui/SKILL.md)                   |
| Browser UI and design sources        | [tmt-design](.agents/skills/tmt-design/SKILL.md)             |
| Blog and handbook prose              | [site/README.md](site/README.md)                             |

New homes or exceptions need infra review and coordinated map/allowlist changes; ignored outputs
are outside the tracked-file map. The [layout skill](.agents/skills/tmt-layout/SKILL.md)
owns moves and the tracked-file guard.

`design/tokens/tokens.json` owns shared tokens; `@tmt/browser-ui` is the shared
component library. Products consume generated output, never copied implementations.
GUI owns the [leaf boundaries and regeneration](design/browser-ui/README.md).
[Release procedures](.agents/skills/tmt-release/SKILL.md) include the archive’s
product-neutral `go/scripts/archive/NATIVE-INSTALL.md`; [dev-only embed](site/README.md) stays site-owned.

## Public blog boundary

`site/src/blog/` builds `site/src/posts/`; the shared Pages workflow uploads only
the verified blog artifact. [site/README.md](site/README.md#blog) owns content,
approval and publishing procedures; Marketing maintains them.

## TypeScript workspace boundary

The `typescript` pnpm workspace owns private developer tooling, fixtures and
browser packages, not a second shipped CLI. Packages resolve declared dependencies
rather than root-hoisted tooling. Runtime contracts and canonical skills retain
their product owners; site tooling keeps its separate lockfile.

### CI selection and worker model

[The component map](.github/components.json) is the single owner of path ownership
and consumer selection. CI selection, binary consumption, version inheritance and
release activation are distinct contracts; registration grants no publication
authority. The [release skill's CI reference](.agents/skills/tmt-release/references/ci-selection.md)
owns map fields, selection, workers, caches, toolchains and advisory lanes.

Selected missing, failed, cancelled or unexpectedly skipped work and empty discovery
cannot satisfy required gates. Publication reuses the native aggregate's scope-skip
proof with check-suite provenance, never recomputed selection or bare skips.

Core, Pages and Remote store tests run Go only. [Nativecompat CI](.agents/skills/tmt-release/references/ci-selection.md#core-workflow) supplies the published Pages alpha (or its predecessor) for compatibility tests.

## Runtime layers

`go/internal/core` owns pure domain policy. `internal/ports` defines interfaces over
domain types. `internal/adapters` implements effects and `internal/cli` composes them.
`internal/sys` owns low-level OS effects. Extensions reach Core through the public
contracts below. [Go architecture tests](go/internal/archtest) enforce dependency
rules; [runtime layers](.agents/skills/tmt-core-runtime/references/runtime-layers.md)
owns package responsibilities.

## Public command boundary

Core's grammar owns the command names and reserves them before external dispatch.
Extensions reach Core through four public interfaces, each owned by its contract:
external `tmt-<name>` commands, the local [extension API](contracts/extension-api.md),
local [MCP](contracts/mcp-v1.md) and [lifecycle hooks](contracts/extension-api.md#lifecycle-hooks).
The [extension surface reference](.agents/skills/tmt-core-runtime/references/extension-surface.md)
owns their module rules and the Core command surface.

[Host status](contracts/driver-protocol-v1.md#host-list) reads local hosts independently without activation or approval. [Session launches](contracts/driver-protocol-v1.md#launch-templates) share restore’s pane opening and startup checks. Core owns typed output and stream selection across human, JSON and
specialized protocols, as defined in the [command output boundary](.agents/skills/tmt-core-runtime/references/extension-surface.md#command-output-boundary).

Files under `contracts/` are Core contracts;
`extensions/<ext>/contracts/` belongs to the squad that owns `<ext>`.
A contract is the single definition owner: guides and skills link to it and never
restate it. The directory listing is the contract index.

## Domain and state ownership

Core's SQLite store owns identities, bindings, requests and finals, jobs and
orchestration, including process groups for check recovery. One adapter holds the connection and every write goes through a Core
service. An extension owns only its `<dataRoot>/<extension>` area and its disposable
caches, reaches Core state through the public interfaces above, and never writes Core
storage. A verified provider hook may admit a first session only through the existing
binding and preferences fences; provider data alone does not create identity authority.
A verified main provider may supersede a live recorded runtime proven non-main when
its launch owner is absent or gone; supersession is not evidence of process death.
User-owned configuration is changed only by the person or by a consented,
compare-and-swap Core command, never by an agent directly. Delivery is uncertain once
input may have reached a terminal, and uncertainty never authorizes replay.

Digest (`go/cmd/tmt-digest`, `go/internal/digestcmd`) owns holds, history, pricing and valuation.
It uses Digest hooks, Core's usage rollup and `tmt tick`, which claims [timers](extensions/tmt-digest/contracts/digest-v1.md#timer-rules) in Digest history before dispatch.
Core owns delivery acceptance, identity state, [message priority](contracts/request-response-v1.md#talk-priority) admission, audited rule revisions, event evidence and [discipline counts](extensions/tmt-digest/contracts/digest-v1.md#discipline-reminders) at checklist settlement.
Core appends [reminders](extensions/tmt-digest/contracts/digest-v1.md#after-compaction) on verified compact starts. Its launch-only `__rule-hook`
verifies the managed caller before recording [shell observations](extensions/tmt-digest/contracts/digest-v1.md#team-rules). Core authorizes [team counts](contracts/extension-api.md#digest-rule-counts) from private Digest history.

The tmt-core-runtime references cover [identities, names and bindings](.agents/skills/tmt-core-runtime/references/identity-bindings.md#ownership-overview),
[storage, requests and configuration](.agents/skills/tmt-core-runtime/references/requests-storage.md#ownership-overview),
[hosts, drivers and channels](.agents/skills/tmt-core-runtime/references/hosts-drivers.md#ownership-overview) (drivers declare [evaluators](contracts/evaluators-v1.md); `adapters/check` runs them)
and [managed skills and native installation](.agents/skills/tmt-core-runtime/references/install-architecture.md#ownership-overview).
The [workspace adapter](.agents/skills/tmt-core-runtime/references/workspace.md) saves [headless mode](contracts/headless-agents-v1.md). The CLI supplies restore destinations and records lost questions.
The [E2E reference](.agents/skills/tmt-e2e/references/test-boundaries.md#evidence-boundaries) defines test evidence. The native harness owns deadline diagnostics. Storage phases and Go stacks grant no process authority.

## Ops extension

Ops uses public JSON, the extension API, `tmt tick` and public host templates. It never
reads private Core, host or provider state. Core and Ops share no private source dependencies.
Core owns identity handoff, verified stop/remove, rooms and orchestration. Jobs pass message labels to Core. [Check jobs](contracts/orchestration-v1.md#check-jobs) need the user's approval, unless the user switched it off. Digest owns its
delivery, locks and deadlines. Ops owns extension data and disposable caches, excluding
Core storage and user configuration. New public APIs need Core review.

`go/cmd/tmt-ops` runs the board and commands in `go/internal/ops`. Its `run` package owns terminal and process I/O.
Workers handle acquisition and effects. Board paint and input do no I/O.
For [live terminal menus](contracts/extension-api.md#live-terminal-menus), Ops owns user confirmation. Core checks the binding and sends the chosen keys.
The board uses `go/internal/tuicomponents` for role-based cell grids and `go/internal/tui` for markup, layout, input and painting.
Applications own data, effects and terminal lifecycle. Colab renders TerminalFrame in the verified TypeScript UI chunk.
Its frozen Rust fixture pins the registry, grid and error bytes.

The [Ops skill](.agents/skills/tmt-ops-dev/SKILL.md) owns workspace, discovery,
checklist and worker mechanics; [tmt-tui](.agents/skills/tmt-tui/SKILL.md) owns the
drawing pipeline and parity checks. The [embedded Ops skill](extensions/tmt-ops/skills/tmt-ops/SKILL.md)
owns user-facing commands and JSON; row-shape changes update it and its native
regression together.

## Release boundary

A local archive install needs the release's signed record beside it ([contract](contracts/release-index-v1.md#signature-format-and-verification)); unpublished candidates are proved with a never-shipped rehearsal build.
Release tooling verifies runtime and linkage for the Go CLI, Ops, Remote, Digest, Pages and
Herdr driver archives. It also checks installers, upgrades and public smoke. Generated extension minima cover product
registration and declaration support; cut metadata freezes the published CLI.
The CLI verifies real archive upgrades through its Go release and install adapters.
Historical cuts retain their original adapter proof. Raw binaries prove neither archives nor public installs. [Handoffs](contracts/native-install-handoff-v1.md)
and [records](contracts/release-index-v1.md) bind release bytes to identity.
Archive, installer, verifier, publication, compiled schema and PR producer/cleanup sources belong to [tmt-release](.agents/skills/tmt-release/SKILL.md).
`typescript/scripts/bundled-license-policy.toml` owns the bundled browser license allowlist. Browser-build
verification uses Vite's emitted metadata, kept outside served and archived inventories.

### Main release cuts

A release is a product-prefixed tag on a main commit. `release.yml` admits green
main runs by cadence, with a deferred cut after a cadence skip, hourly backup and manual dispatch. Each allocated tag owns an
independent pipeline; allocation, failed-draft replacement and predecessor history are in
the [main-cut reference](.agents/skills/tmt-release/references/main-cuts.md#cut-allocation).

Build-time version injection belongs to the [main-cut reference](.agents/skills/tmt-release/references/main-cuts.md#cut-and-source-tooling).

Notes, migration comparison and breaking authorization share the newest published ancestor.
Trusted main scopes Pages failures only from complete acceptance evidence bound to the cut, run and attempt. The worker resolves helper stacks to one spec and keeps raw errors private.
Drafts never advance published evidence. Tags become immutable after all gates pass. Only CLI converges latest to its highest publication.

The [release skill](.agents/skills/tmt-release/SKILL.md#main-cut-authorization) owns publication authorization and product activation; the [main-cut reference](.agents/skills/tmt-release/references/main-cuts.md#publication-gates-and-recovery) owns gates and recovery.

[Release reconciliation](.agents/skills/tmt-release/SKILL.md#project-release-reconciliation) separates delivery from publication; [development procedures](.agents/skills/tmt-dev/references/development.md#project-tracking) define issue lifecycle.

## Maintenance contract

Update this map in the same change when responsibility, dependency direction,
command/error contracts, storage schema or lifecycle, trust boundaries,
resource ownership, shared test infrastructure or release evidence changes.
Keep a significant decision's alternatives, failure behavior and verification
plan in its issue and reflect the delivered boundary here. A green formatter or
checkmark is not architecture evidence.

This file keeps owner maps, dependency direction and cross-cutting invariants, within
the line and byte budgets `typescript/test/tooling/guide-budget.test.ts` enforces. Module-level
rules belong in the owning area skill (`.agents/skills/tmt-core-runtime` for core); a
line that only explains one module's code goes there, not here.

Every change reports its architecture impact and names the affected domain owner,
adapter, CLI composition and tests. New policy belongs in the existing owner;
do not add a parallel TypeScript implementation, provider inventory, config path
registry, release catalog, process runner, archive parser or memory/MCP layer.

## Remote extension

`go/cmd/tmt-remote` serves the door and owns `<dataRoot>/remote/`.
It defaults to loopback; `line` holds its one outgoing connection. Opt-in `network-https` grants no Core operations and refuses mounted Colab.
`extensions/tmt-remote` owns the browser SDK, served assets and protocol fixtures.
[Channel contract](contracts/remote-channel-v1.md) and [architecture](.agents/skills/tmt-remote/references/architecture.md).

- **Core.** Core distrusts Remote. Remote calls only public Core JSON through the absolute
  `TMT_EXECUTABLE` through `go/internal/invoke`.
- **Extensions.** Extensions use Remote's public CLI, browser SDK and the object protocol.
  Neither `go/internal/extobjects` nor its carrier imports a product package.
- **Colab.** Owner-installed at `/r/<prefix>/x/colab/`; see [Colab](#colab-extension).
  Its tab reports bounded, redacted recovery observations to the local door.
  Only the owner control socket exports the [diagnostic windows](contracts/remote-channel-v1.md#local-connection-diagnostics).
- **State leaf.** Go Remote and Colab use `go/internal/extstate`. Core and Colab's
  model cannot consume this leaf.

## Colab extension

Remote mounts Colab over an owner-only socket and owns Host/Origin checks, pairing
and grants. Colab owns content admission and sealing. It uses only public Core and
Remote interfaces. Dependency guards live in `go/internal/archtest`. Decoder isolation
is tested in `go/internal/adapters/pagedecoder`. The model in `go/internal/pagemodel`
reads the frozen wire vectors. `go/cmd/tmt-page` uses `internal/adapters/pages/serve`
for the socket, registration, sync and Remote lifecycle. The [single-user container](extensions/tmt-page/contracts/colab-v1.md#single-user-container)
keeps one serve per volume, its owner socket and Remote's loopback binding.
One writer commits the capacity-triggered cut, edit and bounded recovery receipt together. Block pages use `pageowner.Store` and `pagerecord` records in both the native store and the [Worker trial](extensions/tmt-page/worker/README.md).
Go `internal/adapters/storage/spacestore` uses the extension's `space.db` and migrations. Under the serve lock,
Colab checks each page before switching stores. The `pages.db` key stays outside the data folder. That file holds a guest's grant; a guest gets no page key. Whiteboards and their pictures live in `boards.db` with the same store and key; `internal/adapters/pages/boardowner` makes every change of a board in order.
Go `internal/adapters/pages/page` verifies the signed fold, prepares page and discussion
edits through the isolated decoder and rechecks the snapshot in the write transaction.
Exports keep canonical content separate from renderer-supplied HTML.

Trusted parent chrome admits discussion and sends and resolves reply block references
against the visible page projection. Author HTML runs in an opaque
sandbox frame; its messages are cosmetic claims, never authority. Parent scripts
and styles are self-hosted. The frame's policy denies network access, but author
self-navigation can still leak a request. Only an owner-confirmed Design intake asks native Colab
to download a library from the fixed esm.sh host. Preview, rendering and export use stored bytes.
The isolated native decoder child parses Yjs. A process that holds a writer's key
also edits content which that writer alone signed. No browser route serves plaintext except owner-only local page titles;
the browser Worker provides resource containment, not a security sandbox. Design-system library
helpers come from the pinned page runtime or a locally stored artifact. A release hashes its exact
library names, versions and added library bytes. Renderers verify the stored digest before execution.

The [Colab contract](extensions/tmt-page/contracts/colab-v1.md) owns behavior and
the mounted application boundary. The [Colab skill](.agents/skills/tmt-colab/SKILL.md) routes module,
content, attachment, design-system and verification details. Shared visual sources
remain owned by [tmt-design](.agents/skills/tmt-design/SKILL.md).
