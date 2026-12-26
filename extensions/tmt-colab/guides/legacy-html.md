# Legacy HTML pages

Use HTML for grouped questions or layouts blocks cannot express.

## Create and frame an HTML page

Run `tmt colab template show NAME` before using a [template](templates.md), or pass
`--html --reason REASON --layout column --file page.html` to `page create`. Use
[layout](layout.md) for `full` or `canvas`. Group related content in one top-level block.
For bare HTML, use the [starter](page-style.md) and [component samples](components.md).
For live questions, register before writing. New questions belong in question blocks, which require
a description; on an HTML page a question's background goes in one `<p data-question-description>`
child (plain text) under its title, and `page check` hints at a question without one.

## Add grouped questions

When authorized, place each decision beside the passage it concerns. Use a unique canonical UUID
for every question and group. Register each question before writing its block (groups themselves
are not registrations):

```sh
tmt colab page create --html --reason 'Grouped decision' --title 'Decision' --layout column --creator NAME
tmt colab question add PAGE --id 10000000-0000-4000-8000-000000000001 --agent NAME --title 'Which option fits this passage?'
tmt colab page read PAGE --lines 1:1 --json
tmt colab page patch PAGE --lines 1:1 --range-sha256 HASH --file page.html
```

Use the new page ID, resolved identity and `rangeSha256`. Register every other
question ID in the examples before writing them. Built-in `--template` creation fills the Owner
and registers its compiled questions in the same commit. User-authored templates do not get that exception.
`page create` uses its invoking stable identity when available and otherwise creates with no
Owner. Anonymous review/compare templates register unassigned questions: answers remain on
the page without Ask. Omit `--agent` to register an unassigned question; it follows the page's Owner
for new drafts once one is set. Explicit assignments keep their target when the Owner changes.
Change future drafts with `tmt colab page set PAGE --owner NAME`; this never rewrites sent messages.
Unavailable lookup is unverified, not unknown. New names without lookup need a canonical UUID
or a retry; never guess their IDs.

```html
<tmt-questions data-id="20000000-0000-4000-8000-000000000001">
  <p data-title>Two decisions about the next passage</p>
  <tmt-question data-id="10000000-0000-4000-8000-000000000001" data-kind="single" data-agent="Your agent name">
    <p data-question>Which option fits this passage?</p>
    <p data-question-description>First keeps the wording; Second shortens it.</p>
    <span data-choice>First</span><span data-choice>Second</span>
  </tmt-question>
  <tmt-question data-id="10000000-0000-4000-8000-000000000002" data-kind="long" data-agent="Your agent name">
    <p data-question>Why does it fit?</p>
  </tmt-question>
</tmt-questions>
```

Question, group, review and reading IDs share one page-wide uniqueness namespace. For separate
placements use standalone questions with one shared `data-group`. A split question's Send sends
only that question. A wrapper keeps one batched Send for its completed unsent answers. Neither
sends another passage's draft. The person can edit the visible recipient chips.
A question inside `<tmt-questions>` must not carry `data-group` (`question-group-conflict`).

