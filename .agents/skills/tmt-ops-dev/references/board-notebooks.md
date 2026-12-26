# Board notebooks, detail and replies

[board.md](board.md) owns frame reset, composers and `Scrolls`. The shipped Squad
skill owns [notebook controls and link syntax](../../../../extensions/tmt-ops/skills/tmt-ops/SKILL.md#keep-it-current)
and [detail/reply appearance](../../../../go/internal/ops/guides/tmt-ops/references/appearance.md#board-appearance).
Effect policy belongs to [config-and-effects.md](config-and-effects.md#actions-and-effects);
the [refresh reference](refresh-and-meter.md#refresh-worker) owns worker priority/cancellation.

## Inert text and independent notebook/source utilities

The workspace has no notebook/detail pane or notebook-link activation route.
Selecting an agent never queues `notes.read`; selected worker jobs are typed
Status previews, coherent selected-conversation projections, exact Message sources for
compact details/readers, and bounded recent pane-output observations. The old notebook event, eight-entry
cache, per-squad cursor/link maps and painters are removed. Notebook storage,
public source APIs and saved-identity behavior retain their independent owners.
`board::refresh` calls `observe::observe`, which reads the lead's notes only when
the board shows them or observation is active, and retains the bounded
acquired-data conversion, including missing, no-lead, temporary-identity and
failed-read distinctions; it creates no notebook. Incompatible notebook rendering/handler settings get
located migration notices without rewriting authored values.

`sanitize` in `board_look.go` calls `ptyprotocol.SanitizeOutput` to strip escapes,
controls and hidden formatting. It preserves newlines and script/emoji joiners
and expands tabs to four spaces. Shared Markdown renders headings, lists, underlined links,
filled code and quote gutters; tables use a boxed grid that shrinks the widest
columns and wraps their cells to fit the pane (inside quotes and lists too), and
fall back to source only when even two-cell columns cannot fit. Unsupported HTML, images and footnotes remain
literal. Code lines wrap within the filled block, with a dim `↪` where it fits.
Continuation rows keep their original source line and byte ranges for copy.
Inline code adds no padding. `board_conversation.go` retains transcript
source mappings across paints.
`board_member_links.go` identifies links in text, including bare addresses.
`effects.go` validates `http`, `https` and `mailto` in `openableLink` and
fills the opener argv in `openArgv`. `board_link_hits.go` tracks visible
fragments. `board_link_popover.go` shows the origin, Open, Copy and Show full.
Open is disabled without an opener. Conversation links can also offer Add to
checklist. A local Colab page address is an ordinary link.

`BoardTerminalFeatures` in `effects.go` checks hyperlink support at startup,
including `FORCE_HYPERLINK` and tmux 3.4+ with the client `hyperlinks` feature.
`TerminalLinks` in `board_hyperlinks.go` maps painted conversation URL cells to
OSC 8 sequences, excluding modal, search and selection states. It admits only
validated HTTP(S) destinations, percent-encodes non-ASCII bytes and limits the
encoded URI to 2,000 bytes. `run/board_output.go` writes the linked runs and
repaints changed destinations even when the label text stays the same.

Conversation Markdown preserves authored soft and hard line breaks. A continuation
inside a quote carries only its list indent forward; the quote gutter is added
once per displayed line. Source mappings and copied message bytes stay unchanged.
Conversation bodies always render in full, with no message fold or expansion
control, and the pane scrolls. A separate anchor map preserves reading position
while source mappings retain raw identities.

Whole-token absolute Unix file paths in sent and received message prose render as
atomic basename chips using the registered attachment mark. Matching single or double
quotes delimit a path with spaces on one authored line; their contents stay literal.
Bare paths need at least two nonempty segments, so slash commands such as `/compact`
stay literal. Leading `(`, `[` and `{` and trailing `.`, `,`, `;`, `:`, `)`, `]` and `}`
are prose outside a bare path's source range; quoted paths keep literal punctuation
and may contain one segment.
Code, links, URLs, relative paths and substrings of prose words stay unchanged. A chip
moves intact on wrap and ellipsizes within the usable width. It retains its full path,
occurrence and original token's byte range: message selection copies the original
token including wrapping quotes, while adjacent prose keeps exact partial selection.
The file popover offers Copy full path and Show full only; it never opens a file or
probes the filesystem. Live pane output keeps its literal path presentation.

Markdown keeps styled text, source-line mapping and typed member, URL and file hits.
`resolveMentions` in `board_member_links.go` checks the acquired inventory for
identity UUIDs, `tmt/terminal/<id>`, `tmt/<name>`, `@name` and `#tmt:<name>`.
In the message composer, `board_mentions.go` offers agent and
terminal candidates for `@` or `tmt/` and work references for `#` and `##`.
An agent choice inserts `tmt/<canonical>` as an expanded Editor fold labelled
`tmt-mention:<identity>`. Editing inside drops the fold. `board_send_flow.go`
uses the current name for retained agent folds with known identities.
Member matching is case-sensitive, longest-first and word-bounded.
Bare names need a dash, underscore or digit. Ambiguous names stay literal.
Source and annotation
byte ranges never change. The recipient skills picker (`board_skills.go`) reads
`skills.list` on the existing lane and caches by identity and stamp. At a token start `/`
opens its grouped, filtered menu; a selected skill is an expanded Editor fold. Only retained
skill folds convert to the reported recipient syntax when sent; editing a fold removes its
conversion. Plain programs never open the picker. Normal-weight text-colour underlines
carry UUID tags into visible wrapped/clipped cells; hover and keyboard focus use
the selected-row background. A reference grants no new delivery authority and does no paint/input I/O. Conversation/pane-output Markdown, plain previews,
board task summaries, KeyValue rows and notices share that resolver and hit owner.
Rendered projections are cached by text, width/look and inventory generation;
plain fitted fields resolve their complete original text before deriving visible
hits, so clipping cannot create a shorter member name. Unused plain projections
are evicted after leaving the visible frame set.

One anchored menu offers Message, Jump to host, Copy, Note to lead and Show in
Agents, hiding unavailable actions. It uses existing row action owners and
rechecks UUID/membership and effective bindings on activation. Explicit Agents
navigation preserves drafts and changes only session visibility/search. Conversation references use Left/Right and Enter. On a selected row, `@` opens
a sole visible name's menu, or enters name focus for several: Left/Right chooses,
Enter opens, and Escape or row movement leaves. Ordinary tree fold/expand keys
remain unchanged outside name focus. The optional `@ names` footer never evicts
core hints; authored bindings and editors retain priority. Invalidation discards hits.
Built-in destination recognition grants only a text style;
custom handlers remain authored Config data with migration notices. The selected
agent's attached URL uses existing Open/opener effects and global argv settings;
a compatible explicit binding defines its own action. The removed notebook
adapter does not supply navigation or execution authority.
Legacy note tags and their request projection remain independent source data;
workspace response annotations use exact request IDs and raw source ranges.

## Replies and verification

`requests::replies` admits only recipient finals (`retained`, `expired`,
`unavailable`) from the user's squad-room requests, ordered by submission time.
Originator withdrawal (`withdrawn`, with reason/time) remains Core history and
never becomes a recipient reply, body read or approval. Open requests,
announcements and unknown final states are excluded from this projection.

`requests::bodies` retains the bounded room-final acquisition. The refresh worker
also requests one bounded originator-results page for HOME, member boards and
boards configured with a Replies pane. `home_leads::State` fences that projection by sender
UUID. `row_detail` keeps the newest eight finals (`Detail.finals`, oldest first, one per
request ID, with author, exact text and `submittedAtMs`) for the selected recipient UUID
across room and global observations; `Detail.reply` is the newest of them. In the Squads tree every
open request of the agent to the user (`pending_question`, from `waitingOnYou`) is placed among
them by its send time, so an agent that answers by sending new requests still shows in the
thread. Those windows are
bounded and shared, so the painted conversation (`pane_output_enabled`, Replies pane visible)
also reads its agent's own newest eight once per activation (`SelectedRead::Finals`,
`requests.list` with `originatorId`, `recipientId`, `view:"results"`); a core that refuses
that form leaves the windows as the only source. The user's own sends to that agent and what became
of them come from the committed stream, read with `includeWaiting` (`timelinePage.sentBy`): every
message is there from the moment it was sent, whoever sent it, page by page like the rest. A state
that is stale reads the newest page again. Further back, to the oldest held message that waits, it reads
at most once in `farReadMS`, and after the person's own send-now; a skipped one follows by itself.
Between two refreshes `board_chat_watch.go` looks at `changes.cursor` once a second while a chat is
open, without a frame before it. When the cursor moved, it reads the newest page alone, never further
back; a page that says the same paints nothing. With it goes one `board.inbox` read of this agent alone
(`originatorId`): its open questions to the person replace `waitingOnYou` in its rows, and a refresh
that began before that look does not undo it (`keepNewerQuestions`).
A question that is answered or withdrawn stands at its own time with its state and the person's answer:
`readClosedQuestions` (`board_closed_questions.go`) lists the person's conversation with the agent
(`requests.list`, `view:"conversation"`) as far back as the held page. A chat that opens shows its page
first; then each look reads at most `closedTexts` texts, newest first. The transcript paints
questions only from `convSession.finals`; the session keeps no copy of its own.
Only for a Core that refuses `includeWaiting` does the board keep the list beside the stream
(`sentKey.readWith`): one `requests.list` of the agent's recipient history, the newest 20 own sends
and the messages of others that still wait (`waitsForDelivery`), with at most five full prompts a read.
They are `Detail.sent`; a live session entry
with the same request ID replaces its restored copy, so sends survive an Ops restart. They carry Core's
[message state](../../../../contracts/request-response-v1.md#message-state) and passthrough
capture by exact sender/recipient/request ID. Delivery labels keep `reason.text`
verbatim, beside a mark from Core's state and its supplied countdown; capture and
local activity never override that line, except that an answered message says `answered` and when.
In the stream each own message has one row for it from the start, cut to the width; only a text that
tells the person what to do may take more (`statusRow`). A `not_sent` request that can still go waits (`○`);
only one that cannot failed (`✕`). The ordered send worker also observes the
accepted request once through `requests.show`. Missing state keeps the legacy
local label. While `messageState.canSendNow` holds for an own message, the Send now
chip is below the last message, or at the right end of the row above the composer when the chat fills its pane, with `Ctrl-S` (an authored binding wins outside the
editor). With more than one it says `Send N waiting`: one `tmt send-now` each as the person, oldest first, up to the first that
cannot go. Nothing is sent without that press. The chip is disabled until Core answers, and
the notice is Core's sentence or the re-read state label, never local wording.
That one `requests.show` answer also updates the message above it (`observeSent`), and a
conversation read already under way is dropped as older. A held reply ends its message's
delivery state and action (`settleAnswered`), whichever read brought it first.

The text of the chat moves only for something new to read, once, by its own rows, and never
back down (`board_steady.go`, `TestChatMovesOnlyForWhatIsNew`). These rules keep this:

- What comes and goes takes no row from the chat. The working status line and a full chat's Send now
  chip share the empty row above the composer.
- A message of this session keeps its card, header and state line from the send to the answer. One
  that has not reached the agent stays at the end; any other stands by its time, also when Core's
  stream does not hold it.
- For whom a text is, is decided in one place (`board_reports.go`): `timelineSender.other` for a message,
  `addressees` for a reply, `reportAfter` for a turn's last text. Who asked for a turn is decided in
  `askedTurns.own`, for notes, last text and report: whoever wrote a part of it, whoever began it. A last text for
  the viewer hides the same words as a reply to another agent (`repeats`). Header, colour and filter all use it, and
  nothing is hidden, muted or folded when Core does not know the sender.
- With "You + agent", the last text of a turn that only others started is one row: its first line, then after
  whom and when. The names yield to a number, then only the age stays. A click opens and closes it, and Enter
  does right after `[` or `]` landed on it. It keeps its place on the screen unless its text
  needs the room, and an open one stays open.
  While it is written nothing of it shows, so it never folds away.
- With "You + agent", messages between agents take the place of the empty row between two shown
  messages, and none after the last one. The last text shows only for a turn that the viewer
  asked for. Notes show, live and afterwards, from when the viewer's message is taken, also in a turn that others
  started or joined (`turnBatchIds`); those of a turn that only others asked for stay out. When nothing
  says who asked, they show while the turn runs.
- A note stands by its time (`board_notes.go`; `atMs` of `working.read`), between the messages of its turn too,
  and never by when the board saw it. Without a time, from an older Core, it stands above the answer of its
  turn and until then at the end.
- A note waits for the read that brings its message. A turn's last text stays until its answer is
  there and then goes in the same frame. Both waits end: after two reads, and after 10 s, or 3 s
  once Core let the text go. Each `working.read` asks for at most one more read of the stream while
  something waits; a read that is applied asks for none.
- Nothing at the end looks live while the agent is idle. Notes of a turn without an answer stand with
  its message. Those that name no turn in the page, such as in a board opened later, stay out.
- Rows that still leave the end become empty rows, which the next content fills. They go once when the
  turn ends without an answer, unless the person reads further up, and at once when the filter or the
  size changes.
- The filter works on the rows that the board holds and waits for no read. Drawn text of hidden
  messages is kept. While it leaves room in the pane, the board reads older pages one at a time and
  says "Reading older messages…" in the last empty row.
- A message stands where it was sent, also when a turn takes it after later ones. Its answer comes at
  the end, when it is written. If something stands between the two, the title of the answer names the
  message (`answersLate`: the quote yields first, then the time), the state row of the message goes to
  the answer, and the line at the end says on which message the turn works (`earlierWork`).
- What the board knows from before the loaded page waits for the older page that has its place.
  Messages that still wait for delivery and open questions stay in view. An older page never moves the
  text in view, except after Home, which goes on to the top of that page.
- The place of a reader is a message and the rows from it (`board_chat_place.go`). It holds through the
  filter, on and off, and over a reload, which reads older pages up to a limit to find it.
- Names in a header keep their letters; the time gives way first. A state line that only explains drops
  its reason when it does not fit; one that can name a next step wraps. No row starts with a closing
  mark. A lone CR in a message breaks the drawn row,
  while the stored text keeps its bytes.

When Core publishes `responses.timeline`, the selected worker acquires its committed
conversation stream and canonical response bodies together. `conversation::committed`
groups only consecutive inputs with the same explicit `inputBatchId`; finals end an
input group. Core's ascending entry order is preserved, including clock rollback and
interleaved batches. A final appears once by opaque `responseId`; an explicit reply
appears once by `requestId`, independently of any provider final. No body, time or
request-only provider-final matching is allowed. A pruned canonical final may use the
request's retained first-answer copy only through the same `responseId`.

`conversation::timeline` is the single renderer for this stream and the legacy
observations. Inputs and agent replies use the existing reply-block primitives;
captured answers have an `in turn` header without a second `turn output` or `pane
output` heading. A text is headed and coloured by whom it is for (see the rules above): a
reply to another sender names it and is muted; a last text after others' messages names them
and is normal; unknown page-start attribution remains normal.
Unknown input senders stay unknown, uncertain delivery is labelled, and only explicit
Core failure entries paint a failure caption. Local outgoing entries own optimistic
input/send state, never a second reply body. Each body keeps source/copy/quote
provenance; captions and headers grant none.

Without the capability, existing request and recent-response observations use the
same renderer, keeping their acquired ordering and explicit source identities.
Unlinked answers remain visible; different response IDs stay separate even when
text is identical. No settlement-window grouping or inferred batch is retained.
Missing or truncated output keeps its coverage caption. A failed refresh retains
acquired content; no pane observation decides capture, settlement or reply authority.
Request bodies load off the UI thread on the selected-read lane, newest first, one selected read at a time.
Until Core has answered for a conversation's exchanges (the agent's own finals read, or the shared
originator page where there is none) it shows nothing for the first 400 ms, then `Loading
exchanges…`; "Exchange history unavailable" appears only after a failed read, and never beside
held messages. Finals come from storage
alone (`requests.list` and `requests.show`): the originator notification, which is
`unavailable` for a person with no live pane, and pane output never supply one. A header
derives its age from `Reply.at_ms` at paint, so a held reply keeps its true age.
The conversation renders every loaded final as a distinct request-keyed message,
deduplicating a local outgoing reply by request ID rather than text. Replies and
pane captures preserve authored single newlines through the conversation Markdown
entry; the underlying bytes and request-source authority remain unchanged.
Unavailable/expired source is not an annotatable response. Conversation Checklist changes by
someone other than the Core user appear as muted `≡ actor · checklist · action title · age`
rows. Current held titles identify items; missing items or actor labels say `an item` or
`an agent`. Reorders say `reordered the checklist`. Activity, gap and failure captions
share the transcript viewport but carry no message-source or acknowledgment authority.
The [checklist owner](data-and-state.md#checklist-storage-and-service) holds the public
mutation log cursor and bounded facts; the transcript neither infers changes from snapshots
nor performs reads while painting.

`board::conversation` owns one session per sender/recipient UUID and paints the
same selected-agent response in the Agents detail area for both list modes. Each session
retains the response, source anchor, follow state and Markdown render cache keyed
by source, width and look. Bounded outgoing turns use typed acceptance and exact
request correlation, without a transcript store. A later question from the same agent is a
block below the earlier sends and never clears them; the session keeps up to 512 sends
and 4 MiB. Reading older text pauses follow;
a replacement result is indicated without replacing the displayed request until
End or intentional downward scrolling to the bottom resumes follow. Resize and
new output alone do not resume it; Send enables follow.
Until an exact acquired reply replaces its feedback, a sent turn projects only
held provider activity: current working time, an earlier turn, an observed
current-working-to-idle completion, or honest unknown evidence. Task state and
request attention never establish this progress. Missing/stale evidence clears
unfinished progress; a later idle read alone cannot prove completion. Typed
queued/offline/held/uncertain outcomes keep their own delivery meaning.
Only painted status rows admit the existing frame clock; spinner frames decorate
one glyph without rebuilding the body. The existing token-rate reduced-motion
preference applies even with sampling disabled (selected room override, otherwise
global), and NO_COLOR keeps a static glyph with elapsed text. These clocks acquire
nothing and persist no transcript or provider history.
The shared exchange painter uses Accent and bold for your sender/replier name,
Text for the recipient and other names, and Working for the spinner, `is working`
and `✓`; arrow/time metadata and queued feedback keep their neutral roles.
Status spans are styled before the shared word wrapper so narrow continuations
retain their role without parsing member names or changing layout.
`Scrolls` remains the sole viewport owner. Rendering and reading acknowledge
nothing. Layout uses terminal cells and degrades side/stack preferences to one
focused pane when dimensions cannot support a split.
In Agents member focus, the selected worker discovers the public conversation
capability by exact member UUID: prefer [ordered captured conversation](../../../../contracts/extension-api.md#ordered-captured-conversation),
otherwise use [recent agent responses](../../../../contracts/extension-api.md#recent-agent-responses).
One page starts the session; deliberate upward scrolling requests the older page
on the same selected lane, one read in flight. Timeline cursors stay opaque and
older entries prepend in committed order. The legacy numeric cursor and returned
capture order keep their existing meanings. Core owns retention; Ops never expires
or count-prunes acquired history or sorts a timeline by time or opaque IDs.

`recent_responses` admits page metadata and reconciles cursor chains. An ordinary
latest read splices at the held stable entry IDs (timeline) or one exact held-newest
answer record including provider/truncation metadata (legacy). Ambiguous/missing alignment (including an unalignable retention cut)
or an explicit refresh key/action rebuilds only the held window serially and cancellably:
stop at the first page boundary covering the held item count (with the existing
oldest-time fence only for the legacy response protocol), keeping `nextBefore` for deliberate older paging. Ordinary
snapshot, theme and member refresh effects keep the anchored read. Old content stays
held until the coherent result arrives. Coverage changes update the held history caption
without re-walking an otherwise aligned chain. Failed reads retain loaded answers and the cursor;
a failed older page waits for another deliberate scroll or refresh, without a retry
loop. Actor/member/revision/cursor fences reject obsolete completions.

Agent reply headers use the existing exchange age wording when a source clock is published. A
truncated answer has `answer truncated · full text in the agent's pane` as its
last muted line inside the answer gutter. History captions are inset one cell
and carry a registered state mark. Only the final page can show `older answers not kept` at the top of history;
Core's supplied time is qualified as `at or before`, including migrated floors.
`capture.enabled=false` adds `answers are not captured for this agent: run tmt setup`
while keeping retained answers; absent capture metadata adds no hint and never
causes setup. Pending/observed-empty, unsupported and failed reads remain distinct.
A failed latest read says `Recent pane output unavailable`; a failed older page
names the failure and scroll retry at the older-history boundary. An empty conversation requires both sources
observed empty. Pane text creates no request-source, reply, acknowledgment or
annotation authority. The shared anchor/viewport keeps prepended answers readable
without moving the composer. The Agents tree does not acquire or paint these captures.

Core acknowledgment is the only unread projection. After a successful draw, the
conversation owner admits exact body rows inside the clipped viewport: final or
captured answer, actor/member and source identity. Timeline final/reply bodies carry
the producing transaction's frozen `acknowledgements` revisions directly; they never
substitute a newer revision or infer keys from nearby text. Inputs and failures have
no keys. Only the viewer's listed keys are admitted, at most 50; explicit Mark read
handles a truncated remainder. Legacy bodies retain their public timestamp and held
attention-revision checks. Both placements use the same provenance helper.
Headings, separators and live screens grant no acknowledgment; legacy provider
observations without published frozen keys grant none either.
Loading, hidden, modal-covered, unfocused or failed draws admit nothing; moving the
list selection or jumping with `z` does not mark unseen answers read.

The existing ordered action lane batches 1–50 distinct request/revision pairs through
public `requests.ack`, with at most one batch in flight until its result is adopted.
Acknowledged/already settle the exact revision; notFound settles without retry;
conflict adopts current and keeps it unread until fresh body evidence exists. A late
page cannot regress a held revision or its successful acknowledgment. A write that
failed, or whose result is unknown, claims nothing read and says nothing: it stays
pending and is repeated after 5 s, then after pauses that grow to 5 min. A new
admission tries at once. The exact revision, or a walk's page cursor, makes a repeat
safe: an answer that came later stays unread. Only a mark that Core will never take is
dropped, with a notice: Core refuses a whole batch for one entry that it cannot read, so
the batches get smaller until that entry is alone. The write counts as no action in flight, so it holds back
neither a reload nor a jump.

`board_unread_kept.go` keeps what is still pending when a board ends in
`$XDG_CACHE_HOME/tmt-ops/unread/<viewer>-reads.json`. The viewer's next board takes the
file over and writes the reads. When boards kept the same revision, a manual unread mark
that one of them cleared stays cleared. It is a queue of writes, never evidence that an answer
was read; losing it leaves messages unread.

Every painted `● N unread` (top bar, an Agents row's STATE, the conversation header,
the composer info line) records an `unread_hits` area. The one under the pointer
(`App::unread_hover`, while the board takes input without an overlay) is restyled after
the frame's counts with the composer chip's Hot style. A press on one, or the
`unread` action (`u`), opens `board/unread_overlay` for
their member scope. The overlay fills the board body, keeping the top bar and tabs.
At 100 columns and wider, a grouped list (two fifths, capped at 58 columns) sits beside
the selected answer's markdown, agent/time header and exact-request `re:` line. Below
100 columns, Enter opens detail from the list and Esc returns before closing. Opening
order stays fixed; arrivals append and acknowledged rows remain for that opening.
Read/Unread marks and words accompany ages and previews; hover never selects or reads.

Only successful selected-detail body or terminal unavailable-caption rows grant read
evidence. List previews, Loading, failures, hidden/clipped detail and failed paints grant
none. Actor/member/request/revision fences prevent an old draw from reading a newer
answer. The existing selected lane acquires head pages for previews and follows older
timeline cursors for the selected answer only; no per-row show calls or paint reads.
`r` toggles the selected answer's effective read state, or explicitly retries a failed
read. `board/unread/local` owns the per-viewer machine-local manual marks: effective
unread is Core-unacknowledged OR manually marked. Detail/conversation paint may still
acknowledge Core-unread answers, but never removes a manual mark. Only explicit `r`,
confirmed `a` or member Mark read clears one, after the exact Core acknowledgment
succeeds. The writer owns that settlement even if the UI closes before consuming its
event; exit drains the admitted cache removal. Core acknowledgment remains monotone.
The index retains at most 500 request keys with member, revision, answered time and kind,
never text; fresh Core revisions win and notFound removes a stale key. It lives under
`$XDG_CACHE_HOME/tmt-ops/unread/<viewer>.json` (the ordinary cache fallback applies),
independently of named views/reset-view and shared Config. A full index refuses a new
mark visibly. Existing quiet-lane tasks load it and apply bounded deltas with the shared
extension-state Document lock/publication owner; input/paint do no file I/O. Failed
publication restores the confirmed projection, reports its cause and requires explicit
retry. Concurrent boards update current bytes rather than replacing stale snapshots.

`a` freezes the opening's actor/member scope and held revisions, then asks once before
marking all read. Cancel writes nothing. Confirmation offers the held keys and continues
older metadata in 50-item pages on the existing ordered action lane, filtering that frozen
member set; it never starts a new head scan for later arrivals. One batch is in flight;
conflicts keep the new revision unread and failures are repeated as above. Member-menu
Mark read uses the same walk with one member.
`SelectedRead::UnreadPage` appends older metadata after held scope entries settle, fenced
by actor/session. HOME head refreshes do not reset the continuation; metadata reads alone
never acknowledge. Counts combine the bounded HOME summary and older metadata already
held by the open overlay and manual-mark metadata without double counting. The body-derived prompt uses only the
matching viewer/request input; unavailable original text is labeled instead of guessed.
Paint and hover do no I/O. Shutdown joins the lane, writes for at most 300 ms, not
at all after a failure, and keeps the rest. Only a read that could not be kept is named, in one sentence at exit. Legacy-cutoff consumption belongs to
[the Config owner](config-and-effects.md), never a second unread authority.

Agents focus titles its history `Conversation` on both Core paths. The session
supplies one ordered transcript; its filled three-row input follows the last
observed block with one blank row above, and only overflow pins it to the bottom.
The same InputField/editor owns member and squad focus, with no
frame or title rule. Factory Enter replies to an observed exact question or
messages the selected member/current squad lead from either pane; active Enter
submits, and Esc keeps the draft and returns to the originating list. Common pool
and an unobserved or replaced lead grant no substitute recipient. The effective
footer owns key hints, including the active terminal-capability newline key; authored bindings retain their meaning. The effective Member/Reader
`view-reply` binding (default `v`) opens the full response reader without changing
its exact-source admission; a missing response is explained in the status line.

The composer opens the selected workspace UUID and room directly; row
indices or equal payloads never choose a different membership. `RowSend`
retains the observed sender UUID and squad-note recipient identity.
Submission rechecks the current roster membership, sender and recipient before
producing an effect; a matching name cannot authorize a replacement UUID.
Retained row text alone grants no authority after its membership disappears.

`board_selection.go` handles keyboard and mouse selection in the conversation
transcript. Mouse-up submits the selected passage to the clipboard worker.
A failed copy does not prevent quoting. With the transcript focused,
Shift+arrows extend the selection, `y` copies and Esc or an outside press
clears it. `board_selection_anchored.go` anchors the endpoints to transcript
lines and cell columns. A progress tick, new output, a growing input band
or a scroll preserves the selection. Offscreen text reappears with its line.
A rebuilt transcript first seeks the same displayed text, then a streamed
extension or a line with a changed tail such as an age stamp. Pointer events use the
last painted transcript until the next frame rebuilds it, so output that lands
between a press, a drag and the release never drops a press, the drag or the copy.
A drag reads the pointer against the transcript as it is now and, at the pane's
first or last row, scrolls one line per pointer event, so holding the pointer still
at the edge does not keep scrolling. The selection ends on Esc, an outside press, a
new drag, a conversation switch, or when it can no longer be shown: its lines are
gone, an end's text changed before its end, or a resize re-wrapped the transcript.
`placeSelectionMenu` in `board_selection.go` positions a bordered Selection menu with
`q› Quote`, `y  Copy` and `n  Add to checklist` on their own lines and a dim `Esc clears`, directly below the
selection end. It flips left of the end near the right edge and opens above the first
selected row near the bottom, so it never covers selected text; it stays inside the
pane and falls back to the frame when the pane is too short (no room at all, no menu; the
keys still work). Keys and mouse run the same entries; a press on the border or the hint
neither acts nor starts a selection.
Copy and Quote carry the Markdown source of the selected messages
(`board_copy_map.go` maps displayed rows to messages and source lines). A selection
end inside any source line (list item, quote, heading, table row, code or paragraph) cuts
there, so a few words are exactly those characters; painted-only glyphs (bullets, quote bars,
borders) are skipped when aligning, and text that cannot be aligned copies what it shows.
Markers come with a line selected whole, and code fences or a table's header and delimiter
only with a whole line of that block. Rows without a source (headers, status lines, pane output)
keep their displayed text. A fenced code block's control strip is skipped by selection and
source copy. Its Copy button takes the original fence body on Enter or an unmoved same-cell
release. A runnable fence opens the existing prefilled Run form. Quoting never depends on the
agent's state. The
`q Quote` entry, `q` or Enter inserts a literal quote fold after the logical line
containing the composer caret. The whole current line and later text remain;
the fold occupies its own line and the caret lands on the answer line after it. At the
end of the draft an empty line separates the fold from that answer line, so typed text
starts its own paragraph; inside the draft the following line break already does. Sending
also ends each quote with an empty line when the text after it would otherwise continue
the quote. An empty draft starts with the fold, an empty line and the answer line. Repeating the gesture
keeps quotes and answers in draft order. Before admission, quote CRLF and lone CR
breaks become LF and one terminal break is removed; additional empty lines remain.
Editor owns those admitted bytes and fold ranges; `composer::chat_quotes` retains
only typed provenance by fold ID. The
shared paste/file fold painter, current-hit fences, atomic × removal and full-source
preview also serve quotes. Caret motion skips collapsed folds; there is no undo
facility. Literal quotes grant no request authority and need no source revalidation.

Each squad has its room checklist, separately from each member's conversation list.
The squad row's `○ N todo` count opens the exact room list; the squad detail keeps a
visible Checklist button, including empty or unobserved lists. A known count appears
inline as `Checklist · N todo`. The existing Actions entry opens the same controller.
Current-frame UUID hits, loading and overlay guards prevent a stale row from choosing
another room. A row's optional count yields before the existing state/unread words.

Every open, nonarchived item is a todo, including an item with a reference. Completed
and archived items are absent from board lists and counts. The chip keeps its effective
keycap and reads `Checklist · N todo`, or `Checklist · empty` when none are open.
Completing a row removes it after the admitted write and shows `✓ Completed <title>`;
reopening is a CLI action. Storage and completed-item references remain unchanged.
The global header includes
each room list and each admitted room/member conversation once, independent of search,
collapse or viewport. Unknown and partial totals retain their existing presentation.
[Acquisition ownership](board-home.md#checklist-todo-projection) stays on the existing lane.

The `C  Checklist` chip opens the selected member's Checklist in the Agents right pane;
Ctrl+L from the composer preserves its draft and caret, and Esc returns to it. C on a
squad keeps the squad Checklist surface. The page groups non-archived items under
`Todo · N` and `Done · N`; done items are dimmed. Item provenance is right-aligned,
and a reference gets its own line. The controller retains its existing link hits,
write epochs, edit forms, and unsent drafts. The `U` action asks the selected member
to update the checklist; its session-only state changes to updated only after the
matching final reply. Authored bindings retain precedence. On the page and the member
terminal's list overlay, Enter opens the selected item's link when present; a row
without a link has no Enter action. Add and edit fields appear inline in the list.
The member terminal's `+ Add item` can still open the older list overlay after its write.

`n Add to checklist` in the conversation Link popover or Selection menu opens the existing
checklist draft. Links preselect Link and keep the full URL, with its last path segment
(or host) as the editable title; selections preselect Todo with the selected source
text flattened into the title. On Agents, Kind, Title, Link and From appear inline on the
Checklist page; Up/Down changes fields. Kind uses the shared flat chips, with Left/Right or a current
chip click selecting the explicit kind. An existing
unsent draft is retained instead of being replaced. The held room/member/actor
must still match at entry and submission; an unread checklist cannot be written.
The conversation checklist records descriptive message provenance in the existing item body;
its render metadata grants no request authority and introduces no schema or store.
`conversation::note_source` maps rendered rows to held message metadata, separately
from exact response/quote authority. From shows author, kind and time; the existing
checklist body records one human-readable Source line with the exact request ID or
pane-observation context and timestamp. Mixed and missing sources stay explicit.
The link popover retains its opened source through Show full/back while the transcript
refreshes; another clicked hit replaces it even for the same URL. No URL/text
matching chooses a message source, and source descriptions grant no jump-back
authority. All reads and writes retain the existing checklist worker, revision and
failure ownership.

`board::conversation::screen` shows the selected agent's `pane.screen` in the Talk
pane while `l` is on (`screen_mode`); it replaces the chat and every chat read,
and the Agents-tab Talk pane draws it through `agents_focus`. It is one
selected-read lane, `SelectedRead::PaneScreen(key, round)`: a read is requested
only when the pane is visible and `screen_due_ms` has passed, `round` makes each
request distinct, and a result applies only while the same read is still
selected. A failed read keeps the last good screen marked stale and doubles the
wait up to eight seconds. `board::screen_view` is the trust boundary: it keeps SGR
and drops every other escape and control from the foreign text, and maps colour
by the terminal's depth. The screen is not selectable.

`board::response` separately owns exact raw source, the full-response Reader and
request-bound row-note admission. Its selections insert through the same inline
fold owner, retaining request, passage and recipient revalidation. Sending replaces
each quote fold in place: rendered literal selections use the existing flattened
200-character Markdown excerpt, while exact selections use full multiline
blockquotes. Preview shows the complete admitted text. Exact quotes keep their original source
key and byte range; send admission compares the current source with its normalized
admitted form. Plain text and other
folds remain in order. Details freezes exact-note provenance only when recipient
and source UUID match. Quote metadata does not retain a second payload or choose
a new recipient. UUID draft and submitted-revision fences also cover quote folds.
Alt-Backspace deletes the previous word in the draft.
Native terminal selection remains available with the
terminal's mouse-reporting override. Colab URLs use existing link effects;
native Colab page/thread writes are not implemented.

Relevant tests are `notes` (sanitizer and response anchors), `markdown`, `links`,
`response`, `conversation` and workspace App tests (source authority, composer and
hits), plus `refresh` (selected-message coalescing, generation and child shutdown).
[development.md](development.md#checks) owns verification commands and
[TUI development](../../tmt-tui/references/development.md#board-parity-baseline)
the frozen parity gate.
