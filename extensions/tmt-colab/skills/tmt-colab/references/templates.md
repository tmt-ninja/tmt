## Templates

Templates start HTML pages. `tmt colab template ls` lists built-ins and saved pages.
A bare HTML create copies the space default. A create without `--html` starts a structured page.

Read the template before using it:

```sh
tmt colab template show NAME
tmt colab page create --html --reason "Reuse the saved page template" --title "Week 43" --template NAME
```

`show` lists each block's rules in order. Keep the structure, order and comments. Do not add sections the rules do not name. `page read PAGE` prints a user template's
full source.

A new page is an independent copy. Question blocks in the copy already name you and are already
registered and open; do not register them again, and answer them as you would any question
([questions](questions.md)).

To make a template of a page you wrote: `tmt colab template save PAGE --name NAME [--description
TEXT]`. The name is 1 to 40 of `a-z`, `0-9` and `-`, not one of TMT's. Write rules as one HTML
comment before each block, one line each; the template page shows each above its block to its owner
only. The page needs a layout and registered questions.
`template default NAME|ID` and `--reset` choose what a bare HTML create copies; `template remove
NAME|ID` only stops the page being a template. Errors name the fix (`hint:`).
