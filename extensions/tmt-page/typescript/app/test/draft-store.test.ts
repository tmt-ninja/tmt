import { afterEach, beforeEach, expect, it, vi } from 'vite-plus/test';
import {
  blockDraftStore,
  ownerBlockDraftStore,
  sharedBlockDraftStore,
  type BlockDraft,
} from '../src/block-drafts.js';
import type { ComposerEdit } from '../src/components/message-composer-edit.js';
import {
  DRAFTS_PER_PAGE,
  DraftSession,
  LocalDraftStore,
  pendingMessageStore,
  persistable,
  type DraftStore,
} from '../src/draft-store.js';
import { draftKey, titleKey } from '../src/keyring.js';
import { COMMENT_BYTES } from '../src/thread-records.js';
import { listedDrafts, savedDrafts, unconfirmedDrafts } from '../src/saved-drafts.js';

const stored = new Map<string, unknown>();
const storageAccesses: string[] = [];
let unavailable = false;
let refuseOwnerWrite = false;
let beforeOwnerWrite: (() => void) | undefined;
vi.mock('../src/storage.js', () => ({
  deleteRecord: async (key: string) => void stored.delete(key),
  record: async (key: string, ...values: unknown[]) => {
    storageAccesses.push(key);
    if (unavailable) throw new Error('Storage unavailable');
    if (values.length) stored.set(key, structuredClone(values[0]));
    else return structuredClone(stored.get(key));
  },
  readAdmittedRecord: async (key: string, check: () => void) => {
    check();
    storageAccesses.push(key);
    return structuredClone(stored.get(key));
  },
  recordKeys: async (
    prefix: string,
    after: string | undefined,
    limit: number,
    check: () => void,
  ) => {
    check();
    storageAccesses.push(`list:${prefix}`);
    return [...stored.keys()]
      .filter((key) => key.startsWith(prefix) && (!after || key > after))
      .sort()
      .slice(0, limit);
  },
  writeAdmittedRecord: async (key: string, value: unknown, check: () => void, replace?: string) => {
    if (key.startsWith('owner-block-drafts:')) beforeOwnerWrite?.();
    check();
    storageAccesses.push(key);
    if (refuseOwnerWrite && key.startsWith('owner-block-drafts:')) throw new Error('Aborted write');
    stored.set(key, structuredClone(value));
    if (replace) stored.delete(replace);
  },
}));
beforeEach(() => {
  stored.clear();
  storageAccesses.length = 0;
  unavailable = false;
  refuseOwnerWrite = false;
  beforeOwnerWrite = undefined;
  vi.stubGlobal('navigator', {
    locks: { request: async (_name: string, action: () => unknown) => action() },
  });
});
afterEach(() => vi.useRealTimers());

const RECORD = 'drafts:space:device:page';
const store = (space = 'space', device = 'device') => new LocalDraftStore(space, device);
const edit = (value: string, extra: Partial<ComposerEdit> = {}): ComposerEdit => ({
  value,
  ...extra,
});

const proven = () => {};
const none = () => false;
/** An earlier pairing of this browser and a new one, both the owner's, on one page. */
const paired = async (
  kept: Record<string, ComposerEdit>,
  now: Record<string, ComposerEdit> = {},
) => {
  const old = store('space', 'old');
  await old.adopt('page', proven, none); // proven to be the owner's while it was paired
  await old.apply('page', new Map(Object.entries(kept)));
  const next = store('space', 'new');
  if (Object.keys(now).length) await next.apply('page', new Map(Object.entries(now)));
  return next;
};
const values = (drafts?: ReadonlyMap<string, ComposerEdit>) =>
  Object.fromEntries([...(drafts ?? [])].map(([target, { value }]) => [target, value]));

it('moves the unsent messages of an earlier pairing to the new one, once (#8014)', async () => {
  const next = await paired({ chat: edit('Hello'), 'w:1': edit('A reply') });
  expect(values(await next.adopt('page', proven, none))).toEqual({
    chat: 'Hello',
    'w:1': 'A reply',
  });
  expect(values(await next.load('page'))).toEqual({ chat: 'Hello', 'w:1': 'A reply' });
  expect(stored.has('drafts:space:old:page')).toBe(false);
  await next.apply('page', new Map([['chat', null]]));
  expect((await next.adopt('page', proven, none)).size).toBe(0);
  expect(values(await next.load('page'))).toEqual({ 'w:1': 'A reply' });
});

it('leaves an earlier message where it is while newer words have its place (#8014)', async () => {
  const next = await paired({ chat: edit('Old'), 'w:1': edit('Old reply') }, { chat: edit('New') });
  const adopted = await next.adopt('page', proven, (target) => target === 'w:1');
  expect(adopted.size).toBe(0);
  expect(values(await next.load('page'))).toEqual({ chat: 'New' });
  expect(values(await store('space', 'old').load('page'))).toEqual({
    chat: 'Old',
    'w:1': 'Old reply',
  });
});

it('adopts nothing without the proven owner, from another space or from another page (#8014)', async () => {
  const next = await paired({ chat: edit('Hello') });
  await expect(
    next.adopt(
      'page',
      () => {
        throw new Error('ended');
      },
      none,
    ),
  ).rejects.toThrow('ended');
  expect((await next.adopt('other', proven, none)).size).toBe(0);
  expect((await store('elsewhere', 'new').adopt('page', proven, none)).size).toBe(0);
  expect(values(await store('space', 'old').load('page'))).toEqual({ chat: 'Hello' });
});

it('keeps the text when the move stops after the copy, and when the owner is no longer proven (#8014)', async () => {
  const next = await paired({ chat: edit('Hello') });
  let ended = false;
  const check = () => {
    if (ended) throw new Error('ended');
  };
  // The first look at `taken` is before the copy, the second one after it.
  let looks = 0;
  await expect(next.adopt('page', check, () => ((ended = ++looks > 1), false))).rejects.toThrow();
  expect(values(await next.load('page'))).toEqual({ chat: 'Hello' });
  expect(values(await store('space', 'old').load('page'))).toEqual({ chat: 'Hello' });
  expect(values(await next.adopt('page', proven, none))).toEqual({ chat: 'Hello' });
  expect(stored.has('drafts:space:old:page')).toBe(false);
});

it("never pushes out this pairing's own drafts for earlier ones (#8014)", async () => {
  const many = (name: string, count: number) =>
    Object.fromEntries(Array.from({ length: count }, (_, n) => [`${name}:${n}`, edit(name)]));
  const next = await paired(many('old', 5), many('own', DRAFTS_PER_PAGE - 2));
  const adopted = await next.adopt('page', proven, none);
  expect([...adopted.keys()].sort()).toEqual(['old:3', 'old:4']);
  expect((await next.load('page'))!.size).toBe(DRAFTS_PER_PAGE);
  expect([...(await store('space', 'old').load('page'))!.keys()]).toEqual([
    'old:0',
    'old:1',
    'old:2',
  ]);
});

it('never offers what a pairing left that was not proven to be the owner (#8014)', async () => {
  const visitor = store('space', 'visitor');
  await visitor.apply('page', new Map([['chat', edit('Not yours')]]));
  const next = await paired({ 'w:1': edit('Mine') });
  expect(values(await next.adopt('page', proven, none))).toEqual({ 'w:1': 'Mine' });
  expect(values(await next.load('page'))).toEqual({ 'w:1': 'Mine' });
  expect(values(await visitor.load('page'))).toEqual({ chat: 'Not yours' });
});

it('brings a mention back as it was, never as another agent (#8014)', async () => {
  const mentions = [{ key: { machine: 'm1', agent: 'a1' }, range: { start: 0, end: 4 } }];
  const next = await paired({ chat: edit('@Ann hello', { mentions, edited: true }) });
  await next.adopt('page', proven, none);
  expect((await next.load('page'))!.get('chat')).toEqual({
    value: '@Ann hello',
    mentions,
    edited: true,
  });
});

it('looks for nothing in a pairing that is not the proven owner (#8014)', async () => {
  const session = new DraftSession(await paired({ chat: edit('Hello') }), 'page', () => {});
  storageAccesses.length = 0;
  expect(await session.adopt(() => undefined, none)).toBeUndefined();
  expect(storageAccesses).toEqual([]);
  // A connection that is replaced halfway proves nothing any more.
  await expect(session.adopt(() => ({}), none)).rejects.toThrow('admission ended');
  expect(await session.load()).toEqual(new Map());
  const owner = {};
  expect(values(await session.adopt(() => owner, none))).toEqual({ chat: 'Hello' });
});

