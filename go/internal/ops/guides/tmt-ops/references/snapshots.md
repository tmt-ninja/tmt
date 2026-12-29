# Saved workspace snapshots

Read when you save, list, restore or delete a saved workspace snapshot.

## Saved workspace snapshots

### Restore the team

Choose **Restore team…** even if this host has no snapshots. Press Enter
to return members to their original hosts, or select an available destination.
Core lists unavailable hosts with a reason. Herdr is supported in place only
until moves to Herdr are tested.

Review who would start and where, who is already running, who needs attention
and how many plain windows are planned. Nothing starts until you confirm.
If the plan changes, nothing starts and you get a new preview to review.
Esc drops a pending preview. If the plan cannot be read, choose Try again or Back.
Closing the form leaves a submitted restore running. Reopen Snapshots to see
the results and any next steps. Check Agents before retrying an unknown outcome.

### Open one snapshot

The local list supports tmux and the built-in host. Core decides which store
answers: inside tmux, the original socket's captures; on the built-in host or in a
plain terminal, the built-in members. When the built-in store is empty but tmux
snapshots exist, the list says so and names the `--socket` command; Ops never
switches stores. The list reads Core's Latest capture and named saves for that
store. Selecting or opening a preview is read-only. The dialog keys are those of Add agent
above; Backspace never steps back.

A built-in preview lists each member, its folder and the planned action.
Resume is the default. Choose New conversation to start eligible members
fresh, including those with stale or missing conversation history. Running
and ended members are left alone. Core starts members one at a time through
`tmt resume`. The result lists each outcome and any retry command.

A tmux preview includes capture time, digest, topology, pane directories and
literal recorded argv. Long details are scrollable and paged. Displayed text
never becomes a command.
Save latest capture copies the published capture under an explicit name; it does
not capture the current layout. Delete removes only a confirmed named save.

On tmux, restore defaults to Layout only. Full mode can request eligible agent resume and
recorded TMT command startup. Existing sessions are skipped.

Review shows the host or socket, snapshot, digest and mode. Confirm submits
that selection once using Core's digest guard. A changed or missing snapshot
requires fresh review. Enlarge the terminal when the exact target and
Cancel/Confirm cannot fit readably.

The result preserves session/window/pane mappings and each startup outcome.
Startup requested does not prove a conversation resumed. Partial or Unknown
results retain their explanation; created resources remain, with no automatic
retry or rollback. Closing retains submitted work and its result. Inspect the
built-in members or original tmux resources before deciding a further action. An open
snapshot view, pending command or retained Unknown result defers board reload.

