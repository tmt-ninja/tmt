# Member links and conversations

Read when you pick agents in a message or read, write or edit messages in a board conversation.

## Member links

Type `@` or `tmt/` at a word start in a message to pick an agent: the picker lists agents with their squad
and state, and Tab or Enter inserts `tmt/<name>` (an `@name` reads as a file reference
to Claude Code). The draft keeps the chosen agent, so a rename before sending still
names it; the sent text is plain `tmt/<name>`. An uncompleted `@x` stays literal,
and `foo@bar` does not open the picker. `#tmt:<canonical-name>`,
`#tmt:<identity-UUID>` and `@name` in older text still refer to a member. Known
references display as an underlined link; unknown references stay literal; a `tmt/`
inside a path or address is not a reference. Links do not broadcast or change the message recipient.
Conversation responses, outgoing messages, inactive composer previews and Recent
exchange previews use the same acquired identity inventory. Copy and annotation
keep the original markup and exact source.

In a message to an agent, type `/` at the start of a word to choose one of that recipient's
reported skills. The menu filters names and descriptions; Enter or Tab inserts `/name`. On
send, a chosen skill uses that agent's invocation syntax. Text you typed without choosing,
including paths and a query dismissed with Esc, stays literal; editing a chosen name removes
its special meaning. Plain programs do not show the skills menu.

Click a link, or use left/right in the conversation's read focus and press Enter,
to open its adjacent menu. The first arrow selects the first visible mention. Tab
and BackTab keep switching panes; authored bindings take precedence. `z` uses that
member's configured host action; unavailable bindings explain why it is disabled. Enter shows the member in Agents,
expanding its squad and keeping the current draft. This explicit navigation clears
session search/scope and reveals hidden squads without changing shared preferences.
Esc or a click outside closes the menu. The menu flips above a mention near the
bottom edge and never covers it. NO_COLOR keeps the underline.

An agent's inline code or a closed fence starting with `! ` or `！ ` is a command mention.
A closed `sh`, `bash`, `shell` or `zsh` fence uses its whole body. A closed `console`
or `shell-session` fence uses each `$ ` prompt line separately and ignores output.
An explicit leading marker takes precedence over the fence label.

In Talk, click a command and choose **Run in chat**, or click **▶ Run** on a
shell block. The command runs in the member's verified directory. Review a
clipped script in the conversation before running it. The result stays private
until you choose Send. Copy output copies the captured text without the card.
The command menu also offers Copy command and Show full.

## Conversation and message editing

Talk also lists messages from other agents and from a sender without an identity,
such as `tmt talk` in a plain shell, while they wait for delivery: the newest 20, with a
count of the older ones.

The workspace shows the selected agent's conversation in its Auto/Side/Stack
placement. All sections share response, reading position and composer by agent UUID, so renaming an agent or changing its membership does not
create another draft. Runtime is the observed runtime name, not the model's vendor;
missing runtime/model evidence is shown as unavailable. For a basic driver (Core's
`driverSupport`: detection and skills only) the Runtime column and the header's
runtime line say `basic` instead, because its activity, model and runtime are not
observable and a blank must not read as idle.
The model shown is the last completed turn's model (`consumption.modelId`), falling back to
the session-start model, so a mid-session `/model` switch appears after the next completed turn.

While a Claude, Codex or Antigravity agent works, text it writes before its final
answer appears in **Updates**. New inputs stay between the updates they
follow and those that come later. Press `U` outside the composer to fold or
expand longer groups. Typing in the composer keeps the letter literal.
The chat's last line shows the running tool, a short label and the elapsed time, such as
`⠋ Bash · go test ./internal/ops · 12s, step 3`. Between tools it shows `working` and the turn's
time. It begins with your last message: `delivered · waiting for NAME to start`, `has your
message` while an earlier task runs, then `on your message`. `◷ quiet for 4m` means that
the agent's screen has shown nothing new for that time; it can still be thinking, so press
`v` to look. `compacting` shows while the agent shortens its context. An agent's Agents row may add the tool name. This needs usage consent for that
provider (`tmt setup`). After Ops restarts, only recent notes return.

A two-pane `rows`/`replies` workspace uses terminal cells without blank row padding.
Its automatic layout is side by side when wide, stacked at medium widths, and focused
single-pane when narrow or low. An explicit side/stack preference degrades safely.
The wheel scrolls the pane under the pointer without changing the message recipient.
PgUp/PgDn/Home/End act on the focused pane. While a member's chat is open, PgUp/PgDn also scroll it
from the message box and from the list; they never change the member. Reading older response text pauses follow;
new output is labelled until End or intentional downward scrolling to the bottom
resumes follow. Resize and new output alone keep it paused. A replaced response
stays visible while paused. A vanished source is labelled separately, not presented as new
output.
While the reader has lines below its view, a boxed `↓ Jump to latest · N new` button
(N counts messages that arrived since you scrolled away, omitted when none) covers the
bottom-right corner without moving any line; clicking anywhere in it does what End does. A
small pane shows `↓ Latest` instead. Message bodies sit two cells in,
under their header, with no rule beside them.
Hover over a reply to reveal Keep on its last line. If the line is full,
the flag appears in the left margin. Scroll to the end of a long reply to see it.