it('passes over an earlier record that cannot be opened and takes the next one (#8014)', async () => {
  await store('space', 'lost').adopt('page', proven, none);
  const next = await paired({ chat: edit('Hello') });
  stored.set('drafts:space:lost:page', { nonce: 'x', bytes: 'y' });
  expect(values(await next.adopt('page', proven, none))).toEqual({ chat: 'Hello' });
  expect(stored.has('drafts:space:lost:page')).toBe(true);
});

const block = (value = 'Kept typing', target = 'target'): BlockDraft => ({
  id: 'block',
  target,
  generation: `g-${target}`,
  base: 'Before',
  value,
});
const ownerKey = 'owner-block-draft-key:space:root';
const ownerRecord = 'owner-block-drafts:space:root:page';
const legacyRecord = 'block-drafts:space:old:page';

it('recovers owner drafts after a new pairing and clears only the offered generation', async () => {
  const draft = block();
  const first = ownerBlockDraftStore('space', 'old', () => firstAdmission);
  const firstAdmission = { root: 'root', session: {} };
  expect(await first.save('page', draft)).toBe(true);
  expect(stored.has(legacyRecord)).toBe(false);
  expect(JSON.stringify(stored.get(ownerRecord))).not.toContain(draft.value);
  expect((stored.get(ownerKey) as { key: CryptoKey }).key.extractable).toBe(false);
  const nextAdmission = { root: 'root', session: {} };
  const next = ownerBlockDraftStore('space', 'new', () => nextAdmission);
  expect(await next.load('page')).toEqual([draft]);
  expect(await next.clear('page', { ...draft, generation: 'older' })).toBe(true);
  expect(await next.load('page')).toEqual([draft]);
  expect(await next.clear('page', draft)).toBe(true);
  expect(await next.load('page')).toEqual([]);
});

it('leaves legacy ciphertext after an interrupted write and resumes migration without duplicate offers', async () => {
  const draft = block('');
  expect(await blockDraftStore('space', 'old').save('page', draft)).toBe(true);
  const original = stored.get(legacyRecord);
  const admitted = { root: 'root', session: {} };
  const recover = ownerBlockDraftStore('space', 'new', () => admitted);
  refuseOwnerWrite = true;
  await expect(recover.load('page')).rejects.toThrow('Aborted write');
  expect(stored.get(legacyRecord)).toEqual(original);
  expect(stored.has(ownerRecord)).toBe(false);
  refuseOwnerWrite = false;
  expect(await recover.load('page')).toEqual([draft]);
  expect(stored.has(legacyRecord)).toBe(false);
  expect(await recover.clear('page', draft)).toBe(true);
  expect(await recover.load('page')).toEqual([]);
});

it('resumes a bounded migration across later page opens and preserves records with a missing key', async () => {
  const drafts = Array.from({ length: 9 }, (_, index) => block('Kept typing', `target-${index}`));
  for (const [index, draft] of drafts.entries())
    expect(await blockDraftStore('space', `old-${index}`).save('page', draft)).toBe(true);
  expect(await blockDraftStore('space', 'old').save('another-page', block())).toBe(true);
  expect(await blockDraftStore('space', 'lost').save('page', block('Unavailable'))).toBe(true);
  stored.delete('draft-key:lost');
  const lost = stored.get('block-drafts:space:lost:page');
  const admitted = { root: 'root', session: {} };
  const recovery = ownerBlockDraftStore('space', 'new', () => admitted);
  const initial = await recovery.recover!('page');
  expect(initial).toEqual({
    drafts: drafts.slice(0, 7),
    issues: [{ id: expect.any(String), reason: 'key' }],
  });
  await recovery.markRecoveryIssuesSeen!('page', initial.issues);
  expect(await recovery.recover!('page')).toEqual({ drafts, issues: [] });
  expect(await recovery.recover!('page')).toEqual({ drafts, issues: [] });
  expect(stored.get('block-drafts:space:lost:page')).toEqual(lost);
  expect(stored.has('block-drafts:space:old:another-page')).toBe(true);
});

it('closes owner recovery on lost admission and keeps other spaces and owners separate', async () => {
  const admitted = { root: 'root', session: {} };
  let session: typeof admitted | undefined = admitted;
  const recovery = ownerBlockDraftStore('space', 'device', () => session);
  expect(await recovery.save('page', block())).toBe(true);
  expect(await recovery.load('page')).toEqual([block()]);
  expect(recovery.recoveryOwner?.()).toBe(admitted.root);
  const sealedBytes = () => Buffer.from(JSON.stringify(stored.get(ownerRecord)), 'utf8');
  const before = sealedBytes();
  const keyRecord = stored.get(ownerKey);
  const beforeDenied = storageAccesses.length;
  session = undefined;
  expect(recovery.recoveryOwner?.()).toBe(admitted.root);
  expect(recovery.ownerDraftSession?.()).toBeUndefined();
  expect(await recovery.recover!('page')).toEqual({ drafts: [], issues: [] });
  expect(await recovery.clear('page', block())).toBe(true);
  expect(storageAccesses.slice(beforeDenied)).toEqual([
    'block-drafts:space:device:page',
    'block-drafts:space:device:page',
  ]);
  expect(sealedBytes()).toEqual(before);
  expect(stored.get(ownerKey)).toBe(keyRecord);
  session = { root: 'different', session: {} };
  expect(await recovery.load('page')).toEqual([]);
  const other = ownerBlockDraftStore('other-space', 'device', () => admitted);
  expect(await other.load('page')).toEqual([]);
  expect(sealedBytes()).toEqual(before);
  session = { root: 'root', session: {} };
  expect(await recovery.load('page')).toEqual([block()]);
});

it.each([
  { reason: 'count', count: 32, body: 'typing' },
  { reason: 'bytes', count: 24, body: 'x'.repeat(65_000) },
])('reports the $reason limit and retains the legacy record', async ({ reason, count, body }) => {
  const legacy = blockDraftStore('space', 'old');
  const prior = block('Older text');
  expect(await legacy.save('page', { ...prior, base: body, value: body })).toBe(true);
  const kept = structuredClone(stored.get(legacyRecord));
  const owner = { root: 'root', session: {} };
  const store = ownerBlockDraftStore('space', 'new', () => owner);
  const drafts = Array.from({ length: count }, (_, i) => ({
    ...block(body, `owner-${i}`),
    base: body,
  }));
  for (const draft of drafts) expect(await store.save('page', draft)).toBe(true);
  expect(await store.recover!('page')).toEqual({
    drafts,
    issues: [{ id: expect.any(String), reason }],
  });
  expect(stored.get(legacyRecord)).toEqual(kept);
  expect(await store.clear('page', drafts[0]!)).toBe(true);
  expect((await store.recover!('page')).drafts).toHaveLength(count);
  expect(stored.has(legacyRecord)).toBe(false);
});

it('admits a newer device draft after reconnect without reoffering the earlier owner draft', async () => {
  let admitted: { root: string; session: object } | undefined = { root: 'root', session: {} };
  const recovery = ownerBlockDraftStore('space', 'old', () => admitted);
  const first = block();
  const newer = { ...first, generation: 'after-reconnect', value: 'Newer typing while away' };
  expect(await recovery.save('page', first)).toBe(true);
  admitted = undefined;
  expect(await recovery.save('page', newer)).toBe(true);
  expect(await recovery.load('page')).toEqual([newer]);
  admitted = { root: 'root', session: {} };
  expect(await recovery.load('page')).toEqual([newer]);
  expect(stored.has(legacyRecord)).toBe(false);
  const next = ownerBlockDraftStore('space', 'new', () => admitted);
  expect(await next.load('page')).toEqual([newer]);
});

it('checks the stored owner root on every unlock and leaves the drafts intact on mismatch', async () => {
  const admitted = { root: 'root', session: {} };
  const recovery = ownerBlockDraftStore('space', 'new', () => admitted);
  expect(await recovery.save('page', block())).toBe(true);
  expect(await recovery.load('page')).toEqual([block()]);
  stored.set(ownerKey, { ...(stored.get(ownerKey) as object), root: 'different' });
  expect(await blockDraftStore('space', 'old').save('page', block())).toBe(true);
  const before = structuredClone(stored);
  await expect(recovery.load('page')).rejects.toThrow('Block draft owner mismatch');
  expect(await recovery.clear('page', block())).toBe(false);
  expect(stored).toEqual(before);
});