Old squad tabs, Left/Right tab navigation, tab reorder/pick/hide, factory views and
custom pane geometry do not select a legacy UI. The board reports located
migration notices and preserves authored TOML. `--tabs` is refused. Launch with
`tmt ops ui --squad product` or repeat the option, for example
`tmt ops ui --squad product --squad infra`, to show only those squads for this
session, opening Agents on the first named squad. Scope overrides saved hides,
excludes Common pool, and appears as a chip at the right end of the
`1 Agents  2 Activity` tab strip: `Scope: product +1 ×`, or `Scope: 2 squads ×`
when a whole name does not fit.
Click × or press Escape outside an editor, search or overlay to clear it;
explicit bindings win. Duplicate room IDs collapse and an unknown
or retired name fails before terminal admission with active valid squad names. `all` is an ordinary
squad name. Neither scope nor session reveal changes the saved hidden list;
in-place reload carries both, including a cleared scope. Noninteractive `ui`
reuses the existing listing documents: one unique requested squad gives its
single document, several give `{squads:[...],you}`. Independent `ls --tab`
projections remain available.
See [the migration table](https://github.com/tmt-ninja/tmt/blob/main/extensions/tmt-ops/docs/ui-migration.md) for old-to-new controls.

Ordinary canvas, content and chrome inherit the terminal background. The board
uses shared TMT tokens: `text` for shown tab names, primary counts and
partial/unavailable explanations, `muted` for context and key hints, and `dim`
for separators and incidental metadata. HOME summary state glyphs keep their
semantic roles; their words and counts use `text`. Selection uses the theme's
background and readable text, with words and marks independent of colour. A terminal without a selection
background uses reverse video, including `NO_COLOR`. On a real selection
background the final word policy uses readable `text`, while semantic marks
retain their colors. User theme and tab-color overrides still apply. Colors
reinforce words and marks; never infer state from color alone. The CLI theme is `theme.base` in the global `config.json`;
`tmt config show` shows its value and file. Board themes layer that resolved
theme, then `[board.theme]`, then `[squad.<name>.theme]` in `ops.toml`.
`auto` works in both `ops.toml` theme layers and both picker scopes; the global
`config.json` theme rejects it. Use `tmt ops sq theme set auto` for all boards.

`tmt ops sq theme ls` (or bare `tmt ops sq theme`) lists built-in bases, marking the
current base and its source: `default`, `cli`, `board`, `squad` or `detected`.
`auto` is first and is the board default when no layer sets a base. It chooses
`tmt` or `tmt-light` from COLORFGBG, then an OSC 11 query only when opening an
interactive colored board, with a 100 ms limit and dark fallback. Concrete
configured bases win. Startup keys received during the query are discarded;
late replies never become board actions. Lists never query: without COLORFGBG,
`auto` says “matches the terminal when the board opens”, with JSON
`resolvedBase: null`; a measured result says `auto (tmt-light)` or `auto (tmt)`
and `detected`, retaining its configuration layer in `baseSource`. Add
`--squad <name>` to inspect that squad. These choices affect the board only;
CLI colors stay unchanged.

```sh
tmt ops sq theme set auto                      # match the terminal on all boards
tmt ops sq theme set tmt-light                 # all boards
tmt ops sq theme set mono --squad product      # this squad
tmt ops sq theme rm --squad product            # remove only its base override
```

Set and remove keep token overrides and the rest of the user's TOML. They
refuse if the file changed since it was read. On the board, press `,` and choose
**Theme** to open the picker (`theme` is also a bindable action, with no default key). Arrow keys or j/k preview in
memory; ←→ switch all-boards/this-squad scope, Enter saves, and Esc cancels and restores the
saved look (nothing is kept for a reopen; Tab does nothing).
Common pool offers all-boards scope only. A squad's own base still wins
over an all-boards preview; the picker names that masking setting. A failed
save stays open with a notice; cancel and reopen to read a changed file.
Agents change the user's appearance only when the user requests it.

The selected agent's conversation header shows its name, state, observed presence,
runtime/model, supplied Digest labels, timer observations and resolved link when
available. Missing observations stay unavailable. Read the independent `sq ls`
JSON or `sq status` for full custom fields and domain metadata; those CLI fields
do not create a second detail grid or notebook pane.

The response region shows the selected agent's latest available response as safe
Markdown. Scrolling, copying and source selection send and acknowledge nothing.
A response that is unavailable or still loading is labelled; a withdrawal is not
a recipient reply or approval and does not clear manual pending/state. The shell
owns global attention; selected-target context never substitutes a guessed
recipient for a hidden, removed or unknown target.

Conversation Markdown includes filled, wrapped code blocks, muted quote gutters
and boxed tables (literal source when the grid is too wide). Links and member
references use underlined text; GitHub issue URLs shorten to `owner/repo#N`.
Conversation bodies always render in full; the pane scrolls.

Clicking a link label, a bare `http(s)` address in the text (in the conversation, a
notice, a field or an Agents row, where it also highlights under the pointer), or
pressing Enter on a keyboard-focused link opens a small popover under it. It names the address up to its
host first, because a label can differ from its target, then offers Open, Copy and
Show full (`o`, `y`, `f`). Copy puts the whole address on the clipboard; Show full
lists every character, wrapped. Only `http`, `https` and `mailto` open; any other
scheme stays plain text. Open runs the board's opener: the `opener` row of the Ops
settings (a JSON argv such as `["firefox","--new-tab","{url}"]`; `{url}` is replaced by
the address as one argument, never through a shell, and an opener without `{url}` gets
the address appended), else `open` on macOS, `wslview` (or `cmd.exe /c start`) under
WSL, `xdg-open` with a graphical session. Over SSH there is none unless `opener` is
set: Open shows "no browser here" and Copy stays. A failure to start it is reported in
the status line.

A terminal that supports OSC 8 hyperlinks also makes an `http(s)` label itself clickable
(its own modifier-click, usually Cmd or Ctrl); the popover, Enter and selection stay as
above. The board turns them on only on a positive signal: iTerm2, WezTerm, Ghostty, VS
Code, kitty, Windows Terminal, Konsole, VTE 0.50+, foot or Alacritty, and inside tmux only
3.4+ whose client reports the `hyperlinks` feature. `FORCE_HYPERLINK=1` forces them on and
`FORCE_HYPERLINK=0` off; there is no setting. A `mailto:` address, any other scheme or an
address with control characters is written as plain text without the escape.

Default Enter focuses Talk for the selected agent through the shared conversation
composer; clicking it also focuses. The composer stays visible while idle and
after Send. Factory `t` is unassigned; compatible explicit bindings retain their
meaning. Writing requires a sender (the user). Common pool supports Talk without
inventing
a squad; notes and manual squad status require a real membership.
On a selected workspace member, `y` copies `{name}: {task} ({state})`, and `a`
opens a note to its observed squad lead with the member named, even when a request
is pending. Both actions follow the selection while the conversation is focused.
A missing lead or Common pool membership shows a notice instead of opening a
composer to another recipient. Authored bindings retain precedence.
Press `!` or `！` outside editors and typing terminals to open Run command. Tab chooses
the directory. Up and Down recall commands and return to the current draft.
Esc hides a running command and Ctrl-C requests Stop. Press `c` or click Copy
output to copy the captured text. Keep retains the result under Local or
the confirmed member. On a kept row, Enter opens output, `r` confirms a rerun,
`s` opens a shell in its directory, `m` moves the row, and `x` removes it.

In Talk, submit `!command` or `！command` to run it in the member's verified
directory and send the result to that member automatically. Use `!!` or `！！`
to keep the result private. Refusals keep the draft. On a private result,
`s` sends the command, status and up to the last 200 captured output lines
to the original member. Clicked commands also start private.
Use ↑↓, PgUp/PgDn, Home/End or the wheel over the output to scroll. End resumes
the live tail while a run is active. In the result, `K` keeps it when available,
`r` reruns immediately, `e` edits the next run, and Esc closes. A typing terminal
receives these characters literally.
`reply` focuses the same member message composer; Core settles questions after
direct delivery as described below. Notes retain the actual lead or explicit member
recipient, with the recipient and source rechecked at submission. Esc returns to
the list with the message draft kept; empty input sends nothing.
Every workspace message input completes acquired agent and squad references with
the shared fuzzy matcher. Matching characters are bold; accepting a reference
inserts text only and never changes the recipient. Pages are not candidates.
Member Rename defaults to `r` in the Agents list only;
its reviewed UUID and exact current name must still match before Core changes the name.

Choose **Update status** from the selected lead or member's Actions menu. The
dialog shows exact raw manual `pending` and `state` values separately from
**Requires a reply**. Up/down selects a field or action; Enter toggles **Clear
pending** or **Replace state**. Type the explicit replacement on its row and a
reason on **Reason**, then choose **Apply and notify**. Neither change is
preselected. Clearing pending never infers a new state. PgUp/PgDn scroll long
previews; old/new values stack at narrow widths. The status form leaves the
member's message draft intact; Esc cancels.

Every selected field participates in the atomic apply with its exact raw value
expectation, including locally unchanged selections. The previewed identity UUID,
room, namespace and metadata keys remain fixed. Only actual changes are announced.
A conflict changes nothing,
refreshes the preview, clears field choices and requires another explicit submit. Legacy empty or invalid
metadata refuses with an unsupported-value notice. An unknown apply outcome sends
no notification and cannot be replayed from the form: inspect current metadata
before reopening. Confirmed updates queue an attributed announcement to that UUID;
it does not require a reply or prove delivery. If acceptance is unsettled,
**Retry notification only** is available. Press Enter to try again. The
retry retains the same operation and message and never repeats the metadata update.

**Message member** opens the member's message composer. A person's message goes
directly to the agent's pane when Core reports that it can take direct input;
there is no Ops preamble. Core settles the oldest open request from that agent
only after delivery. Missing capture hooks do not prevent a direct send.
An unavailable capability or sender uses a request instead; the composer names
that fallback. A refusal retains the draft. Uncertain acceptance
never triggers a resend. Status changes remain separate and acknowledge nothing. Open **Update status**
from the row's Actions menu (or an authored `update-status` binding); the form
reuses the existing preview, permission and conflict checks.

Captured answers appear under their message as `turn output`, never a reply. When you
send more messages while the agent is still working on the first, one turn answers them
all and Core binds it to the first only: the board paints those messages as one block under
one `you → <agent>` header, with one status line and the turn's answer after the last
message. A failed send stays in place with its own error and ends the block; a send typed
after the turn settled starts a new block.
Delivery lines use Core's `messageState.reason.text` verbatim, beside a mark from
Core's state and its supplied countdown; activity and capture
state never replace that wording. Older Core or an unavailable observation keeps
the existing local status line. A bound capture may run beyond ten minutes.
`No turn output was captured for this message.` reports Core's
`no_answer` outcome, without sending again. Truncated output is marked. These
messages and captures survive restart through Core request history.

An authored `view-reply` binding opens the selected agent's response.
Press `a` to quote the whole response, or use Shift with the arrow keys to
select a passage first. Ctrl+A selects all. A squad quote opens a note to
the lead. A Common pool quote opens Talk with the same member. At send
time, a changed source or selected range leaves the draft unsent.

Use `annotate lead` or `annotate member` bindings to open a separate note.
The dialog names the recipient and the member the note concerns. Enter
sends the note, Shift+Enter adds a line and Esc cancels. The member's
Talk draft stays separate.

Inside the active message editor, Enter sends and Esc returns to the list with
text kept. The member composer never copies the lead or cycles modes with Tab;
use the explicit Note to lead action for a lead note. Its placeholder names the
member receiving the message.
Narrow or low windows retain an editor row and explain the compact placement in
its title. After Send, the composer stays ready for the next message. The sent
turn appears below the retained response, followed by its delivery label and
independent acquired agent state, then an exactly correlated reply. Follow is on.
Delivery labels report `sending`, `delivered` (written to the pane), `queued`
(in the inbox), `offline · queued`, `held · digest`, or `unknown · do not resend`.
Delivered does not mean the agent saw or read it. Unknown acquired state or stale
observations never become idle by inference. Acceptance clears only the submitted
draft, including an uncertain delivery or an error carrying a retained request;
the board never resends automatically. A refusal without a request keeps the
submitted draft without overwriting newer edits. Opening, cancelling, empty input
or an unavailable member sends nothing and retains the draft.
