# Browser pages

The Remote-owned pairing HTML inlines `assets/pair.js` as its first synchronous script under
an exact CSP hash. It captures/erases the fragment before any script import or subresource;
`no-referrer` and `no-store` remain. `Pages` exposes only the public current descriptor through
`/sdk/pair-offer`. [Pairing](../../../../contracts/remote-channel-v1.md#pairing) owns the manual
ceremony, native `#auto=CODE` first-use flow, cancellation proof and local-process boundary.
The automatic flow labels its page “Connect this browser”, hides the pairing eyebrow and uses
“Not connected” for its blocked state; manual pairing retains its own wording.
The automatic form is hidden before paint; the SDK either reuses/cancels with the stored device
or enrolls exactly the read-only default, then replaces the same tab with its validated target.
No code enters logs, requests, ordinary output or continuation links. Used/cancelled/expired
codes show a plain refusal and a machine-side reopen command. Storage and unconfirmed
reopen failures retain the saved pairing, with no pair-again instruction or silent enrollment.
Only a genuinely absent or verified revoked/expired pairing permits enrollment. Commands use code styling and stay unbroken within the pairing status.
A same-document fragment change restarts capture/erasure and cancels the previous page attempt. Browser fixtures cover erasure before SDK loading, first enrollment,
returning-browser cancellation, another profile's replay refusal and code-free Back/Forward.

The form is served hidden. Manual pairing shows it once, when no earlier pairing exists and the
descriptor and submit listener are ready, so typing never loses its focus or letters.
Its keyboard flow keeps the named comparison region, explicit word confirmation, retained key,
non-stolen focus and Return to Remote behavior. Failed setup never enables enrollment. Existing
manual/foreign-origin/expiry/proof controls remain.

`go/internal/adapters/remote/door/pages.go` embeds the door assets with
`go:embed`. It joins the shared `static.css`, `shell-current-menu.css` and
`busy-steps.css` with Remote's `pages.css` and `tmt-settings.css`, in that order.
`pages_test.go` compares embedded bytes with the browser UI and Remote
sources and checks served bytes, content types and policy. Neither the Go
build nor installed serving runs Node or a generator. The shared package owns
browser roles, fonts/header tokens and Header/Notice/Field/Action presentation;
Remote defines host metrics, viewport layout, safe-area offsets and one window
scrollbar. Regeneration and drift checks belong to the
[shared package](../../../../design/browser-ui/README.md). Remote has no copied palette or shadow styling. Host pages use 14px body text,
controls at least 36px on desktop and 44px on narrow/touch screens, with flat, unframed states. Static hosts use the shared mark's SVG from the
leaf’s static-host contract, pinned by Remote-owned literal
tests. The door neither reads the leaf’s React source nor fetches the mark at runtime.

Static markup uses shared class/slot and native accessibility contracts.
`browser.ts` supplies explicit notice tones and visible state words; decorative marks
never establish access. Browser cases compare computed presentation with current browser
tokens at 1440/390 light/dark and 320 fit, retaining keyboard focus and disabled/loading
states. Standalone notice pages retain their identifying `h1` above the state `h2`. App routes instead put their single `h1` in the shared top bar; loading and unavailable states retain that route identity. Document titles and shell menu/back navigation remain with the shell owner.

The SPA root installs shared top-bar bindings before route adoption. Remote-owned routes put
their single h1 in the bar's left title slot, with module/name/section segments; the shared leaf
hides prefixes and truncates the last segment on phones. TMT Settings updates that title for each
section, including loading and unavailable states. Content keeps its one-line subtitle
and page actions, without a duplicate heading or hero sentence. The shell retains document titles,
Back navigation and common controls; the GUI-owned leaf controls their order. The leaf owns the single trusted Command/Ctrl+K listener; Remote owns the
confined module prefetch, registry and pending-open lifetime. Navigation is unavailable until the
live composed shell describes its admitted modules and sections. A capability-gated
extra shares its extension mount and cache lifetime; extension-wide counts and
the Colab loader use only the primary description. Unconfirmed session counts stay
unconfirmed, rather than using a device count. Search uses Colab's `mountSearchSession` entry;
Colab owns transport admission, the dialog and focus return. Prefetch imports code only after a
live description admits the entry; an unpaired page acquires no extra session or read. Route or
verified Session replacement disposes search and provider registrations, and a late import cannot
open an old route. Root search navigation reuses the management model's existing hold reason for
unsent names and unconfirmed operations. `Search TMT…` names no adapter that has not shipped.
After disposal, a persisted document restoration reloads through the normal entry, preserving
the stored pairing rather than keeping ended sessions or asking to pair again.

## Browser entry

The human serve link names `/`; protocol readiness/status/SDK addresses retain `/r/<prefix>`.
Home and TMT settings follow the [public route contract](../../../../contracts/remote-channel-v1.md#public-browser-routes); they expose only navigation, no state or authority.
`Pages` serves the global list at `/remote/` and the current-door Overview at `/remote/overview` and same-origin `/sdk/landing.js` bootstrap under the existing
CSP/no-store/Host/Origin boundary. `browser.ts` validates local pairing before network, then checks
once on page open through descriptor, verified Session and scope-free `capabilities` observation.
Manual Check again reuses the current Session. An expired Session is silently reopened once
within the manual check; an ended capabilities response is not a pairing refusal. No polling,
inventory, work or grant repair occurs.
Missing/unreadable storage sends nothing. Seven explicit icon-and-text states distinguish local
pairing, checking, connected, different machine, signed refusal and unconfirmed access. Generic
Connected uses no invented friendly name. Technical evidence and local-time checked time stay in
native Details; command Copy actions report denial honestly and leave selectable text.

Only signed refusal supports Not accepted. Its body names pairing removal/expiry only for verified
revoked/expired authority; a session-ended/evicted body offers Check again without claiming pairing
loss. Opaque404 remains unconfirmed even after a
descriptor-only recheck, never another admission. Page-lifetime/signing fences prevent new
requests after departure; per-check fences prevent late painting. A valid stored pairing short-circuits manual enrollment, leaves its offer open and continues
to `/remote/overview`; unreadable/unconfirmed state never enrolls silently. Pair success still links back
to `/remote/overview`, with unchanged fragment erasure, terminal confirmation and disabled-until-ready controls.

The native CLI regression fetches the printed human URL as HTML and verifies protocol-base
refusal with zero request-triggered core calls. Existing Chromium owners cover exact pairing,
entry states, keyboard activation, storage/transport/pin errors, refusal, token metrics and
1440/390 light/dark captures plus a 320-pixel fit check. The SDK fixture covers complete stored-record guards
and page replacement; actual browser/terminal fixtures remain the user-flow evidence owner.

The Remote rail keeps **My Remotes**, this machine's **People** and **My devices**, and a final
**Remote settings** row in the shared settings slot. One `registryView` projection feeds its
known registry total and existing recovery group command; absent member/device counts stay unknown. The rail does
not enumerate a second remote list. This machine is first, explicitly marked, including when
no public reference has been saved. Each row shows its backend, mark plus connection word,
and the viewer role from the existing confirmed readable management observation: a designated
settings browser is Admin; a readable non-designated pairing is Member (M1 browser grants are
users). Unreadable or unconfirmed access is Role unknown. This display grants no authority.
Foreign entries show `◌ Not checked` and are never probed. Current access reuses the page's
existing observation and grants no additional authority. Remember a Remote opens the address
dialog. Row titles open their Remote; the shared overflow menu owns Rename and destructive
Forget, while passive chips show role and this-machine context. Add, rename, browser-local
Forget and confirmed collision-aware import follow the
[browser registry contract](../../../../contracts/remote-channel-v1.md#browser-remote-registry).
Forget states that access is unchanged and offers Undo, which re-adds only the public reference
through the same collision/CAS checks. Handoff fragments are erased before admission. Registry
changes touch only `remotes-v1`; the device record and non-extractable handle remain unchanged.
Foreign Open
never retargets an existing client. Settings blocks it during a request, unknown original outcome
or unsent device name; the original reason and recovery remain on that page. The list and rail
reuse shipped browser-ui roles/icons; Remote owns only their page composition. No optional
signed catalog/default read or client factory is shipped.

## The one web app and public entries

Every app route (`/`, `/settings`, `/remote/` and its current-door tabs, `/digest`, `/page/…`)
is the static `assets/shell.html`; `shell-app.ts` routes inside it, adopting each page's markup
from `assets/*.html` and loading Colab's module from the composed shell's `entry`. The pairing
page stays its own document and mounts the rail only.
Remote’s `remote-routes.ts` is the one browser route/menu declaration. My Remotes is the global
origin-local list; its Open enters the selected door’s Overview. One current-door frame owns the
Overview, People, My devices and Settings tabs, with no Remote ID in
the path. The native page allowlist mirrors that explicit set, and old machine/devices/connect
paths have no shims. The [public route contract](../../../../contracts/remote-channel-v1.md#public-browser-routes)
owns the exact paths. Rail children stay fixed across connection and route changes.
`remote-app.ts` keeps both markup models and persistent tab panels mounted, moving the same form
nodes instead of cloning or remounting their draft/original-outcome owners. Tabs use the shipped
static roles, roving focus, keyboard selection and disposable resize visibility. A registry
observation subscription supplies role and clears it on access loss; no second source or authority
is created. The verified landing Session initializes management once; unavailable management
initializes read-only without another discovery. Manual connection rechecks do not trigger an
extra management admission; later management reads retain their bounded identity-checked recovery.
Unknown access has its own text. The existing composed-shell observation supplies Needs-you counts.
A document-level registry modal remains visible from every tab and is removed on route abort;
late validation cannot write or reopen it.
The door redirects old `/colab` and `/p/<id>` addresses directly into `/page/` under the public route contract.
Remote forwards only `/read/<id>` in place to Colab's public mount socket, with the
Remote-computed `tmt-mount` header.
For that entry it owns no Colab catalog, capability or CSP; no cookie/session lookup occurs.
The [contract](../../../../contracts/remote-channel-v1.md#transport-binding-loopback-http)
owns grammar, admission and reply policy. Real-door tests pin exact extension paths,
header isolation, generic unavailable refusals and unchanged SDK mapping. Browser seam
fixtures assert one redirect for old page links, no redirect for reader entries and fragment secrecy.
Colab's integrated app-routing acceptance remains Colab-owned.

## Owner reads in the app

`owner-reads.ts` is the one client for the [owner browser reads](../../../../contracts/remote-channel-v1.md#owner-browser-reads):
`ownerRead(name, signal)` reads `<mount>/x/-/<name>` (the mount from the shell's `shellAddress`)
and checks the versioned envelope, so a page gets `ok` with the payload, `unavailable` with a
contract reason (an unknown one is `unknown`), `no-session` (no owner mount, or no pairing to open
one) or `unreachable` (no read, no network). The door's generic 404 means its owner session ended,
as on a door restart: the read reopens it from the browser's pairing once and reads again. Reads
that meet the same restart, such as Digest's digest and limits, share that one reopen; it stops
only when every waiting read's signal aborted. `whileVisible(intervalMs, signal, tick)` refreshes only while the route is mounted and
the document visible, at once on showing again, doubling the wait after each failed read up to
eight times. Digest uses this client. `test/owner-reads.test.ts` checks the shared owner-read contract.

## Settings page

The current-door management tabs use the same embedded shared CSS, Header/Notice/Field/Action classes and
Remote host metrics; its additional stylesheet owns settings layout and static listbox geometry.
Normal settings use thin section rules, a desktop summary/control grid and a single-column
narrow layout. Each setting keeps its unchanged hint and original-result feedback beside its
Save action; loading triggers show no invented default value.
Button-triggered, named listboxes use native top-layer popovers with shared static menu CSS:
arrow/Home/End/typeahead navigation, Enter/Space choice, Escape/Tab dismissal and trigger focus
return. Choice changes stay local until Save. Discard restores the latest read for one setting,
including an unset limit, without writing. Refresh updates untouched choices and preserves drafts, including edits made while a save is in flight.
A save confirmation names the value in the original receipt, even if the draft or the latest read differs.
The display-only unset Default stays disabled. The number field appears only for Custom.
It compares decimal text without rounding and explains invalid or oversized values inline before Save.
The [settings-page contract](../../../../contracts/remote-channel-v1.md#remote-settings-page) owns second-press
consequences, draft retention and navigation guards. `settings-controls` supplies presentation;
no operation ID exists before a deliberate confirmation against the admitted target.
The existing page and CSP owners remain unchanged. Remote's `management-page` owns admitted values,
frozen intent/outcome and separate current-access state; `settings-controls` owns the two static
listboxes, while `settings-page` binds forms and inline consequences without
resetting unsent text after a failure or refresh. Refresh retains the current device page
and updates untouched names. **Restore name** replaces a draft with the latest name read
for that device, returns focus to the field and sends no rename. An unsent name blocks
pagination and receives focus until saved or restored. Only the current page of forms is retained. The separately generated
`settings-v1.js` imports the single served public SDK, without another key/channel owner.
Generated modules must pass rebuild byte equality. The owning
[management protocol](../../../../contracts/remote-channel-v1.md#remote-settings-page)
defines the unlimited default/source, capacity, durable last use and atomic remove-others behavior.
Settings combines opening/session controls, Name in this browser (catalog-only CAS), and the honestly labelled current browser/device name. Remote-wide and person names have no new setter. My devices filters the same admitted page to this browser; a missing row is reported, never inferred. One state-aware pairing guidance owner replaces the repeated status/Connect blocks. Only the locally designated browser may remove devices; read-only pages show its exact designation
command. Removed rows disappear without deleting revocation tombstones.

People, Settings and My devices draw only their checking line until access is first read. The rest
is laid out once, in place, so no role needs reserved room; a later Refresh hides nothing.

The existing Chromium pairing fixture also exercises the actual settings page: designated/
read-only values, exact custom cap/off/default source, role removal, retained drafts/caret,
explicit sending-scope enable/disable, lost self-change acknowledgments, original-only recovery,
no resend and process cleanup. Sending controls preserve device-name drafts and other grant policy.
The single frozen original projects into one pre-mounted empty polite status slot beside its setting
or device actions; an absent row falls back above the forms. Recovery stays beside the unknown
result and reads only that original once. Its row omits a duplicate disabled reason; other rows
say “Another change is still unconfirmed. Check its original result first.” Original IDs appear only for
unknown or refused outcomes. Capacity uses “Browser change limit reached. Use the local CLI; do not
retry or reset storage.” Unchanged settings Saves stay disabled with an associated
no-change hint;
draft comparison retains unset/default provenance, and submit-time guards allocate no operation.

A >25-device scenario covers later-page drafts through refresh, another committed effect,
original-receipt recovery and guarded first/next navigation.
Use `TMT_REMOTE_CAPTURE_DIR` for light/dark 1440/390 settings captures; 320 fit is asserted.
Captures include loading/read-only/disabled reasons, drafts/focus, outcome/recovery and self-change
states at 1440/390 light/dark and 320 fit. Refresh restores its initiating keyboard control
only when the person has not moved elsewhere. Device forms and action names use the admitted
device name, never an unsent draft. The capture index records the served state and provenance.

Unchanged access projections do not repaint on unrelated draft input. Short polite slots
announce only changed settled states. Presentation equality never suppresses signed reads
or authority checks.

## TMT Settings General

General uses `commandCopy(text)` to show a terminal reference, a Copy button and inline
success or manual-copy feedback. It never executes the command.

General uses the shared shell module menu and page inset. Its appearance previews keep the existing
browser-only System/Light/Dark theme owner and keyboard choice. General follows the active root theme
when the shell menu changes it. A choice that applied but could not be stored has a page-only notice.
Core's settings come from the owner read `config`: one search, then one card per group in the
catalog's order and words, the same as on the Ops board. `src/tmt-settings-core.ts` knows no
setting by name; Core owns the titles, limits, defaults and commands. A row opens on its default,
when a change takes effect and the command that changes it. Only the chosen owner browser gets
controls, for the keys Remote's closed list names (`src/core-settings.ts`, the contract's Core settings
section); every other browser sees the values and who may change them. The same read says which keys
this browser may change, so opening the page spends none of the device's signed calls; the first change
opens the Session. A change is saved at once, its
row says so in a place that is always there, and no other row moves. A stale or refused change shows
the present value and the reason; a lost answer is read again, never sent again. The Advanced group is folded; a search
looks into it. An invalid stored value is named beside the default in use. When the read fails, a
notice says why, and its copy box holds the command that the reason names, if any. No default or sample stands in for a machine value, and
injected samples stay labelled. The route signal still fences late reads.
The module card links to Modules without a source read. A rejected source read keeps browser
appearance, navigation and terminal guidance usable, with a read failure and no machine values.

## TMT Settings Identities

Identities uses the shared Settings shell menu and inset, with a terminal-reference notice and
read-only inventory. Only source-supplied rows produce the Name/Lifetime/Provider/Presence table
and local selected detail. Rows retain live-first then name order; saved/temporary lifetime is
separate from active/offline presence. Codex and Claude use their product labels; a missing
provider says Not reported. The public table selection frame and aria-current mark the chosen
row; selecting it adds no read, mutation, route or persistence. Long names wrap and the detail
stacks below the table on phone. Without inventory the page says unavailable or empty, preserves
specific refusal text, and names tmt ls with the shared nonexecuting Copy. Injected samples remain
labelled in the notice and inventory; the duplicated sample line is hidden on this section.
Source failure and route-disposal fences remain with the existing page/source owner. A source-read
inventory is a neutral read-only note; only a missing read or refusal is the amber warning, and the
name button's inset focus frame has padding around the name.

## TMT Settings Modules

Modules uses the same shell menu and inset: a subtitle, a read-only note with `tmt extension ls` and the
shared nonexecuting Copy, and one card of module records (glyph tile, name, one line of product copy,
an Installed or Not installed state with its mark, the channel and version in mono). The page keeps
one static map of copy for the product's own modules (`tmt-settings-copy.ts`); another module shows
no line. An installed module gets a Settings action only from the composed shell's description of it,
which can arrive after the read and repaints the card; an uninstalled one never has an action. The
Remote card and its link appear only for an installed, described Remote. Without a browser read the
page shows the amber notice and the command and no record, version or channel. A separate navigation
area links only to settings routes described by the shell, without inferring installation. Sample injection stays
labelled "Sample installed modules". No install, update or read is added by this page.

## TMT Settings Drivers & hooks

Drivers & hooks takes the same inset and shell menu: a subtitle, a note, two nonexecuting Copy commands
(`tmt driver ls` and `tmt setup --status`), a Host drivers card, an Agent hooks card and a card that
says what each role is. A driver is its name, the product's line for herdr (the one map in
`tmt-settings-copy.ts`; another name shows no line), an Approved state and the version in mono; a
driver that no longer runs as approved shows its reason in the waiting tone instead of Approved. A hook
is its provider, whether usage collection is on, and a Set up state. Without a browser read the page
shows the amber notice, the commands and the roles card and no record, version or state; sample
injection is labelled "Sample data". The page installs, approves and removes nothing.

## Digest presentation

`digest-page` combines per-seat activity with Token usage through its Stacked/Lines and Absolute/Share
views, reusing the same reported buckets and palette. Missing observations break lines rather than
becoming zero. A browser-local Name/Usage view preference sorts the seat table and both axes of the
full-width Messages heatmap. Invalid or unreadable stored preferences initially fall back to Usage;
later choices remain active for the mounted page even when persistence fails. Storage holds no report data.
Messages retains all observed participants, quiet zeros and diagonal, and a focusable internal scroller
for large teams. Its owner-local table uses existing accent/text tokens for the sequential tint.
Token areas use the leaf's pastel seat palette and monotone interpolation; sampled values and
incomplete-bucket notes remain unchanged. `digest-page` derives the allowance cards, combined token chart and seat legend,
Messages heatmap and coverage/method footer from `DigestSource`. Allowance uses a fixed
`digest/7d` owner read independently of the selected usage range (the 7d selection shares that
read); `limits` supplies history. Each mounted source reuses that one allowance result
across range switches (including in-flight reads). A switch reads only its selected usage
report; 7d reuses the weekly report itself. The minute refresh obtains a fresh allowance
result. There is no global cache. Limit titles come only from the explicit source `provider`,
never seat model families. Active weekly windows group by provider, duration and reset; the
newest observation reported by a current seat leads each provider, with other windows folded
and labeled by reset, reporter seats and observation age. Histories match that exact window.
A provider with two or more accounts (Core's optional `account {key,label}`, #5274) gets one card per
account, titled such as `Claude · work` (today Core names accounts only for Claude, from its allowance
source), and the windows that name none are `unknown account`; one
account, or none, is one card as before. The key only groups and is never shown, the label is plain
text, and a window or history entry with a malformed account is dropped, never folded into another's.
A provider card requires an observed window; no observations produce one section-level empty
state, and a failed allowance read remains unavailable. A Claude window is shown like any other. Provider history and method
stay disclosures. Provider cards use a horizontal snap carousel with equal heights, a next-card peek
on phones and previous/next controls when it overflows. The page owns range, chart style, scale,
seat order, expanded legend and disclosure state; changed
reports restore open disclosures and summary focus, while unchanged reads retain the existing
DOM and scroll position. Failed refreshes retain the last good report for that range; an
unavailable newly selected range does not display the preceding range's observations. The
route signal owns refresh cleanup. The page uses existing owner reads and does not change allowance accounting or persistence.

Provider usage is a separate numeric table from the selected usage report's `usage.providers`,
with tokens as the primary columns and order. It lists any driver with recorded usage even
without allowance windows; empty drivers are hidden. The additive projection is passed through
Remote's Digest read unchanged, after version/range validation. The browser admits bounded,
safe numeric provider rows and treats absent/malformed projections as unavailable, never empty.
Digest owns the **Input cost estimate (list price)** and its null reasons; the browser only
formats its micro-dollars and displays the table version. Unknown driver ids are plain text,
partial evidence remains marked, and unpriced usage stays visible. The shared table's focusable
horizontal scroller contains wide rows; its compact pattern moves cost and coverage beneath
each provider on phones while retaining the primary token columns.
