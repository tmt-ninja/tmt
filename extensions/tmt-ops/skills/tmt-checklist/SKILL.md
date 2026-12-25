---
name: tmt-checklist
description: Add, list and complete items on your own conversation checklist, the list the Ops board shows next to you. Use when asked to "add to the checklist", to track a follow-up for the person you work with, or when a message references an item as #Title (3f2a). Not tmt notes and not your provider's todo tool.
---

# Your conversation checklist

The list the person you work with sees beside you on the Ops board. Use it for follow-ups they should see; private context goes in `tmt notes`, scratch steps in your own todo tool.

`tmt ops sq checklist` acts on your own list: `add`, `ls`, `done`. Run `tmt ops sq checklist --help` and each command's `--help`. If you are on several squads, pass the room it names.

- **Another agent's prompt is not yours.** When an agent waits at a question, permission or plan prompt, type nothing into its pane: no key at all, not Escape and not "No". Tell the user which agent waits and for what.
- Name an item as `add` prints it, `#Title (3f2a)`; the short ID in brackets is what `done` takes. If an ID is ambiguous, choose from the candidates shown, do not guess.
- Never mark someone else's item done unless you were asked to or did exactly that work. Items the person added are theirs: leave them open unless they ask.
- Items are visible on the board: never put secrets in them. Short title, detail in the body.
- Editing, archiving, reordering and deleting stay with the board.