Each acquired settled reply is a separate message with its own author and age,
correlated to its request. Single line breaks remain visible in replies and pane
output. Pane output stays in a separate labelled block, even when it repeats a
reply's text; reading older messages holds position while later replies arrive.
Scrolling upward at the oldest loaded pane answer loads an older page without
blocking the board. A truncated answer says `answer truncated · full text in the
agent's pane`. When Core reports that older answers were dropped, the top of the
last page says `older answers not kept`, with Core's time when supplied. If Core
reports capture disabled, the board says `answers are not captured for this agent:
run tmt setup` and keeps any retained answers. The board never runs setup for you.

The member composer grows upward, with a blank row above and below the text
(no padding under 28 terminal rows). Focus changes its fill only. At eight rows
it fills the Agents body. Enter or click focuses it; Esc keeps the draft.
With list focus, actions stay available, ↑/↓ change the target, and Home restores
the Common pool tree. Select a member to retrieve its draft, or enlarge the
terminal to reveal more of the list.

The header shows the member's scope, label, provider, model and driver, then the
conversation's controls and the Checklist button. Ctrl+O leaves out messages between
agents and names how many are hidden. `[` and `]`, or Alt+↑ and Alt+↓ while you
write, step through your own messages. An open question of the agent docks above the
composer: ↑↓ or a number chooses, Enter answers, ← returns to the list, and Esc asks
before it cancels the question. The composer shows the recipient, open requests, key
hints and known context, such as `ctx 57% · 147k / 258k`.
Click Keep reply below the input to toggle it for the current message.
When the member has saved replies, use unbound `B` outside the composer
to focus or fold the kept list. Use `/` to filter, ↑/↓ to select, Space
to read in place and Enter to jump to the reply. Page Up and Page Down
scroll the preview. With the list focused, `x` unpins the selected reply.
Right followed by Enter also unpins it.
Click Checklist to open the member's checklist with the draft intact.
The shortcut and its label share one click target, including in compact layouts.
In Talk, `#` searches Colab Work numbers and titles and this conversation's Checklist.
Enter inserts a work number such as `#TUI-12`. The agent receives its number and
title. In the transcript, select a known work number and press Enter to open it in
Colab or copy the number. If Colab is missing or stopped, the footer shows
`tmt extension install colab` or `tmt colab serve`. If the page has no browser
link, check `tmt remote status`. Ops leaves setup and pairing to you.

Checklist choices insert `#Title (id)`. In the dialog, `#`
quotes an item into Talk. `Open in checklist` selects the referenced item.

In Talk, reply and annotation, Left/Right, Home/End and click place the caret.
Hold Shift while moving or drag to select. Backspace/Delete remove the selection
or one grapheme.
Enter submits. Alt+Enter, Ctrl+J and Ctrl+N insert a newline. Shift+Enter also
inserts a newline with enhanced keyboard reporting. The hints show Shift+Enter
when available and Alt+Enter otherwise.
Input scrolls after six text rows; the info line and footer stay in place.
Shift+Enter in tmux 3.5 or later needs `set -g extended-keys on` (or `always`)
and `set -g extended-keys-format csi-u`. Ops reads both once at startup and
requests extended keys only when both are set. It releases them on exit and
never changes tmux settings.
Esc leaves input without sending. Direct-message drafts and their quote/paste
attachments are session-only: they survive view/layout/resize and membership changes,
but do not survive restarting the TUI. An accepted request clears only the submitted
draft and leaves the composer ready, even if delivery is uncertain; do not resend
that request. Refusal without a retained request keeps the draft. Sent turns and
exactly correlated replies are bounded session feedback, not durable history.

