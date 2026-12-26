# Page chrome (#1586)

`colab-header.tsx` and `notice-card.tsx` adapt Colab content to the private
`@tmt/browser-ui/react` Header/Notice exports. Router chrome uses the shared Action/Toggle/List
and static classes; Theme, page icons and close use `BrowserIconAction`.
`BrowserMenu` supplies disclosure state, popup semantics, trigger ref and keyboard handling;
it owns menu dismissal and focus return. Original trusted activation events remain Colab-owned. App and reader
entry points import `/static.css`. Header/card geometry, opaque square surfaces, mark plus
visible state word and shadow-free presentation belong to that leaf; its
[package contract](../../../../design/browser-ui/README.md) owns generation and host inputs.
`colab-header.css` supplies Colab safe areas, fixed viewport placement, body offset and host
metrics; `notice-card.css` retains product page positioning and inherited state-label type. Legacy product color/font
variable names alias the shared browser roles rather than projecting another palette.

Owner headers show muted `by <name>` next to the title; ready readers retain
`By <name>` below it. Only the original author supplies the caption; with none it is absent. `page-attribution.tsx` presents that
field (`Unknown author` when absent) and the independently optional latest publisher in
About this page (Page information for read-only readers). These are escaped publisher-provided display labels, never identity,
permissions or Ask recipient selection. Long captions truncate with the full label in the tooltip and attribution panel.

The reader (`reader-app.tsx`) shows its mode as a pill and its state as plain text in the header. What the link allows is a
note card above the page document ("You can read this shared page." or "You can edit this page.", then the access note),
always in view; the renderer's `frameLead` option (the note's height, read live) takes that room from a frame that fills the
viewport without moving where a revealed element lands (`viewportInset` stays the toolbar), and the page's minimum height
leaves it through `--reader-note-size`, which the app measures, so a short page does not scroll. Info keeps what is about the page, under the About drawer's section headings: the attribution and the
page-scripts warning. The page document owns its own title and head; the reader adds none.

