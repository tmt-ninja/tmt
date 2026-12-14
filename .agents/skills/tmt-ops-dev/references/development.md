# Ops development

The shipped lead skill is `extensions/tmt-ops/skills/tmt-ops/SKILL.md`, a short entry point
whose `references/` files `tmt ops skill show <name>` prints; a new reference also needs its
matching copy in `go/internal/ops/guides/tmt-ops` and an entry in `skill.go`.
See [development procedures](../../tmt-dev/references/development.md)
and [TUI parity](../../tmt-tui/references/development.md#board-parity-baseline).

## Checks

```bash
(cd go && CGO_ENABLED=0 go build -trimpath -tags nativecompat -o bin/tmt-ops ./cmd/tmt-ops)
(cd go && env -u TMUX -u TMUX_PANE go test ./internal/archtest ./internal/ops/... ./internal/tui/... ./internal/tuicomponents/...)
```

Run the Go tests again with `-tags nativecompat`. The native
`typescript/test/native/ops.test.ts` suite uses `go/bin/tmt-ops` or
an absolute `TMT_TEST_OPS` through real Core dispatch in a private sandbox.
It reads rooms and metadata independently. The component map lists the
installation, upgrade, removal and E2E suites. Ops scope also runs Unit tests.

- The Docker Squad lifecycle test kills temporary and saved panes before the first
  list read, then checks the roster and SQLite retirement/binding state; run it
  twice for cleanup.
- Compare the nativecompat Go dependency closures for the CLI and Ops across
  all release targets. Keep shared packages attributed to both products.
- Use disposable roots for cron and checklist tests. Check revision, permission,
  rollback, retirement, lease takeover and replay against durable state.
- Check plain and colored help against `TestHelpMatchesNativePages` and the
  actual dispatcher. Keep board actions out of the command grammar.
- Exercise layout checks offline, including invalid inputs, size bounds and JSON
  exits. Compare tab projections with list results for partial and hidden rows.
- Check the frozen [board baseline](../../tmt-tui/references/development.md#board-parity-baseline)
  and `TestBoardLabelGlyphs`. Names, tasks and notebooks are untrusted text.
  Use private sockets and isolated homes for live terminal checks.
- For frame cost, measure steady state, updates, append, scroll, resize, paste and
  typing at 150, 1,000 and 10,000 agents with 36 squads and 2,000 response lines.
  Retain matched source, hardware, toolchain, raw samples and outliers. Separate
  event, paint and ANSI output costs. Event plus draw p95 limits are 10, 50 and
  50 ms respectively. Whole-process peak RSS must stay within 70 MB including
  startup and the populated Digest probe. The [Rust baseline](https://github.com/pj-tmt/tmt/issues/4324#issuecomment-6331627671)
  is historical evidence only.
- Settings editor changes: cover live preview, focus and age-evidence restoration on cancel,
  invalid input, read-only command entries and stale-file refusal (native edits verify shared
  staleness after reload, including the disabled no-publication path); capture normal and
  narrow states from isolated HOME/`TMT_HOME` and a private tmux socket. The
  [settings editing reference](config-and-effects.md#settings-inspection-and-editing) owns the preview and writer
  contracts.
- Board picker regressions cover shared query/list focus, identity retention on refresh,
  consumed close, scoped preview/save/cancel and stale-file refusal; check clipped mouse maps
  after resize or model replacement and semantic attention styles under background and
  reverse selection (same isolated 160/100/80, dark/light/`NO_COLOR` captures as below).
- Observed token usage checks cover per-identity window boundaries, configured
  1m–24h retention, tab/member cleanup, no-data/zero/gap aging and current model
  attribution. Use the shared consumption-history contract vector for seed/live
  watermark subtraction, re-entry replacement and no-proration boundaries; verify
  public API batching and seed-on-entry without polling on ordinary reload. App projection preserves public `ls` JSON and invalidates only
  changed row derivations. Verify summary animation coordinates, sampled member
  cells and disabled buffer/ANSI equality through the normal renderer.
- UI changes: verify real private-tmux captures in `tmt`, `tmt-light` and `NO_COLOR`,
  at top and end of scroll, with isolated HOME, `TMT_HOME` and XDG cache, and
  the help modal at 160/100/80 columns. Meter CPU measurements (matched 60-second
  idle off/on/reduced-motion; budget below 0.5 percentage point of one core) are
  local evidence, never a CI threshold.

## Embedded skills

The squad executable embeds the lead skill and the playbooks
(`extensions/tmt-ops/playbooks/<name>/SKILL.md`), outside the core skill bundle.
`TestEmbeddedGuidance` and the native tests pin the catalog to the source files; `ops.test.ts` covers
install and removal against isolated provider roots and checks the documented
status row shape against real output. Every command a playbook tells an agent to run
is executed once in a disposable tmux server and git repository before it is
written down. A row JSON or SKILL.md row-doc change also runs the native
`ops.test.ts`; give an optional row key its own bullet.

Squad archive build and verification are in
[tmt-release](../../tmt-release/references/native-release.md#ops-archives).
