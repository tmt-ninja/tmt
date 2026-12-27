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
  const line = { send: () => {}, keeps: true };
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
  closeSession(first, never, never);
  let second: Awaited<ReturnType<typeof openSession>>;
  void openSession(thread, watcher, always).then((session) => (second = session));
  await pause(200);
  expect(second).toBeUndefined();
  serveBoards('page-1');
  await expect.poll(() => second?.key).toBe(thread);
  expect(first.channel.waits).toBe(false);
  closeSession(second!, never, never);
});

it('goes on with a board that is opened again, and one that nobody wants any more stays away', async () => {
  serveBoards('page-1');
  const first = (await openSession(chat, watcher, always))!;
  await first.channel.ready();
  offline('page-1');
  first.channel.draw(new Map([['a', box('a')]]));
  closeSession(first, never, never);
  let wanted = true;
  const other = openSession(thread, watcher, () => wanted);
  wanted = false;
  const again = await openSession(chat, watcher, always);
  expect(again).toBe(first);
  expect(await other).toBeUndefined();
  serveBoards('page-1');
  await expect.poll(() => first.channel.waits).toBe(false);
  closeSession(first, never, never);
});

it('does not wait for a board of another page', async () => {
  serveBoards('page-1');
  const first = (await openSession(chat, watcher, always))!;
  await first.channel.ready();
  offline('page-1');
  first.channel.draw(new Map([['a', box('a')]]));
  closeSession(first, never, never);
  serveBoards('page-2');
  const second = (await openSession('chat:page-2', watcher, always))!;
  await second.channel.ready();
  closeSession(second, never, never);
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
  closeSession(first, heard, never);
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

it('keeps a board as a page though it was closed without a connection, and once', async () => {
  const sent: string[] = [];
  serveBoards('page-1');
  const first = (await openSession(chat, watcher, always))!;
  await first.channel.ready();
  offline('page-1');
  first.channel.draw(new Map([['a', box('a')]]));
  first.channel.keep('Plan');
  first.channel.keep('Another name');
  expect(first.channel.keeps).toBe(true);
  closeSession(first, never, never);
  await pause();
  // It is opened again before the serve is there: the card still says that it is on its way.
  const again = (await openSession(chat, watcher, always))!;
  expect(again.channel.keeping).toEqual({ title: 'Plan' });
  closeSession(again, never, never);
  serveBoards('page-1', { heard: (type) => sent.push(type) });
  await expect.poll(() => first.channel.kept?.workNumber).toBe('TMT-321');
  expect(sent.filter((type) => type === 'board-keep')).toHaveLength(1);
  expect(first.channel.unfinished).toBe(false);
  // The board of a comment is another one.
  const other = (await openSession(thread, watcher, always))!;
  await other.channel.ready();
  expect(other.channel.kept).toBeUndefined();
  closeSession(other, never, never);
});

it('says why a board was not kept after it was closed', async () => {
  serveBoards('page-1');
  const first = (await openSession(chat, watcher, always))!;
  await first.channel.ready();
  offline('page-1');
  first.channel.keep('Plan');
  const why = vi.fn();
  closeSession(first, never, why);
  serveBoards('page-1');
  await expect.poll(() => why.mock.calls).toEqual([['Draw something first.']]);
});

it('does not wait with a picture for a comment that was deleted, and says why', async () => {
  serveBoards('page-1');
  const first = (await openSession(thread, watcher, always))!;
  await first.channel.ready();
  offline('page-1');
  const why: string[] = [];
  const add = (name: string) => first.channel.addFile(new Blob([name], { type: 'image/png' }));
  const told = (error: Error) => void why.push(error.message);
  const stored: Promise<void> = add('one')
    .then(() => undefined, told)
    .finally(() => first.pictures.delete(stored));
  first.pictures.add(stored);
  closeSession(first, never, never);
  serveBoards('page-1', { gone: 't1' });
  const next = (await openSession(chat, watcher, always))!;
  await next.channel.ready();
  // One that was still made smaller when the board ended.
  await add('two').catch(told);
  expect(why).toEqual(Array(2).fill('This comment is not there any more.'));
  closeSession(next, never, never);
});

it.each(['a wish for a page', 'a drawing'])(
  'does not wait with %s for a comment that was deleted',
  async (what) => {
    serveBoards('page-1');
    const first = (await openSession(thread, watcher, always))!;
    await first.channel.ready();
    offline('page-1');
    const [lost, notKept] = [vi.fn(), vi.fn()];
    if (what === 'a drawing') first.channel.draw(new Map([['a', box('a')]]));
    else first.channel.keep('Plan');
    closeSession(first, lost, notKept);
    serveBoards('page-1', { gone: 't1' });
    // The next board of the page comes, and the person hears of what was lost, and only of that.
    const next = (await openSession(chat, watcher, always))!;
    await next.channel.ready();
    const [codes, whys] = [lost.mock.calls.map(([code]) => code), notKept.mock.calls.flat()];
    expect({ codes, whys }).toEqual(
      what === 'a drawing'
        ? { codes: ['COLAB_THREAD_GONE'], whys: [] }
        : { codes: [], whys: ['This comment is not there any more.'] },
    );
    closeSession(next, never, never);
  },
);