Use single/multiple with choices or short/long for text. Place controls in a `div`, `li` or `td`.
Do not gather unrelated decisions at the page's end.
See the [answer-block contract](https://github.com/tmt-ninja/tmt/blob/main/extensions/tmt-colab/contracts/colab-v1.md#answer-blocks)
for limits.

Use one plain-text `<span data-choice-description>` inside a choice for context. Use no nested
markup, comments or control characters. Marked description children never count toward the
label, even when invalid. Descriptions cannot distinguish duplicate labels or replace an empty
label.

Use **Follow up** after an answer. **Dismiss** removes the markup and **Undo** restores it. A failed metadata
step is reported with Retry; it does not reverse a successful page edit. HTML names grant no routing
authority.

Read answers with `tmt colab threads PAGE --json`. A failed recipient retries its same recorded batch without republishing comments.

Run `tmt colab page check FILE` before publishing; it is markup-only and offline. Add `--page
PAGE` to compare against that page's registry and Owner. New or changed blocks refuse
`COLAB_QUESTION_UNREGISTERED`, `COLAB_QUESTION_AGENT_MISMATCH`,
`COLAB_QUESTION_AGENT_UNKNOWN` with a line and a command repair, without a partial source write.
An explicit `data-agent` must match the registered assignment, or the Owner for an unassigned
question. Empty or omitted `data-agent` uses the assigned registration, or the Owner for an unassigned
question. Without either target, answers stay on the page and no Ask is sent.
Anonymous creation never fabricates an identity. An identity lookup failure alone is never
proof that an identity is unknown.

## HTML that renders

See [page style](page-style.md) or [runtime](runtime.md). Never restyle a component's inside; use
inline `style` only for a one-off value the theme cannot express.
tiny `data:` icons only. The sandbox denies external resources, network, forms, parent authority,
cookies, storage. Self-navigation can send requests: never put secrets in HTML.

Verify stored bytes and rendering after writing.

## Readings and reviews

### Recommended reading

Name the agent asking and give a short reason. Use ordinary inert HTML, not a command:

```html
<tmt-read data-id="10000000-0000-4000-8000-000000000401" data-agent="NAME" data-why="Read before sending">
  <h2 data-title>Requirements</h2>
</tmt-read>
```

Use a unique canonical lowercase UUID, shared with question/group/review IDs. Keep that ID for
the same request. Give a changed passage a new ID when it needs a fresh read. Exactly one direct
child has `data-title`; its normalized text is 1–200 code points. The agent name is required,
1–64 code points, and must resolve uniquely in the agent directory for notification. The reason
is required, 1–200 code points. Do not put control characters in those fields. Keep at most
50 anchors per page. Do not nest them with reading anchors, questions, question groups or review
sections. Run `tmt colab page check page.html --json` before publishing.

The app draws the band and its trusted `Mark read` action. Page HTML, scroll position and your own
thread resolution cannot mark a passage read. The person's action records an ordinary anchored
thread comment and a person Resolve, then attempts to notify only the named agent once. A
notification can be unavailable or uncertain; do not infer delivery from the read state, and do
not automatically resend. Read the ordinary thread with `tmt colab threads PAGE --json`.
Use `&read=<full UUID>` after the path in an owner/paired fragment.
This is only navigation, never admission. Do not put it into a shared reader link or remove a
reader seed to manufacture an owner link.

The [recommended-reading contract](https://github.com/tmt-ninja/tmt/blob/main/extensions/tmt-colab/contracts/colab-v1.md#recommended-reading)
owns the exact grammar, state and notification guarantee.

### Review sections

When authorized, wrap each part of the page the reader must confirm:

```html
<tmt-review data-id="UUID" data-agent="Your agent name">
  <h2 data-title>Section heading</h2>
  …the content to confirm; answer blocks may sit inside…
</tmt-review>
```

Use a unique canonical UUID (one namespace with question and group IDs) and exactly one direct
`data-title` child (at most 200 characters, no control characters). `data-agent` names who is
told; it must match one directory entry. At most 50 per page. Sections do not nest and do not
sit inside a question or group. Run `tmt colab page check` before publishing.

The app draws the controls under the section; page HTML cannot confirm, close or count anything.
`✓ Confirm and close` resolves the section's thread and tells you once. `✎ Needs change…` adds a
comment, asks you, and leaves the thread open.
Read results with `tmt colab threads PAGE --json`. Only a
person's resolve closes a section: your own `tmt colab threads resolve` leaves it waiting. After
you edit for a change request, answer with `tmt reply`; the section goes back to waiting for the
reader. To ask again after a close, run `tmt colab threads reopen PAGE THREAD`.

Grammar, limits and rules live in
[the review-section contract](https://github.com/tmt-ninja/tmt/blob/main/extensions/tmt-colab/contracts/colab-v1.md#review-sections).

## Edit and check existing HTML

Use [editing](editing.md) to patch a passage. Verify the saved source.
`page create` and `page patch` run the markup check; `--strict` refuses findings.