it('does not complete a migration under an owner session that was replaced mid-write', async () => {
  const legacy = blockDraftStore('space', 'old');
  expect(await legacy.save('page', block())).toBe(true);
  const original = stored.get(legacyRecord);
  let admitted = { root: 'root', session: {} };
  const recovery = ownerBlockDraftStore('space', 'new', () => admitted);
  beforeOwnerWrite = () => {
    admitted = { root: 'root', session: {} };
    beforeOwnerWrite = undefined;
  };
  await expect(recovery.load('page')).rejects.toThrow('Owner block draft admission ended');
  expect(stored.get(legacyRecord)).toEqual(original);
  expect(stored.has(ownerRecord)).toBe(false);
  expect(await recovery.load('page')).toEqual([block()]);
});

it('keeps interrupted message text encrypted until its own recovery entry is cleared', async () => {
  const pending = pendingMessageStore(store(), 'page');
  const chat = await pending.retain('chat', edit('Chat recovery', { edited: true }));
  const quote = { exact: 'Private destination quote', prefix: '', suffix: '' };
  const comment = await pending.retain(
    'comment',
    edit('Comment recovery', { edited: true }),
    quote,
  );
  expect(chat).toMatch(/^unconfirmed:chat:/);
  expect(comment).toMatch(/^unconfirmed:comment:[a-f0-9-]{36}$/);
  expect(JSON.stringify(stored.get(RECORD))).not.toContain(quote.exact);
  expect(JSON.stringify(stored.get(RECORD))).not.toContain('recovery');
  expect((await store().load('page'))?.get(chat!)).toEqual(edit('Chat recovery', { edited: true }));
  await pending.clear(chat!);
  const restored = await store().load('page');
  expect(restored?.has(chat!)).toBe(false);
  expect(restored?.get(comment!)).toEqual({
    ...edit('Comment recovery', { edited: true }),
    destination: quote,
  });
  unavailable = true;
  expect(await pending.retain('chat', edit('Must not send'))).toBeUndefined();
});

it('a stored message leaves its box and keeps its copy until its agents were asked (#9803)', async () => {
  const pending = pendingMessageStore(store(), 'page');
  const words = edit('Ask both', { edited: true });
  await store().apply('page', new Map([['chat', words]]));
  const key = (await pending.retain('chat', words))!;
  await pending.stored(key);
  const kept = (await store().load('page'))!;
  expect(kept.has('chat')).toBe(false);
  expect(kept.get(key)).toEqual(words);
  // The same words typed again meanwhile are a draft of their own.
  await store().apply('page', new Map([['chat', words]]));
  await pending.clear(key);
  const after = (await store().load('page'))!;
  expect(after.has(key)).toBe(false);
  expect(after.get('chat')).toEqual(words);
});

it('says which files a cut upload lost, and nothing of them once they are stored (#9337)', async () => {
  const words = edit('Our photo', { edited: true });
  const pending = pendingMessageStore(store(), 'page');
  const listed = async () => unconfirmedDrafts((await store().load('page'))!, 'chat');
  const cut = (await pending.retain('chat', words, undefined, 'photo'))!;
  // This tab still uploads: nothing is said. A tab that comes later finds the copy.
  expect(await listed()).toEqual([]);
  pending.settle(cut);
  expect(await listed()).toEqual([
    { key: cut, text: 'Our photo', unconfirmed: true, files: 'photo' },
  ]);
  pending.resume(cut);
  const next = await pending.uploaded(cut);
  expect(next).not.toBe(cut);
  pending.settle(next);
  expect(await listed()).toEqual([{ key: next, text: 'Our photo', unconfirmed: true }]);
  // Asked again, or for a message without files, it stays what it is.
  expect(await pending.uploaded(next)).toBe(next);
  await pending.clear(next);
  expect((await store().load('page'))?.size).toBe(0);
});

it('never calls a message not sent when the store refused to note that its files are stored (#9342)', async () => {
  const marks = new Map<string, string>();
  vi.stubGlobal('localStorage', {
    getItem: (name: string) => marks.get(name) ?? null,
    setItem: (name: string, value: string) => void marks.set(name, value),
    removeItem: (name: string) => void marks.delete(name),
  });
  const kept = store();
  let refuse = false;
  const pending = pendingMessageStore(
    {
      load: (page) => kept.load(page),
      apply: async (page, changes) => (refuse ? false : kept.apply(page, changes)),
    },
    'page',
  );
  const listed = async () => unconfirmedDrafts((await kept.load('page'))!, 'chat');
  const key = (await pending.retain(
    'chat',
    edit('Our photo', { edited: true }),
    undefined,
    'photo',
  ))!;
  refuse = true;
  expect(await pending.uploaded(key)).toBe(key);
  pending.settle(key);
  expect(await listed()).toEqual([{ key, text: 'Our photo', unconfirmed: true }]);
  refuse = false;
  await pending.clear(key);
  expect(await listed()).toEqual([]);
  expect(marks.size).toBe(0);
  vi.unstubAllGlobals();
});

it('the same answer sent again stands for its earlier copies, and for no other (#9419)', async () => {
  const pending = pendingMessageStore(store(), 'page');
  const place = { exact: 'Which title?', prefix: '', suffix: '' };
  const kept = async (value: string, exact = place.exact) => {
    const key = (await pending.retain('comment', edit(value, { edited: true }), {
      ...place,
      exact,
    }))!;
    pending.settle(key);
    return key;
  };
  const earlier = await kept('Yes');
  const others = [await kept('No'), await kept('Yes', 'Which subtitle?')];
  const again = await kept('Yes');
  await pending.replaces(again);
  const keys = [...(await store().load('page'))!.keys()];
  expect(keys).not.toContain(earlier);
  expect(keys.sort()).toEqual([...others, again].sort());
});

it('refuses a new interrupted message instead of evicting earlier unconfirmed sends', async () => {
  const pending = pendingMessageStore(store(), 'page');
  const keys: string[] = [];
  for (let i = 0; i < DRAFTS_PER_PAGE; i++) {
    const key = await pending.retain('chat', edit(`Message ${i}`, { edited: true }));
    expect(key).toBeDefined();
    keys.push(key!);
  }
  expect(await pending.retain('chat', edit('Overflow', { edited: true }))).toBeUndefined();
  expect(await store().apply('page', new Map([['chat', edit('A new draft')]]))).toBe(false);
  const restored = await store().load('page');
  expect(restored?.size).toBe(DRAFTS_PER_PAGE);
  for (const key of keys) expect(restored?.has(key)).toBe(true);
});

it('shows recovered chat and comment sends in their own surfaces without treating them as ordinary drafts', () => {
  const drafts = new Map([
    ['unconfirmed:chat:one', edit('A chat', { edited: true })],
    ['unconfirmed:comment:two', edit('A comment', { edited: true })],
    ['chat', edit('Current draft', { edited: true })],
  ]);
  expect(unconfirmedDrafts(drafts, 'chat')).toEqual([
    { key: 'unconfirmed:chat:one', text: 'A chat', unconfirmed: true },
  ]);
  expect(unconfirmedDrafts(drafts, 'comment')).toEqual([
    { key: 'unconfirmed:comment:two', text: 'A comment', unconfirmed: true },
  ]);
  expect(savedDrafts(drafts, [])).toEqual([]);
});

it('no kept draft is listed under a composer; each returns to the list once it is closed', () => {
  const quote = JSON.stringify({ exact: 'Selected quote', prefix: '', suffix: '' });
  const other = JSON.stringify({ exact: 'Another quote', prefix: '', suffix: '' });
  const drafts = new Map([
    [quote, { value: 'Being typed', edited: true }],
    [other, { value: 'Kept earlier', edited: true }],
    ['unconfirmed:comment:two', { value: 'Interrupted', edited: true }],
  ]);
  const interrupted = { key: 'unconfirmed:comment:two', text: 'Interrupted', unconfirmed: true };
  // A composer in view: neither its own draft nor another selection's sits under it.
  expect(listedDrafts(drafts, [], true)).toEqual([interrupted]);
  expect(drafts.get(quote)?.value).toBe('Being typed');
  expect(listedDrafts(drafts, [], false)).toEqual([
    { key: quote, quote: 'Selected quote', text: 'Being typed' },
    { key: other, quote: 'Another quote', text: 'Kept earlier' },
    interrupted,
  ]);
});

