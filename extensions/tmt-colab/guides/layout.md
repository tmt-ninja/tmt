# Page layout

The app controls each page's frame: the column width, the side gutters and the vertical gap between
top-level blocks. You own the content: colours, type and the layout inside each block.

## Layouts

- `column`: one centred column for reports or review.
- `full`: the same frame with edge-to-edge blocks.
- `canvas`: the page draws its own frame.
- `freeform`: legacy pages that never chose a layout.

## Choose at creation

Follow the [HTML walkthrough](legacy-html.md). `canvas` needs `--reason`, one line saying why the
page draws its own frame. Use `tmt colab page layout PAGE column` to change an existing page,
and `tmt colab show PAGE --json` to inspect it. There is no way back to `freeform`.

## The frame

The top-level elements of `body` share a column up to 1280 px, with 16 px margins on a narrow
window and 16 px between blocks. Group related elements in one section. The trusted question and
review controls share the column.

## Two declarations

Both go on a top-level block. They are the only way to change the frame.

- `data-width="full"` runs the block edge to edge in `column` or `full`.
- `data-gap="tight"` or `"loose"` changes the gap above to 8 px or 40 px.

```html
<section>
  <h2>Release status</h2>
  <p>Two checks are still running.</p>
</section>
<section data-gap="tight">
  <table>
    <tr><td>Build</td><td>✓ Done</td></tr>
  </table>
</section>
<div data-width="full">
  <img src="colab-attachment:9c01aa3e" alt="Timeline" width="1600" height="400" style="width: 100%; height: auto">
</div>
```

A `data-width="full"` block gets its horizontal padding from Pages, which puts its text on the
column. Put your own horizontal padding on a child element.

## What CSS may change

The app overrides these, even with `!important` in a stylesheet. On a top-level block: `width`,
`min-width`, `max-width`, margins and the gap between blocks, plus the horizontal padding and
borders of a `full` block. On `<html>` and `<body>`: horizontal margin, padding and borders, and
the `body`'s `display` and width. Do not set them; they have no effect.

Everything else stays yours: colours, backgrounds, type, a column block's padding and borders,
vertical `<body>` spacing, and any layout inside a block (grid, flex, tables).

An inline `style` attribute with `!important` can still win, and then the block no longer sits on
the column or lines up with the app's controls. The frame is a cosmetic projection, so use the
two declarations instead.

The `body` rule in the [page-style](page-style.md) starter (`max-width`, centred) is for `canvas`
and `freeform` pages; a framed page ignores it.

For the markup that fits inside a block, read [components](components.md)
(`tmt colab skill components`).
