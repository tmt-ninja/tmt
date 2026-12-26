import { afterEach, expect, it, vi } from 'vite-plus/test';
import { boardLine } from '../src/board/line.js';
import type { Item } from '../src/board/record.js';
import { closeSession, openSession } from '../src/board/session.js';
import { serveBoards } from './board-serve.js';

vi.stubGlobal('addEventListener', () => {});
vi.stubGlobal('removeEventListener', () => {});

const watcher = { moved: () => {} };
const always = () => true;
const box = (id: string) => ({ id, kind: 'box', at: [0, 0, 1, 1], order: 'a1' }) as Item;
const chat = 'chat:page-1';
const thread = 'thread:page-1:t1';
vi.mock('../src/board/boards.js', () => ({
  boardOf: (key: string) => {
    const [kind, page, id] = key.split(':');
    return [page, kind === 'chat' ? 'chat' : id];
  },
}));
const pause = (ms = 80) => new Promise((done) => setTimeout(done, ms));
const offline = (page: string) => {
  const line = { send: () => {} };
  boardLine(page, line);
  boardLine(page, line, true);
};
afterEach(() => offline('page-1'));

it('keeps what waits on a closed board until it is stored, and the next board waits for that', async () => {
  serveBoards('page-1');
  const first = (await openSession(chat, watcher, always))!;
  await first.channel.ready();
  offline('page-1');
  first.channel.draw(new Map([['a', box('a')]]));
  closeSession(first);
  let second: Awaited<ReturnType<typeof openSession>>;
  void openSession(thread, watcher, always).then((session) => (second = session));
  await pause(200);
  expect(second).toBeUndefined();
  serveBoards('page-1');
  await expect.poll(() => second?.key).toBe(thread);
  expect(first.channel.waits).toBe(false);
  closeSession(second!);
});

it('goes on with a board that is opened again, and one that nobody wants any more stays away', async () => {
  serveBoards('page-1');
  const first = (await openSession(chat, watcher, always))!;
  await first.channel.ready();
  offline('page-1');
  first.channel.draw(new Map([['a', box('a')]]));
  closeSession(first);
  let wanted = true;
  const other = openSession(thread, watcher, () => wanted);
  wanted = false;
  const again = await openSession(chat, watcher, always);
  expect(again).toBe(first);
  expect(await other).toBeUndefined();
  serveBoards('page-1');
  await expect.poll(() => first.channel.waits).toBe(false);
  closeSession(first);
});

it('does not wait for a board of another page', async () => {
  serveBoards('page-1');
  const first = (await openSession(chat, watcher, always))!;
  await first.channel.ready();
  offline('page-1');
  first.channel.draw(new Map([['a', box('a')]]));
  closeSession(first);
  serveBoards('page-2');
  const second = (await openSession('chat:page-2', watcher, always))!;
  await second.channel.ready();
  closeSession(second);
  // Back on the first page, what waited goes out.
  serveBoards('page-1');
  await expect.poll(() => first.channel.waits).toBe(false);
});