it('encrypts drafts with a key kept apart from title hints and restores exact bytes', async () => {
  const body = 'Line one\nLine 🐈 <script>two</script>';
  const mention = {
    key: { machine: 'machine-1', agent: 'agent-1' },
    range: { start: 0, end: 6 },
  };
  expect(
    await store().apply('page', new Map([['{"exact":"q"}', edit(body, { mentions: [mention] })]])),
  ).toBe(true);
  const sealed = stored.get(RECORD);
  expect(sealed).toEqual({ nonce: expect.any(String), ciphertext: expect.any(String) });
  expect(JSON.stringify(sealed)).not.toContain('Line');
  const loaded = await store().load('page');
  expect(loaded?.get('{"exact":"q"}')).toEqual(edit(body, { mentions: [mention] }));
  // Separate purposes keep separate non-extractable key records.
  const draft = await draftKey('device');
  expect(draft.extractable).toBe(false);
  expect(stored.has('draft-key:device')).toBe(true);
  expect(stored.has('title-key:device')).toBe(false);
  await titleKey('device');
  expect(stored.get('title-key:device')).not.toBe(stored.get('draft-key:device'));
});

it('binds a record to space, device and page even if it is copied', async () => {
  await store().apply('page', new Map([['chat', edit('Scoped')]]));
  const value = stored.get(RECORD);
  stored.set('draft-key:other', structuredClone(stored.get('draft-key:device')));
  for (const [space, device, page] of [
    ['other', 'device', 'page'],
    ['space', 'other', 'page'],
    ['space', 'device', 'other'],
  ]) {
    stored.set(`drafts:${space}:${device}:${page}`, structuredClone(value));
    expect((await store(space, device).load(page))?.size).toBe(0);
  }
  expect((await store().load('page'))?.get('chat')).toEqual(edit('Scoped'));
});

it('ignores malformed, tampered or future-version records and replaces them on the next write', async () => {
  await store().apply('page', new Map([['chat', edit('Good')]]));
  const good = stored.get(RECORD) as { nonce: string; ciphertext: string };
  for (const bad of [
    null,
    7,
    { ...good, extra: true },
    { ...good, nonce: 'AA' },
    { ...good, ciphertext: 'AAAA' },
  ]) {
    stored.set(RECORD, bad);
    expect((await store().load('page'))?.size).toBe(0);
  }
  stored.set(RECORD, good);
  expect((await store().load('page'))?.get('chat')).toEqual(edit('Good'));
  // A readable record with a wrong version or entry shape is not partly trusted.
  const key = await draftKey('device');
  const { seal } = await import('../src/local-seal.js');
  const scope = ['tmt-colab-drafts-v1', 'space', 'device', 'page'];
  const plain = (value: unknown) => new TextEncoder().encode(JSON.stringify(value));
  for (const value of [
    { v: 2, drafts: [] },
    { v: 1, drafts: [{ target: 'a', edit: { value: 1 } }] },
    { v: 1, drafts: [{ target: 'a', edit: { value: 'x', extra: 1 } }] },
    {
      v: 1,
      drafts: [
        {
          target: 'a',
          edit: {
            value: 'x',
            mentions: [{ key: { machine: 'm', agent: 'a' }, range: { start: 0, end: 9 } }],
          },
        },
      ],
    },
    {
      v: 1,
      drafts: [
        { target: 'a', edit: { value: 'x' } },
        { target: 'a', edit: { value: 'y' } },
      ],
    },
    {
      v: 1,
      drafts: Array.from({ length: DRAFTS_PER_PAGE + 1 }, (_, i) => ({
        target: `t${i}`,
        edit: { value: 'x' },
      })),
    },
  ]) {
    stored.set(RECORD, await seal(key, scope, plain(value)));
    expect((await store().load('page'))?.size).toBe(0);
  }
  expect(await store().apply('page', new Map([['chat', edit('Fresh')]]))).toBe(true);
  expect([...(await store().load('page'))!.keys()]).toEqual(['chat']);
});

it('reports unavailable storage honestly and keeps the last good record', async () => {
  await store().apply('page', new Map([['chat', edit('Kept')]]));
  unavailable = true;
  expect(await store().load('page')).toBeUndefined();
  expect(await store().apply('page', new Map([['chat', edit('Lost')]]))).toBe(false);
  unavailable = false;
  expect((await store().load('page'))?.get('chat')).toEqual(edit('Kept'));
});

it('bounds drafts per page and keeps the newest', async () => {
  const many = new Map<string, ComposerEdit | null>();
  for (let i = 0; i < DRAFTS_PER_PAGE + 3; i++) many.set(`t${i}`, edit(`draft ${i}`));
  expect(await store().apply('page', many)).toBe(true);
  const loaded = await store().load('page');
  expect(loaded?.size).toBe(DRAFTS_PER_PAGE);
  expect(loaded?.has('t0')).toBe(false);
  expect(loaded?.has(`t${DRAFTS_PER_PAGE + 2}`)).toBe(true);
  // Updating an old draft makes it the newest, so a later overflow drops another one.
  await store().apply('page', new Map([['t3', edit('updated')]]));
  await store().apply('page', new Map([['new', edit('new')]]));
  const after = await store().load('page');
  expect(after?.get('t3')?.value).toBe('updated');
  expect(after?.has('t4')).toBe(false);
  await store().apply('page', new Map([['t3', null]]));
  expect((await store().load('page'))?.has('t3')).toBe(false);
});

it('refuses an oversized or malformed draft without touching stored ones', async () => {
  await store().apply('page', new Map([['chat', edit('Safe')]]));
  const before = structuredClone(stored.get(RECORD));
  expect(await store().apply('page', new Map([['big', edit('x'.repeat(COMMENT_BYTES + 1))]]))).toBe(
    false,
  );
  expect(
    await store().apply(
      'page',
      new Map([
        [
          'm',
          edit('abc', {
            mentions: [{ key: { machine: 'm', agent: 'a' }, range: { start: 2, end: 9 } }],
          }),
        ],
      ]),
    ),
  ).toBe(false);
  expect(stored.get(RECORD)).toEqual(before);
});

it('persists only deliberate nonblank drafts', () => {
  expect(persistable(edit(''))).toBe(false);
  expect(persistable(edit('  \n'))).toBe(false);
  expect(persistable(edit('@Agent ', { edited: false }))).toBe(false);
  expect(persistable(edit('@Agent hi', { edited: true }))).toBe(true);
  expect(persistable(edit('plain'))).toBe(true);
});

it('coalesces writes, skips clearing what was never saved, and retries after a failure', async () => {
  vi.useFakeTimers();
  const apply = vi.fn(
    async (_page: string, _changes: ReadonlyMap<string, ComposerEdit | null>) => true,
  );
  const failed = vi.fn();
  const session = new DraftSession({ load: async () => new Map(), apply }, 'page', failed);
  session.set('a', edit('one'));
  session.set('a', edit('two'));
  session.set('never-saved', edit('  '));
  expect(apply).not.toHaveBeenCalled();
  await vi.advanceTimersByTimeAsync(500);
  expect(apply).toHaveBeenCalledTimes(1);
  expect([...apply.mock.calls[0][1]]).toEqual([['a', edit('two')]]);
  expect(failed).toHaveBeenLastCalledWith(false);

  apply.mockResolvedValueOnce(false);
  session.set('a', null);
  await vi.advanceTimersByTimeAsync(500);
  expect(failed).toHaveBeenLastCalledWith(true);
  session.set('b', edit('newer'));
  await session.flush();
  expect(failed).toHaveBeenLastCalledWith(false);
  // The failed removal is retried together with the newer change.
  expect([...apply.mock.calls.at(-1)![1]].sort()).toEqual([
    ['a', null],
    ['b', edit('newer')],
  ]);
  await session.close();
  session.set('c', edit('after close'));
  await vi.advanceTimersByTimeAsync(500);
  expect(apply.mock.calls.flatMap((call) => [...call[1].keys()])).not.toContain('c');
});

