---
name: tmt-tui
description: Verify Go terminal markup, utilities, geometry, paint, components and board parity. Load when changing go/internal/tui, go/internal/tuicomponents or board output. Owner - tmt-tui.
---

# Internal TUI markup (`tmt-tui`)

## Drawing boundary

Ops paints with `go/internal/tui` and `go/internal/tuicomponents`. Board
surfaces own application data and effects. Keep the drawing leaves independent
of Ops and of terminal acquisition. `go/internal/archtest` checks package
boundaries, and the [Ops surface map](../tmt-ops-dev/SKILL.md) identifies
the board owners. Run the parity checks in the development reference below.

Keep the last displayed frame intact through the next diff. Replay motion
from an untouched base into alternating outputs. Guard warmed Draw and
Animate paths with `testing.AllocsPerRun` on a visible, changing scene.
Verify motion, expiry and resize alongside the allocation ceiling.

## Terminal screen

`TerminalScreen` in `go/internal/tui` feeds program output into `go/internal/vt100`.
`Frame()` copies visible cells, colours, attributes, wide characters, cursor and input
modes. The caret remains available when the program hides the cursor.
`TerminalKeyBytes`, `TerminalPasteBytes` and `TerminalWheelBytes` encode input for
the current modes. `IsTerminalLeave` recognises `Ctrl-\`. The application owns transport.

## Dialogs

A new overlay that asks, edits, chooses or shows uses `tui.Dialog` and
follows the [Dialogs](../../../design/cli-style.md#dialogs) rule.

- Pick the kind by what the user does: `Confirm` for a yes/no with text (delete
  timer?), `Form` for fields (rename squad), `List` for choosing a row
  (snapshots), `ReadOnly` for reading (agent details).
- `DialogState.Key` and `DialogState.Mouse` are the only key and mouse rule:
  the application acts on the `DialogInput` they return (`Field`, `Content`,
  `Choose`, `Cancel`) and never reads Tab, Esc or an outside press itself.
- `Dialog.Areas` keeps the modal size rule; never compute a dialog rectangle by
  hand. `Dialog.Paint` frames it and paints the `Button` row; the application
  paints the content and adds its field rectangles to `DialogHits.Fields`.
- The application keeps drafts across a close and keeps a running operation going
  when its dialog hides.
- Tests: the package's dialog tests own the rule; a new Ops dialog adds its scene to
  the HOME oracle and a test that Esc and an outside press close it and that a
  draft survives reopen.

## Board review checklist

Ben's TUI principles (12-05, #7256). Check every board change against them. A
departure needs the TUI lead's decision on the issue.

1. Focus shows at a glance through one marker: the bright, heavier title line. Every
   other area stays dim, and `▸`/`▾` mark only fold state.
2. Each state has one symbol and one colour on every page:
   - `●` green: working.
   - `◌` dim: idle.
   - `◷` orange: waits for a batch.
   - `◆` orange: needs you.
   - `✕` red: blocked or failed.
   - `✓` green: done, allowed or on.
   - `○` dim: off or none.
   - `⠋`: only an action in progress.
3. A key means the same thing in every area:
   - Moving and navigating: `↑↓` (and `j`/`k`) move, `⏎` opens, `Esc` goes back one
     level, `Tab` changes area, `/` filters, `?` helps.
   - Acting on the selection: `x` removes and always confirms, `z` runs the host action
     (jump by default), `e` edits or renames, `r` does it now, `Space` turns on or off,
     `n` adds, `a` applies.
   - Other single keys: `K` keeps, `v` shows the live screen, `t` opens a terminal.
   - `^L` opens the checklist.
   - Text fields being typed in use ctrl chords. Bindings a person customised stay.
4. The footer lists only the 3–6 keys the focused area takes. It is generated from the
   effective keymap, so it never disagrees with behaviour.
5. Selection drives the detail beside it. With nothing selected, the detail still shows
   something useful, not instructions.
6. Read by shape and colour, not paragraphs: draw a strip, an arrow or a grid rather
   than a sentence.
7. Actions answer: a spinner while they run and one line when done. Only destructive
   actions confirm.
8. Areas keep fixed positions, with an explicit collapse at each width.
9. One accent colour, only for focus and selection. At most four other colours, each with
   a fixed meaning, and one border style.
10. Still readable on a light background, in 16 colours and without special fonts (the
    ASCII glyphs).

## References

- [references/pipeline-and-components.md](references/pipeline-and-components.md): admission, binding, geometry, paint and component rules.
- [references/development.md](references/development.md): build, test and verification commands.

## Admission rules

- A new consumer, a new dependency, an app-neutral API change or any application
  term in a drawing package needs the TUI lead's review. Keep the package boundaries
  enforced by `go/internal/archtest` and keep product behaviour in the application.
- The leaf acquires nothing: no terminal, clock, settings persistence, markdown or
  provider data. Applications own data, effects, item cursors and terminal
  lifecycle.
- Components implement the
  [full-screen interaction guideline](../../../design/cli-style.md#full-screen-interaction);
  application-owned descriptions and effective bindings supply their text.
- Tokens use `clistyle.Role`. No palette is resolved or copied here.
