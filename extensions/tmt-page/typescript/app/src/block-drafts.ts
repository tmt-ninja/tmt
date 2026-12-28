import { decodeText, text } from '@tmt/colab-client';
import { tableColumns } from './block-model.js';
import { blockTree } from './block-projection.js';
import { BLOCK_TEXT_BYTES, type BlockEntry } from './blocks.js';
import type { TableCell } from './block-text-sync.js';
import { draftKey, legacyBlockDraftKey, ownerBlockDraftKey, readDraftKey } from './keyring.js';
import { open, seal, type Sealed } from './local-seal.js';
import { readAdmittedRecord, record, recordKeys, writeAdmittedRecord } from './storage.js';

export interface BlockDraft {
  /** Stable for one editing session. Two tabs must not replace each other's recovery. */
  target: string;
  generation: string;
  id: string;
  cell?: TableCell;
  base: string;
  value: string;
}

/** Only bounded, usable entries can become a recovery action. */
function validBlockDraft(value: unknown): value is BlockDraft {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false;
  const draft = value as Record<string, unknown>;
  const identifier = (field: unknown) =>
    typeof field === 'string' && field.length > 0 && text(field).length <= 256;
  if (!identifier(draft.target) || !identifier(draft.generation) || !identifier(draft.id))
    return false;
  if (typeof draft.base !== 'string' || typeof draft.value !== 'string') return false;
  if (text(draft.base).length > BLOCK_TEXT_BYTES || text(draft.value).length > BLOCK_TEXT_BYTES)
    return false;
  if (draft.cell !== undefined) {
    if (!draft.cell || typeof draft.cell !== 'object' || Array.isArray(draft.cell)) return false;
    const cell = draft.cell as Record<string, unknown>;
    if (!identifier(cell.table) || !identifier(cell.column)) return false;
  }
  return true;
}

const MAX_DRAFT_BYTES = 3 * 1024 * 1024;
const MAX_DRAFTS = 32;
const legacyPrefix = (space: string) => `block-drafts:${space}:`;
const legacyName = (space: string, device: string, page: string) =>
  `${legacyPrefix(space)}${device}:${page}`;
const legacyScope = (space: string, device: string, page: string) => [
  'tmt-colab-block-drafts-v1',
  space,
  device,
  page,
];

async function readDrafts(
  key: CryptoKey,
  scope: string[],
  stored: Sealed,
  strict = false,
): Promise<BlockDraft[]> {
  const parsed: unknown = JSON.parse(decodeText(await open(key, scope, stored, MAX_DRAFT_BYTES)));
  if (!Array.isArray(parsed)) throw new Error('Invalid block drafts');
  const seen = new Set<string>();
  const drafts = parsed.filter((entry): entry is BlockDraft => {
    if (!validBlockDraft(entry) || seen.has(entry.target) || seen.size >= MAX_DRAFTS) return false;
    seen.add(entry.target);
    return true;
  });
  if (strict && drafts.length !== parsed.length) throw new Error('Invalid block draft entry');
  return drafts;
}

function draftBytes(drafts: BlockDraft[]) {
  const bytes = text(JSON.stringify(drafts));
  return bytes.length <= MAX_DRAFT_BYTES && drafts.length <= MAX_DRAFTS ? bytes : undefined;
}

