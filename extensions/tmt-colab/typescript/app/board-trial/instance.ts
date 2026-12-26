import { randomUUID } from 'node:crypto';
import { existsSync, readdirSync, readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { test } from '@playwright/test';
import { run } from '../acceptance/harness/ask.js';
import { startDoor } from '../acceptance/harness/browser.js';
import { AcceptanceWorld } from '../acceptance/harness/world.js';
import { login } from './login.js';
import { standIn } from './stand-in.js';

// A Colab of its own for a person to try the board in: the real tmt, Remote and Colab with a HOME, a
// store and a tmux server that nothing else uses. It ends, and all in it goes, when the file
// BOARD_STATE/stop appears.
const state = process.env.BOARD_STATE;
const port = Number(process.env.BOARD_PORT ?? 5133);

/** A made-up page with a mockup and a picture to draw on. */
function trialPage(world: AcceptanceWorld, address: string): string {
  const colab = (args: string[]) =>
    JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as Record<string, unknown>;
  const made = colab(['page', 'create', '--title', 'Whiteboard trial']) as {
    pageId: string;
    path: string;
  };
  const { attachment } = colab([
    'attachment',
    'attach',
    made.pageId,
    path.join(import.meta.dirname, 'home.png'),
  ]) as { attachment: { attachmentId: string } };
  let after: string | undefined;
  const block = (type: string, text?: string, props?: object) => {
    const id = randomUUID();
    const op = { op: 'insert', id, type, ...(after && { after }), text, props };
    after = id;
    return op;
  };
  const ops = [
    block(
      'callout',
      'This is a trial with made-up content. A board stays in this browser only, and it is gone when the trial ends. The agent "designer" is a stand-in: it says what it received and cannot draw.',
      { tone: 'working', heading: 'A trial of the whiteboard' },
    ),
    block('heading', 'Log in on a phone', { level: 2 }),
    block('paragraph', 'The two buttons stand close together. Where should "Forgot password" go?'),
    block('mockup', undefined, { system: 'tmt-gui', preset: '390', markup: login }),
    block('heading', 'The first page after it', { level: 2 }),
    block('image', undefined, {
      images: [
        {
          src: `colab-attachment:${attachment.attachmentId}`,
          alt: 'Start page of a travel app with three trips and a list of open questions',
        },
      ],
    }),
  ];
  const file = path.join(world.root, 'trial-page.json');
  writeFileSync(file, JSON.stringify(ops));
  colab(['block', 'batch', made.pageId, '--file', file]);
  return new URL(made.path, `${address}/`).href;
}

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
