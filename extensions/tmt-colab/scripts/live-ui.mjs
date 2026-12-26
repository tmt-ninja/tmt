// Only this private browser tab sees the worktree's module.
import { execFileSync } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { lstatSync, mkdirSync, realpathSync } from 'node:fs';
import { createRequire } from 'node:module';
import { homedir } from 'node:os';
import { join, resolve } from 'node:path';
import { pathToFileURL } from 'node:url';

const base = '/__colab_ui__/';
const port = 5173;
const local = 'http://127.0.0.1:' + port;
const appPath = 'extensions/tmt-colab/typescript/app';
const load = (root, name) =>
  import(pathToFileURL(createRequire(join(root, appPath, 'package.json')).resolve(name)));
const token = () => randomBytes(24).toString('hex');

export function compatible(root, version) {
  if (!/^0\.1\.0-alpha\.\d+$/.test(version)) throw Error('Unknown Colab release');
  // Compare the mounted API, model and browser wire client against the actual running tag.
  try {
    const views = [
      'document-tabs.tsx',
      'page-header-actions.tsx',
      'work-band.tsx',
      'router.tsx',
      'use-page-panels.ts',
    ].map((file) => appPath + '/src/' + file);
    // These files also wire actions to the shell. Require the release's original
    // implementation as the base for local presentation edits.
    execFileSync('git', ['diff', '--quiet', 'tmt-colab-v' + version, 'HEAD', '--', ...views], {
      cwd: root,
      stdio: 'ignore',
      timeout: 10000,
    });
    execFileSync(
      'git',
      [
        'diff',
        '--quiet',
        'tmt-colab-v' + version,
        '--',
        'go/internal/adapters/colab/serve/routes.go',
        'go/internal/colabmodel',
        'contracts/proto',
        'extensions/tmt-colab/typescript/colab-client/src',
        'extensions/tmt-remote/typescript/remote-client/src',
        'design/browser-ui/src',
        'typescript/packages/wire/src',
        appPath + '/src',
        ...views.map((file) => ':(exclude)' + file),
        ':(exclude)' + appPath + '/src/*.css',
        ':(exclude)' + appPath + '/src/panel-push.ts',
        ':(exclude)' + appPath + '/src/page-outline.tsx',
        ':(exclude)' + appPath + '/src/page-rail.tsx',
      ],
      { cwd: root, stdio: 'ignore', timeout: 10000 },
    );
  } catch {
    throw Error('Colab ' + version + ' does not match this checkout or its local tag is missing.');
  }
}

