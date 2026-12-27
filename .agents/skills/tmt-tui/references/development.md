# Internal TUI markup (`tmt-tui`)

Architecture and the style guideline own roles and sizing; this skill holds the
commands, the admitted spellings and the parity gate.

```bash
(cd go && env -u TMUX -u TMUX_PANE go test ./internal/archtest ./internal/ops/... ./internal/tui/... ./internal/tuicomponents/...)
(cd typescript && pnpm --filter @tmt/colab-app --fail-if-no-match test test/terminal-frame.test.ts)
```

## Utility spellings

One spelling per value kind; anything else fails admission with a located error:

- Cells, weights, counts: `w-N`, `h-N`, `basis-N`, `min-w-N`, `max-w-N`, `grow-N`,
  `shrink-N`, `gap-N`, `gap-x-N`, `gap-y-N`, `p-N`, `px-N`, `py-N`, `col-span-N`,
  `line-clamp-N`; also `grow`, `shrink`, `w-full`, `h-full`. `N` is ASCII decimal
  0..4096 terminal cells (`w-4` is four cells, not a rem scale); spans and clamps
  are positive.
- Percentages and tracks: `w-[N%]`, `h-[N%]`, `basis-[N%]`, `grid-cols-[tracks]`.
  Percentages are integers 0..100; tracks are underscore-separated cells,
  percentages, integer `Nfr`, `auto`, or `minmax(a,b)` (no fr minimum; `auto` only
  as the minimum). Bracket integers fail with a bare-form hint.
- Layout: `flex`, `flex-row`, `flex-col`, `grid` (grid conflicts with an explicit flex
  direction). Text: `truncate`, `truncate-middle`, `line-clamp-N`; leaf
  `wrap="true"|"false"` conflicts with all text-flow utilities.
- Unknown or malformed utilities, duplicate/overlapping properties, variants,
  fractional numbers and arbitrary CSS values fail admission. Padding is symmetric.
  View and col default to column, other elements to row; sizes default to auto,
  gaps/padding/grow to zero, shrink to one, text to clipping. `token` names a shared
  `Role`; omission inherits.

- Width steps: `<tmt-switch of="container|terminal">`, `<tmt-case min="sm|md|lg">` and
  `<tmt-default>`; `hide-below="sm|md|lg"` on row, col, cell and text. The names come
  from `design/tokens/tokens.json`; no other attribute (`max`, numbers, style, id,
  token) is admitted on a branch.

## Components

- `Editor` owns exact source, grapheme caret/selection, atomic folded
  ranges, Unicode word motion and visual-line editing, with cached width-dependent
  display geometry. Ctrl-A/E move to visual-line edges; Shift extends motions and
  deletion removes selections first. `EditChord` turns copy, cut, paste and
  select-all chords into keys an Editor answers through `KeyEvent.Edit`; the
  caller owns the clipboard. `SelectAt` is the double and triple click.
  Painting escapes control
  content without changing send/copy source. Callers supply byte limits and own
  submit policy, session drafts, focus and effects.
- `Completion` owns the active source token, stable candidate
  selection and replacement. The token is the word before the caret that starts
  with the caller's trigger (`Update(editor, candidates, trigger)`); the component
  holds no default trigger. Its case-insensitive matcher ignores `-`, `_`, `.`,
  and spaces, ranking exact, prefix, word-start initials, substring, then scattered
  subsequence matches; ties preserve caller order. Label source ranges identify
  matched characters for emphasis, including Unicode case expansion. Callers
  provide candidate identities and decide which fields admit completion; the
  component grants no routing authority.

- `CompileSurface` lowers `tmt-modal`, `tmt-scroll` and `tmt-key-help`
  into primitive templates and checks depth/node budgets and schemas eagerly. A
  surface has one literal-ID modal, one literal-ID scroll body and optional
  `tmt-text slot="footer"|"status"`; components cannot occur in repeats.
- `tmt-list`/`tmt-table` bind a root collection whose rows declare
  `id: StableId`, `disabled: Boolean` and display fields, and contain exactly one
  `tmt-row` template (`as` alias, default `row`); one list or table per scroll
  surface. `tmt-picker` supplies its own modal and scroll body.
- Callers perform effects: route input through `Route` before base handlers,
  discard row maps on resize or model replacement, and call `Picker.Reconcile`
  after `PickerQueryChanged`. Rendering never runs effects.
- Authored `h-N` sets modal height demand within placement bounds (body references still fill
  the body); wrapped footer/status text reserves its measured lines before the scroll
  viewport, while nowrap slots keep their one-line default.
- `MeasureText` is a capped upper bound, not the widest wrapped line; measurement
  and fitting share the recorded text width, and paint reuses it.
- `StatusSlot` paints the first row of a caller-reserved `Rect` with the supplied
  theme and depth. `TextStatus` takes complete display text. `AgeStatus` formats
  the largest floored unit (`s`, `m`, `h`, `d`) followed by English `ago`. Subsecond
  ages are `0s`. An empty prefix has no leading space. The prefix `cached` and
  120 seconds produce `cached 2m ago`. Use `TextStatus` for localized labels.
  A non-nil `Frame` selects one of ten single-cell spinner frames modulo ten.
  The caller controls cadence and reduced motion. With `clistyle.NoColor` every busy frame paints the
  same `[busy]` marker. Markers that do not fit whole are omitted; labels use the
  existing escaped grapheme clipping. A shorter or empty label clears old text
  inside the fixed row. Present it with replacement rows in one completed frame.

## Keyboard walk

Every TUI PR includes keyboard-walk evidence on the reviewed head. At each
layout width, walk every focusable section with enough rows to exercise
scrolling. Verify that Up and Down move a visible selection and stop at the
first and last row. Tab and Shift-Tab reach only drawn sections. Check focus
after resizing, switching sections, and closing overlays so it never lands
where the user cannot see it.

Read the rendered labels, hints, and notices during the walk and replace
internal terminology with the user-facing term. For example, name the
selected hour in the Activity chart. Record the viewport sizes, sections,
keys, and observed results in the PR. Include any failures and repeat the
affected walk on the revised head before approval.

## Board parity baseline

The parity harness keeps the public list bytes for three explicit presets and the
team default; its frames use the current UUID workspace and tree expansion at
120×30, 80×30 and 120×30 again, including every cell's style and state, hits, row
starts and list text/JSON. Presets affect CLI projection, not an alternate UI.
A board PR that intentionally changes captured output
sends the decoded cell/style/hit diff to the owning UX lead and gets approval **before**
regenerating the baseline. The regeneration is its own commit in that PR.

Run the Go checks above. `go/internal/ops/board_oracle_test.go` decodes
`testdata/board/home/tests/oracle.json`. Scene tests paint into real Go buffers.
Compare decoded lines, style runs, hits, tabs, row starts, inputs and actions.
Preserve list text and JSON. Normal tests never rewrite the baseline.
Unexplained changes block handoff.
