import { binary, concat, decodeText, text as bytes } from '@tmt/colab-client';
import { afterEach, expect, it, vi } from 'vite-plus/test';
import type { BlockOp } from '../src/block-model.js';
import { BLOCK_DOCUMENT_BYTES } from '../src/block-page-size.js';
import type { AppliedOp, PageContent } from '../src/page-change.js';
import { blocksOverFrame } from '../src/connection.js';
import { PageChannel, type PageLine } from '../src/page-channel.js';
import { SaveNotApplied, SaveRefused } from '../src/save.js';
import { blockWords } from '../src/block-strings.js';

const ID = '10000000-0000-4000-8000-000000000001';
const FRAME = 64 * 1024;
const MOST = 4 * 1024 * 1024 + 64 * 1024;
const page: PageContent = {
  html: '',
  meta: { title: 'Page', pageType: 'blocks' },
  blocks: {
    [ID]: { type: 'paragraph', parent: 'root', pos: 'V', props: {}, text: { s: 'one', marks: [] } },
  } as never,
};
const paste = (size: number, blocks = 10): BlockOp[] =>
  Array.from({ length: blocks }, () => ({
    op: 'insert',
    id: crypto.randomUUID(),
    type: 'paragraph',
    parent: 'root',
    after: null,
    text: 'ä word '.repeat(Math.ceil(size / blocks / 8)),
  }));
const typed = (set: string): BlockOp => ({ op: 'text', id: ID, set, base: 'one' });

interface Sent {
  type: string;
  change?: { number: number; ops: unknown };
  index?: number;
  count?: number;
  bytes?: string;
}
/** A connection that takes what the real one does: no frame over 64 KiB. */
function connect(channel: PageChannel, known: Record<string, unknown> = { changeBytes: MOST }) {
  const sent: Sent[] = [];
  let busy = 0;
  let fails = 0;
  const lost = vi.fn();
  const line: PageLine = {
    send: (type, fields) => {
      if (type === 'page-change' && fails-- > 0) throw new Error('no name');
      const frame = JSON.stringify({ type, ...fields });
      if (bytes(frame).length > FRAME) throw new Error('the frame is too large');
      sent.push(JSON.parse(frame) as Sent);
    },
    busy: () => busy-- > 0,
    shown: () => {},
    writable: () => true,
    lost,
  };
  channel.connect(line);
  const { writer } = sent.pop() as unknown as { writer: string };
  const join = (last = 0, revision = 1) =>
    channel.deliver('page-joined', {
      stored: true,
      revision,
      last,
      known: true,
      ...(channel.page ? { missed: [] } : { page }),
      ...known,
    });
  join();
  return {
    sent,
    lost,
    changes: () => sent.filter(({ type }) => type === 'page-change'),
    /** The change that the parts so far make. */
    whole() {
      const parts = sent.splice(0);
      expect(parts.map(({ index }) => index)).toEqual(parts.map((_, n) => n));
      expect(parts.every(({ count }) => count === parts.length)).toBe(true);
      return JSON.parse(decodeText(concat(...parts.map(({ bytes }) => binary(bytes!, 32768))))) as {
        number: number;
        base: number;
        ops: { edit: { body: { ops: BlockOp[] } } }[];
      };
    },
    stored: (number: number, revision: number, ops: AppliedOp[] = []) =>
      channel.deliver('page-changed', { revision, writer, number, ops }),
    slow: (times: number) => (busy = times),
    failNext: (times = 1) => (fails = times),
  };
}
afterEach(() => vi.useRealTimers());

it.each([50, 70, 120, 600, 3900])('sends a paste of %i KB as one change', async (kb) => {
  const channel = new PageChannel();
  const line = connect(channel);
  const ops = paste(kb * 1000, kb === 50 ? 10 : 200);
  expect(channel.tooLarge(ops)).toBeUndefined();
  const landed = channel.change(ops);
  const change = kb === 50 ? line.sent.splice(0)[0]!.change! : line.whole();
  expect(change).toEqual({
    number: 1,
    base: 1,
    ops: [{ edit: { kind: 'blocks', action: 'block.batch', body: { ops } } }],
  });
  line.stored(1, 2);
  await landed;
});