export async function startUI(root, plugins = [], checkRelease = compatible) {
  const app = join(root, appPath);
  const { createServer } = await load(root, 'vite');
  const key = token();
  const server = await createServer({
    root: app,
    base,
    appType: 'custom',
    mode: 'live-ui',
    server: {
      host: '127.0.0.1',
      port,
      strictPort: true,
      cors: false,
      hmr: { host: '127.0.0.1', clientPort: port, protocol: 'ws' },
      fs: { allow: [root] },
    },
    plugins: [
      ...plugins,
      {
        name: 'private-colab-ui',
        enforce: 'pre',
        configureServer(s) {
          s.middlewares.use((req, res, next) => {
            if (req.headers['x-development-ui'] !== key) return res.writeHead(404).end();
            next();
          });
        },
        transform(code, id) {
          // Vite appends ?import to relative dynamic imports, which Remote rightly rejects.
          if (['registration.ts', 'guidance.ts'].some((file) => id === join(app, 'src', file)))
            return code.replace(
              "const path = '/sdk/remote-v1.js'",
              "const path = new URL('/sdk/remote-v1.js',location.href).href",
            );
          if (id === join(app, 'src/colab-module.tsx'))
            return "import '@vitejs/plugin-react/preamble';\n" + code;
        },
      },
    ],
  });
  try {
    await server.listen();
  } catch (error) {
    await server.close();
    throw error;
  }
  return {
    server,
    async attach(page, origin) {
      const url = new URL(origin);
      if (
        url.origin !== origin ||
        url.protocol !== 'http:' ||
        url.hostname !== '127.0.0.1' ||
        !url.port ||
        origin === local
      )
        throw Error('Expected a loopback Remote address');
      const client = await page.context().newCDPSession(page);
      const main = (await client.send('Page.getFrameTree')).frameTree.frame.id;
      // Only Vite uses this private channel. Remote sync stays on its native connection.
      const hmr = 'ws://127.0.0.1:' + port + base + '?token=' + server.config.webSocketToken;
      await page.routeWebSocket(
        (url) => url.href === hmr,
        (route) => {
          const socket = new WebSocket(hmr, 'vite-hmr');
          socket.onopen = () => console.log('Colab hot updates connected in the development tab.');
          socket.onmessage = ({ data }) => route.send(data);
          socket.onclose = () => {
            console.log('Colab hot updates disconnected.');
            void route.close().catch(() => {});
          };
          route.onMessage((data) => {
            if (socket.readyState === WebSocket.OPEN) socket.send(data);
          });
          route.onClose(() => socket.close());
        },
      );
      // Use constructed stylesheets for Vite CSS. The shell keeps its original CSP.
      const styles = `
        const sheets = new Map();
        export function updateStyle(id, content) {
          if (!sheets.has(id)) {
            const sheet = new CSSStyleSheet();
            sheets.set(id, sheet);
            document.adoptedStyleSheets.push(sheet);
          }
          sheets.get(id).replaceSync(content);
        }
        export function removeStyle(id) {
          document.adoptedStyleSheets = document.adoptedStyleSheets.filter(s => s !== sheets.get(id));
          sheets.delete(id);
        }
        updateStyle('development', 'body::after{content:"development UI";position:fixed;bottom:2px;left:6px;font:11px system-ui;color:white;background:#773500;padding:2px 6px;border-radius:5px;pointer-events:none;z-index:9999}');`;
      // A cold load asks for hundreds of modules at once. Limit only the loopback
      // Vite reads, including their bodies. Never queue the service's own traffic.
      const pending = [];
      let available = 24;
      async function readAsset(path) {
        if (available) available--;
        else await new Promise((ready) => pending.push(ready));
        try {
          const asset = await fetch(local + path, {
            headers: { 'x-development-ui': key },
            redirect: 'error',
            signal: AbortSignal.timeout(20000),
          });
          if (!asset.ok) {
            await asset.body?.cancel();
            throw Error('Development asset unavailable (' + asset.status + ')');
          }
          return {
            body: Buffer.from(await asset.arrayBuffer()),
            type: asset.headers.get('content-type') ?? 'application/javascript',
          };
        } finally {
          const next = pending.shift();
          if (next) next();
          else available++;
        }
      }
      async function handle({
        requestId,
        request,
        frameId,
        resourceType,
        responseStatusCode: status,
      }) {
        const pass = () => client.send('Fetch.continueRequest', { requestId });
        const u = new URL(request.url);
        if (request.method !== 'GET' || u.origin !== origin || frameId !== main) return pass();
        const path = u.pathname;
        const document = new URL(page.url());
        if (document.origin !== origin || !document.pathname.startsWith('/colab/')) return pass();
        const module =
          /^(\/r\/[a-z2-7]{16}\/x\/colab\/)assets\/(?:[0-9a-f]{64}\/)?colab-module\.js$/.exec(path);
        if (!module && !path.startsWith(base)) return pass();
        const reply = (body, type = 'application/javascript') =>
          client.send('Fetch.fulfillRequest', {
            requestId,
            responseCode: 200,
            body: Buffer.from(body).toString('base64'),
            responseHeaders: [
              { name: 'Content-Type', value: type },
              { name: 'Cache-Control', value: 'no-store' },
            ],
          });
        if (module) {
          if (status !== 200 || resourceType !== 'Script') return pass();
          const release = await page.request.get(origin + module[1] + 'api/serve-release', {
            maxRedirects: 0,
            timeout: 8000,
          });
          if (!release.ok()) throw Error('Could not verify the running Colab release');
          checkRelease(root, (await release.json()).running);
        }
        if (path === base + 'styles.js') return reply(styles);
        const asset = await readAsset(module ? base + 'src/colab-module.tsx' : path + u.search);
        if (path === base + '@vite/client') {
          const code = asset.body.toString('utf8');
          if (!code.includes('removeStyle, updateStyle'))
            throw Error('Development asset format changed');
          return reply(
            code.replace('removeStyle, updateStyle', '') +
              "\nexport {removeStyle,updateStyle} from '../styles.js';",
          );
        }
        return reply(asset.body, asset.type);
      }
      client.on('Fetch.requestPaused', (event) => {
        handle(event).catch((error) => {
          console.error(
            /^(Colab |Unknown Colab|Development asset|Could not verify)/.test(error.message)
              ? error.message
              : 'Development UI request failed',
          );
          client
            .send('Fetch.failRequest', { requestId: event.requestId, errorReason: 'Failed' })
            .catch(() => {});
        });
      });
      await client.send('Network.setCacheDisabled', { cacheDisabled: true });
      await client.send('Fetch.enable', {
        patterns: [
          {
            urlPattern: origin + '/r/*/x/colab/assets/*colab-module.js*',
            resourceType: 'Script',
            requestStage: 'Response',
          },
          { urlPattern: origin + base + '*', requestStage: 'Request' },
        ],
      });
    },
    close: () => server.close(),
  };
}

