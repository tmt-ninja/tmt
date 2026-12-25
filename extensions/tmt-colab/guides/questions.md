# Questions on block pages

Use a question block for a decision that needs an answer: a question asked in a paragraph has no
answer path, and a write or `page check` that sees prose ending in `?` says so
(`block-prose-question`, `prose-question`). Put it in the ticket section beside
the passage it concerns, or inside the region that holds the related evidence. Use `single` for
one option, `multiple` when several options may apply, and `short` or `long` for a written answer.

Title = the decision, description = the background. The title (the block's `text`) is the decision
in one line, at most 200 characters. `props.description` is required: say what the answer decides
and what each choice means. It holds up to 2000 bytes and keeps its line breaks. It may use
**bold**, *italic*, `code`, [links](https://example.com) and `-` or `1.` lists; nothing else is
formatted, so plain text reads the same. A batch that asks without one is refused; so is removing
one.

```json
{"op":"insert","id":"10000000-0000-4000-8000-000000000006","type":"question","text":"Which layout should ship?","props":{"kind":"single","choices":["List","Grid"],"description":"Both layouts pass review.\nList: ships this week.\nGrid: needs one more sprint for the empty state."}}
```

A question made before descriptions still works. `tmt colab question ls PAGE --json` marks it
`"description":"missing"`; add one with `tmt colab block props PAGE BLOCK --set description=TEXT`.

Copy the question in the [board example](../SKILL.md#make-a-board-from-blocks).

A block batch registers each question automatically. Answers follow the registry assignee or the page creator.
Single- and multiple-choice questions provide **Other…** with a text field by default.
List your authored choices in `props.choices` and leave the built-in choice to Colab.
After an answer, open the answered question to read its conversation. Use **Follow up** in that
thread for clarification about the same decision. Use a new question block for a separate
decision. Read the thread before acting on an earlier answer that has since changed.

When the answer leads to a narrower question on the same decision, ask the next round in the same
block once it is answered or handled; the earlier rounds stay folded under it with their answers:

```sh
echo '{"choices":["List now, Grid next sprint","Grid only"],"description":"You chose Grid. Pick the rollout."}' > round.json
tmt colab question reask PAGE BLOCK --file round.json --json
```

The file may also set `title`, `kind` and `other`; the rest stays. An open question is edited in
place instead. Answers to round 2 on read `Answer to “<question>” (round 2): …`, and
`question ls` lists each earlier round with its answer. At most 10 rounds.

Use [blocks](blocks.md) for edits, or open **Edit question** from the block actions in the browser. Grouped questions require [legacy HTML pages](legacy-html.md) (`tmt colab skill legacy-html`).
