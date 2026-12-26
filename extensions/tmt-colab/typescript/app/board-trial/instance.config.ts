import { defineConfig } from '@playwright/test';

// Not a test: the acceptance world's private instance, kept open for a person (#9466). See README.md.
export default defineConfig({
  testDir: '.',
  testMatch: 'instance.ts',
  workers: 1,
  retries: 0,
  timeout: 0,
  reporter: 'line',
  globalSetup: '../acceptance/harness/global-setup.ts',
  globalTeardown: '../acceptance/harness/global-teardown.ts',
});
