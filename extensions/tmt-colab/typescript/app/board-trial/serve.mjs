// The built trial under the page rules of the shipped server. See README.md.
import { existsSync, readFileSync, statSync } from 'node:fs';
import { createServer } from 'node:http';
import { extname, join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { bridge } from './bridge.mjs';

const shipped = readFileSync(
  new URL('../../../../../go/internal/adapters/colab/serve/assets.go', import.meta.url),
  'utf8',
);
const rule = (name) => new RegExp(`const ${name} = "([^"]+)"`).exec(shipped)[1];
const [policy, rendererPolicy] = [rule('policy'), rule('rendererPolicy')];
const out = fileURLToPath(new URL('../node_modules/.board-trial/', import.meta.url));
const types = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript',
  '.css': 'text/css',
  '.woff2': 'font/woff2',
  '.json': 'application/json',
  '.svg': 'image/svg+xml',
  '.png': 'image/png',
};
createServer((request, response) => {
  if (bridge(request, response)) return;
  const { pathname } = new URL(request.url, 'http://trial');
  const file = join(
    out,
    extname(pathname) ? pathname.replace(/^\/colab\//, '/') : 'board-trial/index.html',
  );
  if (!file.startsWith(out) || !existsSync(file) || !statSync(file).isFile()) {
    response.statusCode = 404;
    return response.end();
  }
  response.setHeader(
    'Content-Security-Policy',
    file.endsWith('renderer.html') ? rendererPolicy : policy,
  );
  response.setHeader('Content-Type', types[extname(file)] ?? 'application/octet-stream');
  response.end(readFileSync(file));
}).listen(Number(process.env.BOARD_PORT ?? 5132), '127.0.0.1', () => console.log('ready'));