type DraftEdit = (drafts: BlockDraft[]) => BlockDraft[] | false | undefined;
function draftOperations(change: (page: string, edit: DraftEdit) => Promise<boolean>) {
  const at = (drafts: BlockDraft[], target: string) =>
    drafts.findIndex((draft) => draft.target === target);
  return {
    save: (page: string, edit: BlockDraft) =>
      change(page, (drafts) => {
        if ([edit.base, edit.value].some((s) => text(s).length > BLOCK_TEXT_BYTES)) return false;
        const index = at(drafts, edit.target);
        drafts.splice(index < 0 ? drafts.length : index, index < 0 ? 0 : 1, edit);
        return drafts;
      }),
    /** Drops exactly this generation of a draft (a restored one the person dismissed). */
    clear: (page: string, edit: BlockDraft) =>
      change(page, (drafts) => {
        const index = at(drafts, edit.target);
        if (drafts[index]?.generation !== edit.generation) return undefined;
        drafts.splice(index, 1);
        return drafts;
      }),
    /** Drops what a place keeps unless it is generation `keep`: text that landed, and anything
     * older, goes; only a newer draft on its way stays. */
    settle: (page: string, target: string, keep?: string) =>
      change(page, (drafts) => {
        const index = at(drafts, target);
        if (index < 0 || drafts[index]!.generation === keep) return undefined;
        drafts.splice(index, 1);
        return drafts;
      }),
  };
}

/** Same sealed device store as composers. Older bundles continue to use these record names. */
export function blockDraftStore(space: string, device: string) {
  const scope = (page: string) => legacyScope(space, device, page);
  const name = (page: string) => legacyName(space, device, page);
  const load = async (page: string): Promise<BlockDraft[]> => {
    const stored = await record<Sealed>(name(page));
    if (stored === undefined) return [];
    try {
      return await readDrafts(await readDraftKey(device), scope(page), stored);
    } catch {
      // An unreadable, damaged or future record cannot supply recovery; a new save replaces it.
      return [];
    }
  };
  /** Changes the page's record in its one queue: `edit` returns the drafts to write, `false` to
   * refuse, or nothing when there is nothing to write. */
  async function change(page: string, edit: DraftEdit) {
    try {
      return await navigator.locks.request(name(page), async () => {
        const drafts = edit(await load(page));
        if (drafts === undefined) return true;
        if (!drafts) return false;
        const bytes = draftBytes(drafts);
        if (!bytes) return false;
        await record(name(page), await seal(await draftKey(device), scope(page), bytes));
        return true;
      });
    } catch {
      return false;
    }
  }
  return { load, ...draftOperations(change) };
}
/** The drafts of a page that this browser has an address of (#8980), kept on this device until they
 * reach the page. `unsent` is every text that did not: it can be copied after the address ended,
 * also if this tab was loaded again and never saw the page, whose ID is then `last`. */
export function sharedBlockDraftStore(last?: string) {
  const kept = blockDraftStore('shared', 'guest');
  let unsent: readonly string[] = [];
  const changed = new Set<() => void>();
  const read = async (page: string) => {
    const drafts = await kept.load(page);
    unsent = restorable(page, drafts)
      .map(({ value }) => value)
      .filter((value) => value.trim());
    for (const notify of changed) notify();
    return drafts;
  };
  const then =
    <Args extends unknown[]>(change: (page: string, ...args: Args) => Promise<boolean>) =>
    async (page: string, ...args: Args) => {
      const done = await change(page, ...args);
      await read(page).catch(() => []);
      return done;
    };
  if (last) void read(last).catch(() => {});
  const store: BlockDraftStore = {
    load: read,
    save: then(kept.save),
    clear: then(kept.clear),
    settle: then(kept.settle),
  };
  return {
    store,
    unsent: () => unsent,
    subscribe(notify: () => void) {
      changed.add(notify);
      return () => void changed.delete(notify);
    },
  };
}
export type BlockDraftStore = ReturnType<typeof blockDraftStore> & {
  recover?(page: string): Promise<{ drafts: BlockDraft[]; issues: DraftRecoveryIssue[] }>;
  markRecoveryIssuesSeen?(page: string, issues: readonly DraftRecoveryIssue[]): Promise<void>;
  /** The page binding's last verified owner, for an offer already drawn during a reconnect. */
  recoveryOwner?(): string | undefined;
  /** Changes when the owner can read drafts under a new connection, even for the same root. */
  ownerDraftSession?(): object | undefined;
  /** The last admitted observation in this page binding. This never reads storage. */
  knownOwnerDrafts?(page: string): boolean;
};

