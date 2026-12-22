---
name: tmt-squad-page
description: Keep a squad's Colab page readable for the maintainer, with what needs an answer first, one topic per big piece of work and short to-dos. Load when a squad lead creates, reorders or updates the page where the maintainer follows and decides the squad's work.
---

# Squad page

One Colab page per squad is where the maintainer reads progress, tries results and
decides. GitHub Issues stays the tracker; the page says the same in plain words.

The installed guides own the tools: `tmt colab skill composition` (which block, how
much colour) and `tmt colab skill blocks` (commands). Read both before a redesign.
This skill owns only what makes a squad page work.

## Order

1. **State.** One callout: what happens now and what comes next, in two sentences.
2. **Waiting for the maintainer.** Only open decisions and actions, one to-do or
   question each, with what they have to do in the first words.
3. **Overview.** When there are three or more stages, a table: stage, what the
   maintainer gets from it, state, owner.
4. **One topic per big piece of work**, in working order.
5. **Other work.** One line each.
6. **Done and answered.** One collapsed card. Remove an entry once it is no longer useful.

## A topic

- Mark a level 2 heading with `topic: true`. Name the result, not the component.
- Open with one or two sentences: why, and what is different afterwards. Link the issue.
- Then short to-dos that someone can check off. Colab counts progress from them, so
  write no percentages. Tick one only when it is true for the reader: merged, or
  released if they must try it.
- End with the user-like QA run and the maintainer's own try-out when there is something to try.
- Use a diagram for parts and flow, a mockup for a screen, a table for a comparison.
  A list of long sentences usually wants to be one of them.

## Words

- Write in the maintainer's language, for someone who did not read the issue. Explain
  a name that means something else in another product.
- Keep a line to one fact. If it needs a second sentence, move the detail to the issue.
- Say what is proven, what was only read in the code and what is planned.
- The repository is public and the page can be shared: no unfixed security weakness, secret or host detail.

## Questions

- One decision per question block, beside its context, with a recommended choice first
  and what each choice costs in the description.
- Do not ask what the maintainer already decided, or what the lead can decide.
- After an answer: act, write the decision where it applies, tick the answer to-do and
  move the question to the collapsed card, all in the same turn.

## Updating

- Edit the block in place. A block keeps its comments and answers only while it keeps its ID;
  use `text`, `props` and `move`, not delete and insert.
- Change what is now false before you add anything. A page that only grows stops being read.
- Make a larger change as one `block batch`, then read it back and look at the drawn page.
- On `COLAB_CAPACITY`, export the page to a private folder, then follow the installed
  editing guide. Check the exit code of every write.

Example: the Core page's stages, each a topic with its own to-dos, under one overview table.
