import { defineConfig } from '@playwright/test';
// The browser against the real share service (#8980), which has a build tag of its own. It starts the
// executable that COLAB_SHARE_BIN names, with the built app of COLAB_SHARE_APP. The whole path also
// takes tmt and tmt-remote from TMT_ACCEPTANCE_BIN_DIR.
export default defineConfig({
  testDir: './share',
  testMatch: '**/*.spec.ts',
  workers: 1,
  retries: 0,
  timeout: 60_000,
  reporter: 'list',
  // The whole path runs in a world of the acceptance suite.
  globalSetup: './acceptance/harness/global-setup.ts',
  globalTeardown: './acceptance/harness/global-teardown.ts',
  use: { trace: 'retain-on-failure', reducedMotion: 'reduce' },
});