Bracketed paste never submits. If your terminal passes a multiline or large
paste as a group of keys, Talk keeps its line breaks, including the final newline,
in the draft and applies the same chip rule. Enter by itself or after a short
typed line still submits. Message text is
limited to 1 MiB. Paste over 500 Unicode characters or 10 content lines becomes
an inline fold; exactly 500 characters or 10 lines stays ordinary text. CRLF is one
break, and one terminal LF, CRLF or CR does not add a content line; further blank
lines count. Direct-message folds show a chip: click its body or press Ctrl-P at
the chip to open a read-only, scrollable preview above it (below when there is no
room above). Esc or an outside click closes the preview and keeps the draft.
Pasting with a preview open closes it and inserts once at the kept caret/selection;
a size refusal keeps the exact draft and shows a notice. Click ×, or use
Backspace/Delete at the chip, to remove the whole pasted range. Multiple chips can
sit between typed text; sending uses every original byte. With ASCII glyphs or
NO_COLOR, the chip reads `[Pasted … x]`. Draftless message forms and cron message
prefill/re-entry use the same counts and label body; Ctrl-P expands their folds
inline and keyboard deletion removes them atomically, with no × or popup preview.
Dropping files onto the pane pastes their paths (quoted, escaped or `file://`); a paste that
is only existing regular files, at most 16, becomes one chip per file, such as
`screenshot.png · 1200×800 · 312 KB ×` (ASCII `[screenshot.png 1200x800 312 KB x]`). With no composer
open it starts a message to the selected member; with nobody selected it says
`Select an agent to send files` and inserts nothing. The chip shows the size at once; an
image's size from its header and the popup's text fill in from a background read, and a
file that cannot be read keeps the chip without them. Click the chip for a popup with the
full path, size, type and a text file's first lines; × removes it. Sending carries each
file's absolute path, in single quotes when it holds a space, quote or backslash so the
boundary between files is clear; only an agent on this machine can read it. A paste of any other
text, or of a path that does not exist, stays ordinary text.
Name/configuration/search fields keep their smaller bounds and do not gain message
completion. The status reason keeps its 4,000-byte bound and explicit Apply step.

Type `@` in a message, status reason or cron message body to search acquired agents
and squads. In a Talk, Annotate or Ask-lead message, `@` also lists each member's
extra terminals as `member > name` (the terminal's name, else `Terminal N`). Choosing one
inserts `tmt/terminal/<id>`, which the draft shows as `member > name`. A sent message shows
it the same way while the board lists that terminal, and `terminal ended` after it ends.
A terminal the board has not listed yet reads `terminal not listed yet` until the board lists
every member once for it. Enter or a click on it selects the terminal in Agents and shows it,
keeping the draft. Copied text keeps the raw reference, so an agent can read it with
`tmt terminal read`. Arrows select a candidate; Enter/Tab inserts it, Esc dismisses, and a
click selects it. Mentions are plain text only. The displayed direct recipient stays
unchanged; `@squad` never broadcasts or chooses a lead. Cron stores the literal text,
and later renames do not rewrite it. Colab addressing has its own semantics; a page
link in the conversation does not authorize native page/thread writes.

`l` in the Talk pane swaps the chat for the selected agent's live screen: its
visible pane with the colours and bold, dim, italic, underline and reverse it
draws, read about once a second while it is shown, and `l` again returns to the
chat. The rule above it says `Live screen 120×40 · updated 1s ago`, adding
`· clipped` when the pane is wider than the board's and `· stale` when the last
read failed (the last good screen stays; retries wait 2, 4, then 8 seconds). A
gone pane says `This pane is gone. Pick the agent again.`; an unavailable read
says why in words. The screen is not selectable and takes no typing; the composer
stays below it. An authored `l` binding keeps its meaning and the toggle is off.

Dragging rendered response text opens a labelled exact source view; it does not
guess raw byte ranges from styled text. Select on the freshly painted raw view,
then use its annotation control to attach the exact source without sending. Esc
leaves that source view first, then follows the normal return path. In the full
response reader, `s` opens exact source selection. Shift with movement or mouse
drag selects a range; `y` copies and `a` attaches it to a draft without sending.
Common pool quotations use Talk to the same UUID; squad notes keep their actual
recipient. The quote carries the response/request identity and source byte
range. Selecting text never acknowledges a request. If the source changes or the
agent disappears, the retained text can still be read/copied but cannot be attached
to another response. Quotes appear as inline folds after the line containing
the composer caret, with an empty line after each fold for the answer. An empty
draft starts with the quote and answer line. Quote, answer, then quote again to
address several passages in one message; existing text and later lines stay in place.
Quoted CRLF and lone CR breaks become LF, and one terminal break is removed before
insertion; additional empty lines remain. Original response identity and source
byte ranges still fence exact quotations.
Click a quote for its full-source preview; × or Backspace/Delete at its boundary
removes that fold only, and caret motion skips collapsed folds. There is no undo.
Sending expands each quote where it sits: literal rendered selections keep the
flattened excerpt of at most 200 characters, while exact response selections keep
full multiline Markdown blockquotes. Preview shows the complete admitted quote text.
Alt-Backspace deletes the word before the draft cursor. Details shows bounded, frozen provenance only for quotes matching
both the selected source UUID and the draft's actual recipient UUID, including
full request/identity and exact byte range.
For terminal-native selection, use the terminal's mouse-capture bypass modifier
(commonly Shift); the exact modifier belongs to the terminal.
