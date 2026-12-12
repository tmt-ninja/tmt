import { expect, test } from '@playwright/test';
import { startDoor } from './harness/browser.js';
import { run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import type { AcceptanceWorld } from './harness/world.js';

test.afterEach(disposeActiveWorlds);

/** The real CLI's JSON answer. */
const colabJson = (world: AcceptanceWorld, args: string[]) =>
  JSON.parse(run(world, world.binaries.colab, [...args, '--json']));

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
