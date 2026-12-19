import { defineConfig } from '@playwright/test';
import {
  listAcceptanceFiles,
  loadShardWeights,
  longestFirst,
} from '../../../../typescript/scripts/colab-acceptance-shards.mjs';

const acceptance = { name: 'acceptance', testDir: './acceptance' };
// CLI file arguments filter discovery but do not order Playwright's dispatch queue.
// One project per file gives both workers a single longest-first queue. Keep each
// file's tests together, with a single setup and leak sweep around the entire run.
const projects =
  process.env.TMT_ACCEPTANCE_LONGEST_FIRST === '1'
    ? longestFirst(listAcceptanceFiles(), loadShardWeights()).map((file) => ({
        ...acceptance,
        testMatch: `**/acceptance/${file}`,
      }))
    : [acceptance];

// Real-binary Ask agent acceptance (#1110). It spawns the built tmt, tmt-remote
// and tmt-colab itself, so unlike playwright.config.ts it starts no preview server.
export default defineConfig({
  projects: [...projects, { name: 'stress', testDir: './stress' }],
  testMatch: '**/*.spec.ts',
  workers: 1,
  retries: 0,
  timeout: 120000,
  reporter: 'list',
  // Worlds a killed or interrupted worker could not tear down are stopped here (#5892).
  globalSetup: './acceptance/harness/global-setup.ts',
  globalTeardown: './acceptance/harness/global-teardown.ts',
  use: { trace: 'retain-on-failure' },
});