export interface DraftRecoveryIssue {
  id: string;
  reason: 'key' | 'unreadable' | 'count' | 'bytes';
}

export interface BlockDraftAdmission {
  root: string;
  session: object;
}

const MIGRATION_BATCH = 8;
const MIGRATION_SCAN = 256;
const MAX_SEEN_ISSUES = 128;

/** A Live binding supplies current owner admission at each use. Typing during a disconnect
 * still uses the device store, and those drafts join the owner record upon readmission. */
export function ownerBlockDraftStore(
  space: string,
  device: string,
  admission: () => BlockDraftAdmission | undefined,
): BlockDraftStore {
  const local = blockDraftStore(space, device);
  let presentationOwner: string | undefined;
  const observed = new Map<string, { root: string; kept: boolean }>();

  function access(owner: BlockDraftAdmission) {
    const { root, session } = owner;
    presentationOwner = root;
    const remember = (page: string, drafts: readonly BlockDraft[]) =>
      observed.set(page, { root, kept: restorable(page, drafts).length > 0 });
    const check = () => {
      const current = admission();
      if (current?.root !== root || current.session !== session)
        throw new Error('Owner block draft admission ended');
    };
    const name = (page: string) => `owner-block-drafts:${space}:${root}:${page}`;
    const scope = (page: string) => ['tmt-colab-owner-block-drafts-v1', space, root, page];
    const key = (create: boolean) => ownerBlockDraftKey(space, root, check, create);
    const unlock = async (page: string) => {
      const existingKey = await key(false);
      const retained = await readAdmittedRecord<Sealed>(name(page), check);
      if (retained === undefined) {
        check();
        remember(page, []);
        return { drafts: [], existingKey };
      }
      if (!existingKey) throw new Error('Owner block draft key unavailable');
      const drafts = await readDrafts(existingKey, scope(page), retained, true);
      check();
      remember(page, drafts);
      return { drafts, existingKey };
    };
    const change = (page: string, from: string, edit?: DraftEdit) =>
      navigator.locks.request(name(page), () =>
        navigator.locks.request(
          legacyName(space, from, page),
          async (): Promise<boolean | DraftRecoveryIssue> => {
            const own = await unlock(page);
            const oldName = legacyName(space, from, page);
            const old = await readAdmittedRecord<Sealed>(oldName, check);
            const issue = (reason: DraftRecoveryIssue['reason']): DraftRecoveryIssue => ({
              id: JSON.stringify([
                from,
                typeof old?.nonce === 'string' ? old.nonce.slice(0, 24) : '',
                reason,
              ]),
              reason,
            });
            let legacy: BlockDraft[] = [];
            if (old !== undefined) {
              try {
                const oldKey = await legacyBlockDraftKey(from, check);
                if (oldKey)
                  legacy = await readDrafts(oldKey, legacyScope(space, from, page), old, true);
                else if (!edit) return issue('key');
                check();
              } catch {
                check();
                if (!edit) return issue('unreadable');
              }
            }
            const targets = new Set(legacy.map((draft) => draft.target));
            const combined = [
              ...own.drafts.filter((draft) => !targets.has(draft.target)),
              ...legacy,
            ];
            const next = edit?.(combined);
            if (next === false) return false;
            if (next === undefined && !legacy.length) return true;
            const updated = next ?? combined;
            if (updated.length > MAX_DRAFTS) return edit ? false : issue('count');
            const bytes = draftBytes(updated);
            if (!bytes) return edit ? false : issue('bytes');
            const writeKey = own.existingKey ?? (await key(true));
            if (!writeKey) return false;
            const sealed = await seal(writeKey, scope(page), bytes);
            await writeAdmittedRecord(
              name(page),
              sealed,
              check,
              legacy.length ? oldName : undefined,
            );
            remember(page, updated);
            return true;
          },
        ),
      );
    return { check, unlock, change };
  }

  const seenName = (owner: BlockDraftAdmission, page: string) =>
    `owner-block-draft-seen:${space}:${owner.root}:${page}`;
  const seenIssues = async (name: string, check: () => void) => {
    const value = await readAdmittedRecord<unknown>(name, check);
    if (!Array.isArray(value)) return [];
    return value
      .slice(-MAX_SEEN_ISSUES)
      .filter((entry): entry is string => typeof entry === 'string');
  };

  const recover = async (page: string) => {
    const owner = admission();
    if (!owner) return { drafts: await local.load(page), issues: [] };
    const { check, unlock, change } = access(owner);
    const cursor = `owner-block-draft-migration:${space}:${owner.root}:${page}`;
    const prefix = legacyPrefix(space);
    const issues = await navigator.locks.request(cursor, async () => {
      const found: DraftRecoveryIssue[] = [];
      const migrate = async (from: string) => {
        const result = await change(page, from);
        if (typeof result === 'object') found.push(result);
      };
      // This also checks the owner key before looking for any legacy records.
      await migrate(device);
      const saved = await readAdmittedRecord<string>(cursor, check);
      const after = typeof saved === 'string' && saved.startsWith(prefix) ? saved : undefined;
      const names = await recordKeys(prefix, after, MIGRATION_SCAN, check);
      let migrated = 0;
      let next = names.length === MIGRATION_SCAN ? names.at(-1) : null;
      for (const name of names) {
        check();
        if (typeof name !== 'string') continue;
        const [from, otherPage, extra] = name.slice(prefix.length).split(':');
        if (!from || from === device || otherPage !== page || extra !== undefined) continue;
        await migrate(from);
        if (++migrated === MIGRATION_BATCH) {
          next = name;
          break;
        }
      }
      if (next !== (saved ?? null)) await writeAdmittedRecord(cursor, next, check);
      const seen = new Set(await seenIssues(seenName(owner, page), check));
      return found.filter(({ id }) => !seen.has(id));
    });
    return { drafts: (await unlock(page)).drafts, issues };
  };

  const ops = draftOperations(async (page, edit) => {
    const owner = admission();
    if (!owner) return false;
    try {
      return (await access(owner).change(page, device, edit)) === true;
    } catch {
      return false;
    }
  });
  return {
    recover,
    async markRecoveryIssuesSeen(page, issues) {
      const owner = admission();
      if (!owner || !issues.length) return;
      const { check } = access(owner);
      const name = seenName(owner, page);
      await navigator.locks.request(name, async () => {
        await ownerBlockDraftKey(space, owner.root, check, false);
        const ids = new Set(await seenIssues(name, check));
        for (const issue of issues) {
          ids.delete(issue.id);
          ids.add(issue.id);
        }
        await writeAdmittedRecord(name, [...ids].slice(-MAX_SEEN_ISSUES), check);
      });
    },
    recoveryOwner: () => {
      const owner = admission();
      if (owner) presentationOwner = owner.root;
      return presentationOwner;
    },
    ownerDraftSession: () => admission()?.session,
    knownOwnerDrafts: (page) => {
      const known = observed.get(page);
      return !!known?.kept && known.root === presentationOwner;
    },
    load: async (page) => (await recover(page)).drafts,
    save: (page, draft) => (admission() ? ops.save(page, draft) : local.save(page, draft)),
    clear: (page, draft) => (admission() ? ops.clear(page, draft) : local.clear(page, draft)),
    settle: (page, target, keep) =>
      admission() ? ops.settle(page, target, keep) : local.settle(page, target, keep),
  };
}

