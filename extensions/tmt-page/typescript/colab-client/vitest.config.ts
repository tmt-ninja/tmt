import { lintConfig } from '../../../../typescript/scripts/lint-config.mjs';
import { defineConfig } from 'vite-plus';

export default defineConfig({
  lint: lintConfig,
  fmt: {
    singleQuote: true,
    trailingComma: 'all',
    printWidth: 100,
    sortImports: false,
    sortPackageJson: false,
  },
  test: {
    clearMocks: false,
    passWithNoTests: false,
    // Vitest 5.0.1 leaves its transform cache in the temporary folder without a project.
    projects: [{ extends: true, test: { name: 'colab-client', include: ['test/**/*.test.ts'] } }],
  },
});
