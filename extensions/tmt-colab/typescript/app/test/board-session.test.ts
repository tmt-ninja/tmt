import { encodeBinary, text } from '@tmt/colab-client';
import { afterEach, expect, it, vi } from 'vite-plus/test';
import { boardFrame, boardLine } from '../src/board/line.js';
import type { Item } from '../src/board/record.js';
import { closeSession, openSession } from '../src/board/session.js';
import { serveBoards } from './board-serve.js';

vi.stubGlobal('addEventListener', () => {});
vi.stubGlobal('removeEventListener', () => {});

const watcher = { moved: () => {} };
const always = () => true;
const never = (code: string) => expect.unreachable(code);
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
  closeSession(first, never);
  let second: Awaited<ReturnType<typeof openSession>>;
  void openSession(thread, watcher, always).then((session) => (second = session));
  await pause(200);
  expect(second).toBeUndefined();
  serveBoards('page-1');
  await expect.poll(() => second?.key).toBe(thread);
  expect(first.channel.waits).toBe(false);
  closeSession(second!, never);
});

it('goes on with a board that is opened again, and one that nobody wants any more stays away', async () => {
  serveBoards('page-1');
  const first = (await openSession(chat, watcher, always))!;
  await first.channel.ready();
  offline('page-1');
  first.channel.draw(new Map([['a', box('a')]]));
  closeSession(first, never);
  let wanted = true;
  const other = openSession(thread, watcher, () => wanted);
  wanted = false;
  const again = await openSession(chat, watcher, always);
  expect(again).toBe(first);
  expect(await other).toBeUndefined();
  serveBoards('page-1');
  await expect.poll(() => first.channel.waits).toBe(false);
  closeSession(first, never);
});

it('does not wait for a board of another page', async () => {
  serveBoards('page-1');
  const first = (await openSession(chat, watcher, always))!;
  await first.channel.ready();
  offline('page-1');
  first.channel.draw(new Map([['a', box('a')]]));
  closeSession(first, never);
  serveBoards('page-2');
  const second = (await openSession('chat:page-2', watcher, always))!;
  await second.channel.ready();
  closeSession(second, never);
  // Back on the first page, what waited goes out.
  serveBoards('page-1');
  await expect.poll(() => first.channel.waits).toBe(false);
});

const joined = { board: 'chat', revision: 1, last: 0, known: true, whole: true, items: {} };
it('says what the serve did not take after the board was closed', async () => {
  serveBoards('page-1');
  const first = (await openSession(chat, watcher, always))!;
  await first.channel.ready();
  // The board refuses the change that waits for the connection.
  offline('page-1');
  first.channel.draw(new Map([['a', box('a')]]));
  const heard = vi.fn();
  closeSession(first, heard);
  boardLine('page-1', {
    send: (type, fields) => {
      if (type === 'board-join') {
        const items = encodeBinary(text(JSON.stringify({ ...joined, writer: fields.writer })));
        setTimeout(() =>
          boardFrame('page-1', { type: 'board-joined', index: 0, count: 1, bytes: items }),
        );
      } else if (type === 'board-change') {
        const { number } = fields.change as { number: number };
        const refused = { type: 'board-refused', board: 'chat', code: 'COLAB_PAGE_ARCHIVED' };
        setTimeout(() => boardFrame('page-1', { ...refused, number: String(number) }));
      }
    },
  });
  await expect.poll(() => heard.mock.calls).toEqual([['COLAB_PAGE_ARCHIVED', undefined]]);
  expect(first.channel.waits).toBe(false);
});
