import { randomUUID } from 'node:crypto';
import { existsSync, readdirSync, readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { test } from '@playwright/test';
import { run } from '../acceptance/harness/ask.js';
import { startDoor } from '../acceptance/harness/browser.js';
import { AcceptanceWorld } from '../acceptance/harness/world.js';
import { trialPage } from './page.js';
import { standIn } from './stand-in.js';

// A Colab of its own for a person to try the board in: the real tmt, Remote and Colab with a HOME, a
// store and a tmux server that nothing else uses. It ends, and all in it goes, when the file
// BOARD_STATE/stop appears.
const state = process.env.BOARD_STATE;
const port = Number(process.env.BOARD_PORT ?? 5133);

test('a private Colab for the board', async () => {
  if (!state) throw new Error('Set BOARD_STATE to a directory for the link and the stop file');
  if (port === 5100 || port === 50711) throw new Error(`Port ${port} belongs to somebody else`);
  const stop = path.join(state, 'stop');
  if (existsSync(stop)) throw new Error(`Remove ${stop} first`);
  const world = new AcceptanceWorld();
  try {
    await world.start();
    const answers = standIn(world, await world.startAgent('designer', { gated: true }));
    const door = await startDoor(world, port);
    const links = [trialPage(world, door.address)];
    // BOARD_PAGES: a directory with one `<title>.html` for each page, or `<title>.json`, a file for
    // `tmt colab block batch`.
    const pages = process.env.BOARD_PAGES;
    for (const file of pages ? readdirSync(pages).sort() : []) {
      const { name, ext } = path.parse(file);
      if (ext !== '.html' && ext !== '.json') continue;
      const from = path.join(pages!, file);
      const made = JSON.parse(
        run(
          world,
          world.binaries.colab,
          [
            'page',
            'create',
            '--title',
            name,
            '--json',
            ...(ext === '.html'
              ? ['--html', '--reason', 'A copy to try the board on', '--layout', 'column']
              : []),
            ...(ext === '.html' ? ['--file', '-'] : []),
          ],
          ext === '.html' ? readFileSync(from, 'utf8') : undefined,
        ),
      ) as { pageId: string; path: string };
      if (ext === '.json')
        run(world, world.binaries.colab, ['block', 'batch', made.pageId, '--file', from, '--json']);
      links.push(new URL(made.path, `${door.address}/`).href);
    }
    // One link pairs one browser, on this computer only; the next link takes its place.
    let waiting = false;
    const offer = async () => {
      waiting = true;
      const pair = world.spawn(`pair-${randomUUID().slice(0, 8)}`, world.binaries.remote, [
        'pair',
        '--json',
        '--no-open',
        '--talk',
      ]);
      void pair.exited.then(() => (waiting = false));
      const { link } = await pair.event((value) => typeof value.link === 'string');
      const ready = {
        pair: link,
        colab: `${door.mounts}colab/`,
        pages: links,
        root: world.root,
        opened: new Date().toISOString(),
      };
      writeFileSync(path.join(state, 'ready.json'), `${JSON.stringify(ready, null, 2)}\n`, {
        mode: 0o600,
      });
      void pair
        // A person takes their time; the link ends by itself and the next one comes.
        .event((value) => value.event === 'candidate', 24 * 60 * 60 * 1000)
        .then(() => pair.child.stdin.write('confirm\n'))
        .catch(() => undefined);
    };
    while (!existsSync(stop)) {
      answers();
      // A link that cannot be made is no reason to end a Colab that a person is drawing in.
      if (!waiting) await offer().catch((error: unknown) => console.warn(String(error)));
      await new Promise((next) => setTimeout(next, 500));
    }
  } finally {
    await world.dispose();
  }
});