/** The drafts whose text landed, by generation, in this tab's sessionStorage: written at once when
 * a batch lands, so a reload before the device store drops them never offers them back (#6749).
 * Ids only, never text; the newest `LANDED` are kept. */
const landedKey = (page: string) => `tmt-colab-block-landed-v1:${page}`;
const LANDED = 256;
function ids(stored: string | null): string[] {
  const value: unknown = JSON.parse(stored ?? '[]');
  return Array.isArray(value) ? value.filter((id): id is string => typeof id === 'string') : [];
}
function landedIn(page: string): string[] {
  try {
    return ids(sessionStorage.getItem(landedKey(page)));
  } catch {
    return [];
  }
}

/** The same for the next tab, of one place and only until the device store dropped its draft: a tab
 * that ends in between leaves this note (#9757). A place belongs to one tab, so no two write one. */
const noteKey = (page: string, target: string) => `${landedKey(page)}:${target}`;
const NOTED = 32;
function noted(page: string, target: string): string[] {
  try {
    return ids(localStorage.getItem(noteKey(page, target)));
  } catch {
    return [];
  }
}
function note(page: string, target: string, generations: readonly string[]) {
  try {
    const key = noteKey(page, target);
    if (generations.length) localStorage.setItem(key, JSON.stringify(generations.slice(-NOTED)));
    else localStorage.removeItem(key);
  } catch {
    // Without it the next tab offers the draft.
  }
}
function unnote(page: string, target: string, generations: readonly string[]) {
  const left = noted(page, target).filter((id) => !generations.includes(id));
  note(page, target, left);
}
/** Another tab's draft landed while this one is open: it is not offered here either, also after that
 * tab took its note back. True if `event` was such a note of `page`. */
