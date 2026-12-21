---
name: tmt-ops-dev
description: Build and verify the Ops extension (`tmt-ops`, the board, notebook, cron library, embedded lead skill and playbooks). Load when changing extensions/tmt-ops or running its native and E2E checks. Owner - tmt-tui; core-ops may implement. Not the shipped lead skill `tmt-ops`.
---

# Ops development

## Public integration and state

Ops is independently dispatched as `tmt ops`; its embedded lead skill owns the
command inventory and JSON. Core's public host templates and verified stop/remove
API own launch and close authority. For host templates and the frozen argv
checks before launch, see [the board reference](references/board.md).
No launch observation authorizes uncertain-request replay.

The [refresh reference](references/refresh-and-meter.md#refresh-worker) covers
the board's read lane, held projections and clocks.
Paint and input perform no Core reads. The same reference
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

Go filenames in this guide and its references are relative to `go/internal/ops`
unless a repository path is given. [board_view.go](../../../go/internal/ops/board_view.go)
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

`board_digest_read.go` schedules status reads for `[labels] sources`.
`board_labels.go` validates the supplier's document (see its contract under
`extensions/<name>/contracts`) and projects Digest status from the same read.
`board_row_chips.go` builds supplied chips, marking choices with `▾`, and
falls back to a digest policy chip when there are no supplied chips.

`parseLabelChoose` requires the source namespace as `argv[0]`, one whole
`{value}` argument and a current value among the offered options. `argvFor`
substitutes the value without shell interpolation. `board_digest_actions.go`
accepts only a fresh Digest choice targeting the selected identity. It
checks management authority on the lane and checks it again before applying
the choice through `Core.Succeeds`. A refusal or failure must never be
reported as saved. See [refresh and stale labels](references/refresh-and-meter.md#refresh-worker).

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
  rejects `--json`. `core.go` uses `invoke.Run` (`go/internal/invoke/run.go`) for bounded one-shot
  capture and maps invocation failures to `SquadError`. A confirmed handoff restores the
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
- `ops_grammar.go` defines commands, `parse.go` parses arguments and `help.go`
  renders help with `internal/clistyle`. `app.go` routes bare Ops to help and
  bare `squad` to `squad ls`. `ls.go` adds the board hint only to human output.
  Help and version reject JSON with `JSON_UNSUPPORTED` and exit 1.
  Syntax errors exit 1 and carry the parser's message as `USAGE_ERROR` in JSON.
  `board_ui_command.go` checks `clistyle.DetectInteraction` for `ui`. Ordinary
  noninteractive use lists members, respecting `--squad`. Hotkeys and playbooks
  use `app.consent` in `ls.go` to combine `--yes` and prompt availability.
- Verify the CLI independently of Ops with `(cd go && go build -tags nativecompat -o /dev/null ./cmd/tmt)`.
- Ops is versioned and released independently (`tmt-ops-v<version>` tags). Its
  archive also carries `skills/tmt-ops/`, the same source as the embedded lead
  skill; playbooks under `extensions/tmt-ops/playbooks/` are deliberately outside
  `skills/` (see [config-and-effects.md](references/config-and-effects.md#playbooks)).
