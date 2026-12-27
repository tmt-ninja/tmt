import { chromium, expect, type Page } from '@playwright/test';
import { existsSync, mkdirSync, realpathSync, renameSync } from 'node:fs';
import path from 'node:path';
import { freePort, pageAddress, run } from './ask.js';
import { boardPage } from './board-page.js';
import { pairBrowser, startDoor } from './browser.js';
import { alive } from './process.js';
import { runWorld } from './with-world.js';
import { sweepWorlds } from './world-registry.js';
import { AcceptanceWorld } from './world.js';

// Started only by `scripts/live-ui.mjs --world` (#9597): one member's hot-update window in a world
// of its own. It lasts until the command asks for its end or is gone.
interface Session {
  /** The worktree whose UI is shown. */
  root: string;
  control: string;
  /** Where the captures are kept. Without it they go with the world. */
  shots?: string;
  /** The command's process. */
  owner: number;
  window: boolean;
  page?: string;
}

/** Ports people use for the real service, its previews and its live window. */
const kept = new Set([50711, 5100, 5173]);
async function ownPort(): Promise<number> {
  for (;;) {
    const port = await freePort();
    if (!kept.has(port)) return port;
  }
}

/** The address of a page made from an exported page or from a list of block operations. */
function pageFromFile(world: AcceptanceWorld, address: string, file: string): string {
  const colab = (args: string[]) =>
    JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as {
      pageId: string;
      workNumber?: string;
    };
  const title = ['--title', 'Live page'];
  if (!file.endsWith('.json'))
    return new URL(
      pageAddress(colab(['create', '--html', '--reason', 'Live UI', ...title, '--file', file])),
      address,
    ).href;
  const made = colab(['create', ...title]);
  colab(['block', 'batch', made.pageId, '--file', file]);
  return new URL(pageAddress(made), address).href;
}

const looks = [1440, 390].flatMap((width) =>
  (['light', 'dark'] as const).map((colorScheme) => ({ width, colorScheme })),
);

/** One file for each width and theme, replaced whole so a reader never sees half a picture. */
async function capture(page: Page, folder: string): Promise<void> {
  mkdirSync(folder, { recursive: true });
  for (const { width, colorScheme } of looks) {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await page.emulateMedia({ colorScheme });
    const file = path.join(folder, `${width}-${colorScheme}.png`);
    const draft = path.join(folder, `.${width}-${colorScheme}.png`);
    await page.screenshot({ path: draft, animations: 'disabled' });
    renameSync(draft, file);
  }
}

/** What `scripts/live-ui.mjs` gives: the hot-update server and its release check. */
interface Live {
  startUI(
    root: string,
    plugins: object[],
    checkRelease: (checkout: string, running: string) => void,
    port: number,
  ): Promise<{ attach(page: Page, origin: string): Promise<void>; close(): Promise<void> }>;
  compatible(root: string, version: string): void;
}

export async function liveSession(session: Session, { startUI, compatible }: Live): Promise<void> {
  const ended = () => existsSync(path.join(session.control, 'end')) || !alive(session.owner);
  const say = (event: string, more: object = {}) =>
    console.log(`live-ui ${JSON.stringify({ event, ...more })}`);
  const app = path.join(session.root, 'extensions/tmt-colab/typescript/app');
  // It goes with the folder. Below a node_modules, so that Vite takes its content for dependencies.
  const cacheDir = path.join(session.control, 'node_modules', '.vite');
  const own = new AcceptanceWorld(undefined, { caseIdentity: { case: 'live UI', worker: 0 } });
  const ran = runWorld(own, async (world) => {
    const door = await startDoor(world, await ownPort());
    const url = session.page
      ? pageFromFile(world, door.origin, session.page)
      : boardPage(world, door.address);
    const profile = path.join(session.control, 'profile');
    const drive = await ownPort();
    const context = await chromium.launchPersistentContext(profile, {
      headless: !session.window,
      // Chromium puts a socket there, whose path must stay short.
      env: {
        ...process.env,
        TMPDIR: '/tmp',
        // On Linux the browser's libraries keep a cache in the member's home. It goes with the folder.
        XDG_CACHE_HOME: path.join(session.control, 'cache'),
      },
      viewport: session.window ? null : undefined,
      // A sample page in a private world: a member's own scripts may drive this browser.
      args: [`--remote-debugging-port=${drive}`],
    });
    world.onDispose(() => context.close());
    const { page: pairing } = await pairBrowser(world, 'live-ui', {
      reuse: { clientId: '', name: 'live-ui', context, page: context.pages()[0]!, profile },
    });
    await pairing.close();
    const ui = await startUI(
      session.root,
      [
        {
          name: 'member-window',
          config: () => ({
            cacheDir,
            // A worktree may link the dependencies of another checkout.
            server: {
              fs: {
                allow: [
                  path.resolve(realpathSync(path.join(app, 'node_modules')), '../../../../..'),
                  session.control,
                ],
              },
            },
          }),
        },
      ],
      // This world normally runs programs built from the checkout. A release must match, as always.
      (checkout: string, running: string) => {
        if (/^0\.1\.0-alpha\.\d+$/.test(running)) compatible(checkout, running);
        else say('programs', { version: running });
      },
      await ownPort(),
    );
    try {
      const page = context.pages()[0] ?? (await context.newPage());
      let changed = true;
      let last = 0;
      const note = (event: string, more?: object) => {
        say(event, more);
        changed = true;
        last = Date.now();
      };
      await ui.attach(page, door.origin);
      page.on('load', () => note('loaded'));
      page.on('console', (message) => {
        const text = message.text();
        const update = /^\[vite\] (?:css )?hot updated: (\S+)/.exec(text);
        if (update) note('updated', { file: update[1] });
        else if (message.type() === 'error' && text.startsWith('[vite]')) say('error', { text });
      });
      await page.goto(url);
      await expect(page.locator('[data-block-id], iframe').first()).toBeVisible({
        timeout: 60_000,
      });
      const shots = session.window ? undefined : (session.shots ?? path.join(world.root, 'shots'));
      let closed = false;
      page.once('close', () => (closed = true));
      say('ready', {
        url: page.url(),
        drive: `http://127.0.0.1:${drive}`,
        shots,
        folder: session.control,
      });
      while (!ended() && !closed) {
        // Several files saved together make one set of captures. A person's window is left alone.
        if (shots && changed && Date.now() - last > 300) {
          changed = false;
          await capture(page, shots);
          say('captured', { shots });
        }
        await new Promise((resolve) => setTimeout(resolve, 100));
      }
    } finally {
      await ui.close();
    }
  });
  // The list of worlds is forgotten only when this one is proven gone, also after a failure.
  await ran.finally(async () => {
    if (!existsSync(own.root) && !own.survivors().length)
      await sweepWorlds(AcceptanceWorld.stopServer);
  });
}
