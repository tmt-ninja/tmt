import { lintConfig } from '../../../../typescript/scripts/lint-config.mjs';
import { bundledLicenseOutput } from '../../../../typescript/scripts/bundled-license-output.mjs';
import { build, defineConfig, minifySync, type UserConfig } from 'vite-plus';
import { RENDERER_POLICY } from './test/document-policy.js';
import { boardAssets } from './board-assets.ts';
import { componentPreview } from './component-preview.ts';
import { existsSync, readFileSync, readdirSync, writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { fileURLToPath } from 'node:url';
import path from 'node:path';
import react from '@vitejs/plugin-react';
import { designTokens } from '../../../../design/tokens/tokens-plugin.ts';
import { tuiOracle } from '@tmt/browser-ui/docs-oracle';
import { entryOf, isBuild } from './src/build-stamp.ts';
import { runtimeBuildOptions, runtimeChunksPlugin } from '../../scripts/runtime-chunks.mjs';
import { standaloneBinderPlugin } from '../../scripts/standalone-binder.mjs';
import { designIntakeBoundary } from '../../scripts/design-intake-boundary.mjs';

/**
 * The app build the Colab module is made beside (#4282): the hashed entry of the `dist/index.html`
 * the build before it wrote. The module carries it as its own build, so nothing read after it
 * loaded can rename it. A module without one would never show the update row, so it is refused.
 */
function moduleBuild(): string {
  const index = new URL('./dist/index.html', import.meta.url);
  const entry = entryOf(readFileSync(index, 'utf8'), new URL('http://app.invalid/'));
  if (!entry || !isBuild(entry))
    throw new Error(
      `${index.pathname} names no hashed app entry; run \`vp build\` before the module.`,
    );
  return entry;
}

/** The mounted module is built after the app. Share its immutable generated data chunks instead
 * of emitting a second copy; both entries are served from the same authenticated assets path. */
function appDataChunk(name: string): string {
  const matches = readdirSync(new URL('./dist/assets/', import.meta.url)).filter((file) =>
    new RegExp(`^${name}-[A-Za-z0-9_-]{8}\\.js$`).test(file),
  );
  if (matches.length !== 1)
    throw new Error(`Expected one app ${name} chunk, found ${matches.length}`);
  return `./${matches[0]}`;
}

const runtimeChunks = runtimeBuildOptions(new URL('./', import.meta.url));
/** Mermaid's on-demand modules a page draws with: the five kinds' own and the dagre layout. */
const DRAWN =
  /^(flowDiagram|sequenceDiagram|stateDiagram(-v2)?|ganttDiagram|classDiagram(-v2)?|dagre)-[A-Z0-9]+\.mjs$/;
/**
 * Mermaid's diagram and layout modules, and what they import, in one lazy chunk per build rather
 * than one per module, so the app stays within its file cap (`APP_FILES`). A page that shows any
 * diagram loads every kind's code with it. Vite's preload helper, which the first paint shares with
 * them, keeps a chunk of its own, so the first paint never loads the diagram chunk.
 */
const diagramChunk = {
  codeSplitting: {
    groups: [
      { name: 'preload-helper', test: /vite[\\/]preload-helper/, priority: 2 },
      {
        name: 'diagram-kinds',
        test: /[\\/]mermaid[\\/]dist[\\/]chunks[\\/]mermaid\.core[\\/]/,
        priority: 1,
      },
      // An icon that two chunks draw is otherwise a file of its own, and the native app takes 160.
      { name: 'icons', test: /lucide-react[\\/]dist[\\/]esm[\\/]icons[\\/]/, minShareCount: 2 },
      // The overview and the page share the Work frame. Keep its initial dependencies together
      // so the lazy route does not make a file for each small combination of consumers.
      {
        name: 'work-frame',
        test: /[\\/]src[\\/]work-frame\.tsx$/,
        tags: ['$initial' as const],
      },
    ],
  },
};
/**
 * Colab draws five Mermaid kinds (flowchart, sequence, state, Gantt and class; diagram-source.ts),
 * with Mermaid's default dagre layout (#6746). Everything else Mermaid loads on demand (the other
 * diagram types, the swimlane and cose-bilkent layouts, the size capture and KaTeX) resolves to one
 * stub instead, so that code, and the packages only it uses, are never bundled: the native binary
 * embeds the app within its file and byte caps. The page refuses another diagram type before
 * Mermaid is asked to draw it, a source cannot set a layout, and labels are drawn as SVG text
 * (`htmlLabels` off), which never loads KaTeX: a `$$…$$` label shows as typed.
 *
 * `served` is for the live window, whose server bundles Mermaid apart from the app: Mermaid then
 * imports the app's own two files from that server, so both use one drawing document.
 */
function mermaidFiveKinds(served = false) {
  const require = createRequire(import.meta.url);
  const core = require.resolve('mermaid/dist/mermaid.core.mjs');
  const chunks = path.join(path.dirname(core), 'chunks', 'mermaid.core');
  const loaders = new Set<string>();
  for (const file of [core, ...readdirSync(chunks).map((name) => path.join(chunks, name))])
    for (const [, source] of readFileSync(file, 'utf8').matchAll(
      /import\("\.\/(?:chunks\/mermaid\.core\/)?([^"/]+\.mjs)"\)/g,
    ))
      if (!DRAWN.test(source!)) loaders.add(source!);
  if (loaders.size < 30)
    throw new Error(`Expected Mermaid's on-demand modules, found ${loaders.size}`);
  // Not a \0 id: the emitted chunk's name must start with a letter, as every app asset's does.
  const stub = 'virtual:colab-mermaid-not-drawn';
  const paint = 'virtual:colab-mermaid-paint';
  const own = 'virtual:colab-mermaid-document';
  // Mermaid and its d3-selection find their elements through the global document.
  const global = /(?<![\w$.'"-])document(?=[.;,)\s}\]])/;
  const drawing = /[\\/](?:mermaid[\\/]dist|d3-selection[\\/]dist)[\\/].*\.m?js$/;
  let building = served;
  const given = new Set<string>();
  return {
    name: 'colab-mermaid-five-kinds',
    enforce: 'pre' as const,
    configResolved(config: { command: string }) {
      building = config.command === 'build';
    },
    transform(source: string, id: string) {
      if (!building || !drawing.test(id)) return;
      const within = global.test(source)
        ? `import { drawingDocument as document } from ${JSON.stringify(own)};\n`
        : '';
      if (within) given.add(path.basename(id));
      if (id !== core) return within ? { code: within + source, map: null } : undefined;
      // Pinned Mermaid needs its own rules during layout. Keep the original rules as inert markup
      // for the SVG cleaner and install them before renderer.draw through the app's CSSOM path.
      const insert = `  style1.innerHTML = rules;
  svg.insertBefore(style1, firstChild);
  try {`;
      const dispose = '  const svgNode = root.select(';
      if (source.split(insert).length !== 2 || source.split(dispose).length !== 2)
        throw new Error('Mermaid changed its measuring stylesheet integration');
      return source
        .replace(
          insert,
          `  style1.type = "text/plain";
  style1.textContent = rules;
  svg.insertBefore(style1, firstChild);
  const releaseDiagramRules = adoptDiagramRules(svg, rules);
  try {`,
        )
        .replace(
          dispose,
          `  finally {
    releaseDiagramRules();
  }
${dispose}`,
        )
        .replace(/^/, `${within}import { adoptDiagramRules } from ${JSON.stringify(paint)};\n`);
    },
    // An upgrade that moves these files must not quietly draw in the page again.
    buildEnd(error?: Error) {
      if (error || !given.size) return;
      for (const file of ['mermaid.core.mjs', 'd3-selection.mjs'])
        if (!given.has(file)) throw new Error(`${file} did not get the drawing document`);
    },
    resolveId: (source: string, importer?: string) =>
      served && (source === paint || source === own)
        ? { id: `/src/diagram-${source === own ? 'document' : 'paint'}.ts`, external: true }
        : source === paint
          ? fileURLToPath(new URL('./src/diagram-paint.ts', import.meta.url))
          : source === own
            ? fileURLToPath(new URL('./src/diagram-document.ts', import.meta.url))
            : importer?.includes(`${path.sep}mermaid${path.sep}dist${path.sep}`) &&
                (loaders.has(path.basename(source)) || source === 'katex')
              ? stub
              : null,
    load: (id: string) =>
      id === stub
        ? "throw new Error('The app supports five diagram types with the default layout only');"
        : null,
  };
}

/**
 * Minify the single inline `<script>` in `renderer.html` during the app build (#8064).
 * Constant folding can turn `'<' + '!--'` into `'<!--'`, which puts HTML5's `<script>` tokenizer
 * into Script Data Escaped State (and any later `'<script'` into Double Escaped State so the
 * closing `</script>` stops closing the tag). Escape every `'<!--'` as `'\x3c!--'` and fail closed.
 */
export function minifyRendererHtml(source: string): string {
  const match = source.match(/<script>([\s\S]*?)<\/script>/);
  if (!match) throw new Error('Expected one inline <script> in dist/renderer.html');
  const minified = minifySync('renderer.js', match[1]!);
  if (minified.errors.length > 0)
    throw new Error(`Failed to minify dist/renderer.html: ${minified.errors[0]!.message}`);
  const safeCode = minified.code.replaceAll('<!--', '\\x3c!--');
  if (/<!--|<\/script/i.test(safeCode))
    throw new Error('Minified dist/renderer.html script contains <!-- or </script');
  return source.replace(match[0], () => `<script>${safeCode}</script>`);
}

const settings = (mode: string, ordering = false): UserConfig => ({
  lint: lintConfig,
  fmt: {
    ignorePatterns: ['terminal-frame-assets/**'],
    singleQuote: true,
    trailingComma: 'all',
    printWidth: 100,
    sortImports: false,
    sortPackageJson: false,
  },
  base: mode === 'e2e' ? '/' : './',
  // The decoder worker is the first importer of `yjs` in dev. Pre-bundling it up front keeps
  // Vite from discovering it mid-run and reloading the page under a running test.
  optimizeDeps: {
    include: ['yjs'],
    ...(mode === 'live-ui' && {
      rolldownOptions: { plugins: [mermaidFiveKinds(true)] },
    }),
  },
  // The page runtime's compiler is a prebuilt browser script, so the lib build appends it as text
  // instead of bundling it (see src/runtime/entry.ts and scripts/verify-runtime.mjs).
  plugins: [
    ...(mode === 'production'
      ? [
          bundledLicenseOutput({
            sourceRoot: fileURLToPath(new URL('../../../../', import.meta.url)),
            metadataFile: fileURLToPath(
              new URL('../../../../rust/target/bundled-notices/colab-app.json', import.meta.url),
            ),
          }),
        ]
      : []),
    designIntakeBoundary(!['reader', 'runtime', 'recovery'].includes(mode)),
    mermaidFiveKinds(),
    boardAssets(),
    react(),
    designTokens(),
    {
      name: 'colab-shared-design-data',
      apply: () => mode === 'module',
      enforce: 'pre',
      resolveId(source) {
        const match = source.match(/\/tmt-gui\/generated\/(pages|template|bundle)\.json$/);
        if (match)
          return { id: ordering ? `./${match[1]}.js` : appDataChunk(match[1]!), external: true };
      },
    },
    // The Design route's docs (@tmt/browser-ui/docs-embed) read the Ops oracle at build time.
    tuiOracle(),
    {
      // The frame has no `process`, so React must be its production build, fixed at build time.
      // Library builds do not take `define` for this, so it is replaced where it is read.
      name: 'colab-runtime-production',
      apply: () => mode === 'runtime',
      enforce: 'pre',
      transform: {
        filter: { code: 'process.env.NODE_ENV' },
        handler: (code) => ({
          code: code.replaceAll('process.env.NODE_ENV', '"production"'),
          map: null,
        }),
      },
    },
    {
      name: 'colab-runtime-assets',
      apply: () => mode === 'runtime',
      async generateBundle() {
        // The theme is Tailwind source for a `<style type="text/tailwindcss">` block, not compiled
        // CSS; scripts/generate-runtime-theme.mjs writes it from the design tokens.
        this.emitFile({
          type: 'asset',
          fileName: 'assets/colab-runtime.css',
          source: readFileSync(new URL('./src/runtime/theme.css', import.meta.url), 'utf8'),
        });
        // The design system a page frame carries (#5057), for the standalone export of a page that uses
        // it: the same CSS and `tmt-icon` script the renderer inlines, built by one module.
        const { pageUiStyle, pageUiScript } = await (
          await import('../../scripts/page-ui.mjs')
        ).buildPageUi();
        // One file holds both texts: the app's file inventory is bounded (APP_FILES).
        this.emitFile({
          type: 'asset',
          fileName: 'assets/colab-page-ui.json',
          source: JSON.stringify({ style: pageUiStyle, script: pageUiScript }),
        });
      },
    },
    // The runtime's chunks (#6085): the base carries the prebuilt Tailwind browser compiler as text.
    ...(mode === 'runtime'
      ? [
          runtimeChunksPlugin({
            compiler: readFileSync(
              createRequire(import.meta.url).resolve('@tailwindcss/browser'),
              'utf8',
            ),
          }),
          // The standalone copy's binder checks the chunks just written (#6157).
          standaloneBinderPlugin({ build }),
        ]
      : []),
    {
      // Shared-part styles travel in the declaring component's bundle CSS, rather than in every
      // runtime page. The library build also emits those imported CSS files; do not ship that copy.
      name: 'colab-runtime-shared-parts-css',
      apply: () => mode === 'runtime',
      enforce: 'post',
      generateBundle(_options, bundle) {
        const kept = ['assets/colab-runtime.css'];
        const copies = Object.keys(bundle).filter(
          (name) => name.endsWith('.css') && !kept.includes(name),
        );
        for (const name of copies) delete bundle[name];
      },
    },
    {
      name: 'colab-minify-renderer',
      apply: 'build',
      closeBundle() {
        if (mode === 'runtime' || mode === 'reader' || mode === 'module' || mode === 'recovery')
          return;
        for (const name of ['renderer.html', 'mockup-renderer.html']) {
          const rendererPath = fileURLToPath(new URL(`./dist/${name}`, import.meta.url));
          if (!existsSync(rendererPath)) continue;
          writeFileSync(rendererPath, minifyRendererHtml(readFileSync(rendererPath, 'utf8')));
        }
      },
    },
    {
      name: 'colab-renderer-policy',
      configureServer: (server) => rendererPolicy(server, false),
      configurePreviewServer: mode === 'e2e' ? (server) => rendererPolicy(server, true) : undefined,
    },
    ...(mode === 'e2e' ? [componentPreview()] : []),
  ],
  // `reader` is the public read-only entry: one fixed-name script, stylesheet and decoder worker,
  // so the native server can allowlist exactly these files for unpaired browsers.
  define:
    mode === 'module'
      ? {
          'process.env.NODE_ENV': '"production"',
          // The build this module belongs to, read by src/app-build.ts.
          __COLAB_MODULE_BUILD__: JSON.stringify(ordering ? 'module-order' : moduleBuild()),
        }
      : mode === 'reader'
        ? { 'process.env.NODE_ENV': '"production"' }
        : undefined,
  worker:
    mode === 'reader' || mode === 'module'
      ? {
          format: 'es',
          rollupOptions: { output: { entryFileNames: `assets/${mode}-fold.js` } },
        }
      : undefined,
  build:
    mode === 'recovery'
      ? {
          emptyOutDir: false,
          copyPublicDir: false,
          lib: {
            entry: new URL('./src/guidance.ts', import.meta.url).pathname,
            formats: ['es'],
            fileName: () => 'assets/recovery.js',
          },
        }
      : mode === 'module'
        ? {
            // Colab as a route of the one TMT app: a fixed-name module the app imports from the
            // owner's mount (`assets/colab-module.js`), with its own stylesheet. Minified like the
            // app's own bundle (a library build is not by default): it is the route's first wait.
            emptyOutDir: false,
            copyPublicDir: false,
            minify: true,
            lib: {
              entry: new URL('./src/colab-module.tsx', import.meta.url).pathname,
              formats: ['es'],
              fileName: () => 'assets/colab-module.js',
              cssFileName: 'assets/colab-module',
            },
            // Its lazy routes (Design, #5866) split into chunks. They go under assets/ beside it:
            // the native app inventory admits no script at the build's root.
            rollupOptions: {
              output: {
                chunkFileNames: 'assets/colab-module-[name]-[hash].js',
                assetFileNames: 'assets/colab-module[extname]',
                ...diagramChunk,
              },
            },
          }
        : mode === 'runtime'
          ? {
              emptyOutDir: false,
              copyPublicDir: false,
              lib: {
                entry: runtimeChunks.entry,
                formats: ['cjs'],
                fileName: (_format, name) => `assets/entry-${name}.js`,
              },
              rollupOptions: {
                preserveEntrySignatures: 'allow-extension',
                output: {
                  minify: true,
                  codeSplitting: {
                    includeDependenciesRecursively: false,
                    groups: runtimeChunks.groups,
                  },
                  chunkFileNames: 'assets/[name]-[hash].js',
                },
              },
            }
          : mode === 'reader'
            ? {
                emptyOutDir: false,
                copyPublicDir: false,
                lib: {
                  entry: new URL('./src/reader-main.tsx', import.meta.url).pathname,
                  formats: ['es'],
                  fileName: () => 'assets/reader.js',
                  cssFileName: 'assets/reader',
                },
                // The native allowlist serves the reader one fixed script, so its lazy imports
                // (the Design docs chrome, #6272) stay inside it rather than split into chunks.
                rollupOptions: { output: { codeSplitting: false } },
              }
            : mode === 'e2e'
              ? {}
              : {
                  rollupOptions: { output: diagramChunk },
                  license: {
                    fileName:
                      mode === 'production'
                        ? 'THIRD-PARTY-NOTICES.json'
                        : 'THIRD-PARTY-NOTICES.txt',
                  },
                },
});

// `module-order` is the module's build for the live window, which reads the order of its style sheets
// from it. It needs no app build before it and is never written.
export default defineConfig(({ mode }) =>
  mode === 'module-order' ? settings('module', true) : settings(mode),
);

function rendererPolicy(
  server: Pick<import('vite-plus').ViteDevServer, 'middlewares'>,
  preview: boolean,
) {
  server.middlewares.use((request, response, next) => {
    const path = request.url?.split('?')[0] ?? '';
    if (
      path === '/assets/recovery.js' ||
      /^\/r\/[a-z0-9]+\/x\/colab\/assets\/recovery\.js$/.test(path)
    ) {
      // A mounted URL would resolve the built entry's relative chunks under the mount.
      if (preview) {
        response.writeHead(302, { Location: '/src/guidance.ts' });
        response.end();
        return;
      }
      request.url = '/src/guidance.ts';
    }
    const rendererMatch =
      /^(?:\/r\/[a-z0-9]+\/x\/colab)?\/(renderer\.html|mockup-renderer\.html)$/.exec(path);
    if (rendererMatch) {
      // Mirror the native exact renderer routes for mounted protocol fixtures.
      // Vite otherwise serves the app fallback at this prefix.
      request.url = `/${rendererMatch[1]}`;
      response.setHeader('Content-Security-Policy', RENDERER_POLICY);
      response.setHeader('Referrer-Policy', 'no-referrer');
      response.setHeader('X-Content-Type-Options', 'nosniff');
    }
    next();
  });
}
