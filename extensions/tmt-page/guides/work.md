# Page work

A page can have a two-line summary and ordered sub-pages. Give each part its own page when it
needs its own discussion or owner. To track work within one page, use [heading sections](blocks.md#inline-tickets-and-their-progress).
`tmt page state PAGE todo|in-progress|done --json` sets manual state. The status popover shows computed progress.

`tmt page ls --json --work` adds counted sections, to-dos, project orders and each page's `status`;
`unchecked` means that only opening the page can tell. Section progress
counts headings; page progress counts direct children. `sectionsOmitted` flags an incomplete
listing. Use `tmt page work order show PROJECT --json` for `projectOrdersOmitted` entries.

Resolve an Ops Work reference with `tmt page show tmt/page/COLAB-119 --json` or
`tmt page show COLAB-119 --json`. The exact number is scoped to the selected local owner space.
Pages return the usual `show` response. Use its page ID with `tmt page read PAGE --json`
for the source. A to-do returns `kind: "todo"`, `pageId`, `blockId`, `workNumber`, `revision`
and the current `block`, even when the Work summary omits it. A reserved number whose page or
to-do is unavailable yields an error.

A request from a comment on a block page can end with a to-do it became: `To-do: TEXT` and
`Check it when done:` with the `block lock` and `block props` commands. Run that line when the
work is done; the to-do is added only once the request is sent, and a reply never checks it.

```sh
tmt page subpage create PAGE --title 'Write the guide' --json   # makes a page and attaches it; prints childPage
tmt page subpage attach PAGE CHILD --json                       # an existing page; --before SUBPAGE to place it
tmt page subpage move PAGE CHILD --before SUBPAGE --json        # without --before it goes last
tmt page subpage detach PAGE CHILD --json                       # the page itself stays
tmt page subpage ls PAGE --json
tmt page summary set PAGE --line1 'Release plan' --line2 'Read before the release' --json
```

Archive freezes writes (`tmt page archive PAGE`); `tmt page unarchive PAGE --json` restores them.
An archived child keeps its link and leaves the progress count. Summary lines are 24 and 60
characters: current state and next step.

Every change applies to the page's current revision, or to `--expected-revision` when you pass one;
`COLAB_STALE_BASE` means the page changed, so read it again. An invalid value refuses the whole
change.

## HTML checklists

Under an HTML page's `h2` or `h3`, use native task checkboxes outside forms and fieldsets:

```html
<h2>Release checklist</h2>
<ul>
  <li><label><input type="checkbox" checked> Draft the notes</label></li>
  <li><label><input type="checkbox"> Review the notes</label></li>
</ul>
```

This section shows 1/2. An enclosing section also includes those two tasks. On an owner device,
click the checkbox and confirm the saved change in Pages. Work and the outline update when the
save lands, and the tick survives reload. If the page changed before the save, review the latest
state and select the task again. A shared reader's toggle stays in its frame. Saving a source edit
that adds or removes `checked` also records progress.

## Team Work pages

Each squad has one Work page, kept by its lead. Mark it with the team name:
`tmt page set PAGE --team tmt-gui --json`, and remove it with `--clear-team`. A team name is
1 to 64 lowercase letters, digits and hyphens. A team has one page: naming a team another page
holds is `COLAB_TEAM_TAKEN` (`reason` `team-taken`), and the message names that page; clear it
there first. Archiving a page frees its team for another page. A lead whose member leads a squad attaches that member's Work page under their own
with `tmt page subpage attach`. Members without a squad appear on the lead's page through the
to-dos assigned to them (the to-do's `assignee`). The Team tab in Work shows the tree, and each row's progress
and waiting count include everyone below.

An owner can also choose **More → Set as team Work page…** in the browser. Enter the team
name, then save. Select **Choose a parent Work page after saving** to use the existing parent
picker after the team has been confirmed. The parent is a separate change and must be confirmed
in that picker. Use **Clear team** to remove the assignment without moving the page.

## Agent pages

Each saved agent has a page of its own, titled with its name and owned by it. The Pages service makes
the missing ones at start, every 10 minutes, and soon after an identity change when
`tmt extension hooks enable colab` is on; `tmt page agents sync --json` makes them now. A new
agent page goes under its squad's Work page when exactly one squad room lists the agent;
otherwise it starts at the top. A page that gets its first team name takes in the pages at the top
of the squad's present agents, once; a page that you take out again stays out. A renamed agent's page follows the new name. An archived or deleted
agent page is not made again: bind another page with `tmt page set PAGE --agent NAME`
(`COLAB_AGENT_TAKEN` while another page holds it), or remove the binding with `--clear-agent`.
When an agent is gone, its page is archived if nobody used it, and comes back with the same agent;
a page that you archive or bring back yourself stays as you left it.
`tmt page settings agent-pages off` stops all of this.

## Link rules

A page has one parent, a link never closes a loop, and sub-pages nest at any depth. An attach that
breaks a rule is `COLAB_LINK_REFUSED` with a `reason`: `second-parent` (another page lists it; the
message names that page), `cycle` (the page itself or a page above it), `unavailable` (not a page
of this space) or `invalid-hierarchy` (existing links already conflict). Two writers can still race
into a page with two parents or a loop; `tmt page show PAGE --json` flags them in `page.warnings`.
Detach bypasses hierarchy conflicts. The parent owns the link and must be writable. For an archived
parent, run `tmt page unarchive PARENT`, `tmt page subpage detach PARENT CHILD`, then
`tmt page archive PARENT` to restore its archived state.

For `COLAB_WORK_NOT_MIGRATED`, run `tmt page serve`. The old tasks are backed up in the space's
`migrations/5825/<pageId>.json`. Do not recreate old tasks yourself: tell the person where the copy is.

`subpage create` checks the parent before creating a page. Unarchive an archived parent first. It then
makes an empty structured page and attaches it. Use `--html` for an HTML
page with the title as its heading. If the
attach fails it prints the page it made and the `subpage attach` command that finishes; it never
searches for a page to adopt, so running it again makes another page.
