// What the board's drawing component may bring into the app (#9466). It carries 55 languages, a
// second Mermaid and 230 font files, and asks a public host for a font that it cannot find here. The
// app has a limit of files and asks nobody else, so all of that ends in this one place.
import { createRequire } from 'node:module';
import path from 'node:path';

/** The Latin letters of the hand and of the calm look. All others are the reader's own. */
const KEPT = /\/(?:Excalifont-Regular-a88b72a2|Nunito-Regular-\w+TQ3j6zb)/;
/** Cuts fonts for an SVG. The board makes PNG only, and this carries 1.8 MB. */
const SUBSET = /\/subset-(?:shared|worker)\.chunk\.js$/;
const NOT_HERE = 'virtual:colab-board-not-here';

/** The component and what only it uses, in one file that loads with the first open board. */
export const boardChunk = {
  name: 'board-canvas',
  test: /[\\/]node_modules[\\/](?:@excalidraw|browser-fs-access|canvas-roundrect-polyfill|es6-promise-pool|fractional-indexing|fuzzy|image-blob-reduce|jotai|jotai-scope|open-color|perfect-freehand|pica|png-chunk-text|png-chunks-encode|png-chunks-extract|points-on-curve|tunnel-rat)[\\/]|virtual:colab-board/,
  priority: 1,
};

export function boardAssets() {
  const root = path.join(
    path.dirname(createRequire(import.meta.url).resolve('@excalidraw/excalidraw')),
    '..',
    path.sep,
  );
  let building = false;
  let fonts = 0;
  let languages = 0;
  return {
    name: 'colab-board-assets',
    enforce: 'pre' as const,
    configResolved(config: { command: string }) {
      building = config.command === 'build';
    },
    resolveId(source: string, importer?: string) {
      if (!building || !importer?.startsWith(root)) return;
      const language = /\/locales\/(?!en-)/.test(source);
      if (language) languages++;
      if (language || SUBSET.test(source) || source === '@excalidraw/mermaid-to-excalidraw')
        return NOT_HERE;
    },
    // Pasted Mermaid text stays text: the component catches this and goes on.
    load: (id: string) =>
      id === NOT_HERE
        ? "export const parseMermaidToExcalidraw = () => { throw new Error('Not on the board'); };"
        : undefined,
    transform(source: string, id: string) {
      if (!building || !id.startsWith(root)) return;
      // The letters of the component's own bars, which the board does not show.
      if (/\.css(?:$|\?)/.test(id))
        return { code: source.replace(/@font-face\s*{[^}]*}/g, ''), map: null };
      if (!source.includes('ASSETS_FALLBACK_URL')) return;
      const imports: string[] = [];
      const code = source
        .replace(/"\.\/(fonts\/[^"]+\.woff2)"/g, (_, file: string) => {
          fonts++;
          // The component's own word for a font that the reader has or has not.
          if (!KEPT.test(file)) return '"local:"';
          const name = `boardFont${imports.length}`;
          imports.push(
            `import ${name} from ${JSON.stringify(`${path.join(path.dirname(id), file)}?url&no-inline`)};`,
          );
          return `new URL(${name}, location.href).href`;
        })
        .replace(/`https:\/\/esm\.sh\/(?:[^`]|`[^`]*`)*?\/dist\/prod\/`/, '"about:invalid"');
      if (code.includes('https://esm.sh')) throw new Error('The board still names a font host');
      return { code: `${imports.join('\n')}\n${code}`, map: null };
    },
    // A new version of the component that moves these must not quietly bring them back.
    buildEnd(error?: Error) {
      if (error || (!fonts && !languages)) return;
      if (fonts < 200 || languages < 40)
        throw new Error(`The board's files changed: ${fonts} fonts, ${languages} languages`);
    },
  };
}
