# Design system details

The skill `tmt-design-system` has the rules. These are the lists it leaves out.

## Words in another language

On a page in another language, give the words a component would otherwise show in English.
Each takes one comma list with an exact count; any other count keeps the English words:

| Tag | Prop | Words, in order |
| --- | --- | --- |
| `tmt-ui-work-row` | `words` | High |
| `tmt-ui-work-overview` | `words` | Open work by status |
| `tmt-ui-work-ratio` | `words` | accessible description (defaults to the counts and their labels) |
| `tmt-ui-work-done-chart` | `words` | Completed work, done |
| `tmt-ui-work-field-chips` | `words` | Priority, High, Next, Blocked, PR, Parent, Subpages |
| `tmt-ui-work-next-line` | `words` | Next, No ranked items |
| `tmt-ui-tree` | `label` and `filter-label`, each its own words | Tree; Filter |
| `tmt-ui-document-tabs` | `label` (its own words) and `words` | Open pages; Close, more, tabs, Close others, needs you |
| `tmt-ui-block-menu` | `hint-labels` | choose, insert, close |
| `tmt-ui-mockup-block` | `toolbar-labels` | Auto, Light, Dark, Both, Full screen, Close full screen, Mockup settings, This mockup sets its own colours |

A block menu's `items` name rows as `<id>:<label>` (the catalog row, with no English
description) or `<id>:<label>:<description>`, and `group:<id>:<heading>` renames a group
heading.

## Component libraries

In your own runtime 5 design system, declare only the groups a component uses in its
`libraries` list. Its factory receives them as `libs`, for example `({ html, libs }) => …`.

| Group    | Exports                                                                                                                       |
| -------- | ----------------------------------------------------------------------------------------------------------------------------- |
| `icons`  | `ArrowRight`, `Calendar`, `Check`, `ChevronDown`, `CircleHelp`, `Plus`, `Search`, `X`                                         |
| `layers` | `Dialog`, `DialogTrigger`, `DialogContent`, `DialogTitle`, `DialogDescription`, `Popover`, `PopoverTrigger`, `PopoverContent` |
| `dates`  | `parse(iso)`, `format(iso, pattern)`, `addDays(iso, days)`                                                                    |

- **Icons:** React SVG props such as `size`, `color` and `strokeWidth`. Example:
  `` html`<${libs.icons.Calendar} size=${16} aria-hidden="true" />` ``.
- **Layers:** Nest a trigger and content in the corresponding root. Roots take `defaultOpen`
  or controlled `open` and `onOpenChange`. A trigger takes children (or `asChild`); content
  takes children. Put a title and description inside dialog content, and label popover content.
  For example, with `const { Popover, PopoverTrigger, PopoverContent } = libs.layers`:
  `` html`<${Popover}><${PopoverTrigger}>Details<//><${PopoverContent} aria-label="Details">Saved<//><//>` ``.
- **Dates:** Pass an explicit `YYYY-MM-DD` date or ISO instant ending in `Z`, with no implicit
  current time or local time zone. `pattern` is a string of at most 64 characters. `days` is
  an integer within ±36,600. Invalid inputs return `null`; parsing and arithmetic return ISO
  UTC text. Example: `libs.dates.format('2026-12-11', 'YYYY-MM-DD')`.

The owner adds an exact `package@version` in Design → **Libraries** and confirms the one-time
download from esm.sh. Use a unique lowercase alias of 1–64 characters, starting with a letter
and using only letters, digits and hyphens. Built-in group names are reserved. List the alias
in `libraries` and use `libs[alias]` in the factory. Components and pages use the stored
library offline. Never import or fetch a package from a component or add a CDN script to a page.
When a component needs a package the system lacks, propose it; the owner adds or declines it in
the browser, and nothing is downloaded until they do:

```sh
tmt colab design library propose <system> <package>@<version> [--alias <alias>] --json
tmt colab design library proposals <system> --json   # pending, added or declined
```

A locked release requires its recorded built-in versions and the original added-library bytes.
