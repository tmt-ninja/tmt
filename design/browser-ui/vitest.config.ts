import { defineConfig } from 'vite-plus';
import { lintConfig } from '../../typescript/scripts/lint-config.mjs';
export default defineConfig({
  lint: lintConfig,
  fmt: {
    // The checked distribution is minified by its generator; source CSS remains formatted.
    ignorePatterns: [
      'src/emoji-picker/emoji-data.json',
      'generated/static.css',
      'generated/editorial.css',
      'generated/work.css',
      'generated/docs-embed.css',
    ],
    singleQuote: true,
    trailingComma: 'all',
    printWidth: 100,
    sortImports: false,
    sortPackageJson: false,
  },
  test: {
    passWithNoTests: false,
    // Vitest 5.0.1 leaves its transform cache in the temporary folder without a project.
    projects: [
      {
        extends: true,
        test: { name: 'browser-ui', include: ['test/**/*.test.ts', 'test/**/*.test.tsx'] },
      },
    ],
  },
});