export function heardLanded(page: string, event: StorageEvent): boolean {
  if (!event.key?.startsWith(`${landedKey(page)}:`) || !event.newValue) return false;
  try {
    keepLanded(page, ids(event.newValue));
    return true;
  } catch {
    return false;
  }
}
/** The notes of a page by now. Read them before the drafts: a tab can save text at any time, and what
 * it notes after that is not for `sweepLanded` to judge by drafts from before. */
export function landedNotes(page: string): ReadonlyMap<string, string> {
  try {
    const prefix = noteKey(page, '');
    return new Map(
      Object.keys(localStorage)
        .filter((key) => key.startsWith(prefix))
        .map((key) => [key, localStorage.getItem(key) ?? '']),
    );
  } catch {
    return new Map();
  }
}
/** Drops the drafts that an ended tab saw land, and those of `notes` that no draft needs. */
export async function sweepLanded(
  store: Pick<BlockDraftStore, 'clear'>,
  page: string,
  drafts: readonly BlockDraft[],
  notes: ReadonlyMap<string, string>,
) {
  for (const draft of drafts) {
    const { target, generation } = draft;
    if (noted(page, target).includes(generation) && (await store.clear(page, draft)))
      unnote(page, target, [generation]);
  }
  const kept = new Set(drafts.map(({ target }) => noteKey(page, target)));
  try {
    for (const [key, was] of notes)
      if (!kept.has(key) && localStorage.getItem(key) === was) localStorage.removeItem(key);
  } catch {
    // They stay, and are small.
  }
}
function keepLanded(page: string, generations: readonly string[]) {
  try {
    const kept = [...landedIn(page), ...generations].slice(-LANDED);
    sessionStorage.setItem(landedKey(page), JSON.stringify(kept));
  } catch {
    // Without session storage the device store's own clearing is all there is.
  }
}
/** `value` made from `base` by one insertion (typing at one place): where, and what. */
function insertion(base: string, value: string): { at: number; text: string } | undefined {
  const from = [...base];
  const to = [...value];
  let head = 0;
  while (head < from.length && head < to.length && from[head] === to[head]) head++;
  let tail = 0;
  while (
    tail < from.length - head &&
    tail < to.length - head &&
    from[from.length - 1 - tail] === to[to.length - 1 - tail]
  )
    tail++;
  if (from.length - head - tail !== 0) return undefined;
  return { at: head, text: to.slice(head, to.length - tail).join('') };
}