it('clears sent Chat drafts before the next typing delay and a quick reload (#8508)', async () => {
  vi.useFakeTimers();
  const drafts = new Map<string, ComposerEdit>();
  const session = new DraftSession(
    {
      load: async () => drafts,
      async apply(_page, changes) {
        for (const [key, value] of changes) {
          if (value) drafts.set(key, value);
          else drafts.delete(key);
        }
        return true;
      },
    },
    'page',
    () => {},
  );
  session.set('chat', edit('First note'));
  await vi.advanceTimersByTimeAsync(500);
  expect(drafts.get('chat')).toEqual(edit('First note'));
  session.set('chat', edit(''));
  await vi.advanceTimersByTimeAsync(0);
  expect(drafts.has('chat')).toBe(false);
  session.set('chat', edit('Second note'));
  session.set('chat', edit(''));
  await vi.advanceTimersByTimeAsync(0);
  expect(drafts.has('chat')).toBe(false);
  await session.close();
});

it('learns what is already stored so clearing it is written', async () => {
  vi.useFakeTimers();
  const apply = vi.fn(async () => true);
  const session = new DraftSession(
    { load: async () => new Map([['old', edit('stored')]]), apply },
    'page',
    () => {},
  );
  await session.load();
  session.set('old', edit(''));
  await session.flush();
  expect(apply).toHaveBeenCalledTimes(1);
});

it('persists v1 mention bytes without creator provenance and restores them as manual', async () => {
  const draft: ComposerEdit = {
    value: '@agent text',
    edited: true,
    mentions: [
      {
        key: { machine: 'machine', agent: 'agent' },
        range: { start: 0, end: 6 },
        defaultCreator: true,
      },
    ],
  };
  expect(await store().apply('page', new Map([['chat', draft]]))).toBe(true);
  expect((await store().load('page'))?.get('chat')).toEqual({
    ...draft,
    mentions: [
      {
        key: { machine: 'machine', agent: 'agent' },
        range: { start: 0, end: 6 },
      },
    ],
  });
  const { open } = await import('../src/local-seal.js');
  const bytes = await open(
    await draftKey('device'),
    ['tmt-colab-drafts-v1', 'space', 'device', 'page'],
    stored.get(RECORD) as { nonce: string; ciphertext: string },
    3 * 1024 * 1024,
  );
  expect(JSON.parse(new TextDecoder().decode(bytes))).toEqual({
    v: 1,
    drafts: [
      {
        target: 'chat',
        edit: {
          value: '@agent text',
          edited: true,
          mentions: [{ key: { machine: 'machine', agent: 'agent' }, range: { start: 0, end: 6 } }],
        },
      },
    ],
  });
  expect(draft.mentions?.[0].defaultCreator).toBe(true);
});

it('keeps an edited pending creator reference without losing an existing v1 paired draft', async () => {
  const { seal } = await import('../src/local-seal.js');
  const previous = {
    value: '@old Kept',
    edited: true,
    mentions: [
      { key: { machine: 'old-machine', agent: 'old-agent' }, range: { start: 0, end: 4 } },
    ],
  };
  const bytes = new TextEncoder().encode(
    JSON.stringify({ v: 1, drafts: [{ target: 'old', edit: previous }] }),
  );
  stored.set(
    RECORD,
    await seal(await draftKey('device'), ['tmt-colab-drafts-v1', 'space', 'device', 'page'], bytes),
  );
  expect((await store().load('page'))?.get('old')).toEqual(previous);
  const pending = {
    value: '@creator My draft',
    edited: true,
    mentions: [{ key: { agent: 'creator-id' }, range: { start: 0, end: 8 }, defaultCreator: true }],
  } as ComposerEdit;
  expect(await store().apply('page', new Map([['chat', pending]]))).toBe(true);
  const loaded = await store().load('page');
  expect(loaded?.get('old')).toEqual(previous);
  expect(loaded?.get('chat')).toEqual({
    ...pending,
    mentions: [{ key: { agent: 'creator-id' }, range: { start: 0, end: 8 } }],
  });
});

it('the existing reader rejects a whole composer record containing a typed block entry', async () => {
  const { seal } = await import('../src/local-seal.js');
  const entries = [
    { target: 'chat', edit: { value: 'keep this chat' } },
    { target: 'block:id', edit: { base: 'Plan', value: '', generation: 'edit-1' } },
  ];
  stored.set(
    RECORD,
    await seal(
      await draftKey('device'),
      ['tmt-colab-drafts-v1', 'space', 'device', 'page'],
      new TextEncoder().encode(JSON.stringify({ v: 1, drafts: entries })),
    ),
  );
  expect(await store().load('page')).toEqual(new Map());
});

it('keeps existing composer drafts readable when a block draft is saved', async () => {
  const { blockDraftStore } = await import('../src/block-drafts.js');
  const chat = edit('Keep my chat', { edited: true });
  expect(await store().apply('page', new Map([['chat', chat]]))).toBe(true);
  const draft = {
    target: 'edit-1',
    generation: 'generation-1',
    id: 'block-1',
    base: 'Plan',
    value: 'Plan Friday',
  };
  const blocks = blockDraftStore('space', 'device');
  expect(await blocks.save('page', draft)).toBe(true);
  expect(await store().load('page')).toEqual(new Map([['chat', chat]]));
  expect(await blocks.load('page')).toEqual([draft]);
});

it('copies draft values in page reading order, including cells, and keeps drafts of removed blocks', async () => {
  const { blockDraftClipboardText } = await import('../src/block-drafts.js');
  const { ROW_TYPE } = await import('../src/block-model.js');
  const draft = (id: string, value: string, column?: string) => ({
    id,
    target: `${id}:${column ?? ''}`,
    generation: 'generation',
    base: 'Never copied',
    value,
    ...(column && { cell: { table: 'table', column } }),
  });
  const result = blockDraftClipboardText(
    [
      draft('last', ' Last '),
      draft('row', 'Right', 'right'),
      draft('removed', 'Removed\nkept'),
      draft('row', 'Left', 'left'),
      draft('first', 'First'),
    ],
    {
      last: { type: 'paragraph', parent: 'root', pos: 'k', props: {} },
      row: { type: ROW_TYPE, parent: 'table', pos: 'V', props: {} },
      table: {
        type: 'table',
        parent: 'root',
        pos: 'V',
        props: {
          columns: [
            { id: 'left', name: 'Left' },
            { id: 'right', name: 'Right' },
          ],
        },
      },
      first: { type: 'paragraph', parent: 'root', pos: 'F', props: {} },
    },
  );
  expect(result).toBe('First\n\nLeft\n\nRight\n\n Last \n\nRemoved\nkept');
});

it.each(['unopenable', 'non-array', 'missing value'] as const)(
  'replaces an %s block-draft record and saves the new text durably',
  async (kind) => {
    const { blockDraftStore, BlockDraftSession } = await import('../src/block-drafts.js');
    const { seal } = await import('../src/local-seal.js');
    const recordName = 'block-drafts:space:device:page';
    const scope = ['tmt-colab-block-drafts-v1', 'space', 'device', 'page'];
    const key = await draftKey('device');
    const bad =
      kind === 'non-array' ? { v: 2 } : [{ target: 't', generation: 'g', id: 'b', base: 'x' }];
    stored.set(
      recordName,
      kind === 'unopenable'
        ? { nonce: 'bad', ciphertext: 'bad' }
        : await seal(key, scope, new TextEncoder().encode(JSON.stringify(bad))),
    );
    const store = blockDraftStore('space', 'device');
    expect(await store.load('page')).toEqual([]);
    const session = new BlockDraftSession(store, 'page');
    session.remember('block-1', undefined, 'Plan', 'Plan Friday');
    expect(await session.waitForStorage()).toBe(true);
    expect(await store.load('page')).toMatchObject([{ id: 'block-1', value: 'Plan Friday' }]);
  },
);

it('keeps valid block drafts while dropping malformed entries', async () => {
  const { blockDraftStore } = await import('../src/block-drafts.js');
  const { seal } = await import('../src/local-seal.js');
  const valid = {
    target: 't',
    generation: 'g',
    id: 'b',
    base: 'a',
    value: 'ab',
    cell: { table: 't1', column: 'c1' },
  };
  const malformed = [
    { ...valid, target: 'bad', value: 7 },
    { ...valid, target: 'bad-cell', cell: { table: 't1' } },
  ];
  stored.set(
    'block-drafts:space:device:page',
    await seal(
      await draftKey('device'),
      ['tmt-colab-block-drafts-v1', 'space', 'device', 'page'],
      new TextEncoder().encode(JSON.stringify([malformed[0], valid, malformed[1]])),
    ),
  );
  expect(await blockDraftStore('space', 'device').load('page')).toEqual([valid]);
});

