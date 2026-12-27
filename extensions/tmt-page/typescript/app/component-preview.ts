import { createHash } from 'node:crypto';
import { readFileSync, readdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import type { Plugin } from 'vite-plus';

const manifest = 'colab-e2e.sha256';
const localOutput = 'node_modules/.colab-preview';

// The workflow supplies a trusted artifact from the same revision. Detect stale or partial
// transfers, including missing lazy chunks, without importing any code from the artifact.
export function previewDigest(dir: string, revision = process.env.GITHUB_SHA ?? '') {
  const hash = createHash('sha256').update(JSON.stringify(['colab-e2e-v1', revision]));
  const files: string[] = [];
  for (const entry of readdirSync(dir, { recursive: true, withFileTypes: true })) {
    if (entry.isDirectory()) continue;
    if (!entry.isFile()) throw new Error('Unexpected non-file in Colab component preview');
    const name = path.relative(dir, path.join(entry.parentPath, entry.name));
    if (name !== manifest) files.push(name);
  }
  if (!files.includes('index.html') || !files.includes('src/main.tsx.js'))
    throw new Error('Incomplete Colab e2e preview');
  for (const name of files.sort()) {
    const bytes = readFileSync(path.join(dir, name));
    hash.update(JSON.stringify([name, bytes.length])).update(bytes);
  }
  return hash.digest('hex');
}

export function previewDirectory(dist: string | undefined) {
  if (dist === undefined) return localOutput;
  if (!dist.trim()) throw new Error('COLAB_APP_E2E_DIST must name an e2e build directory');
  const dir = path.resolve(dist);
  const expected = readFileSync(path.join(dir, manifest), 'utf8');
  if (expected !== previewDigest(dir))
    throw new Error('COLAB_APP_E2E_DIST contents or revision mismatch');
  return dir;
}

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
    config(_, { isPreview }) {
      return {
        build: {
          outDir: isPreview ? previewDirectory(process.env.COLAB_APP_E2E_DIST) : localOutput,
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
    writeBundle({ dir }) {
      if (!dir || process.env.NODE_ENV !== 'development')
        throw new Error(
          'Build the Colab e2e preview with NODE_ENV=development for React profiling',
        );
      writeFileSync(path.join(dir, manifest), previewDigest(dir));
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