/** The page already holds what `draft` would restore: its text, or more of the same typing. A
 * draft saved early in a run of typing, whose later saves a reload cut off while the whole run
 * landed, adds nothing, so it is not offered (#6795). */
export function heldByPage(draft: Pick<BlockDraft, 'base' | 'value'>, present: string): boolean {
  if (present === draft.value) return true;
  const typed = insertion(draft.base, draft.value);
  const page = insertion(draft.base, present);
  return (
    !!typed &&
    !!page &&
    typed.text !== '' &&
    typed.at === page.at &&
    page.text.startsWith(typed.text)
  );
}

/** If an earlier save of this insertion landed, only the rest is unsaved. Rebasing
 * on anything else would overwrite independent edits instead of merging them. */
export function recoveryBase(draft: Pick<BlockDraft, 'base' | 'value'>, present: string): string {
  return heldByPage({ base: draft.base, value: present }, draft.value) ? present : draft.base;
}

/** The stored drafts a reload offers: none whose text a tab of this browser saw land. */
export function restorable(page: string, drafts: readonly BlockDraft[]): BlockDraft[] {
  const landed = new Set(landedIn(page));
  return drafts.filter(
    ({ generation, target }) =>
      !landed.has(generation) && !noted(page, target).includes(generation),
  );
}

/** Plain text in the page's reading order. Drafts with no visible address follow in store order. */
export function blockDraftClipboardText(
  drafts: readonly BlockDraft[],
  blocks: Readonly<Record<string, BlockEntry>>,
): string {
  const { tree } = blockTree(blocks);
  const order = new Map(tree.flat().map((block, index) => [block.id, index]));
  const afterPage = order.size;
  const ranked = drafts.map((draft) => {
    const cell = draft.cell;
    if (!cell) return { draft, block: order.get(draft.id) ?? afterPage, row: -1, column: -1 };
    const table = tree.get(cell.table);
    const block = order.get(cell.table);
    const row = tree.rows(cell.table).findIndex((entry) => entry.id === draft.id);
    const column = table ? tableColumns(table.props).findIndex(({ id }) => id === cell.column) : -1;
    if (block === undefined || row < 0 || column < 0)
      return { draft, block: afterPage, row: -1, column: -1 };
    return { draft, block, row, column };
  });
  return ranked
    .sort((a, b) => a.block - b.block || a.row - b.row || a.column - b.column)
    .map(({ draft }) => draft.value)
    .join('\n\n');
}

