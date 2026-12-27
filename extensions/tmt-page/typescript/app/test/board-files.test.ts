import { binary, encodeBinary } from '@tmt/colab-client';
import { describe, expect, it, vi } from 'vite-plus/test';
import { boardsIn } from '../src/board/boards.js';
import { BoardFiles } from '../src/board/files.js';

// The tests run without a window. What asks before leaving is counted here.
const asking = new Set<unknown>();
vi.stubGlobal('addEventListener', (_: string, ask: unknown) => asking.add(ask));
vi.stubGlobal('removeEventListener', (_: string, ask: unknown) => asking.delete(ask));

const PART = 32 * 1024;
type Frame = { file: string; index: number; count: number; bytes: string };

/** A serve that keeps pictures. It answers when asked, so that what is on its way can be counted. */
class Serve {
  readonly has = new Map<string, { kind: string; parts: Uint8Array[]; count: number }>();
  readonly asked: { type: string; frame: Frame }[] = [];
  refuse?: string;
  line = {
    send: (type: string, frame: Record<string, unknown>) =>
      void this.asked.push({ type, frame: frame as unknown as Frame }),
  };
  answer(files: BoardFiles) {
    const next = this.asked.shift();
    if (!next) return false;
    const { type, frame } = next;
    const { file } = frame;
    const there = this.has.get(file);
    if (this.refuse || (type === 'board-file-read' && !there)) {
      files.receive({
        type: 'board-file-refused',
        file,
        code: this.refuse ?? 'COLAB_STATE_MISSING',
      });
      this.refuse = undefined;
    } else if (type === 'board-file-read')
      files.receive({
        type: 'board-file',
        file,
        kind: there!.kind,
        index: frame.index,
        count: there!.count,
        bytes: encodeBinary(there!.parts[frame.index]!.slice()),
      });
    else {
      const whole = there?.parts.length === there?.count && there;
      if (!whole) {
        const kept = frame.index ? there! : { kind: 'image/webp', parts: [], count: frame.count };
        expect(frame.index).toBe(kept.parts.length);
        kept.parts.push(binary(frame.bytes, PART));
        this.has.set(file, kept);
      }
      files.receive({
        type: 'board-file-added',
        file,
        next: whole ? frame.count : frame.index + 1,
      });
    }
    return true;
  }
}
const picture = (size: number) =>
  new Blob([Uint8Array.from({ length: size }, (_, i) => i % 251)], { type: 'image/webp' });
const pump = (serve: Serve, files: BoardFiles) =>
  vi.waitFor(() => {
    if (!serve.answer(files)) throw new Error('nothing was asked');
    while (serve.answer(files));
  });
const same = async (a: Blob, b: Blob) => {
  expect(a.type).toBe(b.type);
  expect(new Uint8Array(await a.arrayBuffer())).toEqual(new Uint8Array(await b.arrayBuffer()));
};

describe('a board’s pictures', () => {
  it('go to the serve and come to another tab as they were, few parts at a time', async () => {
    const serve = new Serve();
    const ann = new BoardFiles('chat');
    ann.connect(serve.line);
    const added = ann.add(picture(10 * PART + 7));
    await vi.waitFor(() => expect(serve.asked).toHaveLength(1));
    serve.answer(ann);
    expect(serve.asked).toHaveLength(4);
    expect(asking.size).toBe(1);
    while (serve.answer(ann)) expect(serve.asked.length).toBeLessThanOrEqual(4);
    const id = await added;
    expect(asking.size).toBe(0);
    expect(id).toMatch(/^[0-9a-f]{64}$/);

    const bob = new BoardFiles('chat');
    bob.connect(serve.line);
    const read = bob.read(id);
    expect(bob.read(id)).toBe(read);
    while (serve.answer(bob));
    await same(await read, picture(10 * PART + 7));
  });

  it('start again after a lost connection', async () => {
    const serve = new Serve();
    const files = new BoardFiles('chat');
    const added = files.add(picture(6 * PART));
    files.connect(serve.line);
    await vi.waitFor(() => expect(serve.asked).toHaveLength(1));
    serve.answer(files);
    serve.answer(files);
    files.disconnect();
    serve.asked.length = 0;
    serve.has.clear();
    files.connect(serve.line);
    while (serve.answer(files));
    const id = await added;
    expect(serve.has.get(id)!.parts).toHaveLength(6);
  });

  it('are refused with a reason, and the next one goes on', async () => {
    const serve = new Serve();
    const files = new BoardFiles('chat');
    files.connect(serve.line);
    serve.refuse = 'COLAB_CAPACITY';
    const first = files.add(picture(5));
    const refused = expect(first).rejects.toMatchObject({ code: 'COLAB_CAPACITY' });
    // Each is named by its bytes first, and that can end in another order.
    await vi.waitFor(() => expect(serve.asked).toHaveLength(1));
    const second = files.add(picture(6));
    while (serve.answer(files));
    await refused;
    await pump(serve, files).catch(() => {});
    await expect(second).resolves.toMatch(/^[0-9a-f]{64}$/);
  });

  it('are not read or sent when they are too large', async () => {
    const serve = new Serve();
    const files = new BoardFiles('chat');
    files.connect(serve.line);
    const large = picture(1024 * 1024 + 1);
    const read = vi.spyOn(large, 'arrayBuffer');
    await expect(files.add(large)).rejects.toMatchObject({
      code: 'COLAB_CAPACITY',
      message: expect.stringContaining('1 MiB'),
    });
    expect(read).not.toHaveBeenCalled();
    expect(serve.asked).toHaveLength(0);
  });

  it('are stored again for an Undo if the board has dropped them', async () => {
    const serve = new Serve();
    const files = new BoardFiles('chat');
    files.connect(serve.line);
    const added = files.add(picture(3 * PART));
    await pump(serve, files);
    const id = await added;
    const known = files.keep(id);
    await pump(serve, files);
    await known;
    serve.has.clear();
    const again = files.keep(id);
    await pump(serve, files);
    await again;
    expect(serve.has.get(id)!.parts).toHaveLength(3);
  });
});

it('takes only a picture with its own structure for a board', () => {
  const file = (filename: string, together?: string) => ({ filename, together });
  const [png, json] = ['whiteboard-deadbeef.png', 'whiteboard-deadbeef.json'];
  expect(boardsIn([file(json)]).size).toBe(0);
  expect(boardsIn([file(png)]).size).toBe(0);
  const [picture, structure, other] = [file(png, 'a'), file(json, 'a'), file(json)];
  expect([...boardsIn([other, picture, structure])]).toEqual([[picture, structure]]);
  expect(boardsIn([picture, other]).size).toBe(0);
  // A sent message has the names only: one structure for each picture, and the rest are files.
  expect(boardsIn([file(png), file(json), file(json)]).size).toBe(1);
});
