---
name: tmt-live-ui
description: Change how the Pages GUI looks or moves in a live window with hot updates. Load when somebody asks to change, polish or try out anything visible in the GUI - colour, spacing, layout, type, panels, motion. Owner - tmt-gui.
---

# Live UI window (`tmt-live-ui`)

## Principles

- Make visible UI changes in the live window, in small steps: edit, look, correct.
- With the owner, use their real page through `live-ui.mjs`, so that they see each change at once.
  Alone, use a page of your own: `live-ui.mjs --world`; `--help` says what it needs.
- The window is for making, not for proof. The proof comes from the built app, before the merge.
- Start from the tag of the running Pages release, so that the page and the service match.
- The person starts and closes the window on their own service. An agent edits the files. It
  never starts, pairs, restarts or stops that service.

## Start

1. Make a worktree from the tag of the running release. `tmt page --version` names the
   installed one; if the window refuses, the terminal names the running one.

   ```sh
   git fetch origin tag tmt-page-v<version>
   git worktree add -b <branch> <worktree> tmt-page-v<version>
   cd <worktree>/typescript && pnpm install --frozen-lockfile
   pnpm --filter @tmt/colab-app exec playwright install chromium
   ```

2. Give the person this command, with the work number of a page that shows the part to change:

   ```sh
   node <worktree>/extensions/tmt-page/scripts/live-ui.mjs W-116 <worktree>
   ```

   It makes a private backup, then opens a window of its own. The terminal stays open.

3. The first time, the person runs `tmt remote pair --no-open` in another terminal, opens the
   link in the first tab, and then opens the printed page there.
4. "development UI" at bottom left says that the tab shows the worktree.

## Work

Change one thing, save, and let the person look before the next. Styles and most components
update in place. The person's words decide; write down what they chose.

The window takes edits to the style sheets, `page-outline.tsx`, `page-rail.tsx` and
`panel-push.ts`. It also takes uncommitted edits to `document-tabs.tsx`,
`page-header-actions.tsx`, `work-band.tsx`, `router.tsx` and `use-page-panels.ts`; it refuses
once one of these five is committed. The other app sources, the shared components in
`design/browser-ui/src` and everything that speaks to the service must equal the release.

## What is real

The first tab runs the worktree's UI on the real service. Edits, comments, Chat and requests to
agents are real and stay. If the page is shared, the others see each edit too. Try things out
only on a page that may change. Other tabs, also in this window, show the installed app.

## End

Close the first tab. That stops the hot updates and ends the command. The service, its pages
and the pairing stay as they are. The backups stay in `~/.tmt-live-ui`; only their owner
removes them.

## When it refuses

A refusal protects the real pages. Remove its cause, never the check. The message is in the
terminal; the tab may only say that Work is not answering.

| Message                                  | Next step                                                                                  |
| ---------------------------------------- | ------------------------------------------------------------------------------------------ |
| `Pages … does not match this checkout …` | Fetch that tag, or take back edits outside the list above and commits of those five files. |
| `Expected the existing Remote service …` | The person checks `tmt remote status`; it must run on port 50711.                          |
| `Backup failed …`                        | The person runs `tmt page backup FOLDER` and reads its error.                              |
| `Port 5173 …`                            | Close the live window that is already open.                                                |
| `Could not start development UI …`       | Install the worktree's dependencies and Playwright Chromium.                               |

After an upgrade of Pages, start again from the new tag. If the change needs a file outside the
list, build the app and show it another way.

## Proof before the merge

1. Close the window. Bring the change onto `main` in the PR's branch and
   [build the app](../tmt-colab/references/development.md#app-and-browser-client).
2. Capture the built app at 1440 and 390, light and dark, beside the named reference, as
   [visual review](../tmt-ui-ux-design/references/visual-review.md) asks.
3. Check motion in the built app: that it runs, its timing, and that reduced motion stops it.
4. Give the person the built result to confirm. A change that looked right in the window and
   not in the build is not done.
