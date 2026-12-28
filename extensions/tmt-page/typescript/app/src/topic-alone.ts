import { type BlockOp, PAGE_PARENT } from './block-model.js';
import type { BlockDraft } from './block-drafts.js';
import type { BlockEntry } from './blocks.js';
import { SaveRefused } from './save.js';
import { text } from './strings.js';
import type { BlocksWrite, DocumentFiles } from './document-files.js';
import { threadBlock, topicOfChat, type ThreadView } from './thread-records.js';
import type { ThreadBinding } from './thread-store.js';
import { topicCode } from './topics.js';
import type { BlocksGuard, PageBinding, PageSnapshot, PageView } from './transport.js';

/** What topic `id` holds, deleted blocks too, as a page of its own (#9479): the topic is the page
 * they are on. Everything but the parent of its own blocks is the page's, the IDs first of all.
 * Nothing when the page has no such topic. */
export function aloneBlocks(
  blocks: Readonly<Record<string, BlockEntry>>,
  id: string,
): Record<string, BlockEntry> | undefined {
  const topic = Object.hasOwn(blocks, id) ? blocks[id] : undefined;
  if (topic?.type !== 'topic' || topic.deleted !== undefined) return undefined;
  const inside = isInside(id, (block) =>
    Object.hasOwn(blocks, block) ? blocks[block] : undefined,
  );
  return Object.fromEntries(
    Object.entries(blocks)
      .filter(([block]) => block !== id && inside(block))
      .map(([block, entry]) => [block, entry.parent === id ? own(entry) : entry]),
  );
}
/** Whether a block is topic `id` or in it, however deep. */
function isInside(id: string, at: (block: string) => BlockEntry | undefined) {
  const kept = new Map<string, boolean>([[id, true]]);
  const inside = (block: string): boolean => {
    const known = kept.get(block);
    if (known !== undefined) return known;
    // A parent that is not there, or a ring of parents, is not in the topic.
    kept.set(block, false);
    const parent = at(block)?.parent;
    const value = parent !== undefined && inside(parent);
    kept.set(block, value);
    return value;
  };
  return inside;
}
/** An entry on the topic's page. Kept with the page's entry: one that did not change stays the same. */
const owned = new WeakMap<BlockEntry, BlockEntry>();
function own(entry: BlockEntry): BlockEntry {
  let value = owned.get(entry);
  if (!value) owned.set(entry, (value = { ...entry, parent: PAGE_PARENT }));
  return value;
}

/** The changes of the topic's page as the page takes them: what is on it is in the topic. */
export function pageOps(ops: readonly BlockOp[], id: string): BlockOp[] {
  return ops.map((op) =>
    // Any other operation stays the same object: a typed change is known by it (`typedChanges`).
    'parent' in op && op.parent === PAGE_PARENT ? { ...op, parent: id } : op,
  );
}

/** The members of an operation that hold the ID of a block. */
const NAMES_A_BLOCK = new Set(['id', 'parent', 'after', 'through']);

/** A thread of the page's as the topic's Chat. Kept with it, so a turn is drawn once. */
const chats = new WeakMap<ThreadView, ThreadView>();
function asChat(thread: ThreadView): ThreadView {
  let chat = chats.get(thread);
  if (!chat) chats.set(thread, (chat = { ...thread, chat: true }));
  return chat;
}

/** The page's view with only topic `id`: its title, its agent, its blocks, the comments on them and
 * its Chat. */
export function aloneView(view: PageView, id: string): PageView | undefined {
  const blocks = view.blocks && aloneBlocks(view.blocks, id);
  if (!blocks) return undefined;
  const topic = view.blocks![id]!;
  const threads = view.threads
    ?.filter((thread) => {
      const block = threadBlock(thread);
      return block !== undefined && (block === id || Object.hasOwn(blocks, block));
    })
    .map((thread) => (topicOfChat(thread) === id ? asChat(thread) : thread));
  const shown = new Set(threads?.map(({ threadId }) => threadId));
  return {
    ...view,
    topic: { id, code: topicCode(view.blocks!, id), page: view.title },
    title: topic.text?.s ?? '',
    owner: (topic.props.owner as PageView['owner']) ?? view.owner,
    icon: undefined,
    template: undefined,
    team: undefined,
    work: undefined,
    priority: undefined,
    next: undefined,
    blocked: undefined,
    blocks,
    ...(threads && { threads }),
    ...(view.asks && {
      asks: view.asks.filter(({ thread }) => thread !== undefined && shown.has(thread)),
    }),
  };
}

/** The page's binding for topic `id` opened on its own: one connection and one history, so an edit
 * here is an edit of the page. When the page has the topic no longer, this view of it has failed. */
