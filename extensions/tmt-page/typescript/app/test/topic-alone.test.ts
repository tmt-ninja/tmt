import { describe, expect, it, vi } from 'vite-plus/test';
import type { BlockOp } from '../src/block-model.js';
import { blockRecords } from '../src/block-projection.js';
import { BlockTree } from '../src/block-tree.js';
import type { BlockEntry } from '../src/blocks.js';
import { isChatThread, topicChatId } from '../src/thread-records.js';
import { mayBeTopic } from '../src/use-block-editing.js';
import type { BlockDraft } from '../src/block-drafts.js';
import { LiveDocumentFiles, type DocumentFilesOptions } from '../src/document-files.js';
import { aloneBinding, aloneBlocks, aloneView, pageOps } from '../src/topic-alone.js';
import type { BlocksGuard, PageBinding, PageView } from '../src/transport.js';

const T = 'aaaaaaaa-0000-4000-8000-000000000001';
const entry = (type: string, parent: string, pos: string, more: Partial<BlockEntry> = {}) =>
  ({ type, parent, pos, props: {}, ...more }) as BlockEntry;
const words = (s: string) => ({ text: { s, marks: [] } });
const owner = { id: 'agent', name: 'gui-claude-4' };
const PAGE: Record<string, BlockEntry> = {
  before: entry('paragraph', 'root', 'b', words('before')),
  [T]: entry('topic', 'root', 'c', { ...words('The topic'), props: { owner } }),
  one: entry('paragraph', T, 'b', words('one')),
  card: entry('card', T, 'c'),
  deep: entry('paragraph', 'card', 'b', words('deep')),
  gone: entry('paragraph', T, 'd', { ...words('gone'), deleted: 1 }),
  after: entry('paragraph', 'root', 'd', words('after')),
  lost: entry('paragraph', 'nobody', 'e', words('lost')),
  ringA: entry('card', 'ringB', 'f'),
  ringB: entry('card', 'ringA', 'g'),
};
const thread = (id: string, block?: string) => ({
  ref: { writer: 'w', id },
  threadId: id,
  anchor: block ? { block } : null,
});
const VIEW = {
  title: 'The page',
  owner: { id: 'other', name: 'other' },
  icon: 'x',
  blocks: PAGE,
  threads: [thread('chat'), thread('page', 'before'), thread('title', T), thread('in', 'deep')],
  asks: [{ writer: 'x', thread: 'in' }, { writer: 'w', thread: 'page' }, { writer: 'w' }],
} as unknown as PageView;

