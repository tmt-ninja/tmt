# Structured pages (blocks)

Run `tmt page block types` first. Use `tmt page block types --json` as the source of truth
for the installed version's prop schemas, defaults and minimal insert examples. The command
reads the [Go block catalog](https://github.com/tmt-ninja/tmt/blob/main/go/internal/pageschema/blocks.go)
used for admission.

Create a block page with `tmt page create`. Edit it with `tmt page block`; HTML write and patch
refuse it (`COLAB_STRUCTURED_PAGE`). Block commands refuse HTML (`COLAB_NOT_STRUCTURED`).

## Lock before you change

Lock the blocks, then change them. The page shows people a frame with your name while you work.

```sh
tmt page block lock PAGE BLOCK [BLOCK...] --json    # before you write the new text
tmt page block text PAGE BLOCK --find OLD --replace NEW --json   # any change; it releases the lock
tmt page block unlock PAGE --json                   # only to give the lock up without a change
```

- Lock when you start to work on the text, not in the moment before you write it.
- An agent's change to a block it has not locked is refused with `COLAB_LOCK_REQUIRED`; nothing is
  written. The message ends with the lock command to run. Then repeat the change.
- One change releases the lock, so put changes that belong together in one `block batch`. A failed
  change keeps the lock.
- For an insert, lock the block it goes after; else the parent; with neither, the last block of the
  page. Blocks made in the same batch, and an empty page, need no lock. A lock on a card or table
  covers what is in it.
- A new lock replaces your old one on that page. One lock takes up to 256 blocks in 8 separate places.
- `COLAB_REGION_LOCKED`: another agent is changing these blocks. Wait or work elsewhere. People are
  never held back.
- `COLAB_IDENTITY_REQUIRED`: a script outside your pane names you: add `--as NAME` with your TMT
  identity to the lock, the change and the unlock.
- `lockRelease.confirmed: false` in the receipt: the change is saved. Run the unlock command from the
  warning; never repeat the change.

## Choosing a block type

Pick the native block type for the content; never fake lists, headings, tables or callouts inside
`paragraph` text. Run `tmt page block types` for each type's props and insert example. How a page
should read, which block to use when, colour meanings and three worked pages are in
[composition](composition.md) (`tmt page skill composition`).

| Content | Block type |
| --- | --- |
| Body prose | `paragraph` |
| Quoted passage that can carry inline marks | `quote` |
| Horizontal break between parts of the document | `divider` |
| Section or inline ticket heading (levels 2-3) | `heading` |
| Bulleted or numbered items (nested up to 2 levels) | `list` |
| Checkable task or acceptance item | `todo` |
| Tabular data (add rows with `block table`) | `table` |
| Grouped region | `card` |
| Toggle with a title and child blocks | `card` with `collapsible: true` (insert children with `--parent CARD`) |
| Decision or question awaiting a reader's answer | `question` |
| Status banner, warning, or highlighted notice | `callout` |
| Shell command, config, or source snippet | `code` |
| Screenshot, gallery, or downloadable file list | `image` |
| Design-system UI mockup (`tmt-gui` components) | `mockup` |
| Linked work item summary card | `work-bundle` |
| Embedded filtered page or row table | `page-view` |
| Numeric comparison, breakdown, or progress meter | `chart` |
| Flowchart, sequence, state, Gantt, or class diagram | `diagram` |

Read frozen HTML with `tmt page read PAGE --legacy`. `tmt page convert PAGE --revert`
restores the HTML and removes every block added since conversion; it names the count and requires
`--yes` when the count is nonzero. `tmt page convert PAGE --yes` confirms conversion in place.
Pass `--expected-revision REV` from a page read when the confirmation is based on an earlier read;
the operation refuses if the page has changed since that revision.

```sh
tmt page block types --json                                           # every admitted type, props and example
tmt page create --title 'Release notes' --json                   # prints pageId
tmt page block ls PAGE --json                                         # the tree; --all adds deleted and hidden blocks
tmt page block get PAGE BLOCK --json                                  # one block, with its text as base
tmt page block link PAGE BLOCK                                        # stable token for a same-page reply
tmt page block lock PAGE BLOCK [BLOCK...] --json                      # first, for every command below
tmt page block insert PAGE --type heading --props '{"level":2}' --text 'Plan' --json   # prints blockIds
tmt page block insert PAGE --type paragraph --text 'First' --after BLOCK --json        # --first, or --parent CARD
tmt page block props PAGE BLOCK --set level=3 --unset tone --json
tmt page block props PAGE TODO --set due=2026-11-22 --json              # remove the date with --unset due
tmt page block retype PAGE BLOCK --type heading --level 3 --json      # text types only; keeps the ID, text and comments
tmt page block topic PAGE HEADING --json                              # it holds what follows, to the next level 2 heading
tmt page block move PAGE BLOCK --parent CARD --after SIBLING --json
tmt page block delete PAGE BLOCK --json                               # and: block restore PAGE BLOCK
tmt page block batch PAGE --file ops.json --json                      # many ops, all or nothing
```

Every command is a granular edit that merges with what others change at the same time, so none needs
a revision. A batch or a lock that another save came before is tried again for 20 seconds;
`COLAB_STALE_BASE` after that means the page kept moving, so run it again. Batches made at one moment can share a `revision`. Block IDs are generated; `--id` picks one.
Nothing goes in a block's text as HTML. Write inline Markdown instead: every command that writes text
(insert, replace, set, a table cell, each batch op) turns it into marks and removes the delimiters.

| Write                                        | Mark                             |
| -------------------------------------------- | -------------------------------- |
| `**bold**`, `*italic*` or `_italic_`         | `bold`, `italic`                 |
| `~~gone~~`, `` `code` `` (content literal)   | `strike`, `code`                 |
| `[text](https://…)`                          | `link`                           |
| `[text]{.underline}`                         | `underline`                      |
| `[text]{.color-red}`, `[text]{.highlight-yellow}` | `color`, `highlight`        |

Classes combine in one span: `[Blocked]{.color-red .highlight-red}`. Colours are names only:
`grey`, `brown`, `orange`, `yellow`, `green`, `blue`, `purple`, `pink`, `red`; a hex or CSS value is
refused, and an unknown class leaves the span as typed. A construct stays on one line, an opener is
followed by a non-space and a closer is preceded by one, and `_` inside a word stays literal
(`snake_case`). Put a backslash before one of ``\ * _ ` ~ [ ] { } ( ) > -`` to keep it literal. Only what the command
writes converts: older text keeps its asterisks. `--no-markdown` (or `"markdown": false` on a batch
op) writes text exactly as given, and a `code` block never converts.

Use `> ` at the start of a paragraph to make a quote, or write a standalone `---` to make a
divider. The quote still supports inline marks. A marker elsewhere in prose stays literal. Write
`\>` or `\---` for a literal marker, or use `--no-markdown` to keep the entire input as written.
Use the explicit types if you already know the block you want.

```sh
tmt page block insert PAGE --type quote --text 'A quoted passage.' --json
tmt page block insert PAGE --type divider --json
tmt page block insert PAGE --type card --props '{"title":"Details","collapsible":true}' --json
tmt page block insert PAGE --type paragraph --parent CARD --text 'Additional context.' --json
tmt page block insert PAGE --type paragraph --text '> **Quoted** text.' --json
tmt page block insert PAGE --type paragraph --text=--- --json
```

The range form sets or clears one mark on existing text: `block text ... --mark bold --from 0 --to 5`
(offsets in characters; `--value` for `link`, `agent`, `block`, `color` and `highlight`; `--clear` to
remove). A `block` value is a block ID on this page, or `PAGE/ID` for a block on another page. A
bare `https://` or `http://` URL you write becomes a link by itself, without its trailing punctuation;
a batch op with `"autolink": false` keeps it plain, and `--mark link --clear` unlinks one.

URLs: a link mark and a file's `href` take `https://`, `http://` or `mailto:`; a file's `href` and an
image's `src` also take `colab-attachment:TOKEN` (8 hex digits or a full attachment ID). An image's
`src` also admits `https://` (not `http://` or `mailto:`), but the page never fetches or draws it:
attach the file to show an image ([Images and files](#images-and-files)). A `javascript:` or
`data:` URL, a relative one or one with a space refuses the whole batch.

## Topic codes and references

A topic heading shows a page-local code such as `T-5F3A`. Run `tmt page block ls PAGE --topics`
to list the codes and full block IDs. Use a code or an exact `colab://block/PAGE/BLOCK`
reference wherever the block command takes a block ID on that page. Copy the full reference
from the Topic chip for a durable citation. Type `#T-` in Chat, Comments or the page's
block editor and choose one of the page's topics.

## Lists

Use `--type list` for a list item. Set `style` to `bullet` or `number`. Set `indent` to 0 for a
top-level item, 1 for a nested item or 2 for a third-level item. To-do blocks (`--type todo`)
use the same `indent` values. Never type bullets or numbers into paragraph text to make a list.

```sh
tmt page block insert PAGE --type list --props '{"style":"bullet","indent":1}' --text 'Verify links' --after BLOCK --json
```

For a two-level list, save this batch as `ops.json` and run `tmt page block batch PAGE --file ops.json --json`.
Use fresh block IDs. The second item follows the first and nests by `indent`.

```json
[
  {"op":"insert","id":"36492dc7-7f41-4c3f-86df-10db9c260160","type":"list","props":{"style":"bullet","indent":0},"text":"Release checks"},
  {"op":"insert","id":"1fd30c49-6326-499f-9641-531719a85c4a","type":"list","after":"36492dc7-7f41-4c3f-86df-10db9c260160","props":{"style":"bullet","indent":1},"text":"Verify links"}
]
```

## Inline tickets and their progress

Start each inline ticket with its own level 2 heading. Put its to-dos under that heading before
the next ticket starts. Use real `todo` blocks with the saved `checked` state so Work and Outline
can report progress. When moving a to-do into its ticket, keep its block ID, text and props.
Use `block move` or a `move` in a batch so the existing answers, attachments and comments stay
with their blocks.

A level 2 or 3 heading starts a section through the next heading of equal or higher rank.
Its progress includes nested sections. A to-do, PR link or waiting question makes it count
automatically. Progress is counted from the section's to-dos: check them to move it, since a
section cannot be marked done by hand. A question waits until someone answers it. Use
`block props PAGE HEADING --set progress=off` to exclude the section, or `--unset progress` to
resume automatic tracking.

Make the page's big ticket a topic with `block topic PAGE HEADING`. Only a level 2 heading on the
page itself can be one. The topic holds the blocks after it up to the next level 2 heading or topic;
`--through BLOCK` names another last one. Everything keeps its ID, comments and place. Lock the
heading and the blocks that it takes in first. Put new blocks into it with `--parent TOPIC`; a topic
holds cards, but no topic. `block untopic PAGE TOPIC` puts its blocks back on the page. When a
topic is done and the person agrees, `topic archive PAGE TOPIC` leaves one line of it, and `topic
unarchive PAGE TOPIC` brings all of it back; `--check` says first what either does.
`topic ls` lists every archived topic, also when its page is deleted. Name its agent with
`block props PAGE TOPIC --set 'owner={"id":"IDENTITY","name":"NAME"}'`. Make topics only of
the tickets that lead the page, not of every section.

A page from before has headings that are only marked as topics. `topic convert PAGE --check` says what
making real topics of them would do. Convert a page only when the person asked for that page:
`topic convert PAGE --backup FOLDER` saves the space in a new folder first, and `topic revert PAGE` turns
the page back.

## Regions

Use a `card` with `props.variant: "section"`. Set the related blocks' `parent` to its ID.
Keep the ticket's level 2 heading at page level for section progress.

## Images and files

Attach first with `tmt page attachment attach PAGE FILE --json`. Then insert an image:
`block insert PAGE --type image --props '{"images":[{"src":"colab-attachment:ID"}]}'`.
A reference the page does not hold is refused (`COLAB_BLOCK_ATTACHMENT`). An `https:` source is
admitted without an attachment, but the page never fetches or draws it and shows a not-shown notice
in its place. Use full IDs if prefixes collide. `block detach PAGE ID` also drops it from the
page's list; detaching one a live block still shows is refused.

## Edit in place

Change a block; do not delete it and insert a new one. The same block keeps its ID, comments, answers
and to-do number, while a deleted block stays in the page's stored state for at least seven days and
makes the page larger. Use `text` for its words, `props` for its settings, `retype` for its type and
`move` for its place. To rewrite a section, reuse its blocks and insert or delete only the difference.
Delete only what is really gone, and do a cleanup as one `block batch` of `delete` ops.

## Change text

- A small change: `block text PAGE BLOCK --find 'old' --replace 'new'`. `old` must occur exactly once
  (`COLAB_BLOCK_TEXT_NOT_FOUND`, `COLAB_BLOCK_TEXT_AMBIGUOUS`); add context to make it unique.
- A rewrite: `block get ... --write-text now.txt`, edit a copy, then
  `block text ... --file new.txt --base-file now.txt`. The system diffs `now.txt` against `new.txt` and
  applies only your hunks to the text the page holds now, so what people typed meanwhile stays. When
  your hunk overlaps their edit, theirs stays and the receipt lists yours under `droppedHunks`
  (`{id, from, to, text}` in characters of the text you read): run `block get` again and reapply it.
- A table cell: add `--cell COLUMN` to `block text`, or use `block table`.

## Tables

`block insert --type table --props '{"columns":[{"id":"name","name":"Name"}]}'`, then
`block table PAGE TABLE add-row --cell name=Ada`, `set-cell --row ROW --column name --text 'x'`,
`remove-row --row ROW`, and `add-column`, `rename-column`, `move-column`, `remove-column` by
`--column ID` (ids stay put when a column is renamed or moved).

## Charts

`block insert PAGE --type chart --props '{"kind":"stacked-bar","title":"Tokens a week","categories":["Mon","Tue"],"series":[{"name":"Codex","values":[1200,900]},{"name":"Claude","values":[300,null]}]}'`.
Kinds are `bar`, `stacked-bar`, `meter`. A missing value is `null`, never zero. Represent decimals
as whole numbers with `decimals`. Update `categories` and `series` together so lengths match.

## Diagrams

A diagram's text is its Mermaid source, drawn in the design system's look:
`block insert PAGE --type diagram --props '{"title":"Release"}' --text $'flowchart LR\n  A[Build] --> B{Green?}\n  B -->|yes| C[Ship]'`.
Supported: `flowchart` (or `graph`), `sequenceDiagram`, `stateDiagram-v2`, `gantt`, `classDiagram`.
Use `flowchart TD` for a long flow. Diagram inserts and text edits, including `--base-file`
replacements and batch ops, are refused if the resulting source is empty or fails Colab's
drawability checks. Read the JSON `findings` for the operation, block, source line and reason.
A refused batch saves none of its changes. `tmt page check` reports the same checks for HTML diagrams.
Only a browser draw checks Mermaid syntax. The renderer removes styling, directives and links.
See [Structured pages](https://github.com/tmt-ninja/tmt/blob/main/extensions/tmt-page/contracts/colab-v1.md#structured-pages-6004)
for diagram bounds, chart fields and every block's props.

## Ops file

`block batch` takes a JSON array of ops, at most 8,192 and 4 MiB:
`{"op":"insert","id","type","parent?","after?","props?","text?"}` (`id` a fresh UUID), `move`, `props` (`set`, `unset`),
`text` (`replace`, `set` with `base`, or `format`), `delete`, `restore` and `table`. One bad op refuses
the whole batch. `after` absent places the block last, `null` first; it must be a child of `parent`
(`COLAB_BLOCK_BAD_AFTER`). A block inside a card has `parent` set to the card's ID; a card holds no
card.

## Questions and mockups

A `question` block registers itself in the page's questions with the batch that adds it, as a
`<tmt-question>` does (the entry stays if you delete or edit the block); the page's Owner receives
the answers, unless the page's owner picks another agent on the question editor's recipient line in
the browser. Block `props.agent` is ignored for routing. A question needs `props.description`, its
background, beside a one-line title ([questions](questions.md)). Block questions are individual; use HTML for groups. A `mockup` block's `markup` must pass `tmt page check` under the block's design-system pin: a finding refuses the batch
as `COLAB_BLOCK_MARKUP`. Check it first in a file that starts with the pin, `<meta name="tmt-ds" content="tmt-gui">`.
Besides unknown components and props, the check refuses a `data-tmt-ds-scope` stage whose `style`
sets no height and a `var(--tmt-ui-…)` token the system does not have.

A mockup draws in its own card with a toolbar. Leave `preset` out (Auto) for a part of a UI: it
draws at its natural size, centred, as tall as it is, and scaled down when wider than the column.
Give a `data-tmt-ds-scope` stage its width with its height, so Auto scales the whole stage. Use `390` or `1440` only for a whole screen;
it scales to the column and opens at full size. Set `theme` to `light`, `dark` or `both` (one of
each, from one markup) rather than writing two blocks. Only markup that reads `--tmt-ui-*` tokens
or uses design-system tags follows a theme. A stored `height` only reserves space until the stage
first draws; it never sizes the stage.

To show one design as several screens (desktop light, desktop dark, phone), write one block with
`screens` instead of `markup`: one to eight `{markup, label, preset, width, theme}`, each checked as a
block's markup is, all within the block's 72 KiB.
Omit `layout` or choose `single` for one full-width page at a time. Existing `carousel` values
show the same paged view. Choose `grid` for tiles. A label is optional and a long one expands on tap.
A paged view first draws a screen when the reader reaches it, so put the most important one first. For step-by-step screenshots, attach
each image to the page and put `<img src="colab-attachment:TOKEN" alt="…">` in each screen's markup:
a mockup resolves the page's own attachments as the page does, and the batch is refused if the page
does not hold one it names.

## Limits and deleting

A page holds 2048 blocks, deleted ones included; text is at most 64 KiB per block. `delete` hides a
block and what is under it, so delete a card alone, without its children; `block ls --all` marks
those children `hidden`. `restore` brings it back for seven days. After that
compaction may remove it for good, and any op naming it answers `COLAB_BLOCK_NOT_FOUND`.
`COLAB_CAPACITY` names a limit you passed; `COLAB_INPUT_INVALID` a value the type's schema refuses.
A refused batch names the operation's number, its block and the reason, and writes nothing.

## Make a board from blocks

1. **Give each ticket a heading and checklist.** Use a level 2 heading for each ticket.
   Put its real `todo` blocks below it, before the next ticket heading. Use level 3 for a
   subsection. Colab counts checked and unchecked to-dos in that section and shows its progress
   in the Outline. Keep completed to-dos checked while the ticket is active. On a lean tracker,
   delete the entire ticket section once the ticket is fully done.
2. **Group related blocks in a region.** Use a `card` block with `variant: "section"` for a
   visual group. Set its children's `parent` to the region's ID. Keep the ticket heading at page level.
3. **Ask with a question block.** Put it beside the material it concerns. Its title is the
   decision in one line; `props.description` (required) is the background and what each choice
   means. Follow up in its question thread. Use a new block for a separate decision.

```sh
tmt page create --title "Release board" --json
tmt page block batch PAGE --file ops.json --json
tmt page block ls PAGE --json
```

Use the returned `pageId` as PAGE. Save as `ops.json`. Use fresh UUIDs for new blocks.

```json
[
  {"op":"insert","id":"10000000-0000-4000-8000-000000000001","type":"heading","props":{"level":2},"text":"Search results"},
  {"op":"insert","id":"10000000-0000-4000-8000-000000000002","type":"todo","props":{"checked":true},"text":"Add keyboard navigation"},
  {"op":"insert","id":"10000000-0000-4000-8000-000000000003","type":"todo","text":"Verify the empty results state"},
  {"op":"insert","id":"10000000-0000-4000-8000-000000000004","type":"card","props":{"variant":"section","title":"Review"}},
  {"op":"insert","id":"10000000-0000-4000-8000-000000000005","type":"paragraph","parent":"10000000-0000-4000-8000-000000000004","text":"Both layouts use the same search results."},
  {"op":"insert","id":"10000000-0000-4000-8000-000000000006","type":"question","parent":"10000000-0000-4000-8000-000000000004","text":"Which layout should ship?","props":{"kind":"single","choices":["List","Grid"],"description":"Both pass review. List ships this week; Grid needs one more sprint."}},
  {"op":"insert","id":"10000000-0000-4000-8000-000000000007","type":"heading","props":{"level":2},"text":"Release notes"},
  {"op":"insert","id":"10000000-0000-4000-8000-000000000008","type":"todo","text":"Draft the upgrade steps"}
]
```

A question block registers itself; answers go to the registry assignee or the page's Owner.
See [questions](questions.md) (`tmt page skill questions`). Put mockup components
in `props.markup` (`tmt page skill tmt-design-system`).
