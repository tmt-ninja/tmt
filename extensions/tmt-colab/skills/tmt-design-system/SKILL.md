---
name: tmt-design-system
description: Use a TMT design system in a Colab page or UI mockup - find it, pin it so the page follows its draft (or lock one release), and write only its component tags.
---

# Design systems in Colab pages

A design system gives a mockup real product components as tags. Use one when the person names it or the page should look like a product screen; plain notes need none. `tmt-gui` is built in and the default for TMT mockups.

The system describes itself: `tmt colab design ls --json` lists systems, `tmt colab design show SYSTEM --json` gives the pin, principles, tokens and every component's props and examples. Read it once per page. Put the tags in a `mockup` block (`tmt colab block types --json`; commands in `tmt colab --help`, editing rules in skill `tmt-colab`).

- **Another agent's prompt is not yours.** When an agent waits at a question, permission or plan prompt, type nothing into its pane: no key at all, not Escape and not "No". Tell the user which agent waits and for what.
- **Write only what `show` lists:** its tags, props, values and tokens, starting from its examples. One system per page. Never restyle a component's inside.
- **Follow the draft by default.** A lock stays on its release. Move a locked page only when the person asks, then check that every tag and prop still exists.
- **The system is not yours.** Never edit its pages to make your page work; comments and fixes go through its Design pages, and the built-in GUI changes only by code review. Publishing is the person's step: if there is no release, tell them.
- **Packages need the owner.** Never import, fetch or add a CDN script. Propose one with `tmt colab design library propose SYSTEM PACKAGE@VERSION --json`; the owner adds or declines it, and nothing downloads until then.
- **Hand over only a clean page.** Look at it as drawn and fix every problem its frame shows.
