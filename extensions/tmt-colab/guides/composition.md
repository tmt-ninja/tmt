# Composing a block page

A valid page is not yet a good one. This guide is about how a page of blocks reads: its order, which
block carries what, and how much colour it uses. Commands, props and the Markdown syntax are in
[blocks](blocks.md) (`tmt colab skill blocks`); `tmt colab block types` lists every prop.

## Page rhythm

1. The page title is the top heading; headings in the page are levels 2 and 3 only.
2. One opening line: a paragraph with the outcome or the state. Use a callout instead only when
   the state is the news (blocked, waiting on someone).
3. H2 sections, in the order the reader needs them. Use H3 only to split a long H2, and never
   skip a level.
4. Keep a section to about seven blocks. Past that, split it, or move the detail to a sub-page
   ([work](work.md)).
5. Stop when the reader has the state, the decision and the next step. Skip any closing summary
   that repeats the top.

## Which block, and when not

| Block | Use it for | Not for |
| --- | --- | --- |
| `callout` | A state the reader must not miss. `tone` is `working`, `waiting`, `review` or `blocked` | Decoration, or a second opening line. At most one per section and three per page |
| `table` | Three or more items compared on the same fields | Two items (write a sentence), or prose in cells |
| `chart` | Numbers across categories or periods (`bar`, `stacked-bar`) or progress to a total (`meter`) | A single number (write it), or more series than a reader can name |
| `diagram` | A flow, a sequence or a set of states | A list drawn as boxes |
| `card` | A group of blocks that belong together, such as a `section` card around a question and its context | A frame around one paragraph |
| `quote` | A short passage from a review, decision or source | Your own summary of the passage |
| `divider` | A break between distinct parts of a page | A line under every heading |
| Toggle (`card` with `collapsible: true`) | Optional evidence or reproduction steps behind a clear title | The outcome, recommendation or next step |
| Topic (`heading` level 2 with `topic: true`) | The page's big ticket, which the outline and page mark out | Every section, or a level 3 heading |
| `question` | One decision, next to the context it needs | Several decisions in one block, or a question the page answers itself |
| `todo` | Work that someone checks off. It drives the section's progress | Status words in a list |
| `image` | Evidence: screenshots before and after, each with a caption that says what to look at | Decoration |
| `mockup` | A UI proposal made of design-system tags (`tmt colab skill tmt-design-system`). Leave `preset` out for a part of a UI; `390` or `1440` only for a whole screen; `theme: both` for light and dark from one markup; a `data-tmt-ds-scope` stage sets its width with its height, so Auto scales it whole | A screenshot of something that already ships |
| `code` | Commands, configuration and output a reader copies | One identifier in a sentence (use inline code) |

## Inline formatting and colour

- Bold the one phrase a skimming reader must catch, at most one per paragraph.
- Use inline code for identifiers, commands, paths and flags.
- Write `[the PR](https://…)` instead of pasting a bare URL in the middle of a sentence.
- Use strike only for something that was true and no longer is, such as a slipped date.
- Use underline only where the reader must notice a word that is not a link. It is rare.
- Colour carries a fixed meaning, and the same name means the same thing on every page:

  | Name | Meaning |
  | --- | --- |
  | `yellow` | Needs attention |
  | `red` | Blocked or at risk |
  | `green` | Done or approved |
  | `blue` | Information or a reference |
  | `grey` | De-emphasised: superseded or optional |

- Highlight a few words, never a sentence or a whole paragraph. Use at most two colours on a
  page; one is better.
- Colour is never the only signal: the words carry it too (`[Blocked]{.highlight-red} on review`).
- `[text]{.color-<name>}` colours the text and `[text]{.highlight-<name>}` sets the background.
  The other names (`brown`, `orange`, `purple`, `pink`) have no fixed meaning, so leave them out
  of status pages.

## Recipes

