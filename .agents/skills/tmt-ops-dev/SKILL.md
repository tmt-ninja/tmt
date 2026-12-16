---
name: tmt-ops-dev
description: Build and verify the Ops extension (`tmt-ops`, the board, notebook, cron library, embedded lead skill and playbooks). Load when changing extensions/tmt-ops or running its native and E2E checks. Owner - tmt-tui; core-ops may implement. Not the shipped lead skill `tmt-ops`.
---

# Ops development

## Public integration and state

Ops is independently dispatched as `tmt ops`; its embedded lead skill owns the
command inventory and JSON. Core's public host templates and verified stop/remove
API own launch and close authority. `board/host_launch` prepares and rechecks
frozen argv for New member and Switch tool; see [the board reference](references/board.md).
No launch observation authorizes uncertain-request replay.

The [refresh worker](references/refresh-and-meter.md#refresh-worker) owns separate
lazy background and interaction API sessions, retained projections, stamps and
independent clocks. Paint and input perform no Core reads. The same reference
owns supplier-estimated savings and usage, which are not provider history.
[Workspace and discovery](references/board.md#workspace-and-retained-identity)
own acquired projections, explicit review and bounded scan generations;
[notebooks](references/board-notebooks.md) owns member-reference projection without
delivery authority.

[Data and state](references/data-and-state.md) owns Core-room membership,
`ops.db`, locked byte-preserving migration and checklist transactions. Core owns
jobs/runs. Confirmed lead changes offer the global
squad-lead union through Core's preview, consent and CAS, never an Ops-owned list.
`ops.toml` remains user-owned and Ops writes use CAS. No Ops configuration or
checklist state enters Core storage. [Board home](references/board-home.md) and
[cron](references/board-cron.md) own view state, membership controls and the
independent display projections; their mutable inventories do not belong in the
root architecture map.

## Board surface ownership

The board lives in `go/internal/ops`. [board_view.go](../../../go/internal/ops/board_view.go)
owns frame orchestration, the frame hit and scroll reset and the `OpsTab` inventory.
`board_app.go` holds interactive state. `board_header.go` and `board_footer.go`
paint the shell, `board_body.go` lays out the body and `board_workspace.go`
owns workspace selection. Keep hits tied to the target the user saw.
`board_row_detail.go` owns shared in-place detail. Conversation, cron,
checklists, unread overlays and orchestration keep their own `board_*.go`
files. `board_menu.go` owns the action menu. `board_reload.go` and
`board_resume.go` handle [reload](references/board.md#reload-in-place).
`run` owns the terminal and worker lifecycle. Paint and input do no I/O.

Derive board rows, bindings and message layout from held inputs. Reuse
unchanged projections and test invalidation on edits, inventory changes
and resize. Bin meter samples in one pass. Expire cached results at the
next five-second slot or an earlier history cutoff. Route periodic Flow
reads through the shared board API session.

The [TUI skill](../tmt-tui/SKILL.md) owns drawing and parity. Surface changes
preserve captured cells, styles, hits and list bytes unless the lead approves
a decoded delta before recording.

## Digest ownership

`digest_owner.go` shares active-actor and user-or-current-lead admission with cron;
cron retains its original errors and tests. `digest_command.go` owns bounded compound
s/m/h duration parsing (1s–24h), command output and Core revision-conflict guidance.
`digest.go` owns the typed optional policy projection, UUID deduplication and one
bounded `digest.policy.show` (up to 256 identities) per list/board acquisition.
Eligible UUIDs come from the acquired `rooms.roster` snapshots, whose contract
excludes retired/nonmembers; document-shaped objects cannot add eligible identities.
Presence (including offline/unknown) is independent of identity retirement.
Command writes pass exactly the [digest contract](../../../contracts/extension-api.md#digest-policy-and-checklist)
fields: target, owner (the user's identity), setter, expected revision and set-only expiry.
No policy storage or retry lives in Squad. `ls` enriches once after all source
observations; aggregate/HOME acquisition shares one read across source and flat rows.
Unsupported, failed or malformed policy reads silently omit digest. Overflow UUIDs
beyond the one bounded batch omit digest. The existing worker acquires board values;
paint/input never read Core. The board clock advances minute labels and hides expiry,
and the existing row cache keys include labels. Shared row detail shows clipped digest
information. Use the native row-shape/management cases, focused parser/projection
and injected-clock renderer checks alongside unchanged cron tests.

## Row labels

`board_labels.go` owns what extensions supply for member rows: the status-document reader
(contract: the supplier's own, `extensions/<name>/contracts`), its validation, and the
background `Reader`. It names no extension; `[labels] sources` is data. `board_row_chips.go`
is the only place that decides what a row's chips are (supplied labels, else the digest
policy chip) and how many fit; every surface asks it for the room left after the member's
name and whole state, and paints roles, never sources.
A label's one possible action is a `choose` (`board_member_labels.go`): the source lists the
options and the argv that applies one, with the namespace of the supplying source as
`argv[0]` and exactly one whole `{value}` element. `Choose::argv` is the only place a
value enters an argv; `Core::succeeds` spawns it with no shell. `run` actions have no
consumer, so such a label stays display-only. `board_digest_actions.go` owns the change: `grant`
(on the lane, never the board thread) resolves the person with `management::actor` and
admits them for `management::DIGEST`; `apply` admits again, runs the argv and words the
result, so a refused or failed change is never reported as saved. The menu and the
composer are the existing `Menu` and `Compose`; the row menu lists `digest` only for a
member whose labels offer a choice. `row_chips` ends that label's chip with `▾`
(`row_chips::offers_choice` finds it again); each painter reports where the chip landed
(`scene::Painted::spot` for the template painters, `RowPaint::choices` for the Rows pane)
into `App::chip_hits`, which `App::mouse` reads before row hits.
Details of the reader thread: [refresh-and-meter.md](references/refresh-and-meter.md#refresh-worker).

## References

- [references/development.md](references/development.md): build, test and verification commands.

[ARCHITECTURE](../../../ARCHITECTURE.md#ops-extension) owns the seam, dependency direction and
public-contract index. The user-facing row and config reference is the embedded lead skill
(`extensions/tmt-ops/skills/tmt-ops/SKILL.md`); do not copy its field lists, state-pattern
grammar or key tables into the references below.

## Reference files

| Topic                                                                                | File                                                      |
| ------------------------------------------------------------------------------------ | --------------------------------------------------------- |
| Membership, leadership marker, `me`, field providers, staleness, reminders, cron     | [data-and-state.md](references/data-and-state.md)         |
| `ops.toml` layering and writes, themes, views, settings, link and action effects     | [config-and-effects.md](references/config-and-effects.md) |
| Board frame, row grid, composition, tabs, scrolling, composers, overlays, validation | [board.md](references/board.md)                           |
| Workspace projection, acquired HOME summaries and header cache                       | [board-home.md](references/board-home.md)                 |
| Inert agent text, notebook/source utilities, conversation and reply authority        | [board-notebooks.md](references/board-notebooks.md)       |
| Board cron acquisition, scoped Timers modal, forms and input                         | [board-cron.md](references/board-cron.md)                 |
| Refresh worker, change detection, token meter, shutdown                              | [refresh-and-meter.md](references/refresh-and-meter.md)   |

## Invariants

- Core reachability: public JSON output and `tmt api` only, through
  `TMT_EXECUTABLE` (or `tmt` on PATH). `resume --show` emits JSON itself and
  rejects `--json`. `runner` maps read results and errors onto `tmt-invoke` for
  bounded capture. An explicitly confirmed member-session handoff restores the
  terminal and stops workers before execing public `tmt resume` in this pane. Go architecture tests
  protect the public Core boundary. The command imports only `internal/ops`
  and `internal/ops/run` from the module.
- A squad is the core room `squad-<name>`. Member fields are identity metadata
  `squad.<name>.<field>`; Squad has no membership store of its own.
- Squad-owned data lives under `<dataRoot>/ops` (`storage.root` from `tmt api`),
  plus disposable caches under `$XDG_CACHE_HOME/tmt-ops/`. `ops.toml` is the
  user's file; agents never write it, and no cron data goes into it or the core
  database.
- Squad never writes `config.json`, a provider directory or tmux state except
  through core commands; `jump` and `back` use `tmt focus`.
- Board-only data (the home model and token-rate meter state, including any
  `usage.*` observation) never enters public `ls --json` or the other public
  documents. Public documents carry display-ready strings; consumers must not
  format them again.
- Paint and input perform no core reads; refresh, providers and notebook reads run
  on workers (see [refresh-and-meter.md](references/refresh-and-meter.md)).
- Command grammar, help and human output go through `tmt-cli-style`
  (`CommandSpec`, `Interaction`); `ui` runs only when `Interaction::view()` is
  `Interactive`, decided once in `main`, otherwise it is `ls`. Bare `tmt ops squad` lists members and adds
  `tmt ops ui opens the board`; bare squad `--json` is identical to squad `ls --json`. Bare Ops shows help; help and version have no JSON form (`JSON_UNSUPPORTED`, exit 1), and every usage error exits 1, a JSON one carrying clap's text. Consent for hotkeys and playbooks is a `Consent` decided in
  `main` from `--yes` and `prompt()`.
- Verify the CLI independently of Ops with `(cd go && go build -tags nativecompat -o /dev/null ./cmd/tmt)`.
- Squad is versioned and released independently (`tmt-ops-v<version>` tags). Its
  archive also carries `skills/tmt-ops/`, the same source as the embedded lead
  skill; playbooks under `extensions/tmt-ops/playbooks/` are deliberately outside
  `skills/` (see [config-and-effects.md](references/config-and-effects.md#playbooks)).
