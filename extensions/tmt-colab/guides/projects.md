## Projects

Projects organize the owner's page list (a page can be in several); display-only, unsigned.
Commands: `tmt colab project add|remove PAGE NAME...`, `project create NAME`, `project ls`,
`project rename NAME NEW`, `project delete NAME` (rename merges onto an existing project;
rename and delete reach archived pages and never delete one). A name is 1 to 32 characters (no control characters, no edge or
doubled spaces); a page is in at most 8. `add` and `remove` replace the page's set (last
writer wins); `changed:false` means no change. `ls` and `show --json` list each page's
`projects`; `ls --project NAME` filters. `pin|unpin PAGE`: Home order (20 max).

Pin up to 20 projects with `project pin NAME [--position N]` and remove with `project unpin NAME`.
`project ls` reports `pinned` and `pinsAutomatic` (recent projects before the first manual pin).

In the page list, **Save as shortcut** stores filters, sort and tab; use **Manage shortcuts** to
edit, reorder or delete shortcuts. Shortcuts are saved in this browser on this machine, per space;
they are not synced or shared. Explicit project pins seed shortcuts once. Failed storage writes
keep the draft and report the error.

## Work order

Ben and leads reorder project work. Read the owner's current order with
`tmt colab work order show PROJECT --json`. Use its revision with
`tmt colab work order move PROJECT ITEM --last --revision REV --json`.
Use `--before ITEM` to insert before another ranked item or `--unrank` to remove the
position. Read `itemDetails` for numbers and titles. A stale move returns the order in `error.current`; review it before moving again. Moving an item sends no message.

The owner generates the work-number prefix from the project name. Set it with
`tmt colab project set NAME --prefix PREFIX` before the first number is issued. After issuance the prefix stays fixed, including
when the numbered item is deleted.

For title-matched pull requests, set the project’s GitHub repository with
`tmt colab project set NAME --repo OWNER/REPO`. Use `--clear-repo` to remove it.
Explicit PR links still work without a configured repository.