Each recipe is one `block batch` file (`tmt colab block batch PAGE --file ops.json --json`) for a
new page made with `page create`. On a page that has blocks, [lock](blocks.md#lock-before-you-change) first. Text is written as Markdown, which the command line converts.
Replace every `id` with a fresh UUID (`uuidgen | tr A-Z a-z`).

### Status page

An opening line, a working callout, then Done, Next and Risks. Progress comes from the to-dos.

```json
[
  {"op":"insert","id":"20000000-0000-4000-8000-000000000001","type":"paragraph","text":"Search ships on **Friday**; the empty state is the last open item."},
  {"op":"insert","id":"20000000-0000-4000-8000-000000000002","type":"callout","props":{"tone":"working","heading":"On track"},"text":"Release candidate `rc.2` is in review."},
  {"op":"insert","id":"20000000-0000-4000-8000-000000000003","type":"heading","props":{"level":2},"text":"Done"},
  {"op":"insert","id":"20000000-0000-4000-8000-000000000004","type":"todo","props":{"checked":true},"text":"Keyboard navigation"},
  {"op":"insert","id":"20000000-0000-4000-8000-000000000005","type":"todo","props":{"checked":true},"text":"Result counts"},
  {"op":"insert","id":"20000000-0000-4000-8000-000000000006","type":"heading","props":{"level":2},"text":"Next"},
  {"op":"insert","id":"20000000-0000-4000-8000-000000000007","type":"todo","text":"Empty results state, [design](https://example.com/empty-state)"},
  {"op":"insert","id":"20000000-0000-4000-8000-000000000008","type":"chart","props":{"kind":"bar","title":"Open issues by area","categories":["Search","Filters","Export"],"series":[{"name":"Open","values":[3,1,0]}],"max":5}},
  {"op":"insert","id":"20000000-0000-4000-8000-000000000009","type":"heading","props":{"level":2},"text":"Risks"},
  {"op":"insert","id":"20000000-0000-4000-8000-000000000010","type":"paragraph","text":"[Needs attention]{.highlight-yellow}: the export API change waits on Core review."}
]
```

### Decision page

Context, the options compared in one table, a recommendation, then the question.

```json
[
  {"op":"insert","id":"30000000-0000-4000-8000-000000000001","type":"paragraph","text":"Search results need one layout for phones and desks."},
  {"op":"insert","id":"30000000-0000-4000-8000-000000000002","type":"heading","props":{"level":2},"text":"Options"},
  {"op":"insert","id":"30000000-0000-4000-8000-000000000003","type":"table","props":{"columns":[{"id":"option","name":"Option"},{"id":"phone","name":"Phone"},{"id":"cost","name":"Cost"}]}},
  {"op":"table","id":"30000000-0000-4000-8000-000000000003","action":"add-row","row":"30000000-0000-4000-8000-000000000011","cells":{"option":"List","phone":"Reads well","cost":"Small"}},
  {"op":"table","id":"30000000-0000-4000-8000-000000000003","action":"add-row","row":"30000000-0000-4000-8000-000000000012","cells":{"option":"Grid","phone":"Two columns, cramped","cost":"Medium"}},
  {"op":"table","id":"30000000-0000-4000-8000-000000000003","action":"add-row","row":"30000000-0000-4000-8000-000000000013","cells":{"option":"List and grid toggle","phone":"Reads well","cost":"Large"}},
  {"op":"insert","id":"30000000-0000-4000-8000-000000000004","type":"heading","props":{"level":2},"text":"Decision"},
  {"op":"insert","id":"30000000-0000-4000-8000-000000000005","type":"card","props":{"variant":"section","title":"Choose a layout"}},
  {"op":"insert","id":"30000000-0000-4000-8000-000000000006","type":"paragraph","parent":"30000000-0000-4000-8000-000000000005","text":"Recommended: **List**, the only option that reads well on a phone at a small cost."},
  {"op":"insert","id":"30000000-0000-4000-8000-000000000007","type":"question","parent":"30000000-0000-4000-8000-000000000005","text":"Which layout should ship?","props":{"kind":"single","choices":["List","Grid","List and grid toggle"],"description":"The table above compares the three. List is recommended; the toggle costs the most."}}
]
```

### Review page

One review callout, the change and its original feedback, the proposal, then findings as to-dos.
Put optional verification details in a Toggle beside the proposal.

```json
[
  {"op":"insert","id":"40000000-0000-4000-8000-000000000001","type":"callout","props":{"tone":"review","heading":"Ready for review"},"text":"The settings panel moves into one sheet on phones."},
  {"op":"insert","id":"40000000-0000-4000-8000-000000000002","type":"heading","props":{"level":2},"text":"What changed"},
  {"op":"insert","id":"40000000-0000-4000-8000-000000000003","type":"quote","text":"Keep every setting on one sheet at phone width."},
  {"op":"insert","id":"40000000-0000-4000-8000-000000000004","type":"heading","props":{"level":2},"text":"Proposal"},
  {"op":"insert","id":"40000000-0000-4000-8000-000000000005","type":"mockup","props":{"system":"tmt-gui","preset":"390","markup":"<main><h1>Settings</h1><p>Every option on one sheet.</p><tmt-ui-button>Save</tmt-ui-button></main>"}},
  {"op":"insert","id":"40000000-0000-4000-8000-000000000009","type":"card","props":{"title":"Verification details","collapsible":true,"collapsed":true}},
  {"op":"insert","id":"40000000-0000-4000-8000-000000000010","type":"paragraph","parent":"40000000-0000-4000-8000-000000000009","text":"At 390 px, tab from the last option to Save and confirm that focus stays in the sheet."},
  {"op":"insert","id":"40000000-0000-4000-8000-000000000006","type":"heading","props":{"level":2},"text":"Findings"},
  {"op":"insert","id":"40000000-0000-4000-8000-000000000007","type":"todo","text":"Save sits under the fold at `390` px"},
  {"op":"insert","id":"40000000-0000-4000-8000-000000000008","type":"todo","props":{"checked":true},"text":"Labels match the [style guide](https://example.com/style)"}
]
```

Then add the screenshots under What changed. The page draws only attached images, never an
`https:` source. Attach each file with `tmt colab attachment attach PAGE before.png --json`,
then insert one image block with both attachment IDs:

```sh
tmt colab block insert PAGE --type image --after 40000000-0000-4000-8000-000000000002 --props '{"layout":"grid","images":[{"src":"colab-attachment:BEFORE-ID","alt":"Settings before","caption":"Before: two stacked panels"},{"src":"colab-attachment:AFTER-ID","alt":"Settings after","caption":"After: one sheet"}]}' --json
```

## Before you hand the page over

Read the page back with `tmt colab block ls PAGE --json` and check:

- Every H2 has content, and heading levels never skip.
- Callouts: at most one per section and three per page, each with a `tone` that matches its words.
- No section runs past about seven blocks.
- Colour and highlight sit on short spans only, with the meanings above, and at most two names
  per page.
- Links have readable text, not a pasted URL in mid-sentence.
- Tables keep to four columns or fewer, since a phone scrolls a wider table sideways.
- A refused batch saved nothing: read its `findings`, fix the ops and run the whole file again.
- A saved batch has passed the drawability checks for diagrams and the page check for mockup
  markup, which for the built-in `tmt-gui` includes its design-system checks. Mermaid syntax and
  another system's problems show only when the page is drawn, so open the page and look at every
  diagram and mockup before handing it over.
