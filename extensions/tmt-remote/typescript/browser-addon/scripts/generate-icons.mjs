// Raster output of the chosen mark (#9267); the shared brand generator owns its artwork.
// Regenerate locally with the package-pinned Chromium. CI checks provenance and dimensions,
// rather than byte-exact anti-aliasing across different hosts.
import { readFile, writeFile, mkdir } from 'node:fs/promises';
import { createHash } from 'node:crypto';
import { chromium } from '@playwright/test';

if (process.argv.length !== 3 || process.argv[2] !== '--write') {
  throw new Error('Use: node scripts/generate-icons.mjs --write');
}
// The toolbar shows the small drawing, the extension's page and the store the whole one.
const drawings = await Promise.all(
  [
    { source: 'design/browser-ui/generated/addon-icon-16.svg', sizes: [16] },
    { source: 'design/browser-ui/generated/addon-icon-small.svg', sizes: [24, 32] },
    { source: 'design/browser-ui/generated/addon-icon.svg', sizes: [48, 128] },
  ].map(async (drawing) => ({
    ...drawing,
    svg: await readFile(new URL('../../../../../' + drawing.source, import.meta.url), 'utf8'),
  })),
);
const browser = await chromium.launch({ headless: true });
try {
  const page = await browser.newPage({ deviceScaleFactor: 1, colorScheme: 'light' });
  const draw = ({ svg, sizes }) =>
    page.evaluate(
      async ({ svg, sizes }) => {
        const image = new Image();
        image.src = 'data:image/svg+xml,' + encodeURIComponent(svg);
        await image.decode();
        return sizes.map((size) => {
          const canvas = document.createElement('canvas');
          canvas.width = canvas.height = size;
          const context = canvas.getContext('2d');
          if (!context) throw new Error('No canvas renderer.');
          context.drawImage(image, 0, 0, size, size);
          return { size, png: canvas.toDataURL('image/png').split(',')[1] };
        });
      },
      { svg, sizes },
    );
  const icons = (await Promise.all(drawings.map(draw))).flat();
  const directory = new URL('../public/icons/', import.meta.url);
  await mkdir(directory, { recursive: true });
  for (const { size, png } of icons) {
    await writeFile(new URL(`icon-${size}.png`, directory), Buffer.from(png, 'base64'));
  }
  await writeFile(
    new URL('source.json', directory),
    JSON.stringify(
      drawings.map(({ source, sizes, svg }) => ({
        source,
        sizes,
        sha256: createHash('sha256').update(svg).digest('hex'),
      })),
      null,
      2,
    ).replace(/\[[\d,\s]+\]/g, (sizes) => JSON.stringify(JSON.parse(sizes)).replaceAll(',', ', ')) +
      '\n',
  );
  console.log(`Generated ${icons.length} icons.`);
} finally {
  await browser.close();
}
