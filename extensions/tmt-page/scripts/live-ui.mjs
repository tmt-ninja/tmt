// Only this private browser tab sees the worktree's module.
import { execFileSync, spawn } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import {
  lstatSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  realpathSync,
  renameSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { createRequire } from 'node:module';
import { homedir } from 'node:os';
import { basename, join, resolve } from 'node:path';
import { pathToFileURL } from 'node:url';

const base = '/__colab_ui__/';
const appPath = 'extensions/tmt-page/typescript/app';
const load = (root, name) =>
  import(pathToFileURL(createRequire(join(root, appPath, 'package.json')).resolve(name)));
const token = () => randomBytes(24).toString('hex');

export function compatible(root, version) {
  if (!/^0\.1\.0-alpha\.\d+$/.test(version)) throw Error('Unknown Pages release');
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
    execFileSync('git', ['diff', '--quiet', 'tmt-page-v' + version, 'HEAD', '--', ...views], {
      cwd: root,
      stdio: 'ignore',
      timeout: 10000,
    });
    execFileSync(
      'git',
      [
        'diff',
        '--quiet',
        'tmt-page-v' + version,
        '--',
        'go/internal/adapters/pages/serve/routes.go',
        'go/internal/pagemodel',
        'contracts/proto',
        'extensions/tmt-page/typescript/colab-client/src',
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
    throw Error('Pages ' + version + ' does not match this checkout or its local tag is missing.');
  }
}

/** The module's style sheets in the order of the built one, which is not the order in which a
 * browser runs the modules: of two equal rules the later one wins (#9782). */
async function styleOrder(root) {
  const { build } = await load(root, 'vite');
  const files = [];
  const before = process.env.NODE_ENV;
  let built;
  try {
    built = await build({
      root: join(root, appPath),
      mode: 'module-order',
      logLevel: 'silent',
      build: { write: false, minify: false },
      plugins: [
        {
          name: 'style-order',
          enforce: 'pre',
          transform(code, id) {
            if (id.endsWith('.css')) return code + `\n.live-ui-order-${files.push(id) - 1}{--at:0}`;
          },
        },
      ],
    });
  } finally {
    // A build turns its whole process to production, and the window's server with it.
    if (before === undefined) delete process.env.NODE_ENV;
    else process.env.NODE_ENV = before;
  }
  const { output } = [built].flat()[0];
  const css = output.find((file) => file.fileName === 'assets/colab-module.css')?.source;
  const order = [...String(css).matchAll(/\.live-ui-order-(\d+)/g)].map(([, at]) => files[at]);
  if (!files.length || new Set(order).size !== files.length)
    throw Error('Could not read the order of the style sheets');
  return order;
}

export async function startUI(root, plugins = [], checkRelease = compatible, port = 5173) {
  const local = 'http://127.0.0.1:' + port;
  const app = join(root, appPath);
  const { createServer } = await load(root, 'vite');
  const key = token();
  const order = await styleOrder(root);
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
          socket.onopen = () => console.log('Pages hot updates connected in the development tab.');
          socket.onmessage = ({ data }) => route.send(data);
          socket.onclose = () => {
            console.log('Pages hot updates disconnected.');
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
        const order = new Map(${JSON.stringify(order)}.map((id, at) => [id, at]));
        // A file added since the start has no place yet and comes last.
        const place = (id) => order.get(id) ?? order.size;
        export function updateStyle(id, content) {
          if (!sheets.has(id)) {
            const sheet = new CSSStyleSheet();
            sheets.set(id, sheet);
            const own = [...sheets].sort(([a], [b]) => place(a) - place(b)).map(([, s]) => s);
            // The page's own constructed sheets stay after them, as after the built one.
            document.adoptedStyleSheets = [
              ...own,
              ...document.adoptedStyleSheets.filter((s) => !own.includes(s)),
            ];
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
        if (document.origin !== origin || !document.pathname.startsWith('/page/')) return pass();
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
          if (!release.ok()) throw Error('Could not verify the running Pages release');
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
          const reason = /^(Pages |Unknown Pages|Development asset|Could not verify)/.test(
            error.message,
          )
            ? error.message
            : 'Development UI request failed';
          console.error(reason);
          // In place of the module, so that the shell does not say that the service stopped.
          (event.resourceType === 'Script' && event.request.url.includes('/x/colab/assets/')
            ? client.send('Fetch.fulfillRequest', {
                requestId: event.requestId,
                responseCode: 200,
                body: Buffer.from(refusal(reason)).toString('base64'),
                responseHeaders: [
                  { name: 'Content-Type', value: 'application/javascript' },
                  { name: 'Cache-Control', value: 'no-store' },
                ],
              })
            : client.send('Fetch.failRequest', {
                requestId: event.requestId,
                errorReason: 'Failed',
              })
          ).catch(() => {});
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

/** A module that only says in the tab why the window does not show the worktree. */
const refusal = (reason) => `
  export function mount(slot) {
    const card = document.createElement('p');
    card.setAttribute('role', 'alert');
    card.style.cssText = 'margin:48px auto;max-width:560px;padding:0 24px;font:15px/1.5 system-ui';
    card.textContent = ${JSON.stringify(
      reason + ' The Pages service still runs. Remove the cause in the worktree, then reload this tab.',
    )};
    slot.setTitle('Development UI');
    slot.main.replaceChildren(card);
    return () => card.remove();
  }`;

function privateFolder(path) {
  mkdirSync(path, { recursive: true, mode: 0o700 });
  const stat = lstatSync(path);
  if (!stat.isDirectory() || stat.uid !== process.getuid() || stat.mode & 0o077)
    throw Error('A private 0700 directory is required');
  return path;
}

/** Names one process: a reused pid has another start time. Empty when it is gone. */
function born(pid) {
  try {
    return execFileSync('/bin/ps', ['-o', 'lstart=', '-p', String(pid)], {
      encoding: 'utf8',
      env: { LC_ALL: 'C' },
      timeout: 5000,
    }).trim();
  } catch (error) {
    if (error.status === 1) return '';
    throw error;
  }
}
/** The folder's mark: the processes that use it. */
function claim(folder, ...pids) {
  const users = pids.map((pid) => ({ pid, born: born(pid) }));
  // Replaced whole: the session reads it while the command adds the session.
  writeFileSync(join(folder, 'users.next'), JSON.stringify(users), { mode: 0o600 });
  renameSync(join(folder, 'users.next'), join(folder, 'users.json'));
}
const memberHome = () => privateFolder(join(homedir(), '.tmt-live-ui'));
/** The one way to a member's folder: by its name, as a private folder right below its home. */
function memberFolder(name) {
  if (typeof name !== 'string' || !/^member-[A-Za-z0-9]{6}$/.test(name))
    throw Error('Not a live window folder');
  const folder = join(realpathSync(memberHome()), name);
  const stat = lstatSync(folder);
  if (!stat.isDirectory() || stat.uid !== process.getuid() || stat.mode & 0o077)
    throw Error('Not a live window folder');
  return folder;
}
/** The processes in the folder's mark, or an error when it has no sound one. */
function users(name) {
  const marked = JSON.parse(readFileSync(join(memberFolder(name), 'users.json'), 'utf8'));
  if (
    !Array.isArray(marked) ||
    !marked.length ||
    !marked.every((user) => Number.isSafeInteger(user?.pid) && user.pid > 1 && user.born)
  )
    throw Error('Not a live window folder');
  return marked;
}
/** Removes a member's folder, but not while the harness still lists a world in it. The list goes
 * once the world is proven gone. Until then it is the only trace of what may still run. */
function removeMember(name) {
  const folder = memberFolder(name);
  if (readdirSync(folder).some((file) => file.startsWith('tmt-acceptance-worlds-'))) {
    console.error(
      'A live window ended before its world was taken down, so its programs may still run.\n' +
        'Stop those that have a "root" from the list in this folder in their command or as their ' +
        'working folder. Then remove the folder: ' +
        folder,
    );
    return false;
  }
  rmSync(folder, { recursive: true, force: true });
  return true;
}
/** Removes what a command left that was killed together with its session. */
function clearAbandoned() {
  for (const name of readdirSync(memberHome())) {
    try {
      if (users(name).every((user) => born(user.pid) !== user.born)) removeMember(name);
    } catch {
      // Not a member's folder, unmarked or just removed by another start: not ours to judge.
    }
  }
}

// A member's window: the same UI on a world of its own, made by the acceptance harness.
// The session (acceptance/harness/live-ui.ts) owns every process. It ends by a file or when this
// process is gone, never by a signal, so its world is always taken down in order.
async function launchWorld(args) {
  const options = { window: false };
  for (let i = 0; i < args.length; i++) {
    if (args[i] === '--window') options.window = true;
    else if (['--page', '--shots'].includes(args[i]) && args[i + 1])
      options[args[i].slice(2)] = resolve(args[++i]);
    else if (!options.root && !args[i].startsWith('--')) options.root = realpathSync(args[i]);
    else throw Error(usage);
  }
  if (options.window && options.shots) throw Error(usage);
  const own = resolve(import.meta.dirname, '../../..');
  const app = join(own, appPath);
  // The browser slot knows a live window by its profile, which is below this folder.
  clearAbandoned();
  const name = basename(mkdtempSync(join(memberHome(), 'member-')));
  const control = memberFolder(name);
  claim(control, process.pid);
  const end = () => writeFileSync(join(control, 'end'), '');
  // Neither the caller's tmux nor its wish to keep test worlds reaches this one.
  const { TMUX, TMUX_PANE, TMT_ACCEPTANCE_KEEP, ...env } = process.env;
  let ended = false;
  const signals = ['SIGINT', 'SIGTERM', 'SIGHUP'];
  const stop = () => {
    if (!ended) console.log('Ending. This stops the window and removes its world.');
    ended = true;
    end();
  };
  for (const signal of signals) process.on(signal, stop);
  try {
    const child = spawn(
      process.execPath,
      [import.meta.filename, '--session', JSON.stringify({ root: own, ...options, name })],
      {
        cwd: app,
        // Own process group: Ctrl-C reaches this process alone.
        detached: true,
        stdio: ['ignore', 'inherit', 'inherit'],
        env: {
          ...env,
          // The harness keeps its list of worlds here, so no other run sweeps this one.
          TMPDIR: control,
        },
      },
    );
    if (child.pid) claim(control, process.pid, child.pid);
    const code = await new Promise((done, fail) => {
      child.once('error', fail);
      child.once('exit', (value) => done(value ?? 1));
    });
    if (code) process.exitCode = 1;
  } finally {
    for (const signal of signals) process.off(signal, stop);
    if (!removeMember(name)) process.exitCode = 1;
  }
}

// The process that owns a member's world. Vite loads the harness, so no test runner stands open.
async function runSession({ name, root, window, page, shots }) {
  // Only the command that made the folder may start its session. Nothing is loaded or removed before.
  const control = memberFolder(name);
  const owner = process.ppid;
  if (!users(name).some((user) => user.pid === owner && user.born === born(owner)))
    throw Error('This live window folder belongs to another process');
  const app = join(resolve(import.meta.dirname, '../../..'), appPath);
  const { createServer } = await load(resolve(import.meta.dirname, '../../..'), 'vite');
  const loader = await createServer({
    root: app,
    configFile: false,
    appType: 'custom',
    logLevel: 'error',
    cacheDir: join(control, 'loader'),
    optimizeDeps: { noDiscovery: true },
    server: { middlewareMode: true, hmr: false, ws: false, watch: null },
  });
  try {
    const { liveSession } = await loader.ssrLoadModule('/acceptance/harness/live-ui.ts');
    // Handed over: loaded by Vite, this file would start once more.
    await liveSession({ root, window, page, shots, control, owner }, { startUI, compatible });
  } finally {
    await loader.close();
    // The command removes its folder. A command that was killed cannot.
    if (!born(owner)) removeMember(name);
  }
}

const usage = `node extensions/tmt-page/scripts/live-ui.mjs [W-number] [worktree]
Defaults to the Pages home and the checkout containing this script.
Requires installed app dependencies, Playwright Chromium, the local release tag
and a running Remote on 127.0.0.1:50711. Use only a trusted checkout.
This creates a private backup of Pages, then opens a dedicated development tab.
Pair once in that tab. Edits and comments are real. Close the tab to stop Vite.

node extensions/tmt-page/scripts/live-ui.mjs --world [--window | --shots FOLDER] [--page FILE] [worktree]
For members: a sample page in a world of its own, never the running service. Several at once.
Needs the built programs in go/bin or TMT_ACCEPTANCE_BIN_DIR.
It shows nothing. Every hot update writes captures at 1440 and 390, light and dark; --shots
keeps them. "drive" is the address for Playwright's connectOverCDP, to click before a look.
--window opens a visible window for a person instead. Closing it ends the command.
--page takes page.html of an export, or a JSON list of block operations.
Ctrl-C ends every process and removes the world.`;

export async function launch(args) {
  if (args.length === 1 && args[0] === '--help') return console.log(usage);
  if (args[0] === '--world') return launchWorld(args.slice(1));
  if (args[0] === '--session')
    return runSession(JSON.parse(args[1])).catch((error) => {
      console.error(error);
      process.exitCode = 1;
    });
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
  const target = status.origin + '/page/' + (work ?? '');
  console.log('Development UI writes to real pages. Backing up first.');
  try {
    const result = JSON.parse(tmt('page', 'backup', backup, '--json'));
    if (!Number.isInteger(result.pages) || !lstatSync(backup).isDirectory()) throw Error();
    if (result.keyFile)
      console.warn('Keep the separate key file of Pages safe. Recovery needs it.');
  } catch {
    throw Error('Backup failed. Check tmt page backup FOLDER before retrying.');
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
