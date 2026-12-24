import { defineConfig } from '@playwright/test';
// The browser against the real share service (#8980), which has a build tag of its own. It starts the
// executable that COLAB_SHARE_BIN names, with the built app of COLAB_SHARE_APP.
export default defineConfig({
  testDir: './share',
  testMatch: '**/*.spec.ts',
  workers: 1,
  retries: 0,
  timeout: 60_000,
  reporter: 'list',
  use: { trace: 'retain-on-failure', reducedMotion: 'reduce' },
});
