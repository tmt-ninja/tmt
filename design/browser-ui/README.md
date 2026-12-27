# Private browser presentation leaf

`@tmt/browser-ui` is a private tmt-ux-owned leaf. Products may depend on it; it
must not import product code. Core and the CLI must neither depend on nor embed
it. The all-file native input guard proves direct literal/manifest-relative inputs
and local single-arm literal-forwarding wrappers at every literal call site;
unproved macro scope, forwarding, aliases or expressions fail closed. The package, its workspace and lockfile entries, shared quality
checks and static COPY integration are in place. Product adoption and product
release readiness are separate consumer work.

## Entries and generation

The emoji chooser is available from `@tmt/browser-ui/emoji-picker`. The host owns
its overlay and save flow and passes `loadEmojiCatalogue` from
`@tmt/browser-ui/emoji-picker/catalogue` to load the data on mount. The picker
stores recents and tone on the current browser. Each category keeps its heading and scroll height.
The grids draw rows near the shared viewport and keep the active row mounted for keyboard focus.
Row counts and indices describe the complete filtered grid. The [generator](scripts/generate-emoji-data.py) pins the source URLs
and checksums. The [Unicode licence](src/emoji-picker/LICENSE.unicode) ships
with its data.

There is no root entry. `@tmt/browser-ui/static.css` exports checked
`generated/static.css`; `@tmt/browser-ui/editorial.css` exports the [editorial layer](#editorial-layer)
(`generated/editorial.css`), which needs `static.css` for its tokens; `@tmt/browser-ui/static` exports the frozen
`browserUiClasses` and presentation types without React; `@tmt/browser-ui/shell` exports the
[Shell](../gui-style.md#shell) model (`shellRail`, `describedMenu`, `shellCount`), its reader
`loadShellAnswer` and the framework-free `mountShell` renderer, with Lucide icon data
(`src/shell-icons.ts`, ISC, `src/LICENSE.lucide`); `@tmt/browser-ui/chart` exports the framework-free chart painters and their pure models ([Charts](../gui-style.md#charts)), including opt-in monotone areas and the six-colour `tmt-ui-chart-seats` palette; `@tmt/browser-ui/react`
exports `BrandMark`, `BrandLockup`, `BrowserShell` (with `useShellBar`, the header slot, and `BrowserShellNotice`, a notice in the bar's notices row under the header, which grows the bar and leaves with a suspended module; search and pairing live in the pill's menu), `BrowserHeader` (`inShell` draws no brand and keeps the product in its accessible name; `titleVisible={false}` draws no heading, for a page whose hero is its heading, and keeps `<product> · <title>` as the landmark's name), `BrowserNotice`, `BrowserField`, `BrowserAction`, `BrowserIconAction`,
`BrowserToggle`, `BrowserCheckbox`, `BrowserList`, `BrowserListRow`, `BrowserCommand`, `BrowserDrawer`, `BrowserDialog`, `BrowserPanel`, `BrowserMenu`, `BrowserTabs`, `BrowserNotifications`, `BrowserChips`, `BrowserChip` and their prop types. The static entry also exports `BrowserTab` and `BrowserTabSelectReason` types. The optional peers are React 19.2.8 and
lucide-react 1.52.0. React components use built-in icons for controls such as Drawer
and Notifications dismissal; IconAction also accepts a caller-supplied icon.
Static serving requires neither peer.

The `./rich-input.css` entry exposes the RichInput stylesheet for hosts that embed the editor
inside an isolated page frame; the `./rich-input` React entry remains the component owner. A
`single` RichInput grows to more lines instead of hiding chips, with its leading icon on the first
line, and a keyboard or scripted focus that would put the caret before everything lands it after the
content instead. A mouse or touch press keeps its own caret, including a tap whose focus arrives only
after the finger lifts.
The React entry also exports `BrowserCardMeter`, `BrowserOverview`, `BrowserEditorial`,
`BrowserVisuallyHidden` and `BrowserChart`. The chart uses the shared series painter and releases
its resize observer when its React owner unmounts. `createSeriesChart` accepts an optional cleanup
receiver for non-React owners that need the same lifetime control.

`@tmt/browser-ui/shell-host` exports the app router and route slots, `@tmt/browser-ui/theme` the
stored theme choice and `@tmt/browser-ui/search` the [search-provider registry](#search-providers).
Products import the leaf only through these entries, never by a path into
`design/browser-ui`; the test-only `@tmt/browser-ui/test-fixtures/*` (files under
`test/fixtures/`, imported with their extension) and `@tmt/browser-ui/gallery/frames` serve
product tests and stay out of every production `src`. The TypeScript boundary test
(`typescript/test/tooling/browser-ui-boundary.test.ts`) enforces both; reading a generated file's
bytes (`new URL(…)`) is not an import.

The browser color, surface and shared metric roles live in the `browser` group
of `../tokens/tokens.json`. Legacy terminal/soft roles remain separately owned.
Fonts and header metrics use the existing authoritative groups. One owner
projects these values and the ordered CSS fragments:

```sh
node design/browser-ui/scripts/generate-static-css.mjs --write
node design/browser-ui/scripts/generate-static-css.mjs --check
```

The generator assembles the authored fragments and minifies component rules with the pinned
Vite CSS compiler (Lightning CSS, with modern CSS retained). The token projection keeps
its original declarations and spelling. Only that generated distribution
is excluded from formatting; authored CSS remains formatted. Source-level policy tests inspect
the assembled source, byte checks inspect the distribution, and browser comparisons verify
that compilation preserves computed paint and layout. The check compares expected bytes without writing. `test/byte-budget.test.ts` holds the gzip
size (level 9) of `generated/static.css` plus `generated/ui.css` to the approved figure in that
test, and `generated/editorial.css` to its own.
The test records the current owner-approved measurement without headroom and the
history of changes to each cap. Overlapping changes rebase
and re-measure rather than adding allowances.
Class encapsulation is retained, and further increases return to the lead. Each pull request
that changes these stylesheets reports their raw sizes. Consumers embed checked CSS;
Cargo and installed products never run the generator. Select light/system-dark
on the document or scope `data-theme="light"`/`data-theme="dark"` on an island.
A dark island on a light page needs dark foregrounds as well as dark surfaces.
Every shared component is opaque and takes the radius scale (`radius-field`, `radius-card`, `radius-menu`, `radius-pill`); only a floating layer (dialog, drawer, menu, popover, tooltip, autocomplete list, notification) takes the one overlay shadow, and resting surfaces stay shadow-free; the product-owned annotation badge/pill exceptions are defined in [browser style](../gui-style.md#popover-composer). Semantic marks retain words.
Links, essential edges, selection indicators and keyboard focus are separate.
Action, chip/add/popup, outer toggle, command/copy and icon tooltip frames use
`--tmt-ui-surface-rule`. Fields and select triggers, and controls drawn by their
border alone (the toggle indicator, an unchecked checkbox or radio), use
`--tmt-ui-color-edge`, which keeps 3:1 against the surface behind it (WCAG 1.4.11).
See [browser style](../gui-style.md), Fields. Selected indicators and keyboard focus
retain their stronger roles.

### Palette and the ref tier

The warm surface and ink accent palette is the browser default. `tokens.json` holds the selected semantic colour,
surface and shadow roles; `browser.ref` holds the primitive values projected as `--tmt-ui-ref-*`.
Chart series and seat colours remain data colours. UI islands inherit semantic roles, with standalone
theme fallbacks. The field, card and menu radii are 10, 14 and 18 px; local previews can override them without
changing the host. `radius-pill` remains for avatars, radios and status dots. The gallery theme section (`?frame=theme-b`) compares the theme and radius choices. The TUI maintains its own palette.

Shadows form one elevation scale, `browser.shadow.elevation-0` to `elevation-3`; `overlay` is level 2.
The `ui` set reads them as `shadow-elevation-1` (Card), `shadow-overlay` (Popover, menus, Select,
Tooltip) and `shadow-elevation-3` (Dialog, Sheet), and the `Surface` part names the levels: paper,
sheet, raised, overlay and modal. The source policy rejects any other shadow. Select, the menus and
Command share one row (`src/ui/item.ts`): a neutral highlighted fill inset from the list edge, the
small radius and the `ui.item-padding` inline padding, never an accent ring.

Motion reads the motion tokens only, and the source policy rejects a literal duration, delay or
easing. Floating layers fade and rise from their Radix `data-side` on fast and leave in two thirds
of it; a dialog pops in on base and leaves on fast; a sheet slides in on base and out on fast. The
line Tabs underline slides between triggers; Switch, Checkbox and Alert move on press or entry, and
Button changes colour only (a press never shrinks its hit area); Skeleton pulses calmly. Reduced motion zeroes every duration, the pulse included.

`pnpm design-docs` serves the design-system docs and the Colab mock (`docs/`,
`vite.docs.config.ts`) on `http://127.0.0.1:5100` for development; `docs/embed.tsx` (export `./docs-embed`)
is the hosted entry Colab's Design route loads, and its host adds the `./docs-oracle` Vite plugin
(`tuiOracle()`), which reads the Ops oracle at build time.
The `./pattern-parts` and `./pattern-parts.css` entries provide the shared page-row, work-band,
message-row and status-line parts used by the pattern examples. Colab's generated Design pages
render the same foundation and pattern examples through the renderer's declared runtime 4 UI
allowlist; composed patterns use sized scopes in both themes. The runtime contract and the
separate host-data capabilities are defined in [colab-v1](../../extensions/tmt-colab/contracts/colab-v1.md).

The mark has no paint servers or document IDs; multiple live or hidden shells render independently.

`scripts/generate-brand.mjs` generates `src/brand-mark-svg.ts` and the static product assets from
`src/brand/`, exact copies of the chosen artwork, and checks its colours against the `brand.mark` tokens. Up to 16px the mark uses the tab drawing. At 17–32px it adds pupils and paws. Larger sizes also show the toe lines. `pnpm check:generated` rejects stale outputs.

PROVENANCE: [#9267](https://github.com/tmt-ninja/tmt/issues/9267), "13 Boot" with the eyes of "07 Peek", selected by Ben.

`generated/favicon.svg` and the 512px app icons are the chosen files themselves; the favicon follows the browser's colour scheme. The browser add-on has one picture for every toolbar, so `generated/addon-icon*.svg` put the pale drawing on a dark tile. Colab and Remote HTML carry
the favicon as a data URI; their literal tests compare the decoded bytes. Colab's design-geometry
browser test rasterizes the 16/24/32px favicon and the 256px icons to check the silhouette and the
terminal in both schemes. Hosts copy generated assets; they never redraw or recolour the mark.

## Host metric inputs

The leaf preserves differing product metrics through explicit custom properties;
it does not guess a product profile or replace them with fallback values. The
host defines every property used by its chosen components. Header sizes are
62px/56px below the 760px threshold. Page positioning, body offset and full attribution disclosure remain host-owned; Drawer and Menu own their top-layer geometry and dismissal.

| Host property suffix after `--tmt-ui-host-`                                             | Existing product values retained for adoption                                                           |
| --------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------- |
| `header-action-gap`                                                                     | Colab 6px                                                                                               |
| `focus-offset`                                                                          | Colab 3px; Remote 4px                                                                                   |
| `toggle-focus-offset`                                                                   | Colab 2px                                                                                               |
| `notice-mark-size`                                                                      | Colab 18px; Remote 30px                                                                                 |
| `eyebrow-line-height`                                                                   | Host's existing line height                                                                             |
| `notice-heading-size`, `notice-heading-weight`, `notice-heading-tracking`               | Colab clamp(26px, 4vw, 36px), 700, -0.03em; Remote clamp(28px, 4vw, 36px), 650, -0.025em; settings 25px |
| `notice-body-size`, `notice-body-line-height`                                           | Colab 16px / 1.55; Remote 17px / 1.6                                                                    |
| `notice-action-gap`, `notice-action-margin`                                             | Remote 12px and 24px; form placement remains host-owned                                                 |
| `action-padding`, `action-min-height`                                                   | Colab 7px 12px with existing height; Remote 10px 22px and 44px                                          |
| `action-size`, `action-weight`, `action-line-height`, `action-font`                     | Colab existing inherited type; Remote 13px / 600 mono with existing line height                         |
| `action-gap`, `action-underline-offset`                                                 | Host's existing gap; Colab underline offset 4px                                                         |
| `icon-action-size`                                                                      | Explicit square icon target; at least 24px. The fixture derives 34px from existing icon/gap tokens.     |
| `field-padding`, `field-size`, `field-line-height`                                      | Colab 8px / 14px / 1.5; Remote 12px 14px / 17px with existing line height                               |
| `field-label-size`, `field-label-weight`, `field-label-line-height`, `field-label-font` | Host's existing label; Remote 12px / 600 mono with existing line height                                 |

Thin notice/action borders use the accepted 1px browser metric; field/header
borders remain 1px. This supersedes earlier shadow and opacity proposals only.
Input autocomplete remains a host-owned listbox. No native select or new font loading enters this leaf.

The bar's first item is the pill (`.tmt-ui-shell-open`, named by its text `tmt · <module>`, with
`aria-expanded`, `aria-controls` and a working-tone dot plus `aria-description` "Paired" while the
view's `rail.paired` is true) at every width (#7026). It opens the menu (`nav.tmt-ui-rail`,
`data-nav-open` on the shell) over a page that never moves: from 901px a 288px float at the top
left under a light scrim, through 900px the window less an 8px inset. Nothing is drawn beside the
page at rest and nothing stores a menu state. The menu owns one scroll column: its head (mark,
wordmark, Close menu) stays sticky, then any leading route group, Search, the rail, and the foot (TMT settings, the
Light / Auto / Dark group and the pairing line, which links to Remote and adds Remote's live
sessions once the root installs its controls). Opening focuses the current row; Escape, a pick, a
press outside and focus moving on to a control outside close it, and focus returns to the pill.
A host header without the shared bar leaves the pill its measured `--tmt-ui-shell-open-width`.
The shell root publishes `--tmt-ui-shell-bar-height` from its bar's border-box layout height.
Sticky descendants can read it in CSS as the bar or its route content changes. The shell clears
the property on disposal. In a hosted shell the main area reserves no band of its own: it starts
under the floating bar. Content starts at `--tmt-ui-shell-head-top`: one `--tmt-ui-space-xl`
below the measured pill bottom on desktop and at the bar's bottom through 900px.
A route marks its first row `data-shell-head-row`: it starts at the same column gutter as the
body. A view with no head row of its own, such as a centred notice or a loading state, marks its
root `data-shell-head-none` and keeps the bar's height as its offset. Sticky tools clear the pill
using the column start the route names in `--tmt-ui-scroll-under-gutter`.
Routes with a viewport-sized scroller use `--tmt-ui-shell-content-height` for the space available
below the head top. Hosted route margins stay inside the shared main box.
The shell and heading metrics follow the concept website: 232px rail, 45px module
rows, 33px sub-items and a 45px brand mark. Body and display text use
`Inter, -apple-system, system-ui, "Segoe UI", sans-serif`, without bundled fonts or
external font requests.

The dimension roles `control-size-l` (large list/search controls), `floating-action-size` (dock
actions), `dock-width` (the Colab floating window) and `rail-group-height` come from the shared
metric tokens; ordinary controls retain `control-size`.

### Shared rail

The shared `.tmt-ui-attention-dot` uses the waiting role and `attention-dot-size`.
It is inline without a ring by default; `data-placement="overlay"` positions it at an
icon's top-right and adds an `attention-dot-ring-width` ring in `surface-sheet`.
Its owner supplies the accessible label and tooltip; the dot is decorative.

`@tmt/browser-ui/manage-list` exports `BrowserManageList` and `BrowserManageDialog` for
host-owned ordered collections and their management sheet. It imports its own chrome-only CSS;
the host supplies commands, persistence, theme and focus fallback. Row mutations admit trusted
input, and the dialog keeps dismissal and focus inside its shared UI layer.

`mountShell` owns the one rail renderer; `BrowserShell` and `HostedShell` pass it the
same `ShellMenu` model. Exactly one deepest current row has `aria-current`. The
current module row uses the high-contrast selection fill, and a current submenu
row uses the softer selection fill. Every width uses the same navigation model.
A valid module Home claim replaces the standalone Home row with the claiming
module. Search and the module rows come first, followed by that current module's
submenu when it has one. Hosts that render the separated submenu load
`@tmt/browser-ui/shell-current-menu.css` with the shell.
Every shell host loads `@tmt/browser-ui/busy-steps.css`: the shell's loading mark, the working
agent and a mark with the class `tmt-ui-busy-steps` draw its stepped ring, and without it the arc.
Rows truncate to one line and retain their full labels on hover.
An update with the same rows keeps them and patches only the selection, counts and labels; only a
change of rows or controls rebuilds the rail (`e2e/rail-update.spec.ts`). A row's tip follows
hover or keyboard focus, never a press.

A child can carry `total` and `count`: one muted, right-aligned tabular total and a waiting-colour
attention dot before it. The tooltip and accessible name retain the attention count. Zero and
unknown totals stay hidden; visible values above 99 read `99+`. Selection retains these roles.
`ShellMenuItem.badges` optionally replaces those counts with up to two short, neutral trailing
labels. Each label is bounded to 24 characters and is included in the row's accessible name.
An optional `leading` node replaces the glyph in its column; its `label` is included in the
accessible name. The shell clones the decorative node and leaves its meaning to the host.
Module rows show nonzero attention as a dot with its count in the accessible name and tooltip.
Optional `ShellMenuItem.icon` adds a decorative leading icon; rows without one retain their indent.
A `locked` section has a muted label and trailing lock. Its link still opens the section’s
read-only explanation, and `note` supplies the accessible description.
A group may supply `fallbackIcon` for iconless rows; an explicit row icon wins. Colab uses
`layout-dashboard` for its dashboard group, independently of the group label.
Group headings use sentence case, label typography and `rail-group-height`.

Each `ShellMenuGroup` has `items` and optional `label`, `fallbackIcon`, `action` and `add`. `action` is
one command with accessible `label` and host-owned `onActivate`; optional `icon` makes it an
icon button, while its absence renders a right-aligned text action. `add` is a
trailing muted button with a decorative 14px plus and the visible, accessible label (for
example `New project`) and `onActivate`; it never navigates or becomes selected. Optional `ShellMenu.settings` is a
navigation row rendered last after a hairline starting at the same 36px child indent. Hosts own commands, navigation, current
state and data; these presentation additions do not change the composed-shell wire format.
Callbacks update without rebuilding an otherwise unchanged view or losing keyboard focus.

A group command may supply `disabledReason`; the rail keeps the disabled control and exposes that
reason in its title. A group may also show an inline `alert` with a host-owned Retry command.
Group, Retry and add commands accept trusted clicks or a single synthetic click within the
same trusted Enter/Space key turn, bound to that key's target. Prevented events do not activate.
The shell keeps the key through the current task because native listeners can run microtasks
between handlers; #6016 tracks sharing this lifetime with the UI menu helper.

A `ShellMenuItem.actions` list provides up to two labelled icon commands. They are siblings
of the navigation link and never activate it. On coarse pointers, commands are visible as soon as
the menu opens, beside the total and attention dot. On other pointers, hovering or keyboard-focusing
the row reveals its commands in place of the total and dot. Command icons are 16px with 1.75
stroke and the button targets are at least 28px. Labels and row geometry do not shift. The left reorder handle uses the shared `.tmt-ui-swap` slot: its decorative leading
icon is the `data-swap="rest"` child and the grip is the `data-swap="reveal"` child.
The slot owns opacity/visibility transitions on the fast motion token, instant under
reduced motion. Hosts set `--tmt-ui-swap-progress` (0/1) and
`--tmt-ui-swap-reveal-visibility` (hidden/visible); ShellMenu drives them from row
hover, focus or drag. The grip remains outside the navigation link, with its full
hit target centered on the retained icon slot, so labels do not move. Rows without
reorder keep their icon. Coarse pointers retain the icon, hide the grip, and use
Colab's Manage for reorder. Rest children are decorative; accessible labels remain
on their owners.

A `ShellMenuItem` may carry `children`, one nested level only (for example squad → member
rows); a child's own `children` are not drawn. Disclosure is host-owned: the item says
`expanded`, and its trailing chevron button (`aria-expanded`, "Show/Hide <label>") calls
the item's `toggle()`. The rail never flips the state itself, and toggling keeps the
phone drawer open. Children hang from a hairline under the parent's label, with the
shared `rail-sub-indent` (8px). A current child is the selected row while its parent is
expanded; a collapsed parent of the current child shows as the selected row instead
(`visibleCurrent`). `emphasis: 'unread'` makes the label bold primary ink and adds
"unread" to its accessible name. It is never a colour, and the `count` slot is unchanged.
A route can place a `ShellMenuGroup` before shared navigation with `leading: true` on both widths,
including when the module provides Home. Labels wrap in that group. Its current row uses
`aria-current` and Home/End focus its first or last link. The mounted app's bar stays transparent
as the route changes.

In the module menu, ArrowUp/Down move between visible rows. ArrowRight opens a parent, or
enters it when it is open; ArrowLeft closes an open parent or returns from a child to its
parent. Enter follows a link or activates the focused disclosure. Menus without
`children` or `emphasis` draw no tree markup.

Optional `ShellMenuGroup.reorder(fromId, toId)` requests moving `fromId` to the position
currently occupied by `toId` in that same group. Dragging the handle or pressing
Alt+ArrowUp/Down within the focused row uses this callback. The host owns the resulting
order, persistence and refusal; the leaf never changes order optimistically. A live region
announces the request, not a persisted result. Host view updates retain focus on the stable
row/control. Replacing the view or disposing the shell cancels active drag state; external
or cross-group drops cannot supply moves. The module-icon wire allowlist is unchanged.

The optional static `page` class (`tmt-ui-page`) applies shared content insets:
33px/36px block/inline, 24px/18px through 760px. Hosts opt in on their content
wrapper and retain width limits, layout and scrolling. Page titles are 37px/720
(29px compact), and card titles are 19px/660; these come from browser metric tokens.

## Editorial layer

Long-form text (Colab author pages, the blog, documents) reads on one type ramp. The `browser.type`
group of `tokens.json` defines the roles, and `static.css` projects them as
`--tmt-ui-type-<role>-<part>`.

- **Roles:** `display`, `h1` to `h4`, `body`, `small`, `caption`, `label` and `code`.
- **Parts:** `size`, `line-height`, `weight` and `tracking`.
- **Reuse:** a part that names a metric reuses it, so the ramp cannot drift from page titles and
  card titles.
- **Compact width:** through 760px, `display` and `body` take their `compact-` sizes.
- **Caption and label:** `caption` (12px) captions a figure; `label` is the 11px caption metric that
  components use.

`editorial.css` sets plain HTML inside one `.tmt-ui-prose` container. Every rule nests under a
single `:where(.tmt-ui-prose)`, so it weighs one element and any component class or author rule wins.
The layer sets:

- headings on the ramp;
- block rhythm (`space-l` between blocks, `space-xs` between list items, no outer space);
- underlined links in `color-link`;
- quotes and `hr`;
- figures and `figcaption`;
- inline `code` and a wrapping `pre` on `surface-code`;
- the `.tmt-ui-tag` label.

A bare `table` takes the [`tmt-ui-table`](#shared-pieces) rules themselves: the generator copies
the marked region of `table.css` with the class rewritten. A chart in a figure is the chart piece
itself. Because the scope appears once, a host can rescope the whole layer.

Colab's page frame does this as `:where([data-colab-design] body)` in the `tmt-starter` layer, so an
author page's plain elements get the layer with no class. The page starter keeps only the page
column, section spacing and its two classes. A consumer such as the blog imports `static.css` and
`editorial.css` through these entries and puts `tmt-ui-prose` on its article. It owns its own layout
and tone, for example a blog-only accent set on the shared tokens.

## Controlled input contracts

### Chat

Import `BrowserChatBubble`, `BrowserChatTyping`, and `BrowserChatComposer` from
`@tmt/browser-ui/chat`. Bubbles accept message children and an optional references slot
for host-owned block links and buttons, which use Chat's reference pill. Optional status
and action slots sit below the message. Pass a status for pending or failed delivery
and omit it after delivery. Agent bubbles show a name and time. Own bubbles require
`ownLabel` (such as “You”) and can include a time in their visually hidden byline. The typing indicator
announces its status politely and suppresses dot animation when reduced motion is requested.

The composer takes a recipient hint, editor, optional attachments and tools, and a
labeled Send action. A BrowserChip in attachments gets Chat's pill shape and supports a
file glyph in its content. The composer shares one focus frame with RichInput. The host owns
the draft, attachments, keyboard submission, recipients, transport, and panel visibility. The
Design tab includes live conversation, typing, and filled-composer examples.

### Compact page-list controls

`presentation="compact"` is an opt-in on flat `BrowserTabs`, `BrowserAction`, and textual
field `BrowserMenu` triggers; `mountBrowserMenu` mirrors it when `triggerText` is present.
Omitting it keeps all existing defaults, including the flat selection and Action's
centered-label mark reservation. Compact does not change boxed/flush tabs or icon/count/crumb
menu triggers. The menu controller and popup geometry remain unchanged.

Compact flat tabs use 11px labels and 31px height, then 10px and 28px through 640px; counts
are 9px. Selection uses the neutral hover surface with primary neutral ink for the label
and count (secondary ink falls below 4.5:1 on the light fill). Tabs retain their named
counts/state, roving focus, wrapping, host selection and mounted panels.

Compact Actions use 12px labels and 37px height, then 10px and 35px through 640px. Their
17px decorative mark sits adjacent to the label in the same slot the busy mark replaces;
there is no trailing reservation. Busy timing, idle paint, focus and activation fences
remain unchanged. Compact textual menu triggers are 164×39px, then 145×39px through
640px, with 12px type, a single-line truncated value and the shared chevron. A host using
`triggerText` must include the current value in the required accessible label; clipping
the visible value never removes that full name. The host still owns sort state.

Website-measured compact metrics stay local to the three component stylesheets; shared
colour, radius and font roles and the global body scale remain unchanged. Gallery `?frame=compact-controls&presentation=compact` exercises
both menu renderers, tab drafts and busy Actions. Product adoption stays with each host;
no product overrides of leaf internals are needed.

### Route module lifecycle

`startShellHost` mounts one route module at a time through a `ShellSlot`. `mount` returns either
the function that releases everything the module started, or a `ShellMounted`
`{ release, suspend?, resume? }`. On a route marked `keep: true`, a module that also gives
`suspend` is kept when its route is left (#5954):

- **Suspend.** The host calls `suspend()` while its slot is still current. The main element the
  module drew in stays where it is, renamed `.tmt-ui-shell-kept`, `hidden` and `inert`, so its
  frames never unload, and a fresh `.tmt-ui-shell-main` takes its place; header and tool nodes,
  which hold no frames, are set aside. Suspended means a hidden document: no module-started
  timers, polling, animation frames or visibility work, and no title, URL or focus changes;
  data-driven updates may still render into the hidden, inert area, and sockets and state stay.
  Focus inside the module moves to the new main area before it goes inert, never to the body.
- **Rail location.** The host remembers a route's last location when it is left. A mounted module
  may provide `location()` so its own history survives a browser traversal; otherwise the host uses
  its last known location. A module whose URLs can carry secrets must return a sanitized
  `location()`. Direct links and browser history keep their destinations.
- **Resume.** Coming back, the host adopts the common top bar again, returns the header and tool
  nodes, the menu and the title, makes the kept element the main again and calls `resume(slot)`
  with a fresh slot. It never calls `mount` again. Focus goes back to where it was in the module
  only when the user returned with the keyboard through the rail.
- **Notices row.** A React shell (`BrowserShell`, `HostedShell`) owns one notices row,
  `.tmt-ui-shell-notices`, the last line of its bar under the header; `BrowserShellNotice` draws
  a notice in it, or in place outside a shell. The bar's measured height includes the row, so a
  notice moves the page down; empty, the row has no box. The row is one of the module's header
  nodes: a top-bar redraw keeps it after the header, and it is set aside with a suspended module
  and returns with it, so a notice never shows on another route. A route that draws no notice
  through a React shell has no row.
- **Release.** One suspended module per route and two in all; the least recently used goes
  first. The host also releases one after 10 minutes, on `pagehide`, on a session change and on
  `dispose`. A `suspend` or `resume` that throws releases the module, and the next visit mounts
  afresh. A released module is never resumed.
- **Session.** `ShellSlot.session(signal)` lends the tab's one Remote session, which the root
  supplies as an opaque `ShellSessions`; browser-ui never names a Remote type.
  `forgetSession(previous)` forgets it only while `previous` is still current, after releasing
  every suspended module. The root calls `ShellHost.sessionChanging()` before it replaces the
  session.

### Shared top bar

The shell offers an opt-in shared top bar through the existing `./shell`, `./shell-host`
and `./react` entries. The root installs `ShellControls.setCommonControls({ openSearch, remote })`;
`ShellHost` delegates that setter, and `BrowserShell` accepts `commonControls`. These bindings
belong to the root, never a route module. A route calls `ShellSlot.setTopBar()` and receives
`readonly title`, `readonly status` and `readonly actions` elements; React's
`BrowserTopBar({ title, status, actions, surface, pillTitle, pillAgent })` portals into those slots. The status precedes the page actions at the far right.
Each `BrowserTopBar` draws into elements of its own, which leave the bar in the frame its view is
hidden or removed, so a view waiting for data never shows its header beside another's (#8815).
`BrowserTopBarLead` keeps what belongs to the window, such as its document tabs, at the start of
the title's place across routes.
Use `surface="flat"` in React or `setTopBar().setSurface?.('flat')` through a native slot to let
the page show through the bar without its bottom rule. The standard surface is
the default. Both options keep the same sticky geometry and controls.
A route can supply a `pillTitle` identity with a title, optional icon and ticket,
and an optional status and task count.
Native hosts use `setTopBar().setPillTitle?.(identity)`. The shell moves the
identity into the existing menu button, caps its width, ellipsizes long titles
and hides the route title slot. Clearing the identity brings the title slot
back. The shell transfers focus to the pill if its title slot had focus.
The title yields width before the status and progress. On phones, the summary
shows only the state dot and count.
A route can also supply a `pillAgent` (`{ name, state }`, natively
`setTopBar().setPillAgent?.(agent)`, with Remote's agent activity state `working`, `idle`,
`unknown` or `ended`). The pill has one mark, which the shell owns, in one place that is always
there and always as wide (#9242): the green pairing dot, or a small spinner in the working colour
while the route's agent works (its still frame under reduced motion). Every other state shows the
pairing dot. No word shows; the mark's title and the pill's name say `<name> is working`,
`is idle`, `is in an unknown state` or `is offline`. While a route does not know its agent yet it
says `reading` (natively `awaitPillAgent?.()`): the mark stays as the route before left it and changes
once, when the answer is there. A route without an agent omits it. On another device a machine that does not answer shows
its waiting dot, never the spinner.
Global Search is the menu's field, above Home (#7026); the dialog it opens returns focus to the
pill. The left group is the pill, then the route-owned title. The route supplies its one page `h1` here, without
a duplicated large content title. Ancestor segments and their `/` separators use
`tmt-ui-topbar-title-prefix` (regular weight and secondary colour); the final segment uses
`tmt-ui-topbar-title-current` and retains the heading’s semibold weight. Optional
project chips/add/pin controls follow the heading in `tmt-ui-topbar-title-chips`. Colab page
author attribution follows those controls as muted `by <author>` text (`tmt-ui-caption`)
inside that same compact-hidden group. At widths
up to and including 900px, prefixes and chips are hidden; only the final segment remains,
truncated with ellipsis. The route owns labels, links, attribution and heading semantics;
the leaf never parses a breadcrumb or reads page state. Readers supply brand/title/author;
pairing, login and error routes supply brand only. Creation and other page actions belong
in the content sub-header; the trailing action slot is for the page menu.

`openSearch(opener)` connects the existing product switcher and its focus return. The platform
shortcut admits a trusted, fresh Command/Ctrl+K outside an editor; untrusted, composing,
repeated or modified requests do nothing. The root supplies search providers and owns their data.

The right group is the status, then page actions; the theme and Remote's status are in the menu's
foot (#7026). Remote is `{ kind: 'confirmed', liveSessions, href }` or `{ kind: 'unconfirmed',
href }`. It counts live sessions, never devices or pages; the pairing line adds a positive count
and links to `href`. The root owns acquisition and freshness, and invalid counts are rejected
before replacing the projection. The Light / Auto / Dark group uses the browser preference; Auto
follows the device and blocked storage still applies the choice.

The root must install common bindings before adopting the new bar. `ShellControls.topBarReady()`
reads whether common controls are installed and the shell is live. `ShellSlot.topBarReady()`
also returns false for a replaced route. React's `useTopBarReady()` reads the hosted slot or
`BrowserShell` controls once per render, and returns false outside a shell. A module can keep
its legacy header when the probe is false; `setTopBar()` still throws when controls are absent.
There is no readiness subscription: the root installs controls before mounting a route and
replaces the route when clearing them. Route departure clears
the title, status and action slots and transient common UI; root disposal releases listeners and pending route
loads cannot install a new header. Legacy header/tools slots remain for existing consumers
until their owning adoption removes them. Gallery `?frame=topbar&renderer=react|native|hosted`
exercises the real renderer and adapter with demonstration root bindings, not product data.

The legacy BrowserHeader has one h1. Optional `leading`, `headingPrefix` and `headingSuffix` slots place
host-owned attribution before the brand, a separator before the title and a crumb or control
after it; none supplies state or changes the default layout. A suffix turns the heading into
one row in the header's title font: the title shrinks (ellipsis) before the suffix does, and a
`BrowserMenu` with `variant="crumb"` there is a borderless text trigger whose value truncates
with an ellipsis while its chevron stays visible. A menu item may carry `separated` to draw a rule above it. A supplied caption requires a stable `captionId`, retaining
full DOM copy and title association; the host supplies a visible full-caption
read path. `brandLink` preserves a caller's native anchor. `disclosure` selects a
caller-owned data attribute; the leaf does not choose or operate a menu.

The brand is Ben's selected cat at a red terminal (`BrandMark`, generated `src/brand-mark-svg.ts`).
It has no tile: the cat is dark in light themes and pale in dark ones, through the `brand.mark`
tokens. Nothing clips it, since its ears reach the edge of its box.
`BrandLockup` adds the `tmt` / `terminal team` words for marketing surfaces.

The header brand is decorative (`aria-hidden="true"`). Mark size and brand gap derive from
the wordmark-size token using the handbook's 33/19 and 12/19 ratios (about 24.32px and 8.84px
with a 14px label); compact and wide headers retain those proportions. The product label and
brand link use the normal text colour. The screen title follows as plain text, without a divider.
`generated/brand-mark-static.svg` is the static-host copy; the header test compares React's
output with that copy, ignoring only formatting whitespace.

Notice tone, visible state label, mark and announcement are explicit. No state,
health, permission or recovery inference occurs. Marks are decorative because
visible state words carry their meaning. Notice eyebrows use uppercase 10px/400 body type with
1.8px tracking; state words retain the host's body type. Other eyebrow contexts are unchanged.
Optional `variant="tinted"` puts waiting, working, review and blocked notices on their existing
soft tone surfaces; muted stays on the sheet. Static hosts set the data-tinted presence attribute
only for tinted notices and omit it for neutral. The default `neutral` keeps the existing markup
and sheet surface. Both retain the full neutral rule and radius: there is no dedicated tone-edge
token. Title, announcement, mark and state words remain independent inputs. Hosts compose
`BrowserCommand` in the body or actions slot and retain copying, feedback and command lifetime.
Tinted captions and state words keep their size and weight but use primary ink for contrast
on every soft surface; decorative marks retain their tone colour.
The gallery's `?frame=notice&theme=light|dark` renders the same Notice examples in isolation
for command focus and contrast checks, without unrelated overlay-demo focus owners.

Field requires stable `controlId`, distinct IDs for rendered description/error,
and an explicit `renderControl` that spreads exactly the supplied ID, class and
ARIA props onto one focusable text control: a native input/textarea, or a
contenteditable root with `role="textbox"` (plus `aria-multiline="true"` when multiline),
or `role="combobox"` when that root owns a popup such as mention completion
(with `aria-expanded`/`aria-controls` supplied by the host).
The supplied `aria-labelledby` points to the visible label's `${controlId}-label`
ID; that ID must also be distinct from control/description/error IDs. A host
supplies focusability, such as `tabIndex={0}`, for a non-native control.
Host IDs precede local description
and current error IDs, with ordered deduplication. Absent content contributes no
ID; error copy does not imply invalid. The host retains value, change handler,
ref, read-only/disabled/access decisions and original control identity. Update
attributes on that same control when access changes; no remount or draft reset.

Action takes one `variant`: `primary` (the accent fill, a group's one main action: at most
one enabled primary per group of actions), `secondary` (the neutral bordered button),
`text` (underlined), `ghost` (plain) or `destructive`. Ghost has no resting fill or edge.
Ghost uses secondary ink at rest, primary ink on hover or keyboard focus, the token hover fill
and one inset keyboard-focus frame. It uses an explicit native button type, retained visible label and optional
busy mark. Optional `leadingIcon: ReactNode` uses that same decorative, aria-hidden
1em mark slot. A supplied `busyMark` replaces it on the existing delay/hold timing,
with no extra slot or width shift; without a busyMark the leading icon stays.
IconAction retains its separate required `icon` input and four variants.
Keep the same optional `busyMark` supplied in ready and busy states;
its leading slot remains in flow while visibility changes, with an equal trailing
reservation that centers the label in both states and preserves button geometry
without changing host padding or typography. Without a mark, both
states retain label-only geometry. The mark is delay-gated: busy shorter than
400 ms shows nothing, and a mark once shown stays at least 400 ms after busy ends
(`busy-mark.ts`; `useBusyMark` and its two constants are exported for hosts that show
their own pending mark on the same timing). A page without React uses the React-free
`createBusyMarkGate` (`@tmt/browser-ui/busy-mark`) and `createActionMark` (`@tmt/browser-ui/static`),
which builds the reserved mark slot an Action carries. Busy keeps the control's appearance, focus and readable label:
it sets `aria-busy` and `aria-disabled`, not native `disabled`, and the click
handler fences activation and cancels a busy submit's form submission. `disabled`
keeps the native disabled styling and wins over busy, without a mark.
Every Action variant keeps its idle fill and ink while busy under hover, press or
keyboard focus; the independent focus frame stays visible. Busy does not introduce
native disable or an appearance prop.
Disabled/busy blocks callback delivery. A supplied disabled reason
requires its stable ID and remains visible. `onActivate` receives the original
React MouseEvent from native button click, including keyboard-generated click;
there is no extra key handler or command DTO. Trusted-event admission remains
with the caller. Host links remain host links. By default `label` names both the
visible action and its accessible name. A host may supply `visibleLabel` for
shorter action text; the full `label` must begin with that visible text and remains
the accessible name.
Text actions have a transparent background in ready and disabled states;
disabled text is muted. Enabled hover and keyboard focus keep the text colour on the lighter `surface.hover` background; selection colors mark only the selected or pressed state.
Field focus recolours the same 1px edge in the focus color (`--tmt-ui-focus-width`, the one
focus width every control uses), entirely inside the border box. Native fields and contenteditable controls
use the same `:focus-visible` treatment, without an outward ring, shadow or size
change. The host's `focus-offset` applies to other controls, not field focus paint;
field label spacing retains its existing host metrics.

Toggle is controlled: fixed label, `aria-pressed`, independent visible checked
indicator and original activation event. It never changes its own pressed value.
The label is text or a host node; an optional `ariaLabel` is the accessible name when the
visible label is a node or abbreviates a longer name.
The leaf owns the symmetric 8px toggle inset through `toggle-gap`; hosts only
supply the focus offset. Disabled styling cannot inherit hover/selected styling. Static hosts perform the
same native semantics and ID associations themselves; CSS owns no effects.

Checkbox is one drawing, `tmt-ui-checkbox` (`browserUiClasses.checkbox`), on a real
`<input type="checkbox">`: a 1em box with an `edge` border, filled with the accent and a
currentColor tick when checked, a short bar when indeterminate, the shared focus edge (the text
colour's edge on a filled box) and the disabled roles.
Static hosts put the class on their own input. `BrowserCheckbox` renders that input with
native props (`checked`/`defaultChecked`, `onChange`, `disabled`, `name`) plus
`indeterminate`; name it with a `<label>` or `aria-label`. The UI layer's Radix `Checkbox`
uses the same class keyed on its `data-state`, so it needs `static.css` loaded.

List uses a named native `ul`; each ListRow is a native `li` with title, updated
metadata, state and optional trailing actions slots. The host owns title links,
metadata formatting, visible state words and menu behavior. Row padding is 10px
vertically and 14px horizontally, from the leaf's list padding tokens. One 1px
rule separates rows. At the header's compact threshold, metadata moves beneath
the title while actions remain at the end. Row insets and action geometry stay
constant across widths. Titles precede actions in DOM and keyboard order.

Colab supplies links for active titles and plain text for archived titles, with
an actions disclosure in both cases. Unknown or out-of-range update times use
`Update time unknown` without a fabricated date or `time` element. The host
retains window scrolling; the list does not establish a scroll container.

IconAction accepts Action's props plus a decorative `icon` node and optional
controlled `pressed`. The nonempty `label` is the button's `aria-label` and
the default visual tooltip copy; icon and tooltip are `aria-hidden`, so the name is
announced once. `pressed` is omitted when absent; supplied false/true becomes
`aria-pressed`, and activation never changes it. Pressed uses selection colors
and a 1px text-colored edge; disabled styling and the busy/disabled event fences take priority.
Busy follows Action's delay-gated mark and focusable `aria-disabled` state.
The icon and busy mark share one fixed square target without changing geometry.
Keyboard-only `:focus-visible` uses a flush 1px focus-token ring; pointer activation
adds no focus ring. Header action groups and a nested navigation landmark share
the host action gap, leaving space between neighboring hover backgrounds.
Disclosure actions instead supply controlled `expanded` and optional `controls`,
forwarded as `aria-expanded`/`aria-controls` on the same button. Hosts may supply
`buttonRef`, `hasPopup` and `onKeyDown` for their own menu focus, popup semantics
and keyboard handling; the leaf does not own the menu. The type contract
requires `expanded` with `controls` and excludes `pressed` from disclosure actions.
Expanded uses the same selection treatment as pressed. While expanded, the tooltip
stays hidden and installs no Escape listener; the host owns menu dismissal.

An optional `tooltipLabel` adds shortcut help while `label` remains the required,
independently sufficient accessible name. `ariaKeyShortcuts` exposes the same
shortcut to assistive technology. Omitted tooltip text defaults to `label`;
help is display-only and never replaces the button name.

Only one icon tooltip is visible per document: opening help dismisses the prior
help synchronously, including when keyboard focus remains on its action. This
ephemeral replacement owner is independent of menu/dialog ownership.
The tooltip is a manual native popover bounded by the visual viewport. It opens
below the button, flips above when its measured height does not fit below and
there is more room above, and clamps to that side when neither side fits. Pointer movement over the action and keyboard `:focus-visible` show it
immediately; layout-only pointer entry and the focus that an opening dialog or
drawer gives do not. The display-only
tooltip never receives pointer events. Activation dismisses it synchronously; a
fresh pointer movement after leaving restores hover help. It closes when neither
pointer hover nor keyboard focus remains;
Escape dismisses it without consuming the host's key event, so a containing menu or dialog closes in the same activation.
Focus restored by that Escape does not open a replacement tooltip; a one-frame
guard ends early on the next non-Escape key. No transition or polling is used. Placement observers and
resize/scroll/Escape listeners exist only while shown and are removed on close/unmount.
An optional `tooltipPlacement={{ anchor, side: 'above' }}` selects a host-owned group
rectangle instead of the button, with an explicit above position. `anchor()` returns the
current group element or null; missing/detached groups show no help. Hover, focus, accessible
names and dismissal still belong to each original button. The group tooltip uses the same
resolved `--tmt-ui-toggle-gap` token as ordinary tooltip spacing, outside its painted label,
and retains the shared viewport clamps, placement observers and cleanup.
Long copy wraps within the viewport and is bounded by the remaining vertical space.
The host's visible disabled reason remains outside the tooltip.

Static hosts use `iconAction` around an `action iconActionControl` native button,
`aria-label`, optional controlled `aria-pressed`, and an `iconActionIcon` decorated
with `aria-hidden`. A sibling `iconActionTooltip` with `popover="manual"` and
`aria-hidden` contains `iconActionTooltipLabel`. Hosts retain native activation,
disabled reason association and disposable hover/focus/Escape/placement behavior;
the fixture demonstrates that contract without React. Do not add a native `title`
or describe the same label again through `aria-describedby`.

Command uses `command`, `commandText`, `commandCopy`, `commandFeedback` and `code`
static names. `BrowserCommand` accepts literal `text`, an optional host-owned
`action`, and optional `feedback` announced once as status. The host supplies a
native button with the copy class and retains clipboard/error/lifetime behavior.
Read-only input hosts keep their own labels/refs with the same text class; long
input values scroll internally, while React command text wraps. There is no
clipboard helper, command parser or page-wide code reset in the leaf. See the
[command contract](../gui-components.md#commands-and-inline-code).

`BrowserListRow` takes an optional `leading` control (a selection checkbox) in its own column before
the title; the compact layout keeps it beside both the title and the metadata.

Tabs has a named horizontal tablist, native tab buttons and persistent panels.
The host supplies ordered `tabs` (stable `id`, `tabId`, `panelId`, label and optional
state), `selected`, `onSelect(id, reason, originalEvent)` and a panel renderer.
Exactly one supplied ID is selected. Left/Right wrap; Home/End select the first/last
tab automatically and move focus. Enter/Space use native activation. The callback
reason is `keyboard` or `activation`; the host retains trusted-event admission.
Tab enters the selected tab, then the active panel's first control. Panels have
no tab stop by default; the host can opt in with `panelTabIndex={0}` (or use `-1`
for programmatic focus). Inactive panels use `hidden`
but remain mounted, preserving host-owned drafts and control identity. Renderer
source text has its separate product-owned visibility and quote contract.

Optional state takes a host-supplied mark, word and existing tone. The accessible
name includes mark, label and state word; colors alone never convey the state.
`status` is a trailing host-owned slot, without an automatic announcement. The
status wraps below the strip when the component is narrower than 480px. The
strip scrolls horizontally, never wraps or animates; selection and resize keep
the selected tab in view without moving the host page. A label wider than the
available strip truncates visually while its full accessible name remains.
The strip is a segmented control: a 1px rule and the control radius around the tabs, the
selected tab on the selection fill with strong text in the neutral text role. State marks retain
their own roles. `variant="flush"` (default `boxed`) drops the frame and the panel padding for
views of a list that sits on the page: the strip keeps its rule underneath and the selected tab
carries a straight 2px accent underline instead of the fill. `variant="flat"` drops the strip's
frame altogether: every tab is its own pill with a transparent 1px edge, and the selected one takes
the selection fill with strong accent ink and a transparent edge that reserves the focus frame,
for a row of states on a page's header; its opt-in `wrap` (`data-wrap` on the root for static hosts) wraps the strip into
rows instead of scrolling sideways, with the arrow-key order staying the DOM order, and scroll stays
the default. A tab's optional `count` (`99+` above 99) is a small muted number after its label,
drawn in every variant; a selected flat count uses neutral text for contrast on the selection fill.
The accessible name carries it as `Label, 6` before any state word.
No product state, routing or persistence belongs to Tabs.
Static hosts use `tabs`, `tabsHeader`, `tabList`, `tab`, `tabMark`, `tabLabel`, `tabCount`,
`tabsStatus`, `tabPanel` classes and supply the same IDs, roles, selected state,
roving tab stop, native activation, panel visibility and disposable resize behavior.

## Fixtures

`/test/fixtures/tabs.html` exercises twelve controlled tabs and retained panel drafts.

From `typescript/`, serve the development fixtures with
`pnpm --filter @tmt/browser-ui --fail-if-no-match exec vp dev --host 127.0.0.1`.
`/test/fixtures/static.html` shows Field/native/contenteditable, toggle and icon states
using checked CSS and a small fixture-only static host. The hover/focus examples
are labeled CSS demonstrations; all icons also support actual hover/keyboard focus.
`/test/fixtures/react.html` runs observable editor/action/tooltip lifecycle assertions
with **Run lifecycle checks**, then retains interactive React controls.
`/test/fixtures/overlays.html` exercises Drawer/Menu focus, retained drafts, iframe/header scrims and bottom-anchor placement.

**Run field focus checks** in the static fixture and the React lifecycle checks
both exercise native and textbox fields: contained focus paint, unchanged geometry
within 1px, the 1px edge recoloured to the focus role, and restoration on blur.
The React checks also measure linked/plain header brands against the same handbook
mark/gap ratios at every viewport, their containment and neutral colour, and the
absence of a title divider.
Use the document's `data-theme` to capture light/dark at 390/1440 and inspect
320px fit. Fixtures use local font fallbacks and no product runtime or remote assets.

Package-local verification after owning workspace integration:

```sh
pnpm --filter @tmt/browser-ui --fail-if-no-match check
pnpm --filter @tmt/browser-ui --fail-if-no-match test
```

## Nested design scopes

`DsScope` is a sized, isolated stage for a design-system example or authored block. Supply its
width and height; it owns a portal, size container, stacking context and local modal state. Its
layers avoid the browser top layer, keep focus and scroll admission inside the stage, and leave
controls outside it usable. Start preview overlays closed. The product's unscoped shell continues
to use its normal viewport and browser top layer. Native shell hosts may pass the explicit
`ShellLayerHost` to place their scoped layers in the same portal. Colab pages use an explicitly sized
`data-tmt-ds-scope` wrapper; their page runtime supplies the portal.

## Gallery

`gallery/` is a dev-only living gallery of the real tokens and components. Run it with
`pnpm --filter @tmt/browser-ui --fail-if-no-match gallery` from `typescript/` (Vite dev server on
`http://127.0.0.1:5183/`, polling watcher; CSS updates in place, a source edit reloads the page). It imports `generated/static.css`,
`generated/ui.css`, `src/react.ts`, `src/shell.ts`, `src/ui` and `../tokens/tokens.json` exactly
as products do; nothing is redrawn. It shows each demo in a light and a dark column scoped with
`data-theme`, and pins hover/focus by mirroring the leaf's own `:hover`/`:focus-visible` rules
onto gallery attributes (`gallery/force-states.ts`). Previews use `DsScope` in the same document:
the phone stage is 390px wide, while its overlays remain closed until opened. `?frame=charts`
shows the real chart demos without competing preview layers for keyboard-focus checks. The gallery uses the website's system font stack without font requests and supplies Colab's host metrics.

When mounted as a local preview route, a side outline (wide screens) or a header dropdown
lists the sections and follows the scroll; the section's name is the page heading's suffix.

`vite.gallery.config.ts` serves the standalone gallery. The workspace export
`@tmt/browser-ui/gallery/frames` exposes its frame renderer for local preview hosts; it does not
add a product route. `gallery/covered.ts` maps every value export of
`src/react.ts` to its section; `tsc` and `test/gallery.test.ts` fail when an export is missing
from that map or is not rendered or called in the gallery source.

## Dialog

`BrowserDialog` is a controlled, content-fitting native modal at every width.
It shares its private show/close/dismiss/focus-return lifetime with Drawer and
renders in place, without a portal or body scroll lock. The opaque surface has one 1px
edge, `radius-l` corners and the overlay shadow, and enters and leaves with the base motion
(see Motion). `size="regular"` (default) caps width at 590px; `size="wide"` caps it at
800px. Both retain 16px viewport/safe-area margins; height is
capped by the available viewport. The body scrolls with contained overscroll and
stacks its children with the `space-l` gap (a bare action, icon action or menu keeps
its own width). Optional `actions` render an end-aligned footer row with the
`space-s` gap; Drawer takes the same `actions` prop.

`presentation="confirm"` centers a decorative warning mark, the string title and
body and centers its footer actions. The host supplies a secondary Cancel and
primary archive action; delete-type confirmation uses the existing destructive
action. It does not change admission, command ownership or
the one-overlay rule; the separate `./ui Dialog` API is unchanged.

The host supplies `open`, title, children and `onDismiss(reason, event)`.
Children may consume Escape for a suggestion level before the dialog sees it.
Unconsumed, unmodified, non-repeated Escape, native close, the Close action and a
backdrop press synchronize the host's controlled open state. The scrim catches
header/iframe presses without click-through. Optional `initialFocus` selects a
control inside the dialog; the connected opener or `focusFallback` receives focus
on dismissal. Navigation may set `restoreFocus={false}` and explicitly focus its
new destination instead. `keepMounted` retains host content while closed; it is
false by default. Values, admission, loading, listbox semantics and navigation
remain host-owned.

## Non-modal panel

`BrowserPanel` is a controlled `aside` labelled by its string heading. It shares
Drawer's heading, optional position caption and Close control. Optional `headerActions`
passes host-owned controls to that shared header immediately before Close in DOM
and keyboard order, with shared spacing. Omitted, it adds no element or layout
change. Optional `closeLabel` and `closeTooltipLabel` override the Close control’s
accessible name and tooltip independently; omitted values keep the shared defaults. Actions retain their labels, admission, state and effects; the panel
retains its existing dismissal and focus ownership. The host selects
`mode="column" | "card" | "sheet"`; the panel does not infer a product breakpoint.
Column mode leaves grid, reflow, dividers and sticky positioning to the host.
The floating card is 330px wide, 12px from the right and bottom, and starts at the
header token plus 13px. The sheet has 7px side/bottom insets and a 75dvh maximum
height. Floating modes use the radius scale and single overlay shadow. An optional
`overlay` slot lets the host render a full-surface presentation after the body;
DOM drag and keyboard capture handlers remain host-owned.

Opening focuses the heading. This region creates no scrim, focus trap, top-layer
modal or page inertness; keyboard and pointer navigation outside remain available.
An unconsumed, trusted, unmodified, non-repeated Escape **inside** the region or
Close requests `onDismiss('escape' | 'close', event)`. The host admits dismissal by
changing `open`; refusal leaves content and focus intact. Admitted closure or
unmount returns focus to the connected opener, or `focusFallback`, only when
focus is still inside the panel or has fallen to the document body/null. A page
control already holding focus keeps it during a host-driven close. Changing mode
or other props while open does not refocus the heading. Drafts, selection,
breakpoints and coordination with modal drawers remain host-owned.

By default, a closed panel unmounts its content. Opt into `keepMounted` when the
content owns work that must survive closure: the same aside and children remain
mounted with `hidden` and scoped `display: none`. Closed content is absent from
the accessibility tree and keyboard navigation; it does not focus its heading or
handle Escape. The open-to-closed transition keeps the focus-return rule above;
updates while already closed do not return focus again. The host still owns its
draft and request lifetimes, including failure and retry behavior.

## Drawer and Menu

Value-menu triggers use a centered ChevronDown icon in the shared icon box. A menu without a value
can pass `triggerText` for a text trigger (the text and a chevron, accessible name `label`) in place
of the icon action: a command that opens a choice rather than a field that holds one. A host
shortcut opens a menu by passing it a new `openRequest` number (a value it mounts with opens
nothing); the menu then behaves as if its trigger had been pressed.

Drawer and Menu render in place; native top-layer promotion keeps ancestor overflow and transforms from clipping them. Keep the mount point visible. Drawer uses native modal containment at every width, without body scroll locking.
Its independently scrolling body uses `overscroll-behavior: contain`. It leaves
8px below the shared header and at the right/bottom edges, 4px through 480px,
including safe-area insets. Regular width is `min(430px, 100vw - 18px)` and through 640px uses
`100vw - 12px`, with safe-area space retained. Wide uses `min(680px, 100vw - 18px)`
and through 640px uses `100vw - 34px`, matching the website's rendered phone width; both retain the safe-area allowance. The opaque surface has one 1px edge, `radius-l` corners and the
overlay shadow, and slides from its edge with the base motion (see Motion). Its scrim covers the header and iframe: a first outside
press dismisses only, a second press acts on the uncovered control. Browser-only
`scrim` is `#12332942` in light and `#030A11AE` in dark; modal drawers
and BrowserDialog also blur the page behind by 3px.

Optional `headerActions` renders host-owned controls immediately before Close in DOM
and keyboard order, with shared spacing. Omitted, it adds no element or layout change;
footer `actions` is separate. Header actions retain their own labels, busy/admission
state and effects. In both Drawer and Panel, BrowserAction controls in this slot use 11px/620
body type, 1.35 line height, 7px/10px padding and the canonical 8px radius by default.
Explicit host control styles retain precedence. Footer/body actions and Close retain their geometry. The leaf does not infer saving or change dismissal/focus ownership.

The host supplies `open`, title/caption, children and `onDismiss(reason, event)`.
It owns busy admission, drafts, attempts and commands. An optional `notice` slot
presents host-owned status and recovery actions below the header. Standard surface
DOM handlers and an optional `overlay` slot let the host present a full-surface drag
target without a second owner inside the drawer body. `keepMounted` retains
children while closed. Escape respects a child's `defaultPrevented`; repeated,
modified or composing keys do not dismiss. Close, backdrop and Escape requests
carry their original events. Focus returns to the connected visible opener, or
the host's supplied fallback when the opener disappears.

Menu retains its host row type and padding, with a 4px token inset inside the 8px popup and
6px row corners so first/last keyboard focus frames stay inside the surface. React and native
hosts share that presentation. Menu uses a native top-layer surface with a transparent catching backdrop and
one open menu per document. It closes before invoking the host command, returning
focus before another dialog opens. Arrows, Home/End and typeahead move among
enabled items; Tab closes. The host owns checked state, command keys, disabled
reasons and menuitem/radio/checkbox semantics. An optional `description` is a non-interactive
first block of the open surface (12px text in the secondary colour, a rule below it) and the menu's accessible description
(`aria-describedby` on the `role="menu"` element). It is not an item and not a focus stop: opening
focuses the first enabled item (the last when the trigger was opened with ArrowUp), or the surface
when none is enabled, and arrows, Home/End and typeahead walk only the enabled items. A menu with
a description but no enabled item still opens; with neither, its trigger is disabled.
Placement uses the visual viewport: below, then above if more room, then constrained
scrolling when neither side fits; right edges align and horizontal placement clamps.
A menu inside a drawer dismisses before that drawer on Escape. Input autocomplete
and anchored annotation windows retain their existing owners.

Optional `onOpenChange(open)` reports actual Menu visibility transitions, without
an initial false. Selection, Tab, Escape, backdrop, native close/cancel,
replacement, anchor removal and unmount close the report once. StrictMode effect
replay does not report a spurious close. This is a presentation signal for host
suspension; it does not transfer command ownership.

## Notifications

`BrowserNotifications` accepts literal host-admitted `events` with stable `id`,
`destination` (`Chat`, `Thread`, `Answer`, `Proposal`), `firstLine`, optional
Thread `quote` and `onActivate(originalEvent)`. It invokes activation once, only
from a trusted native button event. The host owns admission, viewer permissions,
baseline/replay suppression, destination state, navigation and persistent counts.
Changing `pageKey` resets this presentation-only queue and duplicate memory.

FIFO shows three entries, with `N more waiting` for overflow. Each newly visible
entry receives 6000 ms; waiting entries do not age. Hover and focus independently
pause the remaining budget. Dismissal, activation and expiry promote the oldest
waiting event. Unmount cancels timers and listeners.

The host supplies `suspended` for every modal layer (Drawer, Menu, Manage and
attachment dialogs) and `isEligible(event)`. A hidden document uses the same
suspension path. Suspension hides the manual native popover, pauses budgets and
queues arrivals silently. Resume synchronously rechecks **every** retained and
pending entry before any display or announcement; withdrawn entries drop
silently. Hosts must combine all active modal states; closing one of two modals
does not resume presentation. Header counts remain independent.

The top layer sits below the shared header at the right, without a catching
backdrop or autofocus. Arrival preserves focus. Natural Tab reaches controls;
plain Escape in a focused card dismisses that card and consumes its event.
Escape or Dismiss restores the connected, visible focus origin from before entry into the surface; Open leaves focus to the host.
Other owners retain Escape. Opaque cards use shared roles, a 1px edge, the control radius and
the overlay shadow, and enter and leave with the base motion (see Motion). Visual line clamps retain the complete text in the
accessibility tree. A separate persistent polite status announces each newly
displayed event once in FIFO order and holds only currently eligible text: an
active withdrawal drops its item (clearing an emptied status) and never
re-announces surviving cards. Count and timer changes do not reannounce
the interactive stack. Wiring hosts must use one reply announcer, replacing any
existing modal live-region relocation with this suspension contract.

The isolated fake-source fixture is `test/fixtures/notifications.html`. Its
headless Chromium conformance spec uses the pinned Colab browser runner; no
product sources or navigation are wired by the fixture.

## Framework-free menu host

`@tmt/browser-ui/menu-host` exports `mountBrowserMenu(container, options)` and its
item/options/control types. It uses the same controller, menu CSS, native dialog,
placement, keyboard navigation and visibility contract as `BrowserMenu`.
Options provide `label`, keyed `items` and `onSelect(key, originalMouseEvent)`;
optional `triggerText` replaces the default Ellipsis icon trigger, `icon` supplies
a decorative node, and `description`, `disabled` and `onOpenChange` retain the
menu contracts above. Items may supply checked roles, a separator, a disabled reason and passive
`content` nodes. `popupLayout="grouped"` opts into a viewport-capped, 260px minimum menu with
32px rows; `heading` starts a labelled group, `leadingIcon` is decorative, `detail` describes the
item, and `meta` is trailing text included in its accessible name. A detail row grows to fit.
Typeahead and roving focus use item labels and skip headings. Omitting these options preserves the
existing menu DOM and geometry. The React and DOM hosts share this contract.
Keys must be unique. Strings render as text; supplied nodes belong to this
presentation until update/disposal and must contain no second interactive owner.

The returned `update(options)` retains a surviving focused key and reads current
checked/disabled values without selecting anything. `open()` is a host request
for presentation only, and `close()` returns focus to the trigger. `dispose()`
closes without reclaiming route focus, releases observers/listeners and removes
only its own nodes. Calls after disposal are inert. Commands, selected values,
refusals and persistence remain host-owned. A trusted selection closes first and
then delivers the original event to the callback captured for that selection,
even if the close notification synchronously changes the host.

One internal controller owns open/present state, typeahead, popup replacement and
exactly-once visibility for both renderers. `BrowserMenu` retains its React API,
JSX and original SyntheticEvent callbacks. The shared icon-tooltip binding is
internal; IconAction's public API, busy fence, activation and presentation are
unchanged. The gallery's `?frame=menu-host` exercises actual React/native parity,
updates, replacement and drawer nesting in both themes.

## Search providers

`@tmt/browser-ui/search` is the seam of the global search (#4841): `createSearchRegistry()` and
the provider, snapshot, item and group types. It has no import, no UI, no query and no keyboard
handling. A provider has a stable `key`, a `label` (the group heading), a synchronous
`getSnapshot()` and `subscribe(listener)` returning its unsubscribe. A snapshot is `unavailable`
(no admitted current view: not read yet, refused, not paired) or `ready` with items, where an empty
list is a confirmed empty. An item has a `key` unique in its snapshot, a `label`, an optional
`detail`, `words` and glyph `icon` name, and an `href`: a route of this origin (`/path` with an
optional query or hash; other schemes, a `//` or `/\` prefix and whitespace are refused). There is
no fetch, command or activation callback; the host's own navigation opens the `href`.

The registry keeps providers in registration order and re-reads a snapshot only after its provider
notifies; the other groups keep the objects they had. `register(provider)` admits the current snapshot first and returns the withdrawal; a key
registered twice or an invalid snapshot throws and changes nothing. `groups()` returns the same
array until something changes, and a group whose snapshot is invalid or unreadable is
`unavailable`, never rows the provider did not admit. `find(groupKey, itemKey)` returns the item as
the latest snapshot has it, so a selection of a withdrawn or replaced item finds nothing.
`subscribe` notifies after any change; `dispose()` withdraws every provider and listener, and later
calls are inert. A provider's snapshots must already be filtered by the surface's own access:
the registry adds neither reads nor authorization. The dialog, its query and its ranking belong to
the host that renders the groups; `searchSnapshotProblem` names why a snapshot is refused, for a
provider's own tests.

## Chips

`BrowserChips` presents a controlled removable list and an Add search popup.
Each chip's remove control is a square, full-height segment flush with the chip's inner
top, right and bottom edges (a rule on its left); its hover/focus fill meets those edges
and focus recolours its own border. The UI layer's `Chip` draws the same segment.
The host supplies `label`, `items` (`id`, `label`, `removeLabel`, optional `disabled`),
filtered `options` (`id`, `label`, optional `description`/`disabled`), `query` and
`onQueryChange`, `onAdd(id, event)` and `onRemove(id, event)`. It also supplies
`addLabel`, `searchLabel`, `emptyText`, optional `maxItems`/`limitText`, `statusText`,
`disabled`, `addDisabled`, and a `focusFallback` when its opener can disappear.
Values, filtering, directory loading, product limits and effects stay host-owned.
Callbacks retain the original event; the host admits trusted actions.
`BrowserChip` is the same item primitive for a host-owned rich editor, with
`label`, `removeLabel`, `disabled`, `buttonRef` and `onRemove(event)`; that host
restores editor focus and owns removal. Enter/Space on the remove control belongs
to that button, not the surrounding editor. Static classes and item/option types live
in the React-free static entry; checked CSS comes from the generator.
For a separate action on the label, pass `labelButton` and import
`@tmt/browser-ui/chips-action.css` alongside the static styles.

Chips have rounded 1px edges, one-line labels and explicit remove controls. The list
wraps; long names ellipsize without shortening accessible names. Add is disabled
at the host's cap, with its supplied reason. Empty, loading and failure copy is
host-supplied. Colab page-list label tokens use BrowserChip; their Lexical model,
search application and autocomplete retain their owners.

Enter/Space or Up/Down on Add opens a native top-layer surface with a combobox/listbox,
not a menu. Focus
stays in its search field while Up/Down moves the active enabled option. Enter
adds one, closes and returns focus; Escape closes without adding; Tab closes and
continues normal focus order. Empty-field Backspace removes the last chip, when enabled;
text deletion and composition keep normal input behavior. Selected IDs are excluded,
disabled options cannot be added, and modified/default-prevented keys do not act.
A remove action focuses the next/previous surviving remove control, then Add or
the supplied fallback. Menu and Chips share replacement and visual-viewport
placement/cleanup; outside presses dismiss only. Optional `onOpenChange` reports
real transitions only, including native close, replacement, anchor removal and
unmount; StrictMode replay owes no false transition. `test/fixtures/chips.html`
provides isolated keyboard, cap, empty, status and long-name examples.

A chip or option may carry an optional `content` node that the host draws instead of the
label text, such as an agent mark and name. The required string `label` stays the fallback
text when `content` is absent and the accessible name of an option (`label`, plus its
description when it has one); a chip's remove control keeps its own `removeLabel`.
`content` never changes ordering, filtering, caps or events; the host owns what it draws.

## Structured-page blocks

`@tmt/browser-ui/blocks` holds the structured-page blocks (#5981) and imports its own
`blocks.css`, so the shared page UI keeps its byte cap. The parts read the static `--tmt-ui-*`
tokens; the host owns block data, editing, persistence, clipboard and timers. The entry reaches
the root graph (`./react`) and reuses its parts rather than copying markup: `BrowserCheckbox`,
`BrowserTable` (its `hideNarrow` and `nowrap` column indexes only mark cells),
`BrowserNotice` (`title` may be left out, `headingLevel="h3"`, `announcement="note"` gives
`role="note"`) and `BrowserCommand`.

- `BlockDocument` is the page column with the handle gutter. Every block sits in a `Block`
  (`role="group"`, labelled with its type and opening text). At rest a block draws no border,
  fill or shadow, under the pointer too (the handle alone shows which block it is on); `selected`
  is the `surface-selection` tint, and the focus ring shows only on `:focus-visible`.
- Render one `BlockHandle` per editor, inside the last block the pointer entered (it stays when
  the pointer leaves that block, and hides while typing and off the page) or the keyboard-focused
  block; it sits in the gutter 8px left of that block and is out of the Tab order. With no gutter
  (under 480px of document width, or a document its host marks `data-narrow`) it sits at the
  block's end over its text, on the sheet surface, so a tap reaches the block menu;
  `--tmt-block-handle-end` leaves room for what the host draws there. Its grip opens the block
  menu and starts a drag
  (`state="dragging"`, `BlockDropLine`, `BlockGhost`).
- `blockKeyAction` is the one keyboard table: Menu, Shift+F10 or Cmd/Ctrl+/ open the block menu;
  Esc selects; arrows move and Shift+arrows extend the selection; Alt+Shift+arrows move;
  Cmd/Ctrl+D duplicates; Delete deletes; Cmd/Ctrl+Z undoes.
- `BlockMenu` is the insert listbox or, with `kind="actions"`, the block menu (`blockActions`;
  Turn into is not in it: an editor that can change a block's type adds that row). Focus stays in the editor: drive `activeId` with
  `nextBlockMenuItem`. `placement="sheet"` is the phone sheet with 44px rows; `below` and `above`
  name the side of its block a floating menu opens on, and `--tmt-block-menu-room` caps its
  height (360px at most) to the room the host gives it there. `items` names
  catalog rows by label or as `<id>:<text>`, which keeps the row's icon and key but shows `text`
  and no description, so a page in another language mixes in no English; `<id>:<text>:<description>`
  adds the row's own description; the tag's `hint-labels` names its three footer hints the same
  way. `group:<id>:<heading>` renames a group heading
  (`basic`, `structure`, `media`). Any other entry, including a malformed one, is a plain row.
- Content: `HeadingBlock` (levels 2 and 3 only; the page title is the GUI header's),
  `TextBlock`, `QuoteBlock` (semantic quote with a logical start rule), `DividerBlock` (semantic
  horizontal rule), `ListItemBlock`, `TodoBlock` (`BrowserCheckbox`), `TableBlock` (columns marked
  `hideNarrow` leave the view below 480px of the block's own width), `CardBlock` (the only
  framed and nesting block, one level, no resting shadow; collapsible cards use a native disclosure), `Callout` (the tinted notice as a note
  in four tones, each with its mark and word, `calloutLabels`), `CodeBlock` (header with filename,
  language and Copy; the `command` variant is `BrowserCommand`), `CodeTextBlock` (a page's code
  block: the same box and body around the page's own text or editor, with no head),
  `BlockMention` and `BlockToast` (Undo after a delete).
- `QuestionBlock`, `ImageBlock`, `MockupBlock`, `WorkBundle` and `PageView` supply the
  question, media viewer, scoped mockup, referenced work and page-list presentations. The host
  supplies admitted data and owns persistence; an answered `QuestionBlock` opened to change its
  answer starts from `saved` (the choices, Other text or short text given), so changing one choice
  keeps the rest. `PageView` reuses `PageListTable` and one grid
  for its grouped rows. A mockup stage owns its local overlay scope. Its toolbar is two segmented
  groups (width, theme), the chosen segment in the neutral selection tone; the stage hugs its
  content with `height` as a minimum, sits centred when narrower than the block and, at any
  width, scales to fit when wider, never scrolling sideways. The scale shows only its
  percentage (named "Scaled N%"), so a localized page mixes in no English. `labels` names the
  toolbar's Custom, Light, Dark and Viewer segments in the page's language. A stage with no minimum hugs a phone sheet too (the sheet drops its
  60% bound there); with a minimum it is a device, and its sheet keeps the 60% bound.
  Full screen lifts the same block into the top layer (a manual popover, #7449), so the content of
  its stages is never drawn again: only its box grows, the rest of the page is inert, and Escape or
  the toolbar's toggle ends it. Before its content measures, a stage reserves the height it drew last
  in this browser (`localStorage`, numbers only under a one-way hash of the host's `heightKey`), else
  the host's `heightHint`, else a first guess. `MockupLoading` draws a skeleton and the stepped mark in that
  box. The same stationary cells light up in the working-agent pill and when a Colab page opens.
  With several `screens`, the default, `single` and stored `carousel` layouts page through one
  full-width screen at a time. `grid` keeps the tile view. Each screen mounts when first shown.
  `QuestionBlock` keeps the selection while folded. Its host can provide `choiceAction` and
  `renderDiscussion` to discuss an option and put it in the draft. Only Send submits the answer.
  Its `description` is text with its line breaks kept, or the host's rendering of it (Colab draws a
  Markdown subset). `QuestionBlockEditor`'s `onDone(asked)` is `true` for Done and `false` when Esc
  or focus leaving closed it, so a host whose question does not exist yet keeps it only on Done.
  A question asked again names its `round` (from 2) on the status line, and its `earlierRounds`
  (`QuestionRound`: number, title, answer) fold under the actions, closed until opened.
  `ImageBlock`'s viewer (#6969) fills the window (or its mockup stage) less the layer gutter and
  opens with the image fitted, never enlarged past its own pixels. Its buttons, `+` and `-`,
  Ctrl+wheel and a trackpad or touch pinch zoom about the pointer; its 1:1 button, `1` or a
  double-click show the image's own pixels, and `0` or a second double-click fit it again. An
  image larger than the canvas pans by drag (mouse, pen or one finger), wheel or two-finger
  scroll and the arrow keys, and never past its edges. At fit, the arrows and a sideways swipe
  change image and a downward swipe closes it, as Escape does.

The tmt GUI system ports them as `tmt-ui-block-document`, `tmt-ui-block`, `tmt-ui-block-menu`,
`tmt-ui-heading-block`, `tmt-ui-text-block`, `tmt-ui-quote-block`, `tmt-ui-divider-block`,
`tmt-ui-list-item`, `tmt-ui-todo`,
`tmt-ui-table-block`, `tmt-ui-card-block`, `tmt-ui-callout`, `tmt-ui-code-block`,
`tmt-ui-block-mention` and `tmt-ui-block-toast`; `block-document` carries `blocks.css` for all
of them. The additional tags are `tmt-ui-question-block`, `tmt-ui-image-block`,
`tmt-ui-mockup-block`, `tmt-ui-work-bundle` and `tmt-ui-page-view`. Every one of these tags is a
thin runtime 4 wrapper that reads its attributes and renders the part above through `ui`
(`uiParts`), so a page draws exactly what these docs draw and the shared block stylesheet is the
only owner of the look; a part's controls are the `Button` part, never raw buttons that borrow a
host page's button style (#6176). Runtime 3 admits only named, declared host parts and page-data
capabilities, which the work bundle (`page` data) and the page view (`PageListTable`, which
marks the slot the trusted parent paints) still declare; runtime 2 bundles retain their prior
skeleton.
Colab renders live page views in trusted parent chrome and only supplies work-bundle data when
the page has proven owner-only authorship; see the [renderer contract](../../extensions/tmt-colab/contracts/colab-v1.md).
`tmt-ui-table-block` takes its columns and rows as text lists, so the port drift check
skips it. The gallery's `?frame=blocks&part=<part>` frames and `part=editor` demo back the
catalog entries, the block patterns and `e2e/blocks.spec.ts`.

## Motion

Two durations (`fast` 120ms, `base` 180ms), two easings (`ease-out` entering, `ease-in` leaving),
the pop `scale` (0.96) and the `rise` distance (6px) are the `browser.motion` tokens; under
`prefers-reduced-motion` every duration is 0ms, so a change is instant. A native overlay
(dialog, drawer, menu, chips popup, notification) stays mounted with `data-state="closed"`
until its exit has played: `usePresence(open, ref)` (`src/presence.ts`) holds the node through
the exit transition or animation and releases it when `getAnimations()` settles. Native
dialogs and drawers animate with `transition ... allow-discrete` and `@starting-style`; the UI
layer's Radix layers use the named `animate-pop-*`, `animate-fade-*` and `animate-slide-*`
classes over the `tmt-foundation-*` keyframes, with the animated content as the portal's direct
child so Radix Presence can play the exit. A leaving layer (`data-state="closed"`) takes no pointer input, and the UI layer's `admitLayerDismiss` hands its Escape to the open hosted layer under it (the registry in `useLayerController`), so a second Escape inside the exit reaches the dialog at once; a modal Radix layer keeps Radix's body pointer lock until its exit has played. Hover and press on actions and tabs, the menu row tint
and the rail slide use the same tokens. `design/gui-style.md` owns the rule.

`BrowserSidePanel` slides from the right on a wide window and from below on a phone
(`src/side-rail/side-motion.ts`). The host owns the rail contents and placement. Opening Chat
moves the page outline into the panel. Readers can expand or collapse the outline independently
of Chat. Where the panel pushes the page, the host's `onPush`
measures the page, calls `apply` once to change the width and returns how far each part of the page
has to go; the leaf moves those parts with the panel by `translate` alone, so no text wraps again
while they move. While it runs, the scope carries `data-side-panel-moving`. A second turn starts from
where the panel is and takes only the time of the way back. A leaving panel is `hidden` and inert at
once and keeps its content (`data-leaving`) until it is out of sight. One panel in place of another,
and a panel open on mount, do not move.

## Shared pieces

Each piece has static classes in `browserUiClasses`, a gallery section and, where it carries
state, a React component.

- **Count chip.** `BrowserCountChip` is a button with a label, an optional boxed count (`99+`
  above 99) and an optional leading icon; `tone="attention"` is for work that waits on the
  reader. `BrowserMenu` with `variant="count"` (plus `triggerText`, `count`, `tone`, `icon`) is
  the same chip as a menu trigger with a chevron; the count joins its accessible name. The
  shell's rail counts use the same count box beside their visible labels.
- **Avatar.** `BrowserAvatar` draws the initials of a name or handle (`avatarInitials`) in a
  round mark, size `m` or `s`; it is an image with the name as its label unless `decorative`.
  `kind="person"` (the default) is the neutral fill; `kind="agent"` is the selection fill
  with the strong accent ink (`data-kind`), so the two read apart without a glyph.
- **Choice rows.** `BrowserChoice` is a radio or check row with a label, an optional sublabel
  and an optional `hint`; the whole row is the target and the control is a real input
  (`tmt-ui-radio`, `tmt-ui-checkbox`). The hint is a short key at the end of the row (the digit
  that picks it), drawn as a key cap in a `kbd` and hidden from assistive technology. The hint
  sits inside the label, so a row with a hint names its input by the label text
  (`aria-label`) and the key never joins the name. `BrowserChoiceGroup` is the fieldset with its
  legend, `stack` or `inline`.
- **Pager.** `BrowserPager` is `‹ 1/3 ›`: the host owns the 1-based position; the arrows stop at
  the ends; the position is a polite status named `<label> 1 of 3`.
- **Status tile.** `BrowserStatusTiles` is a description list of `BrowserStatusTile` terms: a
  small label over a dot and a value. The dot's tone (`working`, `info`, `waiting`, `review`,
  `blocked`, `muted`) is a hint; the value text carries the meaning. `numeric` sets a count
  large in the display face (about 24px, `data-numeric`), muted at `0`, so a row of tiles keeps its
  shape. Static hosts set `data-numeric` (`count` or `zero`) on the value.
- **State mark.** `tmt-ui-state-mark` is a mark drawn in one 12px box, chosen by `data-shape`
  (`dot`, `ring`, `dashed`, `clock`, `diamond`, `cross`, `unknown`), in the colour of the text around it
  (`data-tone` of `working`, `waiting`, `blocked` or `muted` sets it where that text is not the state's). Every
  mark has the same footprint whatever font a glyph would fall back to; the state word beside it
  carries the meaning, so the mark is `aria-hidden`.
- **Bare status tiles.** `data-bare` on `tmt-ui-status-tiles` drops each tile's border, fill and
  padding for use inside a card: a label over a value, no box in a box. The dot appears only when a
  tile carries a tone. `data-size='hero'` on a numeric value sets it at the page's first-read size
  (about 40px).
- **Card.** `tmt-ui-card` is a flat sheet that groups one subject: `tmt-ui-card-head` (the
  `tmt-ui-card-title` and an optional `tmt-ui-card-meta`) over the body. Static only.
- **Meter.** `tmt-ui-meter` is a read-only measure; its fill's width is `--tmt-ui-meter-fill`
  (0-100) and its colour comes from a chart series class (`tmt-ui-chart-sN`). Give it `role="img"`
  and a label that states the value.
- **Glyph.** `createIcon(name)` (from `@tmt/browser-ui/glyph`, outside the static graph because it reads the
  shell's icon data) returns a `tmt-ui-glyph`: a line icon from the shell's icon set,
  drawn at 1em in the colour of its text and hidden from assistive tech. `link`, `info` and `user` use the
  pinned Lucide Link/Info/User nodes; they do not expand the module-describe icon allowlist.
  `?frame=glyphs` shows both at 14px and 24px.
- **Page head.** `tmt-ui-page-head` holds a `tmt-ui-page-title` (the display face, the page's
  first read) over a `tmt-ui-page-subtitle`. Static only.
- **Stats strip.** `tmt-ui-stats` is one bordered strip of `tmt-ui-stat` cells: a mark or glyph, a
  `tmt-ui-stat-value` (a `tmt-ui-stat-number` in the display face, then its word) and a
  `tmt-ui-stat-caption`. A cell's `data-tone` (`working`, `waiting`, `blocked`, `muted`) colours its
  mark. Cells grow to fill their row, so a wrapped strip has no empty cell.
- **Banner.** `tmt-ui-banner` (`data-tone='waiting'` for what needs the reader) is a tinted band: a
  `tmt-ui-banner-head` (glyph, title, one quiet action) over one `tmt-ui-banner-row` button per item
  (mark, name, state word, detail, note, chevron). Under the compact width a row keeps the mark, name
  and state, with the detail on a second line. Static only.
- **Avatar stack.** `tmt-ui-avatar-stack` overlaps `tmt-ui-avatar`s in one row, for the people of a
  group; decorative, so `aria-hidden` with the names written beside it.
- **Glyph tile.** `tmt-ui-glyph-tile` holds one glyph in a small square tile, the mark of a card with
  one idea.
- **Read-only badge.** A `tmt-ui-chip` whose first child is a `tmt-ui-glyph` (a lock) draws the glyph
  before its label, for a passive badge such as Read only.
- **Recorded value.** `tmt-ui-table-mono` sets a table cell in the mono face, unwrapped, for a value
  shown as typed, such as a cron schedule; `tmt-ui-table-quiet` mutes an identifier beside it.
- **Copy with an icon.** A `tmt-ui-glyph` inside `tmt-ui-command-copy` sits before its label.
- **Search field.** `tmt-ui-search-field` wraps a `tmt-ui-field-control` (`type=search`) with a
  magnifier glyph at its start. Static only.
- **Facts.** `tmt-ui-facts` is a description list of short terms over values, for the properties of
  one selected thing. Static only.
- **Grouped, selectable table.** Inside a `tmt-ui-table-scroll` (the table scrolls there, never the
  page), `data-roomy` on the table gives it a minimum width and roomy cells; `tmt-ui-table-group`
  rows hold a `tmt-ui-table-group-toggle` button (`aria-expanded`, the chevron turns) and a
  `tmt-ui-table-group-count`; `data-selected` on a row draws a tint and a full rounded frame in the selection tone (a roomy table
  keeps separate borders so its cells can round the frame's corners); `tmt-ui-table-select` is the button
  in a row's first cell that selects it (`aria-pressed`). A card with `data-flush` runs the table
  edge to edge. Under the compact width a roomy table has no minimum width: a `data-compact-hide`
  header or cell is dropped and a `tmt-ui-table-compact-meta` line under the row's main cell
  carries its facts, so the table never scrolls sideways. A state chip is a `tmt-ui-chip` with `data-tone` (`working`, `waiting`, `blocked`,
  `review`, or none for neutral): a mark and its word on the state's soft surface.
- **Tree** (`tree.css`, #7522): `BrowserTree` draws rows that fold (Up/Down, Right opens then
  enters, Left folds then leaves) with a filter from a row count; its own entry,
  `@tmt/browser-ui/tree.css`, loaded by the gallery, the docs and a design-system frame that declares
  the part. The capsule menu's own tree is the shell rail's nested rows (`ShellMenuItem.children`).
- **Document tabs** (`document-tabs.css`, #7522): `BrowserDocumentTabs` draws the pages open in a
  window as one row that never wraps, in one surround of the pill's height. Every tab
  is equally wide, 184px down to 144px, from the number of tabs and the row's width alone; a longer
  title ends with an ellipsis. Tabs that do not fit wait behind "+N". One chosen there takes the
  row's last place and keeps it when another tab is chosen (#8815).
  With `order`, a person drags a tab along the row or moves it by keyboard or a listed row's menu, and
  the host gets every id in the new order (#8819).
  Inactive tabs reveal their close button on hover or focus. A narrow strip draws one count button.
  Both its sheet and the overflow list offer individual close buttons and, when the
  host supplies `onCloseOthers`, Close others. The only tab has no close button while its page is
  on screen. With `add`, a "+" ends the row and starts the sheet (#8814). The host owns the open pages and their attention.
  The tab strip shows a replaceable page preview in italics. Pinning the tab keeps that page in the current
  window. The separate Home pin belongs to the page list.
- **Work home parts** (`work.css`, #6474): their stylesheet is `@tmt/browser-ui/work.css`. Work home and design-system frames
  declaring a Work display part load the same rules. The React display parts are exported by
  `@tmt/browser-ui/work-display`. Every work
  status has one tone through `data-state` on a `tmt-ui-work-dot` or a ratio segment: `working`
  and `done` green, `waiting-ci` and `waiting-release` review, `needs-you` waiting, `blocked`
  blocked, `possibly-stalled` the edge grey, others neutral.
  - **Work row.** `tmt-ui-work-row` (a link to the item) holds the dot, `tmt-ui-work-number`,
    `tmt-ui-work-title` (an optional `tmt-ui-work-priority` badge first), `tmt-ui-work-next`,
    `tmt-ui-work-owner` (avatar and name) and `tmt-ui-work-time`. Under the compact width the
    title leads, the next step follows and the number, owner and time share a last line.
  - **Status overview.** A `tmt-ui-work-overview` list of `tmt-ui-work-count`s: a
    `tmt-ui-work-count-number` over a `tmt-ui-work-count-label` (dot and word). A count that
    filters is a button with `aria-pressed`; `data-zero` mutes an empty count.
  - **Status ratio bar.** `tmt-ui-work-ratio` with one `span[data-state]` per status whose
    `flex-grow` the host sets to its count; `role="img"` with a label that states the counts.
  - **Done-count chart.** A `tmt-ui-work-done` list of `tmt-ui-work-done-cell`s: a
    `tmt-ui-work-done-track` (count, then a `tmt-ui-work-done-bar` whose `height` the host sets
    to at most 80% of the busiest cell), then the cell's label. `data-current` darkens the current
    cell; a filtering cell is a button with `aria-pressed` and a label that states its count.
  - **Field chips.** `tmt-ui-field-chips` of `tmt-ui-field-chip`s for a page's title row: a
    `tmt-ui-field-chip-key`, a work dot or an avatar, then the value, which ellipsizes.
    `data-status` sets the status chip in bold; a button opens its field.
- **Passive chip.** A `tmt-ui-chip` whose label is its only child carries no remove control and is
  padded the same on both sides: a label for a state that is not an action.

## Isolated shadcn foundation (Slice1)

`@tmt/browser-ui/ui` is a separate React presentation entry; import its checked
`@tmt/browser-ui/ui.css` explicitly. `cn`, `UiTheme` and `useUiPortalContainer`
provide its foundation; the allocated primitive exports are described below.
Layers exports Dialog, Sheet, DropdownMenu, Popover and stock Tooltip adapters; selection exports the Command family, Combobox, Chip and Chips (see [Controlled selection](#controlled-selection-slice4)). Colab's page list uses the shared PageList parts in `@tmt/browser-ui/data-table` and the `@tmt/browser-ui/rich-input` entry; the host owns navigation, selection, data and actions. The existing `./react`, `./static` and `./static.css` entries stay
unchanged; static never loads React, Radix, cmdk or the new UI graph.

The [browser component contracts](../gui-components.md) retain generation and
consumer ownership. Component qualification does not grant product authority.

### Provenance and dependencies

[`src/ui/provenance.json`](src/ui/provenance.json) records every selected source's
upstream path and SHA-256 at shadcn/ui commit
`8720dec73f5aebed9f649ea58636f54599fdedf1`, plus exact direct dependency versions,
licenses and repositories. Primitives adapt nine selected sources; layers adapt
the five pinned Dialog, Sheet, DropdownMenu, Tooltip and Popover sources; selection adapts the pinned Command source, and the Select pin stays excluded pending #3057. The helper is adapted from that revision's
`apps/v4/registry/new-york-v4/lib/utils.ts` to configure `extendTailwindMerge` with
our `tmt` prefix. The upstream MIT notice is retained in
[`src/ui/LICENSE.shadcn`](src/ui/LICENSE.shadcn). This revision predates upstream's
separate `cn` dependency; adding that package is outside the accepted dependency
set. `class-variance-authority@0.7.1` is Apache-2.0, explicitly accepted for the
first slice needing variants. Button, Badge, Alert and TabsList use genuine CVA;
its exact pin, [retained Apache license](src/ui/LICENSE.cva) and dependency guard admission are reviewed with
the manifest and lockfile. npm tarball integrity and all transitive versions live in the sole workspace
`typescript/pnpm-lock.yaml`; checked provenance must agree with the manifest.

Combobox qualification uses the pinned Radix Popover + Command/cmdk composition.
Command imports Dialog; Layers imports Button. The current upstream Base UI
combobox registry is deliberately not selected; no `@base-ui/react` dependency is
admitted. [Controlled selection](#controlled-selection-slice4) owns their focus,
Tab-commit and composition behavior. React and
lucide-react remain optional peers for the existing leaf entries. The Tailwind
compile API is a development dependency confined to this leaf; no CLI package is
required. No Cargo build or native
installation requires Node or generates UI CSS.

### Local theme, CSS and portal contract

Wrap each new UI island in `UiTheme` and load UI CSS once. Without `theme` an island sets no
`data-tmt-theme` and follows the host's own `--tmt-ui-*` tokens, so a block on a page a person
set dark is dark whatever the system says (with no host tokens that is the system theme);
`theme="light" | "dark" | "system"` chooses one. `data-tmt-ui` owns the namespace; `data-tmt-theme` is independent of
legacy `data-theme` and never changes document/body state. Each island resets its
own variables, so explicit nested themes and nested system preference are
independent of the surrounding island. Only complete `tmt:` utility literals are
compiled; dynamically constructed utilities are unsupported. `cn` merges the
same fixed Tailwind v4 prefix while preserving variants.

[`scripts/generate-ui-css.mjs`](scripts/generate-ui-css.mjs) compiles only utilities,
with no default Tailwind theme, preflight, global reset, global theme variables or
property registrations. The checked output uses native CSS nesting under the
island selector. Tailwind's internal non-inheriting defaults become namespaced
local element/pseudo-element resets inside islands; they cannot affect host or
legacy styles. The island wrapper is a namespace, so place utilities on its
children. Animation/interpolation of registered custom properties is not
qualified here. Source policy rejects raw colors, stock color palettes,
nonprefixed literal classes, stock rounded, shadow and ring utilities. A radius is
one of the named token utilities (`rounded-control`, `rounded-small`,
`rounded-surface`, `rounded-pill`, from `browser.metric.radius*`); the one shadow
is `shadow-overlay` (`browser.shadow.overlay`) and belongs on floating layers only
(dialog, drawer, menu, popover, tooltip, autocomplete list), never on a resting
surface. Layer enter and exit use token-backed `animate-[tmt-foundation-…]`
utilities over the generated `tmt-foundation-*` keyframes, which are the one
global registration the output may carry; durations are the `browser.motion` tokens
(0ms under `prefers-reduced-motion`). Focus uses `outline` and the token-backed
focus width/color, rather than a box-shadow ring.

The sole theme source is `design/tokens/tokens.json`: semantic shadcn color names
alias existing `browser.color`/`browser.surface` roles. `layer-boundary`, generic
`border` and `input` project the light `browser.surface.rule` frame, including
outline/secondary Buttons and native fields. Overlay content uses the named layer
boundary; Tooltip retains stock background/text/arrow with the same thin frame.
`ring` remains `browser.color.focus`; the separate `indicator` alias preserves
`browser.color.edge` for the unchecked Checkbox frame and Switch track. Checked
and invalid state roles retain their own colors; light frames do not weaken
focus or state indicators. Focus width, rule width and radius alias current metrics. New spacing and layer/tooltip z-order
live only in `browser.ui`, which the old static generator does not enumerate.
There is no second palette. Resting UI surfaces stay shadow-free; only a floating
layer takes `shadow-overlay`. Later
components must use these roles for actual styles, not merely expose unused
variables. Token/CSS changes require UX and affected shared-head acceptance.

`useUiPortalContainer()` returns the originating island's own container. Inside a
design stage that is in the stage's portal. Inside a native `dialog` or `[popover]`, which
the browser draws in its top layer while the rest of the page is inert, it stays in the
island. Elsewhere it is in the document's one layer host, `body > [data-tmt-ui-layers]`,
which comes after the product chrome, so a layer paints above chrome that shares its
z-index, such as the side panel (#7193). The
container carries the island's `data-tmt-ui` and `data-tmt-theme`, so a portal takes
that island's namespace and theme without copying variables or registering a global
popup owner. An island without `theme` takes the document's host tokens there. Pass the
container to the real Radix `Portal.container` and render only after it is non-null;
never omit it or render into `document.body` itself. Missing `UiTheme` throws; server
rendering has no portal container. Radix owns modal containment and its dismissable-layer stack. Host close admission
is carried by the layer adapters described below. A layer unable to use this container returns to the
plan rather than introducing a global theme synchronizer.

### Controlled layers (Slice3)

Dialog and Sheet use Radix Dialog for modality. Popover is nonmodal by default;
DropdownMenu retains Radix keyboard navigation, disabled items and submenus.
Tooltip retains stock Radix hover/focus timing and Escape behavior; it has no
busy-veto controller. All portals use their originating `UiTheme` container.
The scrim aliases the existing `browser.surface.scrim` token; layer dimensions
follow the visual viewport with a gutter derived from existing spacing.
The floating contents (DropdownMenu and its submenu, Popover, Tooltip) default
`collisionPadding` to that gutter, 8 px (`layerCollisionPadding`), so no layer touches the
viewport edge; a caller may pass its own `collisionPadding`.
No second popup stack or domain operation lives in this leaf.

Actionable hosts that require close veto must supply a controlled
`useLayerController({ open, onOpenChange, canClose })` as the root's `controller`.
Return `false` from `canClose` to hold a supported dismissal. The controller
passes a reason and the original event when available; all host programmatic
close paths must call `controller.requestClose()`. Raw external `open=false` or
unmount remains authoritative and bypasses this admission. Without a controller,
the roots retain stock Radix state behavior and make no close-veto promise.
Do not perform Ask, upload, request or other domain effects inside the adapters.

Dialog/Sheet initially focus their title, or a usable explicit `initialFocus`
target. `returnFocus` can name a persistent target; `focusFallback` must name a
usable surviving control if the opener may disappear. Radix retains focus
return to a menu trigger by default. Supply both `returnFocus` and `focusFallback`
on menu content when that trigger can disappear; pointer entry does not infer
an opener from whichever unrelated control happened to have focus. The
`focusFallback` takes focus only when it is lost: a nested layer that outlasts its parent's
close finds focus already returned to the parent's target and leaves it there. Radix owns
containment for modal surfaces. Host autofocus handlers run first and can consume
the event. Pinned Radix Popover is nonmodal by default: outside pointer or focus can leave
and dismiss it, but Tab/Shift+Tab loop within its open content. Escape closes
only that Popover and restores its trigger. In a menu submenu, ArrowLeft closes
only the submenu and returns to its parent item; Escape closes the whole menu
and returns to its trigger. These are the pinned stock semantics, not a second
focus navigator.

For menu-to-Dialog/Sheet transfer, create one `useMenuLayerHandoff({ menu, layer,
trigger })` with the controlled menu, destination controller and persistent menu
trigger getter. Connect `onSelect` to the menu item, `onCloseAutoFocus` to the
menu content, and `returnFocus` to the destination content. Keep the destination
root outside the transient menu content. A vetoed menu close does not open the
destination. An admitted selection closes the menu once, suppresses its competing
close autofocus and opens the destination; destination dismissal returns to the
persistent menu trigger, then its supplied fallback if unavailable. These hooks
carry host admission and focus targets; Radix owns surface lifetime and stacking.

### Slice file ownership and checks

| Owner after foundation merge | Exclusive source/barrel                                                                                          | Exclusive gallery fragment                                      |
| ---------------------------- | ---------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------- |
| Slice2 Primitives            | `src/ui/{button,input,textarea,checkbox,switch,separator,badge,alert,tabs}.tsx`, `src/ui/primitives.ts`          | `test/fixtures/ui/primitives.tsx`                               |
| Slice3 Layers                | `src/ui/{dialog,sheet,dropdown-menu,tooltip,popover}.tsx`, `src/ui/{layer,layers}.ts`                            | `test/fixtures/ui/layers.tsx`                                   |
| Slice4 Selection             | `src/ui/{command,combobox,chips}.tsx`, `src/ui/selection.ts`                                                     | `test/fixtures/ui/selection.tsx`                                |
| Foundation/integrator        | `src/ui/index.ts`, `src/ui/{utils.ts,theme.tsx}`, provenance, generator/policy, package/lock, `generated/ui.css` | `test/fixtures/ui/foundation.tsx`, browser fixture wrapper/spec |

Do not edit sibling barrels or fixture fragments. One UX-designated integrator
publishes generated UI CSS and provenance updates after integrating reviewed
slice sources; members hand off their source/fixture changes and generation
results. Component implementation waits for this foundation's accepted merge.
Package/workspace/lock publication has one active issue owner and transfers only
through an explicitly accepted handoff naming its delivered baseline. UI-output
ownership likewise transfers at an accepted merged commit. Staffing is assigned
by the lead, not implied by this file map.

`pnpm --filter @tmt/browser-ui generate` regenerates both checked stylesheets;
`check:generated` verifies exact bytes. Run workspace commands from `typescript/`
(the leaf is a sibling workspace member). Leaf tests include baseline SHA/source
and static CSS hashes, prefix merging, theme/container admission and CSS/token
policy. The shared tooling boundary guard admits new dependencies only inside
`src/ui`, with no alias/static/legacy escape. Existing Colab Playwright config
serves `/test/browser-ui-foundation.html`; its infrastructure-only gallery checks
host/legacy computed styles before and after loading UI CSS, tokens, focus and
originating portals in light/system-dark and nested themes at 320/390/1440.
Screenshots are per-run evidence, not a replacement for observable assertions.

### Primitive contract (Slice2)

`primitives.ts` exports Button/buttonVariants, Input, Textarea, Checkbox, Switch,
Separator, Badge/badgeVariants, Alert/AlertTitle/AlertDescription,
Tabs/TabsList/TabsTrigger/TabsContent/tabsListVariants. Normal native and
Radix props, refs, default values and controlled callbacks remain with the host.
These components contain no product store, command or request state.

Button retains the upstream variants and sizes. Its native busy form requires
`busyLabel`, renders that visible state word, sets `aria-busy`/`aria-disabled`
and disables activation. Busy `asChild` is rejected; links retain their own owner.
Disabled `asChild` exposes `aria-disabled` and blocks ordinary click and activation
keys, including the slotted target's capture callbacks before Slot composition. Native fields retain readOnly/disabled/value and ARIA props; a busy host
uses readOnly plus `aria-busy` and a visible, associated state description.
Checkbox/Switch `readOnly` blocks value-changing activation while retaining focus.
Hosts supply visible names/reasons for disabled, busy and read-only states.

Select is excluded from Stage1 exports and its fixture. Its stock Popper and
item-aligned modes did not satisfy the required after-open visual viewport
containment contract. [Select qualification #3057](https://github.com/pj-tmt/tmt/issues/3057)
requires an owner-reviewed minimal adaptation design before implementation.
Existing product controls remain unchanged; no consumer adoption is included.
Parking Select is not an A5 pass, and no physical mobile keyboard animation is
qualified by this slice.

The allocated primitive gallery and existing-runner
`browser-ui-primitives.spec.ts` cover real values, activation, keyboard focus,
tokens, width containment and state captures. The separate foundation coexistence spec and legacy
source/static hash guards remain required. CSS adds aliases of existing
command-size/caption-size/eyebrow-weight metrics, never a second token palette.

### Controlled selection (Slice4)

`selection.ts` exports the pinned Command family, Combobox, Chip and Chips with
selection prop/event types. Combobox owns its `SelectionOption` primitive props;
Chips owns `SelectionItem` from its displayed/removable fields. Existing Browser
chip values remain structurally assignable, with no UI-to-static source import.
CommandItem retains cmdk's stock value-only
`onSelect(value)` callback; it does not promise an originating keyboard event.
Its `variant="page"` renders a square option with optional `leading` icon and
`meta` location; the default command row is unchanged.
The composed Combobox/Chips callbacks instead receive the actual React event
from the input key handler or item's click capture. Do not add a second host
mutation callback to the underlying cmdk item, cache a last event or synthesize
activation to recover an origin. Cmdk owns active-option navigation and
active-descendant identity; no mirrored active index is maintained.

The host controls open state through the delivered layer controller, options,
selected IDs, query, filtering and all domain caps/dispatch. Supply stable option
IDs and host-filtered options; the composed pattern disables duplicate cmdk
filtering. Busy/read-only/disabled states require a visible `stateLabel`; unknown
operation state is held by the host's busy/admission state with its own words.
The input remains mounted when its originating-island option portal closes.

Enter commits once with its original event after close admission. Combobox Tab
commits once on admitted close by default (`commitOnTab=true`), independently
of `outsidePress`. Chips owns `commitOnTab=false` and omits that prop from
`ChipsProps`, so its Tab closes without committing. Native Tab
traversal remains native; an admitted Tab close suppresses competing close
return-focus only for that transition. A newer admitted focus move also wins
over deferred popup close autofocus, including chip removal. A veto holds open state and makes no
selection callback. Composition/code229, modified/prevented/untrusted keys and
removed/disabled options never commit. Space in the editable query remains text.
No selection/removal key dispatches an enclosing product Send operation.

Combobox outside pointer dismissal allows the underlying action through. Chips
uses the UX-approved optional `PopoverContent outsidePress='dismiss-only'`
shield, while ordinary Combobox and Popover retain default `'through'`. The
transparent, nonfocusable, aria-hidden shield is owned by the layer, shares its
originating portal and lifetime, and always consumes the first pointer press,
even when host close admission vetoes it. The persistent external input remains
usable above the shield with token-backed stacking only while that popup is open;
closed anchors retain no overlay stacking. It is neither hidden nor
focus-trapped by a modal substitute. No document click interceptor or second
popup owner is involved. Escape follows the
accepted layer contract. The host supplies persistent return/fallback targets
when controls may disappear. Chip removal targets a surviving next/previous
enabled remove control, then its input or explicit fallback. Empty-query
Backspace removes only the last eligible supplied chip; nonempty editing is
native. Caps are supplied through eligible options and state words, never
inferred as a recipient/parser rule in this leaf.

After an admitted removal, Chips focuses the first candidate that actually takes
focus: the next, then previous, enabled surviving remove control, then its input,
then the host `focusFallback`. A candidate that the same host update disabled, hid
or made inert is skipped, and native `focus()` keeps its normal scrolling.

While Chips is open, its persistent input owns one `visualViewport.resize`
listener. On the next animation frame, only an actually focused input outside
the real visual viewport is revealed with nearest-block/inline `scrollIntoView`.
Close/unmount removes the listener and cancels pending work. This event-driven
reveal neither changes popup placement nor mutates focus, query or close state;
ordinary Combobox does not add it.

The allocated selection gallery/unit/spec own selection proofs, including
original-event identity, exactly-once callbacks, blocked/veto cases, focus and
viewport/theme coverage. Only `browser-ui-selection.spec.ts` is allocated in
Colab; existing foundation HTML/runner remain its infrastructure. Added shard
wall time and exact-head Colab acceptance accompany delivery. No consumer
migration or Select revival is included.

## Browser audits

From `typescript/`, install the frozen leaf tools with
`pnpm --filter @tmt/browser-ui... install --frozen-lockfile --ignore-scripts`, then run
`pnpm --filter @tmt/browser-ui test:browser --workers=2`. The Playwright config starts
only the private gallery, on port 5184 by default (`BROWSER_UI_TEST_PORT` overrides it),
and the /docs site one port above it for the docs preview layout sweep. It never
attaches to an existing server or opens a product/host fixture.

The Chromium suite measures rounded borders, text inset, control radii, focus frames,
border-only control contrast and field boundary visibility, plus overlay exit
and reduced motion. Seeded controls prove each audit detects a violation and accepts its
repair.

`pnpm --filter @tmt/browser-ui test:tui-docs` runs the TUI docs suite
(`docs/tui/playwright.config.ts`) against its own docs server on port 15835
(`TUI_DOCS_TEST_PORT` overrides it); the same CI job runs it after the gallery audits.
CI selection and gate ownership live in the
[CI guide](../../.agents/skills/tmt-release/references/ci-selection.md#worker-gates).

### List table and page subheader

The framework-free `createListTable` renders caller-supplied columns and rows without owning navigation, selection, data, or keyboard state; React lists use `PageListTable` (`@tmt/browser-ui/data-table`). Columns supply `id`, `label` and optionally `hideBelow: 'phone'`. The host passes a root `className` (the third argument to `createListTable`) and sets `--tmt-ui-list-tracks` and optionally `--tmt-ui-list-tracks-compact` in its stylesheet; no inline style is emitted. Shared CSS selects compact tracks at the shared compact breakpoint, falling back to the regular tracks and then a single `minmax(0, 1fr)` column. The host supplies one cell per column and owns links and row actions; each cell names its column in `data-column` for host placement, and a row may carry host `data-*` attributes (the second argument to `row`, named without the prefix) for its own selection, keys or tests. Compact layouts hide headers and marked cells; supply compact tracks so the remaining cells align:

```css
.people-table {
  --tmt-ui-list-tracks: 2fr 1fr;
  --tmt-ui-list-tracks-compact: minmax(0, 1fr);
}
```

`BrowserPageSubheader` and `createPageSubheader` render a content subheader with a title, optional count, subtitle, actions, and heading level (default 2). Counts use the shell count pill. The host owns actions and the top-bar title; the subheader does not replace the page identity in the top bar.