it('knows what a change can take once the serve told where the page is stored', () => {
  const channel = new PageChannel();
  expect(channel.told).toBe(false);
  connect(channel);
  expect(channel.told).toBe(true);
  // Known of the page, also while it waits for the next connection.
  channel.disconnect();
  expect(channel.told).toBe(true);
  const signed = new PageChannel();
  connect(signed, { stored: false, changeBytes: undefined });
  expect([signed.told, signed.page]).toEqual([true, undefined]);
});

// What names each paragraph counts too, so many of them pass 64 KiB with less text than one does.
it.each([1, 10, 70, 200])('sends %i paragraphs of any size around one frame', async (blocks) => {
  const channel = new PageChannel();
  const line = connect(channel);
  const old = new PageChannel();
  connect(old, {});
  const ways = new Set<string>();
  for (let kb = 20, number = 1; kb <= 70; kb++, number++) {
    const ops = paste(kb * 1000, blocks);
    expect(channel.tooLarge(ops)).toBeUndefined();
    const landed = channel.change(ops);
    const parts = line.sent[0]!.count !== undefined;
    const change = parts ? line.whole() : line.sent.splice(0)[0]!.change!;
    expect(change).toMatchObject({ number, ops: [{ edit: { body: { ops } } }] });
    line.stored(number, number + 1);
    await landed;
    ways.add(parts ? 'parts' : 'whole');
    // A serve that takes no parts: what one frame does not hold is refused before it is sent.
    if (parts) expect(old.tooLarge(ops)).toMatchObject({ most: 63 * 1024 });
  }
  expect(ways).toEqual(new Set(['whole', 'parts']));
});

it('sends a paste of many paragraphs with their marks, and names the count of what it cannot', async () => {
  const channel = new PageChannel();
  const line = connect(channel);
  const mark = (id: string, from: number): BlockOp => ({
    op: 'text',
    id,
    format: { from, to: from + 1, mark: 'bold', value: true },
  });
  const ops = paste(20_000, 200).flatMap((op) => [
    op,
    ...[0, 2, 4].map((at) => mark((op as { id: string }).id, at)),
  ]);
  expect(ops).toHaveLength(800);
  expect(channel.tooLarge(ops)).toBeUndefined();
  const landed = channel.change(ops);
  const change = line.sent[0]!.count ? line.whole() : line.sent[0]!.change!;
  const batches = (change.ops as { edit: { body: { ops: BlockOp[] } } }[]).map(
    ({ edit }) => edit.body.ops,
  );
  expect(batches.map(({ length }) => length)).toEqual([256, 256, 256, 32]);
  expect(batches.flat()).toEqual(ops);
  line.stored(1, 2);
  await landed;
  const many = Array.from({ length: 8193 }, () => ops[1]!);
  expect(channel.tooLarge(many)).toEqual({ size: 8193, most: 8192, count: true });
  // On a text that others may change meanwhile, each mark is a part of its own.
  const marks = Array.from({ length: 300 }, (_, at) => mark(ID, at));
  for (const [count, wanted] of [
    [256, 256],
    [300, 2],
  ] as const) {
    line.sent.splice(0);
    const sent = channel.change(marks.slice(0, count));
    expect(line.sent[0]!.change!.ops).toHaveLength(wanted);
    line.stored(line.sent[0]!.change!.number, line.sent[0]!.change!.number + 1);
    await sent;
  }
  const scope = { space: 's', page: 'p', epoch: 'e' } as Parameters<typeof blocksOverFrame>[0];
  expect(blocksOverFrame(scope, ops.slice(0, 256))).toBeUndefined();
  const over = blocksOverFrame(scope, ops.slice(0, 257))!;
  expect(over).toEqual({ size: 257, most: 256, count: true, store: true });
  expect(blockWords.blockEdit.pasteTooBig(over)).toBe(
    'Nothing was pasted. It has 257 blocks and formats and one change here can take 256. Use smaller parts. More at once needs the page store, which the owner turns on with tmt colab settings.',
  );
});

