import fs from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { pageAction } from '../test/page-actions.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { openPage, run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import type { AcceptanceWorld } from './harness/world.js';

test.afterEach(disposeActiveWorlds);

/** The real CLI's JSON answer. */
const colabJson = (world: AcceptanceWorld, args: string[]) =>
  JSON.parse(run(world, world.binaries.colab, [...args, '--json']));

/** Capture the screen at each review width and theme. */
async function captureAll(page: Page, dir: string, name: string) {
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const) {
      await page.setViewportSize({ width, height: 900 });
      // No motion: a theme switch must not capture colours mid-transition.
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
      await page.screenshot({ path: path.join(dir, `7522-${name}-${width}-${theme}.png`) });
    }
  await page.setViewportSize({ width: 1440, height: 900 });
}

interface Listed {
  pageId: string;
  title?: string | null;
}

test("serve gives every saved agent one page of its own, under its squad's Work page (#7522)", async () => {
  await withWorld(async (world) => {
    world.linkExtensions();
    const colab = (args: string[]) => colabJson(world, args);
    const work = colab(['page', 'create', '--title', 'GUI squad', '--no-open']);
    colab(['page', 'set', work.pageId, '--team', 'tmt-gui']);
    const builder = await world.startAgent('builder');
    const loose = await world.startAgent('loose');
    // The real Core's squad room for the team, as Ops makes one: only builder is in it.
    for (const args of [
      ['room', 'create', 'squad-tmt-gui', '--json'],
      ['room', 'join', 'squad-tmt-gui', '--identity', builder.id, '--json'],
    ]) {
      const done = await world.tmt(args);
      expect(done.code, done.stderr).toBe(0);
    }
    // Every world starts with agent pages off; this one turns them on before serve starts.
    expect(colab(['settings', 'agent-pages', 'on']).agentPages).toBe(true);
    await startDoor(world);

    const own = (name: string) =>
      (colab(['ls']).pages as Listed[]).filter((page) => page.title === name);
    await expect
      .poll(() => [own('builder').length, own('loose').length], {
        message: 'one page for each saved agent',
        timeout: 30_000,
        intervals: [100, 250, 500],
      })
      .toEqual([1, 1]);
    const [builderPage] = own('builder');
    const shown = colab(['show', builderPage!.pageId]).page;
    expect(shown.agent).toEqual({ id: builder.id, name: 'builder' });
    expect(shown.owner).toEqual({ id: builder.id, name: 'builder' });
    // Placed under the team its one squad room names; the agent in no room starts at the top.
    expect(colab(['subpage', 'ls', work.pageId]).children).toEqual([builderPage!.pageId]);
    expect(colab(['show', own('loose')[0]!.pageId]).page.agent.id).toBe(loose.id);

    // The serve already made them: a sync now changes nothing.
    expect(colab(['agents', 'sync'])).toEqual({ created: [], renamed: [], skipped: [] });
  });
});

test('an agent in two squads is in both teams, and a page can be given to it (#7522)', async () => {
  await withWorld(async (world) => {
    const captures = process.env.COLAB_7522_CAPTURE_DIR ?? path.join(world.root, 'captures');
    fs.mkdirSync(captures, { recursive: true });
    world.linkExtensions();
    const colab = (args: string[]) => colabJson(world, args);
    for (const [title, team] of [
      ['GUI squad', 'tmt-gui'],
      ['Core squad', 'tmt-core'],
    ])
      colab([
        'page',
        'set',
        colab(['page', 'create', '--title', title, '--no-open']).pageId,
        '--team',
        team,
      ]);
    const notes = colab(['page', 'create', '--title', 'Release notes', '--no-open']);
    const builder = await world.startAgent('builder');
    for (const room of ['squad-tmt-gui', 'squad-tmt-core'])
      for (const args of [
        ['room', 'create', room, '--json'],
        ['room', 'join', room, '--identity', builder.id, '--json'],
      ]) {
        const done = await world.tmt(args);
        expect(done.code, done.stderr).toBe(0);
      }
    colab(['settings', 'agent-pages', 'on']);
    const door = await startDoor(world);
    const own = () => (colab(['ls']).pages as Listed[]).find((page) => page.title === 'builder');
    await expect.poll(() => own()?.pageId, { timeout: 30_000 }).toBeTruthy();

    // In two squads, its page stays at the top level, and its list row names both teams once the
    // serve has summarised the pages in the background.
    const teams = () =>
      (colab(['ls', '--work']).pages as (Listed & { summary?: { teams?: string[] } })[]).find(
        (page) => page.title === 'builder',
      )?.summary?.teams;
    await expect.poll(teams, { timeout: 30_000 }).toEqual(['tmt-core', 'tmt-gui']);
    // Each team's My team lists it.
    const browser = await pairBrowser(world, 'agent-pages-owner');
    const page = await openPage(door, browser, notes);
    await page.goto(new URL('/colab/?view=team', page.url()).href);
    const tree = page.locator('[data-team-tree]');
    for (const team of ['tmt-gui', 'tmt-core'])
      await tree.getByRole('button', { name: `Show ${team}'s team` }).click();
    const agentRows = tree.locator('.team-work-row').filter({ hasText: 'Agent' });
    await expect(agentRows.locator('.team-work-name > a')).toHaveText(['builder', 'builder']);
    await expect(agentRows.first().getByRole('link', { name: 'Open builder' })).toHaveAttribute(
      'href',
      new RegExp(own()!.pageId),
    );
    await captureAll(page, captures, 'team-agents');
    // Its own page says whose it is beside the title.
    await agentRows.first().getByRole('link', { name: 'Open builder' }).click();
    const chip = page.locator('.agent-page-chip');
    await expect(chip).toHaveText(/^Agent/);
    await expect(chip).toHaveAttribute('title', "builder's own page");
    await captureAll(page, captures, 'agent-chip');

    // Owner agent… gives a page to the agent.
    await page.goto(new URL(notes.path, `${door.address}/`).href);
    await (await pageAction(page, 'Owner agent…')).click();
    const dialog = page.getByRole('dialog', { name: 'Owner agent', exact: true });
    await dialog.getByRole('combobox', { name: 'Owner agent' }).click();
    await page.getByRole('option', { name: 'builder', exact: true }).click();
    await expect(page.getByRole('listbox')).toHaveCount(0);
    const save = dialog.getByRole('button', { name: 'Save owner', exact: true });
    await expect(save).toBeEnabled();
    await page.mouse.move(1, 1);
    await captureAll(page, captures, 'owner-agent');
    await save.click();
    await expect(dialog).toBeHidden();
    expect(colab(['show', notes.pageId]).page.owner).toEqual({ id: builder.id, name: 'builder' });
  });
});
