## Block page look

Use heading, paragraph, table and callout blocks for the document. Put product markup in a mockup block. Add the blocks together with `tmt colab block batch`.

## Legacy HTML styling

The frame supplies design tokens (`--tmt-ui-*`), components and the theme. With `tmt-starter`,
a `tmt-ui-` class or `<tmt-icon>`, normal headings, lists, tables and code receive the shared
editorial look. Set both a body background and a text colour, or neither. The
[starter](#legacy-html-styling) adds spacing and two colour helpers. Use the
[HTML walkthrough](legacy-html.md) for layouts and [components](components.md) for samples.
## Tailwind utilities

Utilities compile with the design system's roles, such as `text-secondary bg-sheet border-rule flex gap-2`.
Use them around and between design-system components, never to restyle a component's inside
(its own classes and parts stay as published). Use an inline `style` only for a one-off value the
theme cannot express. Do not use a colour Tailwind's default palette names (`bg-blue-500`): it does not exist
here. Write each class name in full (a lookup of complete names, never `text-${state}`). Mark every state with a symbol and a word, never colour alone.

### Theme base layer

React pages use the frame's paper colour. Code scrolls inside its block.
Use the focus colour for rings or outlines.

The app already shows the brand, page title and actions. Do not add a site header,
navigation, product mark or wordmark, or any sticky or fixed bar. Begin with the
content; the user sees one page header.

The app sets root data-theme (light or dark) before scripts and on live changes,
overwriting any author-pinned value, and the design tokens follow it: colour with the `--tmt-ui-*`
variables. CSS keyed only on prefers-color-scheme follows the OS.

For a fixed look, paint the page yourself: set the body background and text colour, and the components take
the scheme you paint (a page painted light stays light under a dark viewer). Author CSS owns colours and
backgrounds. A downloaded `page.standalone.html` carries the design system and follows the OS.

Use [answer-block markup](questions.md) for questions: one topic/section per
`tmt-questions` group, with long explanatory prose outside the group. The app draws
the tabs, state, choice tiles and Send controls; do not hand-build forms or import
the React browser leaf into authored HTML. The group heading inherits page ink;
its muted `Q:` prefix and the pinned light answer card are supplied by Pages.

<!-- BEGIN generated page style -->

```html
<style>
@layer tmt-starter {
  * { box-sizing: border-box; }
  body {
    max-width: 1280px;
    margin: 0 auto;
    padding: 16px;
  }
  section { margin: 0 0 16px; }
  section > :last-child { margin-bottom: 0; }
  .muted { color: var(--tmt-ui-color-secondary); }
  .waiting { color: var(--tmt-ui-color-waiting); }
}
</style>
<!-- Examples to copy with fresh UUIDs (this comment is inert); see tmt colab skill legacy-html
<tmt-questions data-id="20000000-0000-4000-8000-000000000001">
  <p data-title>One decision</p>
  <tmt-question data-id="10000000-0000-4000-8000-000000000001" data-kind="single" data-agent="Your agent name">
    <p data-question>Which option?</p>
    <span data-choice>First</span><span data-choice>Second</span>
  </tmt-question>
</tmt-questions>
<tmt-read data-id="10000000-0000-4000-8000-000000000002" data-agent="Your agent name" data-why="Read before choosing">
  <h2 data-title>Requirements</h2>
  <p>The passage.</p>
</tmt-read>
-->
```

<!-- END generated page style -->
