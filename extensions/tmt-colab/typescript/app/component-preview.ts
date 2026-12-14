import { readFileSync, readdirSync } from 'node:fs';
import path from 'node:path';
import type { Plugin } from 'vite-plus';

// Playwright imports these entries inside page.evaluate, outside Vite's module graph.
// Keep the original URLs so page.route can still intercept the app bootstrap.
export function componentPreview(): Plugin {
  const input: Record<string, string> = {
    'test/colab-client': '../colab-client/src/index.ts',
    'src/main.tsx': 'src/main.tsx',
    'src/guidance.ts': 'src/guidance.ts',
    'src/style.css': 'src/style.css',
  };
  for (const name of readdirSync('test')) {
    if (/\.html$|browser\.tsx?$/.test(name)) input['test/' + name] = 'test/' + name;
  }
  for (const name of readdirSync('e2e').filter((name) => name.endsWith('.ts'))) {
    const source = readFileSync(path.join('e2e', name), 'utf8');
    for (const [, entry] of source.matchAll(/['"`]\/((?:src|test|e2e)\/[\w-]+\.tsx?)['"`]/g))
      input[entry] = entry;
  }
  const style = '\0component-style:';
  return {
    name: 'colab-component-preview',
    enforce: 'pre',
    config() {
      return {
        build: {
          outDir: 'node_modules/.colab-preview',
          // Render probes watch component names and crash fixtures inspect exception text.
          minify: false,
          cssMinify: false,
          rollupOptions: {
            input,
            preserveEntrySignatures: 'strict',
            output: {
              entryFileNames: '[name].js',
              // Keep the lazy TUI model observable at its own URL in the network trace.
              chunkFileNames: (chunk) =>
                chunk.moduleIds.some((id) => id.endsWith('/docs/tui/model.ts'))
                  ? 'docs/tui/model.js'
                  : 'assets/[name]-[hash].js',
            },
          },
        },
      };
    },
    generateBundle() {
      this.emitFile({ type: 'asset', fileName: 'index.html', source: readFileSync('index.html') });
    },
    configurePreviewServer(server) {
      server.middlewares.use((request, response, next) => {
        const url = request.url?.split('?')[0] ?? '';
        // A rewrite would evaluate the same file twice, under the source URL used by
        // page.evaluate and the built URL used by HTML and other modules.
        if (Object.hasOwn(input, url.slice(1)) && !url.endsWith('.html')) {
          response.setHeader('Content-Type', 'text/javascript');
          response.end(`export * from ${JSON.stringify(url + '.js')};`);
          return;
        }
        next();
      });
    },
    // A module imported directly by the browser has no HTML entry to link its CSS.
    // Install each compiled stylesheet once, in module evaluation order.
    async resolveId(source, importer) {
      if (!source.endsWith('.css') || source.startsWith('virtual:')) return;
      const resolved = await this.resolve(source, importer, { skipSelf: true });
      if (resolved) return style + resolved.id + '.js';
    },
    load(id) {
      if (!id.startsWith(style)) return;
      const file = id.slice(style.length, -3);
      return `import css from ${JSON.stringify(file + '?inline')};
        const sheet = document.createElement('style');
        sheet.dataset.componentStyle = ${JSON.stringify(path.relative(process.cwd(), file))};
        sheet.textContent = css;
        document.head.append(sheet);`;
    },
  };
}