export class BlockDraftSession {
  readonly latest = new Map<string, BlockDraft>();
  readonly targets = new Map<string, string>();
  readonly writes = new Map<string, Promise<boolean>>();
  readonly durable = new Set<string>();
  /** Each draft's own save while it is on its way. */
  private readonly saving = new WeakMap<BlockDraft, Promise<boolean>>();
  /** Drafts whose batch landed: none is saved from then on. */
  private readonly landed = new WeakSet<BlockDraft>();
  /** This tab's drafts in the order it made them, and each place's saved ones, oldest first. */
  private readonly order = new WeakMap<BlockDraft, number>();
  private made = 0;
  private readonly saved = new Map<string, BlockDraft[]>();
  constructor(
    readonly store: BlockDraftStore,
    readonly page: string,
  ) {}
  remember(id: string, cell: TableCell | undefined, base: string, value: string) {
    const address = JSON.stringify([id, cell?.table, cell?.column]);
    const target = this.targets.get(address) ?? crypto.randomUUID();
    this.targets.set(address, target);
    const draft = { id, cell, base, value, target, generation: crypto.randomUUID() };
    this.order.set(draft, ++this.made);
    this.latest.set(target, draft);
    this.durable.delete(target);
    if (!this.writes.has(target)) {
      const writing = this.writeLatest(target);
      this.writes.set(target, writing);
      void writing.finally(() => this.writes.delete(target));
    }
  }
  private async writeLatest(target: string): Promise<boolean> {
    while (true) {
      const draft = this.latest.get(target);
      if (!draft || this.landed.has(draft)) return true;
      const saving = this.store.save(this.page, draft).catch(() => false);
      this.saving.set(draft, saving);
      const ok = await saving;
      if (ok) this.saved.set(target, [...(this.saved.get(target) ?? []), draft].slice(-16));
      if (this.latest.get(target) !== draft) continue;
      if (ok) {
        this.durable.add(target);
        if (typeof window !== 'undefined')
          window.dispatchEvent(
            new CustomEvent('colab:block-draft-durable', { detail: { id: draft.id } }),
          );
      }
      if (this.latest.get(target) !== draft) continue;
      return ok;
    }
  }
  /** The newest draft kept for a place. */
  kept(id: string, cell: TableCell | undefined): BlockDraft | undefined {
    const target = this.targets.get(JSON.stringify([id, cell?.table, cell?.column]));
    return target === undefined ? undefined : this.latest.get(target);
  }
  /** The stored drafts to offer. One that this tab made is offered only while its text did not land and
   * no newer one of its place is kept: that one has what was typed since (#9757). */
  offers(drafts: readonly BlockDraft[]): BlockDraft[] {
    const own = new Set(this.targets.values());
    return restorable(this.page, drafts).filter(({ target, generation }) => {
      if (!own.has(target)) return true;
      const latest = this.latest.get(target);
      if (!latest || this.landed.has(latest)) return false;
      if (latest.generation === generation) return true;
      // The newer one could not be kept, so this is all that the device has.
      return !this.durable.has(target) && !this.writes.has(target);
    });
  }
  matching(id: string, cell: TableCell | undefined, value: string) {
    const draft = this.kept(id, cell);
    return draft && draft.value === value ? draft : undefined;
  }
  /** `draft`'s batch landed (or its text needs no recovery): the store drops it and anything older
   * for its place, after its own save if one is on its way, and never waits for a newer draft's
   * save. A newer draft typed meanwhile (a join right after a split) stays; until it is saved a
   * reload restores nothing that landed (#6749). */
  async admitted(draft: BlockDraft): Promise<boolean> {
    this.landed.add(draft);
    // At once: this text and every older one saved for its place are never a reload's to offer.
    const at = this.order.get(draft) ?? Infinity;
    const older = (this.saved.get(draft.target) ?? []).filter(
      (saved) => (this.order.get(saved) ?? 0) <= at,
    );
    const buried = [...new Set([draft, ...older])].map(({ generation }) => generation);
    keepLanded(this.page, buried);
    note(this.page, draft.target, [...noted(this.page, draft.target), ...buried]);
    this.saved.set(
      draft.target,
      (this.saved.get(draft.target) ?? []).filter((saved) => !older.includes(saved)),
    );
    await this.saving.get(draft);
    const newer = this.latest.get(draft.target);
    const keep = newer && newer !== draft && !this.landed.has(newer) ? newer.generation : undefined;
    if (!(await this.store.settle(this.page, draft.target, keep))) return false;
    unnote(this.page, draft.target, buried);
    if (this.latest.get(draft.target) !== draft) return false;
    this.latest.delete(draft.target);
    this.durable.delete(draft.target);
    return true;
  }
  async forget(id: string, cell: TableCell | undefined): Promise<boolean> {
    const target = this.targets.get(JSON.stringify([id, cell?.table, cell?.column]));
    const draft = target && this.latest.get(target);
    return draft ? this.admitted(draft) : true;
  }
  /** Text that neither the page nor the store has. The page has a landed draft's text, also while a
   * slow store still removes the draft (#9344). */
  unsafe() {
    return [...this.latest].some(
      ([target, draft]) => !this.durable.has(target) && !this.landed.has(draft),
    );
  }
  /** Waits for every save, one that begins meanwhile too. */
  async waitForStorage() {
    while (this.writes.size) await Promise.all(this.writes.values());
    return !this.unsafe();
  }
}