it('keeps the newest unsaved block text after an older save is acknowledged', async () => {
  const { blockDraftStore, BlockDraftSession } = await import('../src/block-drafts.js');
  const blocks = blockDraftStore('space', 'device');
  const session = new BlockDraftSession(blocks, 'page');
  session.remember('block-1', undefined, 'Plan', 'Plan Friday');
  expect(await session.waitForStorage()).toBe(true);
  const first = session.matching('block-1', undefined, 'Plan Friday')!;
  session.remember('block-1', undefined, 'Plan', '');
  expect(await session.waitForStorage()).toBe(true);
  session.admitted(first);
  const reopened = await blocks.load('page');
  expect(reopened).toHaveLength(1);
  expect(reopened[0]).toMatchObject({ id: 'block-1', base: 'Plan', value: '' });
});

it('reopens a durable block draft until its own save is admitted', async () => {
  const { blockDraftStore, BlockDraftSession } = await import('../src/block-drafts.js');
  const session = new BlockDraftSession(blockDraftStore('space', 'device'), 'page');
  session.remember('block-1', undefined, 'Plan', 'Plan Friday');
  expect(await session.waitForStorage()).toBe(true);
  const draft = session.matching('block-1', undefined, 'Plan Friday')!;
  const reopened = blockDraftStore('space', 'device');
  expect(await reopened.load('page')).toEqual([draft]);
  session.admitted(draft);
  await expect.poll(() => reopened.load('page')).toEqual([]);
});

it('offers its own block draft until a newer one is kept or it landed (#9757)', async () => {
  const { blockDraftStore, BlockDraftSession } = await import('../src/block-drafts.js');
  const store = blockDraftStore('space', 'device');
  let full = false;
  const session = new BlockDraftSession(
    { ...store, save: async (page, draft) => !full && store.save(page, draft) },
    'page',
  );
  const type = async (value: string) => {
    session.remember('block-1', undefined, 'Plan', value);
    await session.waitForStorage();
    return session.matching('block-1', undefined, value)!;
  };
  const first = await type('Plan F');
  expect(session.offers([first])).toEqual([first]);
  // More saves than the tab's short list of landed drafts knows.
  let last = first;
  for (let n = 1; n <= 20; n++) last = await type(`Plan F${'r'.repeat(n)}`);
  expect(session.offers([first])).toEqual([]);
  expect(session.offers([last])).toEqual([last]);
  full = true;
  const unkept = await type('Plan Friday');
  expect(session.offers([last])).toEqual([last]);
  await session.admitted(unkept);
  expect(session.offers([first, last])).toEqual([]);
  // Another tab's, or one from before a reload, is offered.
  const other = { ...first, target: 'other', generation: 'other' };
  expect(session.offers([other])).toEqual([other]);
});

it('does not recover a resolved block draft when its local write was in flight', async () => {
  const { blockDraftStore, BlockDraftSession } = await import('../src/block-drafts.js');
  const store = blockDraftStore('space', 'device');
  let finish!: () => void;
  const held = new Promise<void>((resolve) => {
    finish = resolve;
  });
  const session = new BlockDraftSession(
    {
      ...store,
      save: async (page, draft) => {
        await held;
        return store.save(page, draft);
      },
    },
    'page',
  );
  session.remember('block-1', undefined, 'Plan', 'Plan Friday');
  const draft = session.matching('block-1', undefined, 'Plan Friday')!;
  const resolved = session.admitted(draft);
  finish();
  await resolved;
  expect(await store.load('page')).toEqual([]);
});

it('calls landed text safe while a slow store still works on it (#9344)', async () => {
  const { blockDraftStore, BlockDraftSession } = await import('../src/block-drafts.js');
  const store = blockDraftStore('space', 'device');
  const saves: (() => void)[] = [];
  let removed!: () => void;
  const removing = new Promise<void>((resolve) => (removed = resolve));
  const session = new BlockDraftSession(
    {
      ...store,
      save: async (page, draft) => {
        await new Promise<void>((resolve) => saves.push(resolve));
        return store.save(page, draft);
      },
      settle: async (...given) => {
        await removing;
        return store.settle(...given);
      },
    },
    'page',
  );
  session.remember('block-1', undefined, 'Plan', 'Plan F');
  session.remember('block-1', undefined, 'Plan', 'Plan Friday');
  expect(session.unsafe()).toBe(true);
  // The page takes the text before the store has saved its first letter.
  const admitted = session.admitted(session.matching('block-1', undefined, 'Plan Friday')!);
  expect(session.unsafe()).toBe(false);
  saves[0]!();
  expect(await session.waitForStorage()).toBe(true);
  // Newer text is not landed.
  session.remember('block-1', undefined, 'Plan Friday', 'Plan Friday noon');
  expect(session.unsafe()).toBe(true);
  await expect.poll(() => saves.length).toBe(2);
  saves[1]!();
  expect(await session.waitForStorage()).toBe(true);
  removed();
  await admitted;
});

it('waits for a block draft whose save begins during the wait (#9344)', async () => {
  const { blockDraftStore, BlockDraftSession } = await import('../src/block-drafts.js');
  const store = blockDraftStore('space', 'device');
  const saves: (() => void)[] = [];
  const session = new BlockDraftSession(
    {
      ...store,
      save: async (page, draft) => {
        await new Promise<void>((resolve) => saves.push(resolve));
        return store.save(page, draft);
      },
    },
    'page',
  );
  session.remember('block-1', undefined, 'Plan', 'Plan Friday');
  const waited = session.waitForStorage();
  session.remember('block-2', undefined, '', 'Call');
  saves[0]!();
  await expect.poll(() => session.durable.size).toBe(1);
  saves[1]!();
  expect(await waited).toBe(true);
});

it('drops a landed block draft at once while a newer one for the block is still being saved (#6749)', async () => {
  // A split's text lands just after the join that follows it was typed: until the join's draft is
  // saved, a reload must not find the split's half and offer it back.
  const { blockDraftStore, BlockDraftSession } = await import('../src/block-drafts.js');
  const store = blockDraftStore('space', 'device');
  let hold = false;
  const held: (() => void)[] = [];
  const session = new BlockDraftSession(
    {
      ...store,
      save: async (page, draft) => {
        if (hold) await new Promise<void>((resolve) => held.push(resolve));
        return store.save(page, draft);
      },
    },
    'page',
  );
  session.remember('block-1', undefined, 'First half Second half', 'First half');
  expect(await session.waitForStorage()).toBe(true);
  const split = session.matching('block-1', undefined, 'First half')!;
  hold = true;
  session.remember('block-1', undefined, 'First half', 'First half Second half');
  const join = session.matching('block-1', undefined, 'First half Second half')!;
  void session.admitted(split);
  await expect.poll(() => store.load('page')).toEqual([]);
  // The join's draft is kept once saved, and goes when the join lands.
  held.shift()!();
  await expect.poll(() => store.load('page')).toMatchObject([{ value: 'First half Second half' }]);
  expect(await session.admitted(join)).toBe(true);
  expect(await store.load('page')).toEqual([]);
});

it('a draft saved early in a run of typing that landed whole is held by the page (#6795)', async () => {
  const { heldByPage } = await import('../src/block-drafts.js');
  const draft = (base: string, value: string) => ({ base, value });
  // The first key of a cell's typing was saved; the reload cut off the later saves, and the whole
  // run landed: the page holds it.
  expect(heldByPage(draft('', ' '), ' abcdefgh')).toBe(true);
  expect(heldByPage(draft('ab', 'aXb'), 'aXYZb')).toBe(true);
  expect(heldByPage(draft('Plan', 'Plan'), 'Plan')).toBe(true);
  // Anything the page does not hold is still offered: typing newer than the page, typing over a
  // change made elsewhere, the keys a split moved, and a deletion.
  expect(heldByPage(draft('Ship', 'Ship it'), 'Ship')).toBe(false);
  expect(heldByPage(draft('First half', 'First half later'), 'Primo half')).toBe(false);
  expect(heldByPage(draft('Second step. Now.', 'Second step. Now.T'), 'Second step. Now.')).toBe(
    false,
  );
  expect(heldByPage(draft('Ship it', 'Ship'), 'Ship it now')).toBe(false);
  expect(heldByPage(draft('ab', 'aXb'), 'abX')).toBe(false);
});

