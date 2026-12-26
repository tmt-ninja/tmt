// What the board's drawing component may bring into the app (#9466). It carries 55 languages, a
// second Mermaid and 230 font files, and asks a public host for a font that it cannot find here. The
// app has a limit of files and asks nobody else, so all of that ends in this one place.
import { createRequire } from 'node:module';
import path from 'node:path';

/** The hand's letters and the calm ones; another font falls back to the reader's own. */
const KEPT = /\/(?:Excalifont|Nunito)\//;
const NOT_HERE = 'virtual:colab-board-not-here';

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
      if (language || source === '@excalidraw/mermaid-to-excalidraw') return NOT_HERE;
    },
    // Pasted Mermaid text stays text: the component catches this and goes on.
    load: (id: string) =>
      id === NOT_HERE
        ? "export const parseMermaidToExcalidraw = () => { throw new Error('Not on the board'); };"
        : undefined,
    transform(source: string, id: string) {
      if (!building || !id.startsWith(root) || !source.includes('ASSETS_FALLBACK_URL')) return;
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
