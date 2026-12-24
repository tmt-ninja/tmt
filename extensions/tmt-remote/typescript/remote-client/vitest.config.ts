import { defineConfig } from 'vite-plus';

export default defineConfig({
  resolve: {
    alias: { 'remote-browser-sdk': new URL('./src/browser.ts', import.meta.url).pathname },
  },
  test: {
    clearMocks: false,
    passWithNoTests: false,
    // Vitest 5.0.1 leaves its transform cache in the temporary folder without a project.
    projects: [{ extends: true, test: { name: 'remote-client', include: ['test/**/*.test.ts'] } }],
  },
});