describe('a topic opened on its own', () => {
  it('has all that is in it as a page of its own, deleted blocks too', () => {
    const alone = aloneBlocks(PAGE, T)!;
    expect(Object.keys(alone).toSorted()).toEqual(['card', 'deep', 'gone', 'one']);
    const tree = new BlockTree(blockRecords(alone).records);
    expect(tree.children().map(({ id }) => id)).toEqual(['one', 'card']);
    expect(tree.children('card').map(({ id }) => id)).toEqual(['deep']);
  });
  it('holds no other topic, on its own and on the page', () => {
    const tree = new BlockTree(blockRecords(PAGE).records);
    expect(['before', 'one', 'deep'].map((id) => mayBeTopic(tree, id))).toEqual([
      true,
      false,
      false,
    ]);
    expect(
      mayBeTopic(new BlockTree(blockRecords(aloneBlocks(PAGE, T)!).records), 'one', true),
    ).toBe(false);
  });
  it('keeps an entry that did not change, so it is not drawn again', () => {
    const [a, b] = [aloneBlocks(PAGE, T)!, aloneBlocks({ ...PAGE }, T)!];
    for (const id of Object.keys(a)) expect(b[id]).toBe(a[id]);
    expect(PAGE.one!.parent).toBe(T);
  });
  it('is not there when the page has no such topic', () => {
    expect(aloneBlocks(PAGE, 'one')).toBeUndefined();
    expect(aloneBlocks(PAGE, 'nobody')).toBeUndefined();
    expect(aloneBlocks({ ...PAGE, [T]: { ...PAGE[T]!, deleted: 1 } }, T)).toBeUndefined();
  });
  it('has its title, its agent and the comments on it', () => {
    const view = aloneView(VIEW, T)!;
    expect([view.title, view.owner, view.icon]).toEqual(['The topic', owner, undefined]);
    expect(view.topic).toEqual({ id: T, code: 'T-AAAAAA', page: 'The page' });
    expect(view.threads!.map(({ ref }) => ref.id)).toEqual(['title', 'in']);
    expect(view.asks!.map(({ thread }) => thread)).toEqual(['in']);
    const page = { ...PAGE, [T]: { ...PAGE[T]!, props: {} } };
    expect(aloneView({ ...VIEW, blocks: page }, T)!.owner).toBe(VIEW.owner);
  });
  it('has its own Chat, and not the one of the page', () => {
    const writer = '0f1e2d3c-4b5a-4968-b777-8695a4b3c2d1';
    const own = {
      ...thread(topicChatId(writer, T), T),
      ref: { writer, id: topicChatId(writer, T) },
    };
    const page = { ...thread(writer), ref: { writer, id: writer } };
    const view = { ...VIEW, threads: [...VIEW.threads!, own, page] } as unknown as PageView;
    const chats = (threads: PageView['threads']) => threads!.filter(isChatThread);
    expect(chats(view.threads)).toEqual([page]);
    const alone = aloneView(view, T)!.threads!;
    expect(chats(alone).map(({ threadId }) => threadId)).toEqual([own.threadId]);
    expect(alone).toHaveLength(3);
    // The same object each time: a turn is drawn once.
    expect(chats(aloneView({ ...view }, T)!.threads)[0]).toBe(chats(alone)[0]);
  });
  it('puts what is on its page in the topic, and leaves every other operation the same object', () => {
    const typed: BlockOp = { op: 'text', id: 'one', set: 'One', base: 'one', overlap: 'both' };
    const ops: BlockOp[] = [
      { op: 'insert', id: 'x', type: 'paragraph', parent: 'root', after: 'one', text: '' },
      { op: 'move', id: 'deep', parent: 'root', after: null },
      { op: 'move', id: 'one', parent: 'card', after: 'deep' },
      typed,
    ];
    const sent = pageOps(ops, T);
    expect(sent.map((op) => 'parent' in op && op.parent)).toEqual([T, T, 'card', false]);
    expect(sent[2]).toBe(ops[2]);
    expect(sent[3]).toBe(typed);
  });
});

it('has the answers to its questions, whose threads name the question and no block', () => {
  const quote = { exact: 'Which?', prefix: '', suffix: '' };
  const answer = (id: string, questionId: string, deviceAuthor = true) => ({
    ...thread(id),
    anchor: quote,
    comments: [{ questionId, deviceAuthor }],
  });
  const threads = [answer('in', 'deep'), answer('out', 'before'), answer('claimed', 'deep', false)];
  const alone = aloneView({ ...VIEW, threads } as unknown as PageView, T)!;
  expect(alone.threads!.map(({ threadId }) => threadId)).toEqual(['in']);
});

