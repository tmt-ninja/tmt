import { defineConfig } from '@playwright/test';
import acceptance from './playwright.acceptance.config.js';
import { pageJourneys, isolatedJourneys } from './acceptance/harness/core-gate.js';

// Keep the ordinary acceptance and stress discovery inventories disjoint. Only the
// dedicated command selects this subset and enables the page worker fixture.
export default defineConfig({
  ...acceptance,
  projects: [
    { name: 'core-pages', testDir: './acceptance', grep: pageJourneys },
    { name: 'core-isolated', testDir: './acceptance', grep: isolatedJourneys },
  ],
  forbidOnly: true,
  reporter: process.argv.includes('--list')
    ? 'list'
    : [
        ['list'],
        ['./acceptance/harness/core-gate.ts'],
        ...(process.env.PLAYWRIGHT_JSON_OUTPUT_FILE ? [['json'] as ['json']] : []),
      ],
});