export function aloneBinding(
  binding: PageBinding,
  id: string,
  opened: PageView['blocks'],
): PageBinding {
  let blocks = opened ?? {};
  const at = (block: string) => (Object.hasOwn(blocks, block) ? blocks[block] : undefined);
  /** Every write goes through here. A block can have left the topic since the change was made, by an
   * Undo of long ago too, or while the line was cut: then nothing is written. One that the page does
   * not have is the serve's to judge: this tab may have just made it. */
  const write: BlocksWrite = async (ops, files) => {
    const sent = pageOps(ops, id);
    const guard: BlocksGuard = (page) => {
      const now = (block: string) => (Object.hasOwn(page, block) ? page[block] : undefined);
      const inside = isInside(id, now);
      for (const op of sent)
        for (const [key, name] of Object.entries(op))
          if (NAMES_A_BLOCK.has(key) && now(name as string) && !inside(name as string))
            throw new SaveRefused('COLAB_BLOCK_NOT_FOUND', text.topic.left);
    };
    guard(blocks);
    return binding.blocks!(sent, files, guard);
  };
  const removed = async () => {
    const all = (await binding.earlier?.removed()) ?? [];
    // The page store has a deleted block here only, not in the page.
    const gone = new Map(all.map(({ id: block, block: entry }) => [block, entry]));
    const inside = isInside(id, (block) => gone.get(block) ?? at(block));
    return all.filter((entry) => entry.id !== id && inside(entry.id));
  };
  const changed: Partial<PageBinding> = {
    subscribe: (publish, failed) =>
      binding.subscribe((view) => {
        blocks = view.blocks ?? {};
        const alone = aloneView(view, id);
        if (alone) publish(alone);
        else failed(new Error('This topic is no longer on its page.'));
      }, failed),
    blocksOver: binding.blocksOver && ((ops) => binding.blocksOver!(pageOps(ops, id))),
    blocks: binding.blocks && write,
    topicDrafts: async (drafts) => {
      const inside = isInside(id, at);
      const of = ({ id: block, cell }: BlockDraft) => cell?.table ?? block;
      const gone = drafts.every((draft) => at(of(draft)))
        ? []
        : (await removed().catch(() => [])).map((entry) => entry.id);
      return drafts.filter((draft) =>
        at(of(draft)) ? inside(of(draft)) : gone.includes(of(draft)),
      );
    },
    // Its title is the topic's text. The revision is the title that was read.
    metadataRevision: binding.blocks && (async (shown) => shown.title ?? ''),
    metadata:
      binding.blocks &&
      (async (action, body, base) => {
        if (action !== 'page.title') throw new Error('A topic has no such setting.');
        await binding.blocks!([
          { op: 'text', id, set: body.title as string, base, overlap: 'both' },
        ]);
      }),
    inTopic: true,
    pageHas: (block) => !!at(block) && at(block)!.deleted === undefined,
    earlier: binding.earlier && {
      texts: (block) => binding.earlier!.texts(block),
      removed,
    },
    // These are of the whole page.
    work: undefined,
    compact: undefined,
  };
  // The page may get another one while it is open; one stays the same object.
  let chat: { of: ThreadBinding; as: ThreadBinding } | undefined;
  Object.defineProperty(changed, 'discussion', {
    get() {
      const of = binding.discussion;
      if (of && chat?.of !== of)
        chat = {
          of,
          as: over(of, {
            inTopic: true,
            createChat: (body, attach) => of.createChat(body, attach, undefined, id),
          }),
        };
      return of && chat!.as;
    },
  });
  let files: { of: DocumentFiles; as: DocumentFiles } | undefined;
  Object.defineProperty(changed, 'files', {
    get() {
      const of = binding.files;
      if (of && files?.of !== of)
        files = {
          of,
          as: over(of, {
            addToBlocks: of.addToBlocks && ((stored, ops) => of.addToBlocks!(stored, ops, write)),
            changeWithBlocks:
              of.changeWithBlocks && ((ops, change) => of.changeWithBlocks!(ops, change, write)),
          }),
        };
      return of && files!.as;
    },
  });
  return over(binding, changed);
}
/** `target` with some of its members changed; every other one is its own. */
function over<T extends object>(target: T, changed: Partial<T>): T {
  return new Proxy(target, {
    get(own, key) {
      if (Object.hasOwn(changed, key)) return changed[key as keyof T];
      const value: unknown = Reflect.get(own, key, own);
      return typeof value === 'function' ? value.bind(own) : value;
    },
  });
}

/** The page as loaded, with only topic `id`: what the route of a topic opens. */
export function aloneSnapshot(page: PageSnapshot, id: string): PageSnapshot | undefined {
  const alone = aloneView(page as PageView, id);
  const { binding } = page;
  return (
    alone && {
      ...page,
      ...alone,
      ...(binding && { binding: aloneBinding(binding, id, page.blocks) }),
    }
  );
}