The mounted app also supplies a display-only Remote session snapshot through the existing
Header status slot. It reads the admitted SDK device list, up to 20 pages of 50 rows,
on mount, visible-tab return and opening the details. One read owns all pages; a
refusal or unfinished traversal shows an unconfirmed count, never a partial sum or zero.
Current browser comes first, then recent activity; details omit zero-session rows without
changing the confirmed count.
Counts describe live Sessions, not tabs, and closing a tab may take about a minute to appear.
The read time and this limit stay visible in the tooltip. A successful complete read supplies
the same-origin `/settings` link. Hosted/detached adapters and missing Sessions show no chip.
`remote-presence.ts` owns the finite snapshot and replacement/close fences. Replacement
starts one read after any stale read settles; close prevents that successor. `mounted.ts`
uses its already-admitted Session without reopening. `remote-header.tsx` owns only presentation
and the three refresh triggers. In Colab's own shell the shared top bar draws the Remote link:
`useShellRemoteStatus` projects the snapshot (a confirmed count as the badge, linking to the
settings link; unconfirmed or no source as the glyph alone, linking to the rail's Remote), so the
chip's device-details tooltip and More's Remote entry are not drawn there. The hosted mount, which has
no common controls yet (#5239, #5227), keeps the space home's Tooltip chip and, through 640px, a
Remote submenu in More; its page header keeps no chip. Either mount shows `△ Remote offline` (a mark
and a word) in the page's status only while the count cannot be confirmed. No shared header
API, presence stream, periodic polling or new Remote operation is introduced.

The [Colab build](../../../../go/scripts/build-colab.sh) combines the shared static CSS
with the Colab header, reader and notice styles. Go embeds the resulting `chrome.css`
and brand mark alongside the built app. The [asset handler](../../../../go/internal/adapters/colab/serve/assets.go)
serves the embedded CSS at `/assets/chrome.css` and renders the static recovery shell
without inline script or style exemptions in the parent CSP. The shell loads the
admitted app's recovery script only when present. Otherwise the details stay visible.
Embedding and serving these assets work offline without Node or external fetches.

The page (`OpenPage` in `router.tsx`) owns the state and hands it to three parts: `page-rail.tsx` draws the
rail, `page-discussion.tsx` the Comments panel with its caption and a new comment's window, and `page-notices.tsx`
what a page says when its connection ended or it cannot be shown.

`router.tsx` retains one active Source, Comments, Chat, Agents, Files, Export, Manage or
About overlay. Files owns its preview/removal subview locally in `FilesSurface`:
these dialogs replace the drawer and return focus to the selected file action.
The retained Files upload draft and admitted read owner do not unmount during
that switch. Only explicit Preview/Download reads bytes, and only confirmation
writes a file-reference removal; decorative type marks are inert.

The rail's panel (`BrowserSidePanel`, named Page panel) holds Chat, Comments and, on a writable
block page with an Owner, To-dos. The rail's Tidy to-dos only opens and closes that tab; it never
sends (Ben, #7157). The tab lists the page's to-dos under the nearest heading above each
(`pageTodoGroups`), read only, a subsection indented under its heading and each heading with the
page heading's own progress (`sectionProgress`), or an empty state. Its footer's one trusted Send,
offered on a page without to-dos too (Ben, #7157), asks the page's Owner to tidy the checklists through Chat's quick send. Send is disabled, with its reason, while
discussion is unavailable, the Owner is working, a tidy send is pending or Chat holds an
unsent message. That busy state (`useOwnerActivity`, the [contract's owner busy
state](../../../../extensions/tmt-colab/contracts/colab-v1.md#agent-working-state-line-3331)) also
holds back a diagram's Tell and sets the shell pill's `pillAgent`, which is `reading` while the page
opens and until its first answer, so the pill's one mark does not blink between pages (#9242). The
shell comes with Remote, of any age: what is new to it goes through a new optional method, never as a
new value through an old one (#9299).

`page-header-actions.tsx` owns the page's More menu. It is the side rail's last control, after
Chat, Comments, Select and Tidy (`BrowserSideRail`'s `end` slot): after a separator on a wide
window, the phone bar's last item, named there like the other tools (Ben, 12-02). A Design page has
none; routes without the rail (Home, All pages, Remote) keep their own menus. Search is the shell
pill's. More lists, top to bottom: Share… (the page's sharing and connection words as secondary text; it
opens the Manage dialog), Remote (the submenu above), Projects… (when the viewer writes
projects; opens the picker below), Pin to top / Unpin (below 640px, once the owner list confirms a
non-archived page the viewer can write), Agent status (writers only; the read-only presence
observations return focus to More on close), Files (count; while the page holds a file or the viewer can add
one), Source, Removed blocks… (a page of the page store, for who can write it), Export page, a rule, then Manage page, Theme: Light/Dark/System and About this page.
Every Colab page route (an open page, its opening frame, a shell page) uses the
[shared flat bar surface](../../../../design/browser-ui/README.md#shared-top-bar), at rest and
scrolled; Work and section routes keep the standard bar. On a page route the bar reserves no background and no rule, content passes under the bare
bar area, and only the pill, the tabs and the state chip keep their own opaque fill (Ben, 12-02).
The bar names no project; the meta line's label chips do. The page's tab carries its icon and title
at all times, so the pill keeps to its module (#8814). Its tabs take another order by drag, keyboard or
a listed row's menu (#8819). When the page heading passes above the bar, a
chip at the bar's right end shows the meta line's computed state and live to-do count, on a phone
their dot and number, until the heading comes back into view. Its place is always kept. A mount
without document tabs joins the icon, ticket, title and state into the pill instead. On a phone, the
bar's status and label sub-row and its edge meter step away once the window scrolls, the page's top
keeping the row's room; the outline strip, a control over content, keeps its
fill.
The title metadata carries the existing computed state and live to-do count,
then quiet project labels. The state word opens status details. More → Projects… opens the
existing project picker when the viewer can write. Section counts sit beside their headings;
progress marks remain in the outline.

On a wide page the reading column's content is centred between the screen's left edge and the
side rail, or a pushing panel (#7194). The outline strip at the screen edge pushes it right only
when it would come within 16px of the strip. Hovering the strip opens the outline with a gap on
its content-facing side. While the list is open, a tick jumps directly to its heading. The list
closes when the pointer leaves the strip and list or on Escape.

When a pushing panel opens or closes, `panel-push.ts` is the page's part of the
[shared movement](../../../../design/browser-ui/README.md#motion): it changes the width once, reads
again what the page decides from its width (`widthReaders` in `router.tsx`), scrolls so the line at
the top of the window stays there, and returns how far the column, its title and the outline have to
go. A new part of the page that decides something from the width joins `widthReaders`. An HTML page's
frame keeps its old width until it has said where its line goes in the new one
([contract](../../../../extensions/tmt-colab/contracts/colab-v1.md)).

A panel's state draws the page view again, not the blocks: `still-blocks.tsx` draws them only when a
prop that they show changes. A new prop for the blocks keeps its identity between renders; a handler
written inline joins `HANDLERS`.
What the page knows beside its blocks' content (comments, questions, image and work sources, the
right to annotate) arrives after the first drawing: `page-facts.tsx` holds it, and the part that
shows a fact reads it there with `usePageFact`. A tab switch draws each block once;
`acceptance/block-draws.spec.ts` counts it and names the inputs behind a repeated drawing.

On headers with a project group (`page-projects.tsx`), the group follows the title as one
writer-only button: up to three 22px pills, a count of the rest, and Plus; an empty group
shows Plus and Project.
Below 640px only the header group reduces to Plus. List rows show the first pill, a count of the
rest and Plus at both widths; empty rows show Plus alone. The group opens the existing
`PageProjectsMenu` (up to eight projects, New project… names one and puts this page in it).
The row's ⋯ → Projects… and `l`, and the rail's More → Projects…, use that same open request.
Each group is one visible focus target, exposes every membership in its accessible name/title,
and restores focus on close without taking focus away from a new dialog. Writer row pills open
the picker; a project is a search-bar condition chip selected through Filter. Its Project group
ends with Manage projects… for writers. Viewer row tags retain read-only filtering.
Opening observes the catalog; choosing a project or creating one is the write. Long project and
Access text uses an ellipsis with the full text available on hover. The chips come from the list the space home last loaded, so arriving
from the list reads nothing extra. A page opened by a link has no list yet: it reads `spaceHome(signal)`
once on open (#4130), and leaving the page aborts that read through the signal, so no read outlives
the page. The owner list is also read when the picker opens and after each write. A header whose viewer
cannot write projects shows no project control. The desktop pin beside the chips and the phone's More item use
the same `PageProjects` write, owner-list refresh and refusal words; the menu only projects its
confirmed pin state and pending write. Archived pages and non-writers have no pin item. Below 480px a pin
refusal also appears in a closable shared inline Alert in flow under the header, using the same refusal
words. In the shell it joins the header slot, pushing the phone sub-bar and page down by its height. That notice alone announces the failure at that width; the header keeps its mark. Success,
leaving the page or Close clears it; at 480px and wider the existing header alert is unchanged.
Each moved action keeps its accessible name and handler. Icons are centralized inline SVG;
labels supply hover and keyboard-focus tooltips. Counts come from the existing page projection.
The selection control, the Chat action and the Comments action are one capsule, the dock, in the page's
corner (one border, radius and the design system's overlay shadow, token gaps between equal
`floating-action-size` buttons), in
that order. Each button's hover and keyboard tooltip is centered above the whole capsule,
with at least the shared tooltip's `--tmt-ui-toggle-gap` spacing outside the painted label;
`BrowserIconAction.tooltipPlacement` owns that geometry without changing names or activation.
Chat and Discussion open in the same retained non-modal floating frame above the measured dock.
Its width uses `dock-width`; narrow screens use `space-m` side gutters. Its height fills the
available viewport from `space-m` below the top bar to the measured clearance above the dock. The dock remains visible and highlights the open action; the page remains
interactive. Chat keeps its existing messages, composer, audience and mode. Unread is a decorative waiting
dot at the action's upper-right corner; `Chat · Unread` remains its accessible name and tooltip,
and opening clears it without resizing the dock. Comments shows
the open-thread count (`.dock-count`, held while threads verify), as plain text; unseen status
stays in the action's accessible name. The dock motion clips the window to the dock and is
suppressed under reduced motion; a panel already open on mount has no opening motion.
The rail opens Chat, Comments, To-dos when available and the separate Resources panel. On phones, the
sheet sits above the rail so readers can switch panels directly.
Resources counts the non-removed entries in its default list. Only HTML pages keep Selection
mode, for picking whole rendered elements. Block pages offer Annotate for selected text and
Comment on the block. Comments has no keyboard shortcut.
Its mark plus `Unread` (also on the Chat menu entry) is device-local reply attention,
not the unresolved/Unseen count. Only visible Chat history at its end clears it;
toast dismissal/expiry, closing and reload do not. Close/Escape restores the opener.
`BrowserMenu` retains its row trigger for conversation actions and accepts an icon for
headers; keyboard navigation skips disabled entries, Escape returns focus, and selection
returns focus before opening a portal. Open header menus sit above the update row and
selection controls. Local choice/action menus, native actions, Ask previews, reader
information panels and management dialogs use the shared one-pixel edge roles
without shadows; keyboard focus keeps its visible outline. Every panel that floats over
page content has that one-pixel `--tmt-ui-surface-rule` edge on all four sides, once: the
shared drawers and dialogs from the leaf, and the annotation window and thread popover
(`.annotation-popover`) from `style.css`. It knowingly sits below the 3:1 boundary floor of #3959
(about 1.5:1 on `#fafafa`): a deliberate exception for floating panels (Ben, 2026-10-20), not to be reopened.
The Manage page stays a centred modal `dialog`: its Close is disabled and Escape ignored while a change loads, applies or is pending, which `BrowserDrawer` cannot express yet (#4851). It is a rounded sheet of sections, each a 13px heading over a rule, with fields, menus and buttons on the shared field, rule and radius tokens (the `.management-dialog` rules in `style.css`).
Explicit theme choices are radio menu items.
Owner page and space-home headers use one shared-height row. Inside the TMT web shell
([Shell](../../../../design/gui-style.md#shell)) `ColabHeader` renders into the shell's header slot
from whichever route draws it and draws the title alone, then muted original author: no brand, mark
or module crumb, because the rail's head carries the brand and the rail names the module, and no
project crumb. The display-only `local · <backendName>` identity
(`local` when absent) is not a visible element: it is in the header's accessible name
(`Colab · local · <backendName> · <title>`). In Colab's own shell (`SharedTopBar`, #5237) Colab is the
root of the shared top bar's common controls: Search opens the route's quick switcher (the bar owns
the one ⌘K listener), Theme is the bar's menu, and the page's status (needs-you, attention marks) and
remaining actions go into the bar's action slot through `BrowserTopBar`; its More (no Theme or
Remote entries) is the side rail's. The route's title goes into the bar's title slot as its one `h1`: a section route
reads `Colab / <section>` (All pages or the scope, Settings, Open a page, the error title), a page
its title alone, then the page's project chips, + and pin and the
`by <author>` caption; on a phone (≤900px) only the last segment stays, ellipsized. A sub-page's
title follows its place in the hierarchy (#5506, `page-hierarchy.tsx`, from the owner list the
viewer already has): before the title a hierarchy icon, the direct parent's name linking to it and
the parent's `done/total` progress chip, whose menu goes back to the parent or across to a sibling
with each page's state; after the title `N sub-pages ▾` lists the direct sub-pages. A part that
does not apply, or that the list cannot name, is absent. On a phone the bar keeps the parent's
progress chip and the title only. No title row or
content heading repeats it, and the connection identity is not in the bar. `barRef` hands the page the
sticky bar to measure its clearances from. On a page the status band is the second layer: sticky
directly under the bar (on a phone after the module tabs, which scroll away), scrolling inside itself
when expanded taller than the room left, and the renderer counts it with the bar as the chrome a
revealed element clears (`viewportInset`). The
hosted mount still portals the header into the shell's `bar` and `tools` slots (Search and the
Remote chip) until it adopts the bar. A standalone header (reader, mounted and
native screens) still starts with the TMT mark and the `Colab` wordmark, then `/`, and names the
brand, an unlinked group, `Colab · local · <backendName>`;
below 480px it shows the mark only, the wordmark visually hidden and kept in that name. The shell's
module menu holds All pages, device-local shortcuts with their counts, any Dashboards and Colab
settings; the space home shows its scope as plain text after the title. Author hides below 900px; the title truncates without
changing its DOM copy. The page header's status slot holds, in order, the needs-you entry
(only while something waits) and the attention marks, each shown only while its state holds, as
one mark plus a word: `△ Remote offline`, `◉ Shared` (a page readable by anyone but its owner must
not hide in a menu) and `○ Archived`. Below 480px a mark keeps its glyph and its word is visually
hidden, never removed from the accessible name. The connection words (`Private · Live`,
`Reconnecting…`) are not shown: they stay in the document, visually hidden, and are Share…'s
secondary text; trouble surfaces in the notice below the header. The base actions and status names stay accessible at every
width; the pin moves into More below 640px as described above, and CSS owns fitting. Header, body and
update-notice offsets use shared heights, including at 320px. Reader and guidance headers keep their defaults. No menu grants writer admission.

More places Questions… after Pin to top and before Agent status. The page's one Owner is changed under
the title alone; About shows it beside the immutable original author, and edits neither. The Questions
dialog includes source-removed
registrations and verified Open / Answered / Handled state; only the owner device gets Mark handled
and Reopen. Link editors see “Only the page owner can change this here”, never CLI guidance for the
owner's store. The dialog captures one verified revision and keeps its choices on refusal. Source keeps
its own draft/save lifetime; metadata neither subscribes to keystrokes nor replaces its save owner. The
shared-link reader keeps its existing Info surface: the Owner and authors and the same read-only registry
rows, with no metadata write callback or owner-store CLI guidance. Local readers derive
those rows from their already-admitted own records; no extra read, pairing or Ask is introduced.

Home keeps one vertical list viewport. Pins come first, then the stage tabs row, which ends with
Save as shortcut and New page; when the tabs overflow they scroll and the two actions stay at the
right (on phones as square icon actions with accessible names). After the full controls boundary
passes the top, the sticky compact row retains condition chips, the same mounted search editor, Filter and New page.
It sticks beside the pill, or below the bar while document tabs show there.
On phones Sort is an icon action on the search row; at wider widths it scrolls away.
A list-root IntersectionObserver derives this presentation without a stored preference;
resize and instant scroll jumps sample the same boundary geometry. Observers and listeners
disconnect on unmount. Search drafts, route filters, row selection and command owners survive
the transition; reduced motion disables its animation.

Header search results and page-list titles are real links with router-generated URLs.
Plain click/Enter keep the existing same-tab navigation and focus behavior. Modified clicks
retain the browser's native tab/window and context-menu actions; Ctrl/Cmd+Enter opens the
highlighted search result in another tab, and Shift+Enter in another window, leaving the
current search open. Filter suggestions remain choices rather than navigation links.
Reading links retain their existing reading hint; Needs-you links open the full page (and
retain that hint for readings), while plain menu selection still jumps to its local target.

`pendingNeedsYouCount` in `needs-you.ts` supplies the ready page count. More shows a waiting
dot and a `Needs you (N)` action for a positive count. It opens the grouped list in
`needs-you-header.tsx`. A menu row is the shared `BrowserAvatar`
(decorative, size `s`, the first named agent's initials; a row with no agent keeps the room), the
title on the first line and the agent names (the avatar already shows the agent, so no icon), then
an answer's question count, on the second; each line is one ellipsized line and the row's
accessible name stays `title · agents`. The open menu keeps 8px from every edge of the window
(the shared layer default). At zero nothing shows: only a one-pixel, visually
hidden element labelled `✓ Nothing waits` remains. When the open list empties,
focus returns to More. An update with the menu closed leaves focus alone. The shared DropdownMenu supplies grouped
labels, dismissal and keyboard handling; its modal scroll lock retains Colab's fixed-header
and safe-area padding, so opening it does not shift the authored page. Menu rows contain a one-line target title and muted
agent. Groups are `Please read`, `Please answer`, then `Please confirm`, each with its count.
Picking a row finishes menu dismissal before scrolling/opening the existing target and
focusing its first action. Read-only targets retain content focus and navigation, never writes.
The [contract](../../../../extensions/tmt-colab/contracts/colab-v1.md#page-summary-2588) owns
the shared pending-state and count rules; header state is not another read or publication owner.

The page index uses leaf List/Row presentation with newest-update-first ordering,
then displayed title and page ID for ties. Active titles are links; archived titles
remain plain text with their actions menu. Tab order is title then actions for
active rows. Each row shows a relative update time with an absolute local date
in its tooltip, and Private, Shared or Archived. Missing and out-of-range times
show `Update time unknown` without a date or `time` element. On compact screens,
metadata sits beneath the title. The Actions disclosure contains Details, full
page ID, the retention setting and Manage page. The index uses window scrolling;
only the header stays fixed. Neither titles nor retention hints grant access.

The browser window scrolls the author page. `renderer.ts` initially sizes the
opaque iframe to the remaining viewport, disables its scrollbar, then uses the
bootstrap's document-height reports to grow or shrink it. Reports are untrusted,
exact-shaped and bound to the current frame/render ID. The parent coalesces
updates at most every 100 ms and caps height at 1,000,000 CSS pixels. Five increasing
reports within two seconds indicate viewport-coupled growth; this page alone
falls back to a viewport-high, internally scrolling frame. Over-limit claims clamp to that hard maximum. Replacement/abort clears timers and listeners.

The bootstrap installs ResizeObserver and mutation/resize hooks before author
HTML. Its local fragment-link offsets let the parent scroll the window below the
header; fallback pages instead scroll to the target internally. Neither layout
nor anchor reports grant a publication capability. Quote capture/resolution and
the existing selection channel remain cosmetic and keep working after resize.
Selection capture waits for pointer/keyboard release; the parent Annotate control (an icon-only round button named
`Annotate`) sits at the selection's lower right, or beside or under it on a phone. With mode off, C annotates a completed selection; otherwise it toggles mode.
It stays outside text entry, IME, repeats and modifiers;
Alt+Enter keeps its explicit annotation action. The parent-only bottom-right toggle clears
open panels spatially; overlapping anchored windows fit above its reserved bottom strip. Escape closes a nested menu or mention list, then the active drawer, then the retained anchored window, then exits mode, one level per press. Chat and anchored drafts are kept. Busy sends are not collapsed by Escape. In mode, one outline
marks the hovered target; text-bearing clicks and completed selections open the retained
anchored discussion. Textless targets show a temporary hint and create nothing. Readers
have no toggle. No selection navigation prepares, publishes or sends an Ask.
All inline slot kinds report closed-disclosure visibility through the existing cosmetic port. The parent
keeps their controls mounted with `display:none` while hidden, retaining unsent drafts and measurements;
opening any containing `details` recomputes placement. Hidden controls are unavailable to inline
notification/focus navigation but retain their measurement request kind without a re-request loop.
`e2e/inline-slots.spec.ts` and `question-chip.spec.ts` cover nested disclosures, focus exclusion and
draft survival at 1440/390 in both themes, with captures attached to test results. The renderer specs
retain coverage of the non-compact before/after protocol without restoring a legacy question UI.

Question cards follow the actual authored group/standalone bounds measured by the
opaque frame, through the existing slot owner and its strict cosmetic protocol.
The [inline slot contract](../../../../extensions/tmt-colab/contracts/colab-v1.md#own-stream-discussion-records-1427)
owns the exact shapes and admission limits. The parent floating-action placement
effect reuses its resize/scroll observer to clear attached visible question cards
containing footers, including answer controls, recipients and Send, and
the open work band's controls, its head row included (the band is above the page, so the placement
searches the whole workspace and observes its size, as the band opens without resizing the host;
it settles over a few passes, because moving above one control can land on the next);
with no available space above them and below the pinned band's top, the floating actions
temporarily hide while header
entry points remain available. Card/FAB observers and scroll listeners clean up with that effect. This does not
change drafts, active-tab geometry retirement, selection coordinates or send policy.
Author backgrounds and widths belong to the page, except on a `column` or `full` layout
(#3913), where Colab owns the frame (below); parent theme tokens style chrome. `theme.ts` reads the parent's explicit root choice, otherwise the live OS
preference; theme actions record Light/Dark or remove the explicit choice for System only on activation. `renderer.ts` subscribes
for its mounted lifetime and projects the effective light/dark value through the
bound init/port. The bootstrap sets root `data-theme` before author code and updates
it without replacing the document. Question cards use Colab’s effective theme throughout. Question frame
text uses generated browser sheet/text roles; parent-drawn card bodies, controls and
follow-up composers inherit the same theme. Fixed-look author pages do not override
that card theme. The [renderer contract](../../../../extensions/tmt-colab/contracts/colab-v1.md#renderer-and-live-anchors)
owns the exact shapes and author CSS selector rule: the bundled starter follows
Colab's choice, while media-only author CSS follows the OS. Fixed-look pages use
unconditional CSS palettes, not a pinned root theme attribute; the bundled skill
shows that authoring rule. The unstyled white
canvas, sandbox attributes, source limits and CSP remain unchanged.

**Design system in the frame (#5057).** Every page frame carries the leaf's whole `static.css` and the page
host profile (`src/page-host.css`) in the `tmt-ui` layer (order `colab-frame, tmt-starter, tmt-ui`) in a
`<style>` of its own, so the hover-driven rewrite of the highlight sheet never reparses it, and defines
`<tmt-icon name>` from the runtime's Lucide list (`generate-renderer-style.mjs` writes both the sheet and
`page_check/page_ui.json`, the names `page check` accepts). The sheet is capped at 120,000 bytes. A page
using only the documented subset in `components.md` looks like the product's components. The lowest layer
(`colab-frame`) also paints a page that uses the design system (its source contains `tmt-ui-`,
`<tmt-icon` or `tmt-starter`; the bootstrap writes `data-colab-design` on the root) with the paper, ink and
link accent tokens of the viewer theme (`src/page-base.css`), on `body`, so components with no fill of
their own stay readable in dark; the starter and any author CSS win over it. The frame's paint measurement
also writes `data-colab-scheme` on that root, and on a sheet's, and the design tokens follow it, so components
and marked passages take the scheme the page paints, not the viewer's. Any other page keeps the white canvas in both themes.

**Page frame (#3913).** `mountRenderer({ layout })` adds an optional `layout` to the bind; only
`column` and `full` make the bootstrap set `data-colab-layout` and the generated `src/page-frame.css`
apply, in a layer declared before author styles. The column (`min(1280px, 100% - 32px)`), the
16/8/40 px gaps and `data-width="full"` are defined there and nowhere else in the frame; the
parent's `.canvas[data-layout] .inline-block-layer` rule in `style.css` repeats the column's gutter
so reading and review bands sit on it; every band also keeps out of the marker lane below. Question
blocks keep the frame's own measurement of their passage. The frame's chip marker is out of flow,
so it adds no blank line between blocks. `PageSnapshot.layout` and `PageView.layout` carry the verified
`meta.layout` (and `layoutReason` for a canvas); `freeform`, `canvas` and absent bind no column: a
mounted one is a sheet (#9003, `.canvas[data-sheet]` in `style.css`), with the same space at both sides, the
outline in the left one and the markers, drawn by `sheet-markers.tsx`, in the right one. Every other
page gets the frame's 28 px right marker lane (`--colab-lane`) from its first paint:
the renderer stands a comment's number there, centred on its line, so it never covers text and the
first thread moves none (on a framed page 4 px after the column's end, beside its text; otherwise at
the frame's edge); threads on lines closer than one marker share a `+n` pill that posts
`colab.render.open-list`, and the parent opens Comments on its retained selection or the first matching discussion. The thread whose window is open is
the renderer handle's `select(id | null)`, which `router.tsx` calls with the open thread and which
posts `colab.render.select` (the frame accepts only the current request and an ID it holds); the
frame paints that passage in `::highlight(colab-selected)` above the hover look, or on its overlay
marks without the Highlight API, and rings that thread's lane marker (`data-colab-selected`).
That look has its own ground and ink, so it reads on any color of the author's, and a selection takes it
while the keyboard is outside the frame (`data-colab-picked`), as when its comment is written.
`router.tsx` binds the renderer from the live view; `use-page-renderer.ts` mounts a fresh frame
only when its frame key changes (the page, `layout`, page type, and `sourceFrameKey` in
`renderer.ts`: a source that may hold a script, an inline handler or the runtime marker is keyed by
its whole text), so a metadata-only change remounts the frame. Any other source change goes to the
open frame as `handle.update(source)` (#5022, protocol in colab-v1): the bootstrap's `PAGE MORPH`
region in `renderer.html` changes the body in place, skipping what the frame owns (`frameNodes`,
`data-colab-*`, `frameHidden`, drawn `tmt-icon` children) and keeping reader state, and its table of
node cases is `e2e/page-morph.spec.ts`. An update costs what changed, not the page (#5891): the
morph leaves a node whose source equals the previous source's node in the same place, a change
inside whole top-level nodes parses only those nodes when `planFragment` shows that equals the
whole parse (the doctype and the document's own `html`, `head` and `body` tags give no node; an
`svg` or `math` subtree, and a `select` holding only options, is one element up to its end tag; a
top-level paragraph left open is its own node that an edit beside it parses again; and a block's end
tag closes the list items and paragraphs left open in it. `topLevelSpans` refuses the rest, so these
pages parse whole on every update: a `script`, `noscript`, `template`, `iframe` or `frameset`
anywhere, content after the body's end tag, an unterminated comment, other `<!`/`<?` markup, an
`svg` or `math` whose content breaks back out into HTML (anything but text in a `title` or `desc`),
a `select` holding anything but options, a stray or misnested end tag, an inline element left open,
a paragraph left open with an element open inside it, a list item left open with anything but a
paragraph open inside it, a table that is not explicit and strict, `/>` on a non-void element, and
a heading, `a`, `button`, `form` or `nobr` opened inside its own kind. An edit that touches a style,
a table, an `svg`, `math` or `select`, a question, review or read block, a handler or a design marker
parses the whole page too, and an edit may hold the document's own tags only unchanged. The
seeded-edit test in that spec compares 200 random edits over the page templates with the full parse), the frame's
style element is written only when its text changes (a rewrite restyles and relays the whole
page), and the anchor and question passes walk the page text only when they have something to
match. On success the router's `contentRevision` counter re-runs
the highlight, select, question and slot effects without a `loading` state; the question pass sets
the question, review and reading marks on the blocks the parent admits and clears them (and the
`hidden` it put on a question's choices) from any element it no longer admits (#5213); a refusal, the 2 s
deadline or a port error remounts. The reader view (`reader-app.tsx`) still remounts on every
source. The About drawer's `PageLayoutSection` names the layout and a canvas's reason. The About drawer is four sections (Owner, original author and publisher; Layout; Page size; Page scripts), each a heading over a rule, in `about-drawer.css` scoped to that drawer; the reader's Page information keeps its own rows. An inline `style`
with `!important` is the one author declaration the frame cannot override.

Source revisions replace or update only the author renderer, not parent chrome. `router.tsx`
keeps the mounted annotation input and frozen quote/rectangle during loading;
page-ID changes reset page-local selection, panels and in-memory drafts; saved drafts
return with their own page. Existing
thread highlights are projected again when the new render is ready or the source was applied in place. A plain click or tap
on a resolved highlight opens its existing discussion, including in selection mode; native
drag selection stays available. The bounded resolver chooses the shortest quote with a
stable ID tie-break, and the parent admits only current known-thread view actions. `renderer.ts`
checks the frozen composer quote through the same bounded cosmetic resolver: the
reserved empty anchor ID resolves without painting a highlight or creating a
marker/action. Only an admitted resolution response marks the check complete;
pending checks do not show the stale-quote hint. Annotation/Chat submits and recipient selection use `BrowserAction`: the existing
Enter intent selects the one primary submit, while other submits and recipient selection
remain text actions. The ready primary Send is solid; disabled Send stays outlined and muted.
Busy, echo and page-open timing follow the shared
[transient states](../../../../design/gui-style.md#transient-states).
Export page files use public list rows with decorative type icons, real filenames and secondary Download actions whose accessible names include the filename. The Page files heading and named list have no additional named section. Export attachment rows put real size/availability reasons in the public description slot below the wrapping filename, without Files-panel layout. Requested marks and truthful preparation/download status remain with ExportPanel; the drawer header provides its single close action.
`MessageComposer` configures its retained mention-aware combobox on the shared
`RichInput` editing boundary and `BrowserField`. The caller owns popup ARIA and
message policy; the shared input owns focus, caret/IME and editor history. Its
optional accessory is inside the input below text at the shared text left edge.
The accessory holds the shared `MessageToolbar` (Attach, Mention, the recipient pill and
Send); the helper line sits under the input. The pill's list is a multi-select `Listbox`
whose choices edit the mention tokens through the editor, and its last row is the Owner
preference (`Start new messages with @owner`), shared by this page/viewer device's Chat,
annotations and replies. The accessory stays presentation-only and separate from recipient
ownership.
`BrowserPanel` owns the shared title, audience caption and Close action; Chat
keeps its mounted `ConversationWindow` history/composer with its inner header hidden.
Close uses `BrowserIconAction`; its tooltip and focus presentation belong to the leaf.
Escape dismisses the tooltip and reaches the containing drawer or dialog in the same activation. Annotation surfaces and drawers are shadow-free.
Source loading does not block
discussion input or explicit sends, which use the frozen quote and verified
connection; renderer failures and connection errors still block them. It
releases the old channel before replacement without clearing parent selection or
removing the old frame; failures and ordinary abort/destroy still remove it. An
open annotation sits below the failure notice when renderer geometry is gone,
keeping the full notice readable with input and sending disabled by the current failure. It
retains the previous frame height during replacement and preserves the current
window offset through that replacement, clamped by the new document's bounds.
Later height reports do not replay an older offset over newer scrolling.
An opened page is idle (#4089): the frame measures its height from the body and the root's scroll
height and holds it until the body reads differently, so a last block whose bottom margin collapses
through the body's cannot make the height alternate. An idle or scrolled page sends the app no frame
message, which `large-page-idle.spec.ts` counts.
The [UI contract](../../../../extensions/tmt-colab/contracts/colab-v1.md#own-stream-discussion-records-1427)
owns draft survival and stale-quote behavior.

The annotation window uses the same `ThreadWindow` as Comments from first
selection through the committed conversation. Its composer and message bodies use
the host field body scale (14px/1.5), shared with Chat. Mention chips inherit the
composer's font size and retain their compact line height. Captions use the browser
caption or host label tokens.
The shell derives its gaps and insets from the browser gap and host field padding,
without a larger mobile or desktop annotation font. Authored page styles remain isolated.
The composer stays mounted on first send; Close, Escape and outside press collapse without sending
or resolving. Page-owned drafts keep the exact edit and recipient for reopening
the known thread. Current renderer anchor positions locate marker-opened windows;
viewport dimensions clamp their square, shadow-free surface independently of
document height. The shell fits its content without reserved history height and
grows away from the same selection edge through first Send. At the viewport cap,
only history scrolls; the field and Send remain visible. An open annotation stays
clamped inside the viewport even when its selection endpoint is offscreen.
Its shared icon actions retain hover/keyboard tooltips; a long status title truncates before the fixed
right-aligned controls; attachment metadata stays on that same header row.
Header/composer stay in place while messages scroll, including
an associated delayed reply to an earlier turn. Unrelated live publications keep
the reader's message-history position. This changes no renderer messages,
subscription, publication admission or reply association. Comments remains the
explicit full-history/details view.

`BrowserDrawer` renders in place and native modality promotes it above the header/frame. Desktop drawers float on
the right on an opaque square surface with a 1 px border on every edge.
Source, Agents, Files and Export leave 8 px below the header and at the
right and bottom edges (4 px through 480 px), plus top/right/bottom safe-area insets. All widths use native modal containment;
menus use a transparent catching backdrop and consume Escape before their drawer. Neither changes renderer
width or content layout; the header and page edge remain visible.
Panel bodies scroll independently. Chat’s bounded floating body keeps its header and
non-shrinking composer visible, with only message history scrolling.
All widths use native modal containment without body scroll locking; resizing preserves the mounted draft and editing selection. The body contains overscroll. A header or iframe backdrop press dismisses only, never clicks through.
Close/Escape restores focus, and media listeners/dialogs clean up on close or
unmount. Chat initializes on first opening; closed Source and Chat surfaces retain drafts and admitted history, and the
Comments panel stays mounted and hidden while closed, retaining its conversation state; page-owned drafts also survive a remount;
closing never dispatches, abandons or retries. Source places its existing Save action before Close in the shared header. The owner and editor link share stateless editor presentation while retaining their separate draft and save/request owners. The paper editor scrolls long lines within its bordered field and resizes vertically; its lower metadata (the page's 11px sans in the secondary colour, the waiting tone while the draft differs) reports draft/base equality, never persistence, and names the format (HTML); the editor is 10px under 760px. Export closes its preparation and
revokes download Blob URLs. Manage opens after its menu closes and initially
focuses its non-interactive heading without an outline while metadata loads;
Its title and Close stay fixed while only the management body scrolls.
Tab reaches its enabled controls with visible focus outlines, and
Close/Escape restores the trigger's focus. Safety details
remain available from About this page, reader Page information and blocked views; visibility never
substitutes for writer admission.

Related (#7570) sits below an ordinary page's title when the owner catalog
identifies a parent, direct sub-page, active conversation link or document link.
Each target appears once, newest first by message time or target update time.
Four chips (two on phones) precede an overflow control listing all targets.
The team tree remains in Work → Team.

The side panel starts closed. Explicit tab and close choices follow this window
across pages (#7572). A thread address opens its discussion without saving a
panel choice. Comments starts on the Open list unless a filter was chosen.
A link to a filtered-out thread reveals it in All for that discussion only.
`comments-listing.ts` owns the Open / Needs you / Resolved / All sequence from the verified
threads and existing attention metadata. `BrowserThreadList` draws a list of 200 cards or fewer
whole. A longer one draws only the cards near the viewport and the tab stop, so 500 threads keep the
1,500-element budget (#8490); the browser's find in page and a screen reader's browse mode then see
the drawn cards only. Each card carries its place and the list's size, and the arrow keys, Home and
End cover every thread. Deleted
and Chat records stay excluded. `use-thread-filter.ts` keeps the filter on this
device, accepting the previous Show-resolved preference as All when no filter is
stored. The static position `n / m` and Previous / Next follow that sequence;
the rail count remains the canonical pending count. When an Open thread resolves, it leaves the filter and the next matching thread is selected.
An agent resolution is announced in the panel. The same mounted window
retains its draft, input node and Not-notified warning. A reserved status line
keeps the quote, messages and composer still through a status change. The reply composer stays last and pinned. Page-level comments are sent from Chat;
Discussion does not offer a separate creation action, including in an empty filter.
Escape closes the panel from inside it; on the page it still falls through to the
annotation window and HTML Selection mode. `Show in the page` scrolls to the passage
and leaves the panel open. Opening the dock or changing its filter keeps the page offset; arrows and explicit
passage navigation retain their existing reveal behavior. Colab's explicit close handler
returns focus to the Comments action before the closing clip can keep the old
composer temporarily focusable. The router owns the static position,
filter and arrows, and a header slot; the thread window portals its Resolve/Reopen icon action there,
keeping its busy fence and failure line. A resolved discussion retains the dashed
`quiet` passage mark (the highlight request's seventh field). A mention remains
the composer's soft tag. The panel stays mounted and hidden while closed; a
newly selected thread opens at its latest message. A reader at the end follows
new messages while one scrolled up is held.

`agent-status-panel.tsx` presents the canonical read-only `LiveAsk` observation
inside the Agents drawer. It reads only while opened or after explicit Recheck,
retains transient directory failures as a labelled stale snapshot, and drops rows
on ended/evicted/scope-denied or changed page/client admission. Session/directory
faults never become offline presence. Pending results are fenced on close and
binding replacement; this presentation has no message or recovery capability.
The read owner and typed failure boundary are defined in [Ask agent](ask-agent.md).

`e2e/chrome.spec.ts` compares header and state-card dimensions, font metrics, state words/colors and window-scroll
containment across every screen (including the compact one-row page header) at 1440/390/320 in light/dark, including responses
from the native no-app socket fixture. Short-screen midpoint checks add an inert
scroll probe; their top captures show the natural notice layout.
`e2e/layout.spec.ts` covers window-scrolled 1440/390 light/dark short/long captures,
five icons and visible metadata, menus, overlays that preserve page geometry, and focus/Escape.
`e2e/live-update.spec.ts` covers annotation/thread/Chat draft survival, frozen-quote
sends, highlight reprojection, window offsets and page-change resets at 1440/390.
`e2e/renderer-scroll.spec.ts` covers owner and reader resizing, local anchors,
viewport-growth fallback and malformed/stale/over-limit claims. `e2e/theme.spec.ts`
covers OS defaults, explicit choices, live updates, render bindings and cleanup
without reload, plus the media-only CSS limit. `e2e/column-frame.spec.ts` and
`e2e/column-bands.spec.ts` cover the frame's column, gaps, `full` blocks and author overrides, and
the bands on it, at 1440, 1024, 390 and 2000 px; `e2e/band-clearance.spec.ts` measures, on the needs-you sample
page in `freeform` and `column` layouts at 1440, 1024 and 390 px, that no band covers page text or another band,
also after a live width change (the frame and the bands catch up with each other in 100-200 ms, so the check waits
for the clear state); `e2e/renderer.spec.ts` covers the layout bind key. Existing Ask,
discussion, management and export scenarios verify the publication controls;
run the [app/browser and real-binary acceptance gates](development.md).

A card the parent draws over the author's page (the compact question block, group and answer batch) is the page sheet of the active theme, white on light, with a 1px
`--tmt-ui-surface-rule` boundary and no dark edge (the block draws its rule as an outline inside
its box, so it moves nothing), whatever the page paints; it is not the
needs-you band (#4068 reversed #3959's band surface, which read as a dark slab). Its text keeps the
normal secondary colours, which hold 4.5:1 on the sheet. The 3:1 boundary floor does not apply to
the rule, by the owner's decision (as for floating panels, #4025).
`e2e/page-surface-contrast.spec.ts` holds text to 4.5:1 and every card to the sheet and the rule, on
a light, a dark and an unpainted page in both themes at 1440 and 390 px.

**Progressive open (#3894).** `Live.snapshot()` returns once the first admitted view has
published the document; the threads, asks and presentations follow when `#publishViews` has
verified them. Until then `PageView.discussionPending` is set and those three fields are absent,
never empty, so nothing unverified reads as verified: the router shows no comment count (the
dock's Comments action carries no number), no `Needs you` entry (not `✓ Nothing waits`),
no inline question, review or reading layer, and no thread highlights. The Comments panel and the
Chat window show one quiet `Loading comments…` status instead of a list or composer. The document
frame does not move when verification arrives; the layers and the count then appear. `ThreadStore`
reports unavailable until verified, so no write can start from a pending view. `e2e/progressive-open.spec.ts`
holds the verification back through the fixture's `discussionPending` option. A page this window left
comes back with the discussion it had verified then (`KeptPage.shown`), and nothing is pending.

`use-reply-notifications.ts` owns page-local Chat/Thread/Answer presentation over admitted
Ask finals and discussion comments; `reply-notifications.ts` reuses authenticated
Yours refs and existing comment/Ask associations. The page read owner baselines
the binding's first current view after loading, including a cached snapshot;
initial and unavailable reads never replay history. The shared leaf owns FIFO budgets,
hover/focus pause, hidden-document suspension and once-only polite display.
ConversationWindow reports visible/following state and reveals stable record keys.
Chat activation opens its existing window, while Thread activation reuses the
canonical quote/anchored-window path. Visible-at-end destinations suppress arrivals.
PageMenu and native Manage/attachment owners report actual visibility to the page.
An open anchored Thread window also holds the queue so toasts cannot cover its
history or composer. All active surfaces must close before resume rechecks the
latest admitted view; retained items preserve FIFO order and are not re-announced.
Header counts, drafts, Send and recipient admission keep their current owners.

Answer uses the question layer's checked thread association. Card owners suppress replies
already in open, visible history. Activation opens and focuses the existing block. The page
supplies its rendered header's live bottom for reveal offsets and visible-record reporting.
The explicit arrival outline
uses the focus token and clears on blur or the next pointer/key interaction.
Busy clicks wait behind the existing send fence for at most five seconds. Pending
activation/reveal is cancelled on page change, withdrawal or timeout without late
scroll, focus or cue. Ordinary Chat/Comments and inline cards remain reachable if
a busy activation expires. One leaf polite region replaces the legacy announcer.
Agent replies in Chat and threads share `ConversationTurn`.
An agent reply has one look, running or finished: no driver edge, colour or word, and a
running turn shows only the chip's working state (#4111). Stable turn keys preserve focus.
Comment, Chat and reply bodies render through `MarkdownText` (#4112): `markdown.ts` parses a safe
subset into a tree (never HTML), capped at 20 000 characters, depth 3 and 4 000 nodes, and a body
over a cap stays plain paragraphs. Every scan over a body is linear (a search that found nothing from
a position is not repeated; brackets are matched once), so a body of unmatched openers cannot stall a
reader. Text leaves keep their mention chips. `classifyHref` admits `/page/<selector>` links and older short links of
this space as links; a plain click routes in the app through `shortLinkRoute` like a page link in a
page (#4091), and a modified click stays the browser's. Outside `https:` URLs stay inert words with
the URL until outside links are confirmed (#4083), and every other target stays literal text.
The data flow is owned by [Ask agent](ask-agent.md#verified-reply-treatment); the visual
rule is in [GUI style](../../../../design/gui-style.md#conversation-turn).

While recovery is required, the active Drawer presents the connection owner's existing
Reconnect action in a mark-and-word notice below its header. It owns no connection
state, probe or timer, and reconnect keeps the composer and draft mounted.

Document tabs (#7522) show in the shared bar while a page is open: on every page, also when it is the
only one (#8814), and on Work, the page list and a page that cannot open. "+" after the tabs, and
first in a phone's sheet, opens the page search with recent pages first; the chosen page gets a tab
of its own, or the one it has, and is shown. `document-search.ts`
owns the `tabs=` value and `document-tabs.tsx` its actions; the root route keeps the set across
navigations. On a wide bar the strip replaces the title and the pill keeps to its module; from 900px
down a count button comes before the title, so it never moves. Host-drawn page links use
`DocumentAnchor`, `useTabLink` or `useTabClick` for Cmd/Ctrl-click; a team tree row gives the
shared menu its `openInTab`, which keeps the menu open. Page content, search, the quick switcher and Needs you keep the
browser's own modified click.
