// What the board's drawing component may bring into the app (#9466). It carries 55 languages, a
// second Mermaid and 230 font files, and asks a public host for a font that it cannot find here. The
// app has a limit of files and asks nobody else, so all of that ends in this one place.
import { createRequire } from 'node:module';
import path from 'node:path';

/** The Latin letters of the hand and of the calm look. All others are the reader's own. */
const KEPT = /\/(?:Excalifont-Regular-a88b72a2|Nunito-Regular-\w+TQ3j6zb)/;
/** Cuts fonts for an SVG. The board makes PNG only, and this carries 1.8 MB. */
const SUBSET = /\/subset-(?:shared|worker)\.chunk\.js$/;
/** The component's way to open and save files, which splits itself too. */
const FILES = /[\\/]node_modules[\\/]browser-fs-access[\\/]/;
/** The component names older versions of these, which bring 32 packages without their license. The
 * app's own version of both does the same. */
const SHARED = /^@radix-ui\/react-(?:popover|tabs)$/;
const NOT_HERE = 'virtual:colab-board-not-here';

interface Resolver {
  resolve(source: string, importer: string, options: { skipSelf: boolean }): Promise<unknown>;
}

export function boardAssets() {
  const root = path.join(
    path.dirname(createRequire(import.meta.url).resolve('@excalidraw/excalidraw')),
    '..',
    path.sep,
  );
  const own = createRequire(import.meta.url).resolve('@tmt/browser-ui/react');
  const radix = createRequire(own).resolve('radix-ui');
  let building = false;
  let fonts = 0;
  let languages = 0;
  let kept = 0;
  let shared = 0;
  return {
    name: 'colab-board-assets',
    enforce: 'pre' as const,
    configResolved(config: { command: string }) {
      building = config.command === 'build';
    },
    resolveId(this: Resolver, source: string, importer?: string) {
      if (!building || !importer?.startsWith(root)) return;
      if (SHARED.test(source)) {
        shared++;
        return this.resolve(source, radix, { skipSelf: true });
      }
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
      if (!building || !(id.startsWith(root) || FILES.test(id))) return;
      // The letters of the component's own bars, which the board does not show.
      if (/\.css(?:$|\?)/.test(id))
        return { code: source.replace(/@font-face\s*{[^}]*}/g, ''), map: null };
      const imports: string[] = [];
      const take = (what: string, from: string) => {
        const name = `boardPart${imports.length}`;
        imports.push(`import ${what}${name} from ${JSON.stringify(from)};`);
        return name;
      };
      // One file loads with the first open board. The component's own splitting makes a dozen more.
      let code = source.replace(
        /\bimport\(\s*"([^"]+)"\s*\)/g,
        (_, from: string) => `Promise.resolve(${take('* as ', from)})`,
      );
      if (code.includes('ASSETS_FALLBACK_URL')) {
        code = code
          .replace(/"\.\/(fonts\/[^"]+\.woff2)"/g, (_, file: string) => {
            fonts++;
            // The component's own word for a font that the reader has or has not.
            if (!KEPT.test(file)) return '"local:"';
            kept++;
            return take('', `${path.join(path.dirname(id), file)}?inline`);
          })
          .replace(/`https:\/\/esm\.sh\/(?:[^`]|`[^`]*`)*?\/dist\/prod\/`/, '"about:invalid"');
        // The page that Remote puts around Colab loads no font files (its policy names none), so the
        // two travel in the board's own file and are handed over as bytes.
        const whole = code;
        code = code.replace(
          /new FontFace\((\w+),\s*(\w+),/,
          (_, family: string, from: string) =>
            `new FontFace(${family}, ${from}.includes('base64,') ? Uint8Array.from(atob(${from}.split(/base64,|\\)/)[1]), (one) => one.charCodeAt(0)) : ${from},`,
        );
        if (code === whole) throw new Error('The board makes its fonts in another way now');
        if (code.includes('https://esm.sh')) throw new Error('The board still names a font host');
      }
      return imports.length ? { code: `${imports.join('\n')}\n${code}`, map: null } : undefined;
    },
    // A new version of the component that moves these must not quietly bring them back.
    buildEnd(error?: Error) {
      if (error || (!fonts && !languages)) return;
      // Each font in the app has its license beside `src/board`.
      if (fonts < 200 || languages < 40 || kept !== 2 || !shared)
        throw new Error(
          `The board's files changed: ${fonts} fonts, ${kept} kept, ${languages} languages, ${shared} shared`,
        );
    },
  };
}
