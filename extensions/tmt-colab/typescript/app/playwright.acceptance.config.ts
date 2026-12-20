import { defineConfig } from '@playwright/test';
// Real-binary Ask agent acceptance (#1110). It spawns the built tmt, tmt-remote
// and tmt-colab itself, so unlike playwright.config.ts it starts no preview server.
export default defineConfig({
  projects: [
    // #7711 CI proof only. The shard's normal file filters still apply to both projects.
    { name: 'acceptance', testDir: './acceptance', testIgnore: '**/page-size.spec.ts' },
    {
      name: 'acceptance',
      testDir: './acceptance',
      testMatch: '**/page-size.spec.ts',
      repeatEach: 2,
    },
    { name: 'stress', testDir: './stress' },
  ],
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
