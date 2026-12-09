# Questions on block pages

Use a question block for a decision that needs an answer. Put it in the ticket section beside
the passage it concerns, or inside the region that holds the related evidence. Use `single` for
one option, `multiple` when several options may apply, and `short` or `long` for a written answer.

Title = the decision, description = the background. The title (the block's `text`) is the decision
in one line, at most 200 characters. `props.description` is required: say what the answer decides
and what each choice means. It is plain text, takes line breaks and holds up to 2000 bytes. A batch
that asks without one is refused; so is removing one.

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

Use [blocks](blocks.md) for edits, or open **Edit question** from the block actions in the browser. Grouped questions require [legacy HTML pages](legacy-html.md) (`tmt colab skill legacy-html`).