it('sends the whole change again when the connection ends in the middle', async () => {
  const channel = new PageChannel();
  const first = connect(channel);
  const ops = paste(600_000);
  vi.useFakeTimers();
  first.slow(2);
  let landed = false;
  const change = channel.change(ops).then(() => (landed = true));
  const after = channel.change([typed('two')]);
  // It waits for room before each part, and nothing overtakes it.
  expect(first.changes()).toHaveLength(0);
  await vi.advanceTimersByTimeAsync(20);
  const count = first.sent[0]!.count!;
  expect(first.changes()).toHaveLength(count);
  first.sent.splice(0);
  channel.disconnect();
  const second = connect(channel);
  expect(second.whole().ops[0]!.edit.body.ops).toEqual(ops);
  expect(landed).toBe(false);
  second.stored(1, 2);
  await change;
  // What was typed after it goes out next.
  expect(second.sent.map(({ change }) => change!.number)).toEqual([2]);
  second.stored(2, 3);
  await after;
});

it('stops sending parts to a connection that ended', async () => {
  vi.useFakeTimers();
  const channel = new PageChannel();
  const first = connect(channel);
  first.slow(1);
  const change = channel.change(paste(600_000));
  channel.disconnect();
  const second = connect(channel);
  await vi.advanceTimersByTimeAsync(50);
  expect(first.changes()).toEqual([]);
  expect(second.whole().number).toBe(1);
  second.stored(1, 2);
  await change;
});

it('refuses with the reason what a serve from before this cannot take, and goes on', async () => {
  const channel = new PageChannel();
  const line = connect(channel, {});
  const ops = paste(70_000);
  expect(channel.tooLarge(ops)).toMatchObject({ most: 63 * 1024 });
  const refused = channel.change(ops);
  const next = channel.change([typed('two')]);
  await expect(refused).rejects.toMatchObject({
    code: 'COLAB_CAPACITY',
    message: expect.stringMatching(
      /^This change was not made. It takes \d+(\.\d)? KB and one change here can take 63 KB\./,
    ),
  });
  await expect(refused).rejects.toBeInstanceOf(SaveRefused);
  expect(line.sent.map(({ change }) => change!.number)).toEqual([1]);
  line.stored(1, 2);
  await next;
  expect(line.lost).not.toHaveBeenCalled();
});

it('names a change that did not go out for any other reason, and sends the next', async () => {
  vi.useFakeTimers();
  const channel = new PageChannel();
  const line = connect(channel);
  line.failNext();
  const first = channel.change([typed('two')]);
  const next = channel.change([typed('three')]);
  await expect(first).rejects.toBeInstanceOf(SaveNotApplied);
  expect(line.sent.map(({ change }) => change!.number)).toEqual([1]);
  line.stored(1, 2);
  await next;
  // Nothing waits for an answer to it.
  await vi.advanceTimersByTimeAsync(60_000);
  expect(line.lost).not.toHaveBeenCalled();
});

it('says before a paste what the page has room for', () => {
  const channel = new PageChannel();
  connect(channel);
  expect(channel.tooLarge(paste(3_900_000, 200))).toBeUndefined();
  expect(channel.tooLarge(paste(4_190_000, 200))).toMatchObject({ page: true });
  expect(channel.tooLarge(paste(5_000_000, 200))).toMatchObject({ most: MOST });
  // What takes blocks away always goes out.
  expect(channel.tooLarge([{ op: 'delete', id: ID } as BlockOp])).toBeUndefined();
});

it('names the limit of a page of blocks as an agent reads it, in one unit (#9237)', () => {
  expect(blockWords.blockEdit.pageFull).toContain('A page holds 4 MiB,');
  expect(
    blockWords.blockEdit.pasteTooBig({
      size: 5 * 1024 * 1024,
      most: BLOCK_DOCUMENT_BYTES,
      page: true,
      store: true,
    }),
  ).toContain('It takes 5 MiB and the page has room for 4 MiB.');
});