describe('the binding of a topic opened on its own', () => {
  const page = () => {
    let publish: (view: PageView) => void = () => {};
    const binding = {
      secret: 'the page',
      texts: { text: () => 'exact' },
      subscribe(next: typeof publish) {
        publish = next;
        return () => {};
      },
      blocks: vi.fn(async () => ({ droppedHunks: [], seq: 1 })),
      close(this: { secret: string }) {
        return this.secret;
      },
    };
    return { binding, show: (view: PageView) => publish(view) };
  };
  it('shows the topic of each view, and says when the page has it no longer', () => {
    const { binding, show } = page();
    const [seen, gone] = [vi.fn(), vi.fn()];
    aloneBinding(binding as unknown as PageBinding, T, PAGE).subscribe(seen, gone);
    show(VIEW);
    expect(seen.mock.lastCall![0].title).toBe('The topic');
    expect(gone).not.toHaveBeenCalled();
    show({ ...VIEW, blocks: {} });
    expect(seen).toHaveBeenCalledTimes(1);
    expect(gone).toHaveBeenCalledTimes(1);
  });
  it('sends its changes to the page, a new title as the text of the topic', async () => {
    const { binding } = page();
    const alone = aloneBinding(binding as unknown as PageBinding, T, PAGE);
    await alone.blocks!([{ op: 'move', id: 'deep', parent: 'root', after: null }]);
    expect(binding.blocks.mock.lastCall).toEqual([
      [{ op: 'move', id: 'deep', parent: T, after: null }],
      undefined,
      expect.any(Function),
    ]);
    // The page asks it again before a lost change goes out once more.
    const [, , guard] = binding.blocks.mock.lastCall as unknown as [unknown, unknown, BlocksGuard];
    expect(() => guard(PAGE)).not.toThrow();
    expect(() => guard({ ...PAGE, deep: { ...PAGE.deep!, parent: 'before' } })).toThrow(
      'no longer in this topic',
    );
    const base = await alone.metadataRevision!(aloneView(VIEW, T)!, 'title');
    await alone.metadata!('page.title', { title: 'New' }, base);
    expect(binding.blocks.mock.lastCall).toEqual([
      [{ op: 'text', id: T, set: 'New', base: 'The topic', overlap: 'both' }],
    ]);
    await expect(alone.metadata!('page.icon', { icon: 'y' }, base)).rejects.toThrow();
  });
  it('knows whether its page has a block, also one that is not in the topic', () => {
    const { binding, show } = page();
    const alone = aloneBinding(binding as unknown as PageBinding, T, PAGE);
    alone.subscribe(vi.fn(), vi.fn());
    const has = () => ['after', 'one', 'gone', 'nobody'].map((id) => alone.pageHas!(id));
    expect(has()).toEqual([true, true, false, false]);
    show({ ...VIEW, blocks: { ...PAGE, after: { ...PAGE.after!, deleted: 1 } } });
    expect(has()).toEqual([false, true, false, false]);
  });
  it('sends its Chat to the Chat of the topic, over the connection the page has now', async () => {
    const createChat = vi.fn();
    const discussion = { deviceId: 'device', createChat, edit: vi.fn() };
    const source = { ...page().binding, discussion: undefined as unknown };
    const alone = aloneBinding(source as unknown as PageBinding, T, PAGE);
    expect(alone.discussion).toBeUndefined();
    source.discussion = discussion;
    await alone.discussion!.createChat('Hello');
    expect(createChat.mock.lastCall).toEqual(['Hello', undefined, undefined, T]);
    expect(alone.discussion!.deviceId).toBe('device');
    expect(alone.discussion).toBe(alone.discussion);
  });
  it('lists only what was deleted in the topic', async () => {
    const removed = [
      { id: 'gone', block: PAGE.gone },
      { id: 'x', block: entry('paragraph', 'card', 'x') },
      { id: 'lostCard', block: entry('card', T, 'y') },
      { id: 'under', block: entry('paragraph', 'lostCard', 'z') },
      { id: 'outside', block: entry('paragraph', 'root', 'z') },
      { id: 'other', block: entry('paragraph', 'nobody', 'z') },
    ];
    const binding = {
      ...page().binding,
      earlier: { texts: vi.fn(), removed: async () => removed },
    };
    const alone = aloneBinding(binding as unknown as PageBinding, T, PAGE);
    expect((await alone.earlier!.removed()).map(({ id }) => id)).toEqual([
      'gone',
      'x',
      'lostCard',
      'under',
    ]);
  });
  it('writes nothing to a block that has left the topic, however late the write comes', async () => {
    const { binding, show } = page();
    const alone = aloneBinding(binding as unknown as PageBinding, T, PAGE);
    alone.subscribe(vi.fn(), vi.fn());
    const undo: BlockOp[] = [{ op: 'delete', id: 'one' }];
    await alone.blocks!(undo);
    show({ ...VIEW, blocks: { ...PAGE, one: { ...PAGE.one!, parent: 'root' } } });
    binding.blocks.mockClear();
    const refused: BlockOp[][] = [
      undo,
      [{ op: 'text', id: 'one', set: 'x', base: 'one', overlap: 'both' }],
      [{ op: 'delete', id: 'deep' }, ...undo],
      [{ op: 'move', id: 'deep', parent: 'root', after: 'one' }],
      [{ op: 'insert', id: 'x', type: 'paragraph', parent: 'before', after: null }],
    ];
    for (const ops of refused)
      await expect(alone.blocks!(ops)).rejects.toMatchObject({ code: 'COLAB_BLOCK_NOT_FOUND' });
    expect(binding.blocks).not.toHaveBeenCalled();
    // The page may not show yet what this tab has just made, and a deleted block comes back.
    await alone.blocks!([{ op: 'text', id: 'new', set: 'x', base: '', overlap: 'both' }]);
    await alone.blocks!([{ op: 'restore', id: 'gone' }]);
    await alone.blocks!([{ op: 'move', id: 'deep', parent: 'root', after: 'card' }]);
    expect(binding.blocks).toHaveBeenCalledTimes(3);
  });
  it('puts a block with a file in the topic, and asks where it is once the file is ready', async () => {
    let ready = () => {};
    const blocks = vi.fn(async () => ({ droppedHunks: [], seq: 1 }));
    const { binding, show } = page();
    const files = new LiveDocumentFiles({
      service: { publication: () => new Promise<[]>((done) => (ready = () => done([]))) },
      source: () => '',
      publish: async () => {},
      blocks,
      page: () => ({ blocks: PAGE }),
    } as unknown as DocumentFilesOptions);
    const alone = aloneBinding({ ...binding, blocks, files } as unknown as PageBinding, T, PAGE);
    alone.subscribe(vi.fn(), vi.fn());
    expect(alone.files).toBe(alone.files);
    const image = (after: string | null): BlockOp => ({
      op: 'insert',
      id: 'x',
      type: 'image',
      parent: 'root',
      after,
    });
    const descriptor = { attachmentId: 'file' };
    const stored = [{ original: { descriptor } }] as never;
    const added = alone.files!.addToBlocks!(stored, [image('one')]);
    ready();
    await added;
    expect(blocks.mock.lastCall).toEqual([
      [{ ...image('one'), parent: T }],
      { set: [descriptor] },
      expect.any(Function),
    ]);
    // An Undo of a file's deletion, with the file still to be listed.
    await alone.files!.changeWithBlocks!([image(null)], { set: [descriptor] } as never);
    expect(blocks.mock.lastCall).toEqual([
      [{ ...image(null), parent: T }],
      { set: [descriptor] },
      expect.any(Function),
    ]);
    blocks.mockClear();
    const late = alone.files!.addToBlocks!(stored, [image('one')]);
    show({ ...VIEW, blocks: { ...PAGE, one: { ...PAGE.one!, parent: 'root' } } });
    ready();
    await expect(late).rejects.toMatchObject({ code: 'COLAB_BLOCK_NOT_FOUND' });
    await expect(
      alone.files!.changeWithBlocks!([{ op: 'delete', id: 'one' }], { remove: ['file'] }),
    ).rejects.toMatchObject({ code: 'COLAB_BLOCK_NOT_FOUND' });
    expect(blocks).not.toHaveBeenCalled();
  });
  it('offers the drafts of its own blocks, deleted ones too', async () => {
    const draft = (id: string, table?: string) =>
      ({ target: id, id, ...(table && { cell: { table, column: 'c' } }) }) as BlockDraft;
    const drafts = [
      draft('one'),
      draft('before'),
      draft('gone'),
      draft('row', 'card'),
      draft('row2', 'after'),
      draft('stored'),
      draft('elsewhere'),
    ];
    const removed = [
      { id: 'stored', block: entry('paragraph', 'card', 'x') },
      { id: 'elsewhere', block: entry('paragraph', 'root', 'x') },
    ];
    const { binding, show } = page();
    const alone = aloneBinding(
      { ...binding, earlier: { removed: async () => removed } } as unknown as PageBinding,
      T,
      PAGE,
    );
    alone.subscribe(vi.fn(), vi.fn());
    const own = async () => (await alone.topicDrafts!(drafts)).map(({ id }) => id);
    expect(await own()).toEqual(['one', 'gone', 'row', 'stored']);
    show({ ...VIEW, blocks: { ...PAGE, one: { ...PAGE.one!, parent: 'root' } } });
    expect(await own()).toEqual(['gone', 'row', 'stored']);
    // Without the list of deleted blocks it says nothing about one that is not there.
    const plain = aloneBinding(binding as unknown as PageBinding, T, PAGE);
    expect((await plain.topicDrafts!(drafts)).map(({ id }) => id)).toEqual(['one', 'gone', 'row']);
  });
  it('is the page in everything else', () => {
    const { binding } = page();
    const alone = aloneBinding(binding as unknown as PageBinding, T, PAGE);
    expect(alone.texts).toBe(binding.texts);
    expect(alone.close()).toBe('the page');
  });
});
