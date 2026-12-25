# Board views and row details

Read when you define board tabs, filters or sections, need a `sq ls --json` field beyond the row basics, or change the startup tab, board view or member list.

## Read the board


`tmt ops sq ls --tab <name>` returns one configured or built-in board tab's document,
with the independent CLI rows, sections, attention, columns and lines. Hidden
squads remain included. `leads` lists each squad lead; `all` lists squad summaries.
`--tab` cannot be combined with `--squad` or `--refresh-fields`. An unknown tab
returns `SQUAD_TAB_NOT_FOUND`; an empty tab has an empty rows array.

### Fields of a row

- Each row has `id`, `name`, `lifetime`, `presence` (`active`, `offline` or
  `unknown`), `pane`, `activity` (self-reported status, or null), `state`,
  `pending`, `fields` (the `squad.<name>.*` values except the internal
  leadership marker and retired row note, by field name,
  with the user's column sources, formats and field providers applied;
  these strings are already display text and must not be formatted again),
  `failed` (fields whose provider failed; they show `?`), `annotation` (the user's open note
  about this row, or null) and `waitingOnYou` (open requests from this member to
  the user), and `staleness` (observed task/state age).
- Every row has a separate `staleness` object, and `squad.notesStaleness`
  describes the lead's notebook: `state` (`disabled`, `unknown`, `fresh`,
  `stale`), `unchangedSinceMs`, `ageMs`, `activityAfterUpdate` and `reasons`.
  Unknown timestamps are null. Age is observed raw task/state or exact notes
  content age, not file/core modification time. First observation starts the
  clock; never infer older age from a cursor or missing evidence. Text `ls`
  labels stale rows and notes with their age. See the [reminder configuration](activity.md#optional-observed-age)
  for reset and evidence limits.
- A row with `pending` owes the user a decision. It is marked ◆, and the crew
  and team layouts list it first.
- A row has the optional `digest` object when Core supports the digest policy read:

`presence` is observed by TMT, not reported by the member. `activity` is what
the member reported about itself. CLI row marks and state vocabulary remain
independent source facts. The workspace labels observed presence as `active` or
`offline`; missing presence remains unknown.

### Define a view

Define a cross-squad member view in `ops.toml`:

```toml
[tabs]
order = ["tab:needs-me", "leads", "all"]
pin = ["tab:needs-me"]

[tabs.needs-me]
filter = "pending or waiting_on_you"
sort = ["squad", "name"]

[tabs.needs-me.bind]
enter = "jump"

[[tabs.needs-me.section]]
title = "Blocked"
filter = "state = blocked"
sort = ["squad", "name"]

[tabs.needs-me.section.bind]
o = "tab"
```

Run `tmt ops sq ls --tab needs-me --json` for that view. It includes leads and
members across all squads, including hidden squads. Names use the squad-name
rules; `leads`, `all`, `colors`, `order`, `pin` and `hide` are reserved.
`tab:<name>` distinguishes a user view from a squad in `order`, `pin` and
`hide`; unplaced views follow the default tabs in definition order. These independent views remain reachable through `ls --tab`; they do not add
interactive shell tabs.

Filters use the section language: field presence, `=`, `!=`, `and`, `or`, `not`
and parentheses. Fields include `squad`, `name`/`member`, `state`, `pending`,
`presence`, `lifetime`, `role`, `task`, `activity`, projected custom fields, and
`waiting_on_you` (present when a member waits on the user). With no
user name resolved, that field is absent. Sort keys ascend by default; prefix `-` to
descend. Missing values stay last; bound numeric values retain numeric order.
The view filter selects rows before sections. Each matching section may repeat
a row, with unmatched rows following untitled; an omitted filter selects all.
Tab bindings override global bindings, and section bindings override tab bindings.
Views use the squad/member/state/task row preset; per-tab `rows` are unsupported.
At most 16 user views and 16 sections per view are allowed. Invalid definitions
fail Config reading with their setting path, including hidden views.

- A cell has optional `token`, its semantic theme role, which overrides
  threshold/provider colors for that cell. Team publishes
  `lines[1][2].token = "waiting"` for its pending second line; unstyled cells
  omit the key. This is decoration metadata, not a changed row value.
- A column's `width` is null, a cell count or a percentage string such as
  `"30%"`. Covered-track percentage widths total at most 100% and resolve against data width
  after the CLI grid's gaps. `min`/`max` remain cells; this geometry does not
  arrange the workspace.
- A column has optional `valueOnly: true` when no row line covers its positional
  track. It remains a value source but reserves no CLI grid width; other columns
  omit this key. See [Columns and row lines](layout.md#columns-and-row-lines).
- A column has `overflow` only when configured: `"ellipsis"` or `"wrap"`.
  Without it, cells use ellipsis. Wrapped continuations align to the cell start.
- A wrapped column has `max_lines`, its bounded visual-line count (1–8, default 2).
  The last line uses an end ellipsis if cut, even with `truncate = "middle"`. This differs from document-level `lines`,
  which describes the configured row grid.
- Text `ls` keeps legacy natural sizing unless a shown column opts into percent
  width or overflow. Opt-in text uses the shared grid and fit rules; a pipe's
  budget is natural data widths plus gaps before priority hiding, so text may
  wrap, truncate or hide columns. JSON row values stay full.
- `squad`: `name`, `roomId`, `layout` (`crew`, `pr-queue`, `minimal` or `team`),
  `lead` (a row, or null) and `attention`: `state` (`waiting`, `blocked` or
  `normal`), `waiting` (members that owe the user a decision or wait for an
  answer) and `blocked` (members in the `blocked` state). These remain CLI/source
  facts; the Agents Usage band and Measure view own the dashboard aggregate, while the squad tree displays
  observed membership state. The common shell shows UUID-deduplicated online/blocked observations and the
  global checklist todo total on every tab; tab labels have no attention badge.
- `sections`: always a list. Unless the user defined sections, it holds exactly
  one section with `title: null` containing every member except the lead. With
  user sections, members that match none follow in a final `title: null`
  section. Text `ls` shows the lead first; JSON never moves it into `sections`,
  and its source member counts exclude it. The workspace's UUID roster includes
  the lead once in the squad count rather than adding a second synthetic row.
- `squad.noteAnnotations` is optional: open notebook-line requests from the
  user to the current lead, as `{requestId, line, quote}` with a
  zero-based source `line` and bounded sanitized `quote`. It is absent when
  none are observed. This remains an independent source projection; the workspace
  uses the selected agent's response annotation flow rather than notebook markers.
- `squad.idleAlert` is `{enabled, afterMs}`: the squad's effective
  [idle alert](idle-alerts.md) setting, present for every squad.
- A row, the lead's included, has the optional `idleAlert` object only while that alert is on and
  Core reports the member `idle` for at least the threshold: `{state, sinceMs}` where `state` is
  `over` (the lead is told or due to be) or `excepted` with `reason` `pending` or `hold` (no notice).
  `sinceMs` is Core's idle start in both states. It is absent, never null, otherwise.

  `{active, digestUntilMs, remainingMs, heldCount}`. Times are milliseconds; inactive
  windows have zero remaining time. Failed/older Core reads omit it. The board shows
  `digest 30m · 2 held`, rounding remaining minutes up (then `1h20m`); zero held is
  omitted. Complete chip units fit the current tree/conversation budget; trailing
  labels are omitted when space is short. There is no inline `e` expansion.
- Extensions can label member rows. The board asks each extension in `[labels] sources`
  in `ops.toml` (default `["digest"]`; `[]` turns it off) for `tmt <name> status --json`,
  in the background every few seconds, and shows the labels it supplies after the
  member's name, led by the extension's name in `muted` and in the roles the extension
  chose, such as `digest Auto · 3 held · Due now`. A member with supplied labels shows
  them instead of the `digest …` chip, never both. Nothing waits for it: an absent,
  slow, failing or malformed extension changes nothing, and labels from one that stops
  answering disappear after 30 seconds. Labels give way to the member's name and the
  whole state word: narrow rows drop trailing labels first, show the extension's name
  only with its first label, and show no chip when those do not fit. Read the
  extension's `status --json` for its complete current labels.
  The sources are read when the board starts; restart it after changing them.
- A label may offer a choice; its chip ends with `▾`, such as `digest Auto ▾`. Click the
  chip, press `D` (`digest`, rebindable) on a member row, or choose Digest in its
  action menu to open that member's choices. The board marks the current value
  with `(current)`. The extension supplies presets such as Auto and Every 5m.
  Enter or a click applies a preset. The wheel and Up/Down move the highlight.
  Esc closes the menu. A click outside the entries does nothing.
  In `Custom…`, enter a duration such as `20s`, `10m` or `1h`. Submitting an empty
  field restores the default. Tab moves between the field, Set and Cancel. If an
  edit would exceed 128 bytes, the field keeps its previous text and Set stays
  disabled until you edit again. Esc cancels without applying a change.
  As with `tmt ops digest`, only the user and the squad's lead may change delivery.
  Ops checks access when opening the menu and again when applying the change.
  If the extension offers no choices for a member, the action menu omits Digest
  and `D` explains why. The board uses the extension's command arguments and
  passes the chosen text to `tmt` as a single argument without invoking a shell.
  Check the refreshed chip after a change. If the outcome is
  uncertain, check the current setting before trying again.
- In Agents, hover a HELD count for the oldest hold and the next scheduled batch.
  Click the count or press `h` on the selected agent to read the held messages.
  Press `s` for the selected message, `S` to offer a normal Digest batch now,
  or Enter to open Talk. Digest and the recipient's current receiving policy
  still govern the batch. Esc or an outside click closes the popover.
- A row has the optional `colors` key only when a cell has a color:
  `{field: theme token}`. `colors.state` holds the resolved state token; other
  keys come from the user's column thresholds or a field provider's suggestion.
  Colors only decorate; read the values.
- States come from the layout: crew and team use `working idle blocked review testing
hold`; pr-queue uses `preparing ready sent merged`; minimal has no fixed list.
  Color and order resolve through exact `[squad.<name>.states]` entries (including
  layout presets), then the first matching `[[squad.<name>.state_patterns]]`,
  then the default. Patterns require `match` and `color`; optional `sort` is
  0-999 and `ignore_case` defaults to false. `*` matches any run, `?` one Unicode
  scalar, and other characters are literal. Case-insensitive matching compares
  each scalar's Unicode lowercase form. Limits: 64 patterns per squad and 256
  UTF-8 bytes per nonempty match. An exact entry wins entirely; unspecified
  pattern sort ranks after ranked states. State text and tab attention stay the
  same. Do not change the user's vocabulary without asking.

## Startup tab

`tmt ops ui --tab agents|activity` opens a fixed destination.
The aliases `1` and `2` match the tab strip. The retired `overview` opens
Agents. Retired saved destinations open Agents. The flag wins over the
global `[board] startup_tab` preference, which accepts the same destinations
and `last` (default). `last` keeps the selected view layer's saved destination. Edit **startup tab** in Ops Config or
run `tmt ops sq config set board.startup_tab activity`. Invalid authored values are
ignored with a notice and left untouched; an invalid flag or edit is rejected.
In-place reload keeps its current destination rather than reapplying this cold
startup choice. Without an interactive terminal, the flag validates and the
existing listing behavior is unchanged.

## Choose a board view

Press `,` and choose **Layout** to place Talk beside the agent list (Side),
below it (Stack) or according to terminal size (Auto). These per-user Ops
preferences persist through Config's compare-and-set writer; stale-file refusal
keeps current state and preserves comments and unrelated values. They change
presentation only, not workflow state, membership, provider or sampling policy.
Saved squad hiding uses optional `workspace.hidden`, a unique array of at most
1,024 canonical lowercase room UUIDs. Empty saves remove the key; missing means
none. Unknown/deleted IDs remain stored without pruning and count nowhere in the
UI. Scope and reveal are session state, separate from these preferences and from
retained cold-start view hints.

Factory `sq view` configuration and custom pane keys no longer choose the UI.
Their authored bytes remain intact and located migration notices identify them.
There is no legacy mode. Independent CLI list/layout configuration retains its
own reader and validation; it is not a second interactive editor or shell.

## Squad member list

Agents shows one expandable squad tree and Common pool, with explicit room and
identity targets. Lead badges and member counts include the lead once.

In the Agents list, a member's STATE shows Core's observed activity, such as
`● working 12m`, `idle` or `ended`. The elapsed time comes from Core. Unknown
activity is a muted `?`. When the board's last read failed, or is older than its
refresh interval (at least 5 s) plus 10 s, the cell says `stale` with the time of
Core's last event, such as `? stale 4m ago`. With refresh off, rows go stale and
stay stale until you refresh. A narrow cell can omit the age. Unread replies
replace the activity words with `● N unread`, with only the glyph in the unread
colour. The idle alert mark stays alongside the idle word when due. The Agents
list omits all authored state words, and the Talk/Measure header shows observed activity.
`tmt ops sq set <member> state=…` still sets the state shown for the lead in squad
detail, in the member's Measure STATE tile and in idle notices, with `hold`
exempting idle alerts and `blocked` contributing to the `✕ N blocked` header count.
The squad Board section shows task, pending and next.

The working and idle counts use Core activity once per agent and count a stale
agent as unknown. Each squad TEAM glyph shows Core activity (`?` when stale or
unknown). Attention and presence are scoped observations. Failed observations
remain partial or stale.
A collapsed squad shows its worst observed state. Display names never provide
operation authority.

Enter focuses the selected agent's composer in the shared conversation; the
configured Inspect action remains available. Factory `t` is unassigned, and `z`
jumps to the available host. Source-provided labels retain their semantic roles
and choice actions; a choice click opens that exact control rather than sending.
Digest uses the same UUID context and existing Core authorization. Refresh and
resize retain the target and clear old hit rectangles. Reading requires no sender
and sends/acknowledges nothing; writing requires a user name (Core's `user.name`; see `tmt ops sq me`).

## Team workflow and previous board view

Workflow presets remain independent of the new shell. Squads with no layout key
use team unless their simple board form keeps crew; explicit crew, pr-queue and
minimal keep their workflow settings. Team uses crew states, pending-first order,
the existing task/PR/model projections and a 30-minute observed-age default.
A missing PR link never invokes `gh`; unavailable or failed provider values keep
the normal missing/unknown distinction. Authored row/provider tables and reminder
overrides retain their validation. They do not revive a factory board view.