it('Keep sends only the missing suffix of an insertion already partly saved', async () => {
  const { recoveryBase } = await import('../src/block-drafts.js');
  for (const phrase of [' continuous', ' blue green']) {
    const draft = { base: 'Plan', value: 'Plan' + phrase + ' ' };
    expect(recoveryBase(draft, 'Plan' + phrase)).toBe('Plan' + phrase);
    expect(recoveryBase(draft, 'Plan other')).toBe('Plan');
  }
  const middle = { base: 'ab', value: 'a🍏🍎b' };
  expect(recoveryBase(middle, 'a🍏b')).toBe('a🍏b');
  expect(recoveryBase(middle, 'ab🍏')).toBe('ab');
  expect(recoveryBase({ base: 'Plan', value: 'Ship' }, 'Plane')).toBe('Plan');
});

it('a reload never offers text this tab saw land, though the store still holds an older copy (#6749)', async () => {
  const values = new Map<string, string>();
  vi.stubGlobal('sessionStorage', {
    getItem: (key: string) => values.get(key) ?? null,
    setItem: (key: string, value: string) => void values.set(key, value),
  });
  const { blockDraftStore, BlockDraftSession, restorable } = await import('../src/block-drafts.js');
  const store = blockDraftStore('space', 'device');
  let hold = false;
  const held: (() => void)[] = [];
  const session = new BlockDraftSession(
    {
      ...store,
      save: async (page, draft) => {
        if (hold) await new Promise<void>((resolve) => held.push(resolve));
        return store.save(page, draft);
      },
    },
    'page',
  );
  session.remember('block-1', undefined, 'Second step.', 'Second step. Now.T');
  expect(await session.waitForStorage()).toBe(true);
  // The rest of the word is typed and sent; its save is slow, so the store keeps the half word.
  hold = true;
  session.remember('block-1', undefined, 'Second step.', 'Second step. Now.Third');
  const sent = session.matching('block-1', undefined, 'Second step. Now.Third')!;
  const landing = session.admitted(sent);
  expect(await store.load('page')).toMatchObject([{ value: 'Second step. Now.T' }]);
  expect(restorable('page', await store.load('page'))).toEqual([]);
  for (const finish of held.splice(0)) finish();
  await landing;
  await expect.poll(() => store.load('page')).toEqual([]);
  // Text that has not landed is still offered.
  hold = false;
  session.remember('block-1', undefined, 'Second step. Now.Third', 'Unsent words');
  expect(await session.waitForStorage()).toBe(true);
  expect(restorable('page', await store.load('page'))).toMatchObject([{ value: 'Unsent words' }]);
  vi.unstubAllGlobals();
});

/** A browser's storage as each of its tabs has it: `localStorage` is one, `sessionStorage` its own. */
function browserTabs() {
  let full = false;
  const storage = () =>
    new Proxy({} as Record<string, unknown>, {
      get: (kept, name) =>
        name === 'getItem'
          ? (key: string) => kept[key] ?? null
          : name === 'setItem'
            ? (key: string, value: string) => {
                if (full) throw new DOMException('full', 'QuotaExceededError');
                kept[key] = value;
              }
            : name === 'removeItem'
              ? (key: string) => void delete kept[key]
              : kept[name as string],
    });
  const shared = storage();
  vi.stubGlobal('localStorage', shared);
  const tab = () => vi.stubGlobal('sessionStorage', storage());
  tab();
  return { tab, shared, fill: () => void (full = true) };
}
/** A tab whose text landed, and that ends before the device store dropped its draft. */
async function endedTab() {
  const { BlockDraftSession } = await import('../src/block-drafts.js');
  const store = blockDraftStore('space', 'device');
  const session = new BlockDraftSession(
    { ...store, settle: () => new Promise<boolean>(() => {}) },
    'page',
  );
  session.remember('block-1', undefined, 'Plan', 'Plan Friday');
  await session.waitForStorage();
  const draft = session.matching('block-1', undefined, 'Plan Friday')!;
  void session.admitted(draft);
  return { store, draft };
}

it('a new tab does not offer what a tab that ended saw land, and drops it (#9757)', async () => {
  const { BlockDraftSession, landedNotes, restorable, sweepLanded } =
    await import('../src/block-drafts.js');
  const { tab, shared } = browserTabs();
  const { store, draft } = await endedTab();
  tab();
  const drafts = await store.load('page');
  expect(drafts).toEqual([draft]);
  expect(restorable('page', drafts)).toEqual([]);
  expect(JSON.stringify(shared)).not.toContain('Friday');
  // Another draft of that place that did not land is offered.
  const later = { ...draft, generation: 'later' };
  expect(restorable('page', [later])).toEqual([later]);
  await sweepLanded(store, 'page', drafts, landedNotes('page'));
  expect(await store.load('page')).toEqual([]);
  expect(Object.keys(shared)).toEqual([]);
  // A tab that goes on takes its own note back, and a note without a draft goes with the next look.
  const next = new BlockDraftSession(store, 'page');
  next.remember('block-1', undefined, 'Plan', 'Plan Monday');
  await next.waitForStorage();
  await next.admitted(next.matching('block-1', undefined, 'Plan Monday')!);
  expect(Object.keys(shared)).toEqual([]);
  shared['tmt-colab-block-landed-v1:page:gone'] = '["x"]';
  shared['tmt-colab-block-landed-v1:other:gone'] = '["x"]';
  await sweepLanded(store, 'page', [], landedNotes('page'));
  expect(Object.keys(shared)).toEqual(['tmt-colab-block-landed-v1:other:gone']);
  vi.unstubAllGlobals();
});

it('QA429 cleanup of a prior snapshot preserves another tab’s later save marker', async () => {
  const { BlockDraftSession, landedNotes, restorable, sweepLanded } =
    await import('../src/block-drafts.js');
  const { tab } = browserTabs();
  const { store } = await endedTab();
  tab();
  const notes = landedNotes('page');
  const initial = await store.load('page');
  expect(initial).toHaveLength(1);
  let resume!: () => void;
  const paused = new Promise<void>((resolve) => {
    resume = resolve;
  });
  let entered = false;
  const clear = async (page: string, draft: BlockDraft) => {
    entered = true;
    await paused;
    return store.clear(page, draft);
  };
  const sweep = sweepLanded({ clear }, 'page', initial, notes);
  expect(entered).toBe(true);
  tab();
  const writer = new BlockDraftSession(
    { ...store, settle: () => new Promise<boolean>(() => {}) },
    'page',
  );
  writer.remember('block-1', undefined, 'Plan', 'Plan Saturday');
  await writer.waitForStorage();
  const draft = writer.matching('block-1', undefined, 'Plan Saturday')!;
  void writer.admitted(draft);
  tab();
  expect(restorable('page', await store.load('page'))).toEqual([]);
  resume();
  await sweep;
  expect(await store.load('page')).toEqual([draft]);
  tab();
  expect(restorable('page', await store.load('page'))).toEqual([]);
  vi.unstubAllGlobals();
});

it('cleanup leaves what a tab noted of the same place after the drafts were read (#9757)', async () => {
  const { landedNotes, sweepLanded } = await import('../src/block-drafts.js');
  const { shared } = browserTabs();
  const { store, draft } = await endedTab();
  const key = Object.keys(shared)[0]!;
  const notes = landedNotes('page');
  const later = JSON.stringify([draft.generation, 'later']);
  // The tab went on: it saved more, whether its draft of before was there to drop or not.
  shared[key] = later;
  await sweepLanded(store, 'page', [], notes);
  expect(shared[key]).toBe(later);
  await sweepLanded(store, 'page', [draft], notes);
  expect(shared[key]).toBe('["later"]');
  vi.unstubAllGlobals();
});

it('an open tab no longer offers what another tab saw land (#9757)', async () => {
  const { heardLanded, restorable } = await import('../src/block-drafts.js');
  const { tab, shared } = browserTabs();
  const { draft } = await endedTab();
  const key = Object.keys(shared)[0]!;
  const event = { key, newValue: shared[key] } as StorageEvent;
  tab();
  delete shared[key];
  expect(restorable('page', [draft])).toEqual([draft]);
  expect(heardLanded('other', event)).toBe(false);
  expect(heardLanded('page', { key, newValue: null } as StorageEvent)).toBe(false);
  expect(heardLanded('page', event)).toBe(true);
  expect(restorable('page', [draft])).toEqual([]);
  vi.unstubAllGlobals();
});

