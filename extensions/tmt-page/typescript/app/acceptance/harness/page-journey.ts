import { test } from '@playwright/test';
import { startDoor, type Door } from './browser.js';
import { runWorld, withWorld } from './with-world.js';
import { AcceptanceWorld } from './world.js';

type Host = { world: AcceptanceWorld; door: Door };
type PageJourney = (
  scenario: (world: AcceptanceWorld, door?: Door) => Promise<void>,
) => Promise<void>;

// Only page-local assertions belong here. The store contains earlier pages and paired
// devices. Every case must create its own pages and pair a fresh, uniquely named profile.
export const pageTest = test.extend<{ runPage: PageJourney }, { pageHost: Host | undefined }>({
  pageHost: [
    async ({ browserName }, use, info) => {
      if (info.project.name !== 'core-pages') return use(undefined);
      if (browserName !== 'chromium') throw new Error('Core page journeys require Chromium');
      const world = new AcceptanceWorld(undefined, {
        caseIdentity: { case: 'core page journeys', worker: info.workerIndex },
      });
      // Worker teardown owns this world. A failed test discards its entire worker.
      await runWorld(world, async () => use({ world, door: await startDoor(world) }));
    },
    { scope: 'worker' },
  ],
  runPage: async ({ pageHost }, use, info) => {
    if (!pageHost) return use(withWorld);
    const { world, door } = pageHost;
    await use((scenario) => scenario(world, door));
    if (info.status !== 'passed') {
      await world.observeFailure();
      return;
    }
    await world.finishPageJourney();
  },
});