function privateFolder(path) {
  mkdirSync(path, { recursive: true, mode: 0o700 });
  const stat = lstatSync(path);
  if (!stat.isDirectory() || stat.uid !== process.getuid() || stat.mode & 0o077)
    throw Error('A private 0700 directory is required');
  return path;
}

const usage = `node extensions/tmt-colab/scripts/live-ui.mjs [W-number] [worktree]
Defaults to the Colab home page and the checkout containing this script.
Requires installed app dependencies, Playwright Chromium, the local release tag
and a running Remote on 127.0.0.1:50711. Use only a trusted checkout.
This creates a private Colab backup, then opens a dedicated development tab.
Pair once in that tab. Edits and comments are real. Close the tab to stop Vite.`;

export async function launch(args) {
  if (args.length === 1 && args[0] === '--help') return console.log(usage);
  const [work, checkout = resolve(import.meta.dirname, '../../..')] = args;
  if (args.length > 2 || (work && !/^W-[1-9]\d*$/.test(work))) throw Error(usage);
  const root = realpathSync(checkout);
  if (!lstatSync(join(root, appPath, 'package.json')).isFile()) throw Error(usage);
  const home = privateFolder(join(homedir(), '.tmt-live-ui'));
  const profile = privateFolder(join(home, 'browser'));
  const backup = join(home, 'backup-' + Date.now());
  const tmt = (...args) =>
    execFileSync('tmt', args, {
      encoding: 'utf8',
      timeout: 120000,
      stdio: ['ignore', 'pipe', 'pipe'],
    });
  const status = JSON.parse(tmt('remote', 'status', '--json'));
  if (!status.running || status.origin !== 'http://127.0.0.1:50711')
    throw Error('Expected the existing Remote service on 50711');
  const target = status.origin + '/colab/' + (work ? 'p/' + work : '');
  console.log('Development UI writes to real pages. Backing up first.');
  try {
    const result = JSON.parse(tmt('colab', 'backup', backup, '--json'));
    if (!Number.isInteger(result.pages) || !lstatSync(backup).isDirectory()) throw Error();
    if (result.keyFile) console.warn('Keep the separate Colab key file safe. Recovery needs it.');
  } catch {
    throw Error('Backup failed. Check tmt colab backup FOLDER before retrying.');
  }
  console.log('Private backup:', backup);
  const ui = await startUI(root);
  let context;
  try {
    const { chromium } = (await load(root, '@playwright/test')).default;
    context = await chromium.launchPersistentContext(profile, {
      headless: false,
      viewport: null,
      serviceWorkers: 'block',
    });
    const page = context.pages()[0] ?? (await context.newPage());
    await ui.attach(page, status.origin);
    context.on('page', () => {
      console.log(
        'Additional tabs use the regular UI. Paste the address in the original development tab.',
      );
    });
    console.log(
      'Use the first tab in Google Chrome for Testing. Keep this terminal open.\n' +
        'If needed, run tmt remote pair --no-open in another terminal. Copy the link into that first tab.\n' +
        'After confirmation, paste this address in the same tab and look for "development UI" at bottom left.\n' +
        target,
    );
    page.once('close', () => context.close().catch(() => {}));
    await page.goto(target, { waitUntil: 'domcontentloaded' });
    await new Promise((done) => context.once('close', done));
  } finally {
    await context?.close();
    await ui.close();
  }
}
if (process.argv[1] && import.meta.url === pathToFileURL(resolve(process.argv[1])).href)
  launch(process.argv.slice(2)).catch((error) => {
    console.error(
      /^(node extensions|A private|Expected the existing|Backup failed|Port 5173)/.test(
        error.message,
      )
        ? error.message
        : 'Could not start development UI. Check tmt remote status, Chromium and the checkout dependencies.',
    );
    process.exitCode = 1;
  });