it('offers a landed draft to a new tab when the browser has no room for the note (#9757)', async () => {
  const { restorable } = await import('../src/block-drafts.js');
  const { tab, fill } = browserTabs();
  fill();
  const { store, draft } = await endedTab();
  tab();
  expect(restorable('page', await store.load('page'))).toEqual([draft]);
  vi.unstubAllGlobals();
});

it('does not finish discarding a draft until its stored copy is removed', async () => {
  const { blockDraftStore, BlockDraftSession } = await import('../src/block-drafts.js');
  const store = blockDraftStore('space', 'device');
  let release!: () => void;
  let clearing!: () => void;
  const held = new Promise<void>((resolve) => {
    release = resolve;
  });
  const started = new Promise<void>((resolve) => {
    clearing = resolve;
  });
  const session = new BlockDraftSession(
    {
      ...store,
      settle: async (page, target, keep) => {
        clearing();
        await held;
        return store.settle(page, target, keep);
      },
    },
    'page',
  );
  session.remember('block-1', undefined, 'Plan', 'Plan Friday');
  expect(await session.waitForStorage()).toBe(true);
  let completed = false;
  const discard = session.forget('block-1', undefined).then((result) => {
    completed = true;
    return result;
  });
  await started;
  expect(completed).toBe(false);
  expect(await store.load('page')).toHaveLength(1);
  release();
  expect(await discard).toBe(true);
  expect(await store.load('page')).toEqual([]);
});

it('writes the latest block edit promptly after a rapid typing burst', async () => {
  const { BlockDraftSession } = await import('../src/block-drafts.js');
  type Draft = import('../src/block-drafts.js').BlockDraft;
  const started: Draft[] = [];
  let finishFirst!: (value: boolean) => void;
  const first = new Promise<boolean>((resolve) => {
    finishFirst = resolve;
  });
  const session = new BlockDraftSession(
    {
      load: async () => [],
      save: async (_page, draft) => {
        started.push(draft);
        return started.length === 1 ? first : true;
      },
      clear: async () => true,
      settle: async () => true,
    },
    'page',
  );
  for (let i = 1; i <= 20; i++) session.remember('block-1', undefined, 'Plan', `Plan ${i}`);
  const lastInput = performance.now();
  expect(started.map((draft) => draft.value)).toEqual(['Plan 1']);
  finishFirst(true);
  expect(await session.waitForStorage()).toBe(true);
  const latestDurableMs = performance.now() - lastInput;
  expect(started.map((draft) => draft.value)).toEqual(['Plan 1', 'Plan 20']);
  expect(latestDurableMs).toBeLessThan(300);
});

it('keeps the leave guard active if the block draft cannot be saved', async () => {
  const { blockDraftStore, BlockDraftSession } = await import('../src/block-drafts.js');
  unavailable = true;
  const session = new BlockDraftSession(blockDraftStore('space', 'device'), 'page');
  session.remember('block-1', undefined, 'Plan', 'Plan Friday');
  expect(await session.waitForStorage()).toBe(false);
  expect(session.unsafe()).toBe(true);
});

// #7544: a send's recovery copy is an unconfirmed message only once its send ended unrecorded, or
// when an earlier tab left it; never while this tab still records it, nor after it recorded.
it('lists a recovery copy as unconfirmed only after its send ends unrecorded', async () => {
  const stored = new Map<string, unknown>();
  const store = {
    load: async () => undefined,
    apply: async (_page: string, changes: ReadonlyMap<string, unknown>) => {
      for (const [key, value] of changes)
        if (value === null) stored.delete(key);
        else stored.set(key, value);
      return true;
    },
  } as unknown as DraftStore;
  const pending = pendingMessageStore(store, 'page');
  const listed = () =>
    unconfirmedDrafts(stored as ReadonlyMap<string, ComposerEdit>, 'chat').map((item) => item.key);
  const first = (await pending.retain('chat', { value: 'Recording', edited: true }))!;
  expect(stored.has(first)).toBe(true);
  expect(listed()).toEqual([]);
  pending.settle(first);
  expect(listed()).toEqual([first]);
  pending.resume(first);
  expect(listed()).toEqual([]);
  pending.settle(first);
  // A copy an earlier tab left is unconfirmed as soon as it is read.
  stored.set('unconfirmed:chat:earlier', { value: 'Left behind', edited: true });
  expect(listed()).toEqual([first, 'unconfirmed:chat:earlier']);
  const second = (await pending.retain('chat', { value: 'Recorded', edited: true }))!;
  // A recorded send's copy read back before its delete lands is no unconfirmed message.
  const copy = stored.get(second);
  await pending.clear(second);
  stored.set(second, copy);
  expect(listed()).toEqual([first, 'unconfirmed:chat:earlier']);
});

it('keeps what a visitor typed for the next tab until it reaches the page', async () => {
  const draft = { target: 't', generation: 'g', id: 'a', base: '', value: 'words' };
  expect(await sharedBlockDraftStore().store.save('page', draft)).toBe(true);
  // Loaded again after the address ended: this tab never gets the page.
  const again = sharedBlockDraftStore('page');
  await vi.waitFor(() => expect(again.unsent()).toEqual(['words']));
  await again.store.settle('page', 't');
  expect(again.unsent()).toEqual([]);
  const none = sharedBlockDraftStore();
  await none.store.load('page');
  expect(none.unsent()).toEqual([]);
});

it('stores words at once, and waits longer between writes that take long', async () => {
  vi.useFakeTimers();
  let takes = 0;
  const apply = vi.fn(async () => {
    if (takes) await new Promise((resolve) => setTimeout(resolve, takes));
    return true;
  });
  const session = new DraftSession({ load: async () => new Map(), apply }, 'page', () => {});
  session.set('chat', edit('a'));
  await vi.advanceTimersByTimeAsync(0);
  expect(apply).toHaveBeenCalledTimes(1);
  takes = 20;
  session.set('chat', edit('ab'));
  await vi.advanceTimersByTimeAsync(20);
  expect(apply).toHaveBeenCalledTimes(2);
  // Later keys do not put the write off.
  for (let at = 0; at < 199; at++) {
    session.set('chat', edit(`abc${at}`));
    await vi.advanceTimersByTimeAsync(1);
  }
  expect(apply).toHaveBeenCalledTimes(2);
  await vi.advanceTimersByTimeAsync(1);
  expect(apply).toHaveBeenCalledTimes(3);
  takes = 5000;
  session.set('chat', edit('long'));
  await vi.advanceTimersByTimeAsync(5220);
  const slow = apply.mock.calls.length;
  session.set('chat', edit('longer'));
  await vi.advanceTimersByTimeAsync(400);
  expect(apply).toHaveBeenCalledTimes(slow + 1);
});

it('offers the words of an interrupted send once, and takes them out of the box with their copy', async () => {
  const quote = { exact: 'Quote', prefix: '', suffix: '' };
  const words = async () => [...(await store().load('page'))!.keys()].sort();
  const pending = pendingMessageStore(store(), 'page');
  const chat = await pending.retain('chat', edit('Hello'));
  const comment = await pending.retain('comment', edit('Note'), quote);
  await store().apply(
    'page',
    new Map([
      ['chat', edit('Hello')],
      [JSON.stringify(quote), edit('Note')],
      ['writer:thread', edit('Note')],
    ]),
  );
  // The page went before the box was emptied.
  const session = new DraftSession(store(), 'page', () => {});
  expect([...(await session.load())!.keys()].sort()).toEqual([chat, comment, 'writer:thread']);
  await session.flush();
  expect(await words()).toEqual([chat, comment, 'writer:thread']);
  // Recorded: the copy goes, and the same words in the box with it. Newer words stay.
  await store().apply('page', new Map([['chat', edit('Hello')]]));
  await pending.clear(chat!);
  expect(await words()).toEqual([comment, 'writer:thread']);
  const next = await pending.retain('chat', edit('Hello'));
  await store().apply('page', new Map([['chat', edit('Something new')]]));
  await pending.clear(next!);
  expect((await store().load('page'))!.get('chat')).toEqual(edit('Something new'));
});

it('keeps the words that are put back from a copy into the box', async () => {
  const copy = await pendingMessageStore(store(), 'page').retain('chat', edit('Hello'));
  const session = new DraftSession(store(), 'page', () => {});
  await session.load();
  session.set('chat', edit('Hello'));
  session.set(copy!, null);
  await session.flush();
  expect([...(await store().load('page'))!]).toEqual([['chat', edit('Hello')]]);
});
