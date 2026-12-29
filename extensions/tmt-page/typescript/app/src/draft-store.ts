import { decodeText, exactKeys, requireValue, text } from '@tmt/colab-client';
import type { ComposerEdit } from './components/message-composer-edit.js';
import { draftKey, legacyBlockDraftKey } from './keyring.js';
import { open, seal, type Sealed } from './local-seal.js';
import { MESSAGE_RECIPIENT_LIMIT } from './message-recipient.js';
import {
  deleteRecord,
  readAdmittedRecord,
  record,
  recordKeys,
  writeAdmittedRecord,
} from './storage.js';
import {
  COMMENT_BYTES,
  sameAnchor,
  validateAnchor,
  validateRef,
  type DiscussionRef,
  type ThreadAnchor,
} from './thread-records.js';
import { createContext } from 'react';

/** Recovery metadata is stored with the draft text, not in its identifier; `pendingFiles` says why
 * one thing is. */
export type StoredDraft = ComposerEdit & { destination?: DiscussionRef | ThreadAnchor };

/** The files of a send, as its words name them. */
export const PENDING_FILES = ['photo', 'photos', 'file', 'files'] as const;
export type PendingFiles = (typeof PENDING_FILES)[number];

/** What a copy's send had not stored yet. It stands in the key because an older tab refuses a page's
 * whole record for one field it does not know, and would lose every draft in it. */
export function pendingFiles(key: string): PendingFiles | undefined {
  const [, , files, more] = key.split(':');
  return more === undefined ? undefined : PENDING_FILES.find((name) => name === files);
}

/** The ID of the message that a copy is of: the message is written under it, so the page can tell that
 * this very message arrived, whatever its words are (#9419). */
export const copiedMessage = (key: string) => key.slice(key.lastIndexOf(':') + 1);

const sameDestination = (a: StoredDraft['destination'], b: StoredDraft['destination']) =>
  a && b && 'writer' in a && 'writer' in b
    ? a.writer === b.writer && a.id === b.id
    : !!a && !!b && !('writer' in a) && !('writer' in b) && sameAnchor(a, b);

/** Says that a copy's files are stored where the draft store refused to rename the copy. Without it a
 * message that went out would be called not sent (#9342). */
const filesStoredMark = (key: string) => `tmt:colab:files-stored:${key}`;
/** The files that a copy's send never stored, so its message was not sent. */
export function unsentFiles(key: string): PendingFiles | undefined {
  const files = pendingFiles(key);
  try {
    return files && localStorage.getItem(filesStoredMark(key)) === null ? files : undefined;
  } catch {
    return files;
  }
}

/** Recovery text is device-local and never authorizes another publication. */
export interface PendingMessageStore {
  retain(
    kind: 'chat' | 'comment',
    edit: ComposerEdit,
    destination?: DiscussionRef | ThreadAnchor,
    /** What still uploads: the message is not sent before that is stored. */
    files?: PendingFiles,
    /** The message's ID where its files already have one; `copiedMessage` reads it from the key. */
    message?: string,
  ): Promise<string | undefined>;
  /** The same answer is sent again to the same place: `key` stands for its earlier copies too. */
  replaces(key: string): Promise<void>;
  /** Its files are stored and its record is next: from here on it may have been sent. */
  uploaded(key: string): Promise<string>;
  /** Its message is stored and its agents are asked next. The words leave their box; the copy stays,
   * as it alone names the agents if the page goes before each was asked (#9803). */
  stored(key: string): Promise<void>;
  clear(key: string): Promise<void>;
  /** The send ended unrecorded: its copy is an unconfirmed message now. */
  settle(key: string): void;
  /** A retry records the same copy again. */
  resume(key: string): void;
  /** Whether the page has the copy's message after all: only its confirmation was lost. */
  arrived?(key: string): boolean;
}

/**
 * The recovery copies of sends this tab is still recording, and of sends it recorded (#7544). A
 * copy read back while its send is live, or after its send recorded, is no unconfirmed message;
 * one whose send ended unrecorded, or one an earlier tab left, is.
 */
const recording = new Set<string>();
const recorded = new Set<string>();
/** Copies whose words left their box already: the same words typed there since are another draft. */
const unboxed = new Set<string>();
const watchers = new Set<() => void>();
let revision = 0;
const touched = () => {
  revision += 1;
  for (const watch of watchers) watch();
};
export const sendCopies = {
  unconfirmed: (key: string) => !recording.has(key) && !recorded.has(key),
  subscribe(watch: () => void) {
    watchers.add(watch);
    return () => void watchers.delete(watch);
  },
  revision: () => revision,
};
export const PendingMessageContext = createContext<PendingMessageStore | undefined>(undefined);

export function pendingMessageStore(store: DraftStore, page: string): PendingMessageStore {
  return {
    async retain(kind, edit, destination, files, message = crypto.randomUUID()) {
      const key = `unconfirmed:${kind}:${files ? `${files}:` : ''}${message}`;
      const draft = kind === 'comment' && destination ? { ...edit, destination } : edit;
      recording.add(key);
      recorded.delete(key);
      touched();
      const kept = await store.apply(page, new Map([[key, draft]])).catch(() => false);
      if (kept) return key;
      recording.delete(key);
      touched();
      return undefined;
    },
    async replaces(key) {
      const drafts = await store.load(page).catch(() => undefined);
      const copy = drafts?.get(key);
      if (!copy) return;
      const earlier = [...drafts!].flatMap(([other, { value, destination }]) =>
        other !== key &&
        other.startsWith('unconfirmed:comment:') &&
        sendCopies.unconfirmed(other) &&
        value === copy.value &&
        sameDestination(destination, copy.destination)
          ? [other]
          : [],
      );
      if (!earlier.length) return;
      if (!(await store.apply(page, new Map(earlier.map((other) => [other, null]))))) return;
      for (const other of earlier) recorded.add(other);
      touched();
    },
    async uploaded(key) {
      const files = pendingFiles(key);
      if (!files) return key;
      const keep = () => {
        try {
          localStorage.setItem(filesStoredMark(key), '1');
        } catch {
          // This browser keeps nothing now: there is no other place to say it.
        }
        return key;
      };
      const draft = (await store.load(page).catch(() => undefined))?.get(key);
      if (!draft) return keep();
      const next = key.replace(`:${files}:`, ':');
      recording.add(next);
      recorded.delete(next);
      const moved = new Map([
        [key, null],
        [next, draft],
      ]);
      if (!(await store.apply(page, moved).catch(() => false))) {
        recording.delete(next);
        return keep();
      }
      recorded.add(key);
      recording.delete(key);
      touched();
      return next;
    },
    async stored(key) {
      recording.delete(key);
      recorded.add(key);
      touched();
      const copy = (await store.load(page).catch(() => undefined))?.get(key);
      if (copy && (await store.apply(page, new Map([[key, copy]]), true))) unboxed.add(key);
    },
    async clear(key) {
      recording.delete(key);
      recorded.add(key);
      touched();
      if (await store.apply(page, new Map([[key, null]]), !unboxed.delete(key)))
        try {
          localStorage.removeItem(filesStoredMark(key));
        } catch {
          // The copy is gone, and nothing reads its mark.
        }
    },
    settle(key) {
      recording.delete(key);
      touched();
    },
    resume(key) {
      recording.add(key);
      touched();
    },
  };
}

/** Unsent drafts kept per page; the oldest is dropped first. */
export const DRAFTS_PER_PAGE = 32;
const TARGET_BYTES = 64 * 1024;
/** Bounds one page's decrypted record, which is always read and written whole. */
const RECORD_BYTES = 3 * 1024 * 1024;
/** A write reads, opens and seals the page's whole record. The next one waits ten times as long as the
 * last one took, so that typing beside a large record stays quick, and never longer than this. */
const WRITE_PAUSE_MAX_MS = 400;
/** Record names read at once when an earlier pairing's drafts are looked for. */
const SCAN = 256;

/**
 * Device-local persistence behind the page's in-memory drafts. A target is the owner's
 * draft key (`writer:id` for a thread, the quote selector JSON, or `chat`). Persisted
 * bytes are never sent, authorize nothing and are not a second committed-comment model.
 */
export interface DraftStore {
  /** The saved drafts, or `undefined` when device storage cannot be read. */
  load(page: string): Promise<ReadonlyMap<string, StoredDraft> | undefined>;
  /** Applies the changes (`null` removes) on top of what is stored. True only once durable.
   * `sent`: each changed recovery copy is one of a recorded message, so the same words leave its box. */
  apply(
    page: string,
    changes: ReadonlyMap<string, StoredDraft | null>,
    sent?: boolean,
  ): Promise<boolean>;
  /**
   * Moves here what an earlier pairing of the same owner in this browser kept for the page, and
   * returns it (#8014). Marks this pairing as the owner's for the next one.
   * `check` throws once the space's owner is no longer proven; a target that is `taken` stays
   * where it is, as newer words have its place.
   */
  adopt?(
    page: string,
    check: () => void,
    taken: (target: string) => boolean,
  ): Promise<ReadonlyMap<string, StoredDraft>>;
}

/** A nonblank, deliberately edited message is a draft; a creator seed alone is not. */
export function persistable(edit: ComposerEdit): boolean {
  return edit.edited !== false && edit.value.trim() !== '';
}

function validEdit(value: unknown, target: string): StoredDraft {
  requireValue(value !== null && typeof value === 'object' && !Array.isArray(value));
  const fields = value as Record<string, unknown>;
  requireValue(
    Reflect.ownKeys(fields).every(
      (k) =>
        k === 'value' ||
        k === 'mentions' ||
        k === 'edited' ||
        (k === 'destination' && target.startsWith('unconfirmed:comment:')),
    ),
  );
  const body = fields.value;
  requireValue(typeof body === 'string' && text(body).length <= COMMENT_BYTES);
  const edit: StoredDraft = { value: body as string };
  if (Object.hasOwn(fields, 'edited')) {
    requireValue(typeof fields.edited === 'boolean');
    edit.edited = fields.edited as boolean;
  }
  if (Object.hasOwn(fields, 'mentions')) {
    const mentions = fields.mentions;
    requireValue(Array.isArray(mentions) && mentions.length <= MESSAGE_RECIPIENT_LIMIT);
    edit.mentions = (mentions as unknown[]).map((mention) => {
      exactKeys(mention, ['key', 'range']);
      requireValue(
        mention.key !== null && typeof mention.key === 'object' && !Array.isArray(mention.key),
      );
      exactKeys(
        mention.key,
        Object.hasOwn(mention.key, 'machine') ? ['machine', 'agent'] : ['agent'],
      );
      exactKeys(mention.range, ['start', 'end']);
      const { machine, agent } = mention.key as Record<string, unknown>;
      const { start, end } = mention.range as Record<string, unknown>;
      if (Object.hasOwn(mention.key, 'machine'))
        requireValue(typeof machine === 'string' && machine.length > 0 && machine.length <= 64);
      requireValue(typeof agent === 'string' && agent.length > 0 && agent.length <= 64);
      requireValue(Number.isSafeInteger(start) && Number.isSafeInteger(end));
      requireValue((start as number) >= 0 && (start as number) < (end as number));
      requireValue((end as number) <= (body as string).length);
      return {
        key: {
          ...(machine !== undefined ? { machine: machine as string } : {}),
          agent: agent as string,
        },
        range: { start: start as number, end: end as number },
      };
    });
  }
  if (Object.hasOwn(fields, 'destination')) {
    const destination = fields.destination;
    if (destination && typeof destination === 'object' && Object.hasOwn(destination, 'writer'))
      validateRef(destination);
    else validateAnchor(destination);
    edit.destination = destination;
  }
  return edit;
}

/** A strict, ordered decode. Any malformed entry rejects the whole record. */
function decodeRecord(bytes: Uint8Array): Map<string, StoredDraft> {
  const parsed: unknown = JSON.parse(decodeText(bytes));
  exactKeys(parsed, ['v', 'drafts']);
  const { v, drafts } = parsed as { v: unknown; drafts: unknown };
  requireValue(v === 1 && Array.isArray(drafts) && drafts.length <= DRAFTS_PER_PAGE);
  const result = new Map<string, StoredDraft>();
  for (const entry of drafts as unknown[]) {
    exactKeys(entry, ['target', 'edit']);
    const { target, edit } = entry as { target: unknown; edit: unknown };
    requireValue(typeof target === 'string' && target.length > 0);
    requireValue(text(target as string).length <= TARGET_BYTES && !result.has(target as string));
    result.set(target as string, validEdit(edit, target as string));
  }
  return result;
}

function encodeRecord(drafts: ReadonlyMap<string, StoredDraft>): Uint8Array<ArrayBuffer> {
  return text(
    JSON.stringify({
      v: 1,
      drafts: [...drafts].map(([target, edit]) => ({ target, edit })),
    }),
  );
}

const fits = (drafts: ReadonlyMap<string, StoredDraft>) =>
  drafts.size <= DRAFTS_PER_PAGE && encodeRecord(drafts).length <= RECORD_BYTES;

/** The draft's key of the place that a recovery copy was sent to. */
function placeOf(key: string, { destination }: StoredDraft): string | undefined {
  if (key.startsWith('unconfirmed:chat:')) return 'chat';
  if (!key.startsWith('unconfirmed:comment:') || !destination) return undefined;
  return 'writer' in destination
    ? `${destination.writer}:${destination.id}`
    : JSON.stringify(destination);
}

/** The newest drafts that fit the per-page count and byte bounds. */
function bounded(drafts: Map<string, StoredDraft>): Map<string, StoredDraft> {
  while (
    drafts.size > DRAFTS_PER_PAGE ||
    (drafts.size > 1 && encodeRecord(drafts).length > RECORD_BYTES)
  ) {
    // Never silently evict an interrupted send. Refuse another recovery write if all entries
    // are unconfirmed. A deliberate second Send can still publish without recovery.
    const oldest = [...drafts.keys()].find((key) => !key.startsWith('unconfirmed:'));
    if (oldest === undefined) throw new Error('Unconfirmed messages fill draft storage');
    drafts.delete(oldest);
  }
  return drafts;
}

/** Encrypts one record per space, device and page with the device-local draft key. */
export class LocalDraftStore implements DraftStore {
  constructor(
    readonly space: string,
    readonly device: string,
  ) {}
  #scope(page: string, device = this.device) {
    return ['tmt-colab-drafts-v1', this.space, device, page];
  }
  #record(page: string, device = this.device) {
    return `drafts:${this.space}:${device}:${page}`;
  }
  async #read(page: string): Promise<Map<string, StoredDraft>> {
    const stored = await record<Sealed>(this.#record(page));
    if (stored === undefined) return new Map();
    try {
      return decodeRecord(
        await open(await draftKey(this.device), this.#scope(page), stored, RECORD_BYTES),
      );
    } catch {
      // A corrupt, foreign-scope or unknown-version record has no usable draft; the next
      // write replaces it. Key and storage faults surface from the caller's own reads.
      return new Map();
    }
  }
  async load(page: string) {
    try {
      return await this.#read(page);
    } catch {
      return undefined;
    }
  }
  async apply(page: string, changes: ReadonlyMap<string, StoredDraft | null>, sent = false) {
    try {
      return await navigator.locks.request(`colab-drafts:${this.#record(page)}`, async () => {
        const drafts = await this.#read(page);
        for (const [target, edit] of changes) {
          // A recorded message's words leave their box in the write that settles its copy: a page that
          // goes between the two would put a sent message back into the box.
          const copy = sent ? drafts.get(target) : undefined;
          const place = copy && placeOf(target, copy);
          if (place !== undefined && drafts.get(place)?.value === copy!.value) drafts.delete(place);
          // An update moves to the newest position so the oldest is the one dropped.
          drafts.delete(target);
          if (edit !== null)
            drafts.set(
              target,
              validEdit(
                {
                  ...edit,
                  ...(edit.mentions
                    ? {
                        mentions: edit.mentions.map(
                          ({ defaultCreator: _defaultCreator, ...mention }) => mention,
                        ),
                      }
                    : {}),
                },
                target,
              ),
            );
        }
        const kept = bounded(drafts);
        // When unconfirmed sends fill the record, don't report a new draft as stored if
        // protecting those sends forced the new draft out.
        if (
          [...kept.keys()].some((key) => key.startsWith('unconfirmed:')) &&
          [...changes].some(([target, edit]) => edit !== null && !kept.has(target))
        )
          return false;
        const sealed = await seal(
          await draftKey(this.device),
          this.#scope(page),
          encodeRecord(kept),
        );
        await record(this.#record(page), sealed);
        return true;
      });
    } catch {
      return false;
    }
  }
  /** Says that a pairing was proven to be the owner's. The space ID is made from the owner's key, so
   * the device is all it has to name. */
  #ownerMark(device: string) {
    return `draft-owner:${this.space}:${device}`;
  }
  async adopt(page: string, check: () => void, taken: (target: string) => boolean) {
    // Marked while it is proven, for the pairing after this one.
    await writeAdmittedRecord(this.#ownerMark(this.device), true, check);
    const moved = new Map<string, StoredDraft>();
    const prefix = `drafts:${this.space}:`;
    for (let after: string | undefined; ;) {
      const names = await recordKeys(prefix, after, SCAN, check);
      for (const name of names) {
        const [from, of, more] = String(name).slice(prefix.length).split(':');
        if (!from || from === this.device || of !== page || more !== undefined) continue;
        try {
          // Another person may have paired in this browser: their words are never offered.
          if ((await readAdmittedRecord(this.#ownerMark(from), check)) !== true) continue;
          for (const [target, edit] of await this.#adoptFrom(from, page, check, taken))
            moved.set(target, edit);
        } catch {
          check(); // One record that cannot be opened stays, and hides no other.
        }
      }
      if (names.length < SCAN) return moved;
      after = String(names.at(-1));
    }
  }
  /** Copies first and removes after, each under its own record's lock: a stop between the two
   * leaves the text twice, never nowhere, and two tabs cannot wait for each other. */
  async #adoptFrom(
    from: string,
    page: string,
    check: () => void,
    taken: (target: string) => boolean,
  ) {
    const oldName = this.#record(page, from);
    const key = await legacyBlockDraftKey(from, check);
    const readOld = async () => {
      const sealed = await readAdmittedRecord<Sealed>(oldName, check);
      if (!key || !sealed) return new Map<string, StoredDraft>();
      return decodeRecord(await open(key, this.#scope(page, from), sealed, RECORD_BYTES));
    };
    const old = await readOld();
    const moved = new Map<string, StoredDraft>();
    if (!old.size) return moved;
    const done = await navigator.locks.request(`colab-drafts:${this.#record(page)}`, async () => {
      let kept = await this.#read(page);
      const copied = new Map<string, StoredDraft>();
      // The newest first, for as long as there is room beside this pairing's own.
      for (const [target, edit] of [...old].reverse()) {
        const own = kept.get(target);
        if (own ? own.value !== edit.value : taken(target)) continue;
        const next = own ? kept : new Map([[target, edit], ...kept]);
        if (!fits(next)) break;
        kept = next;
        copied.set(target, edit);
      }
      if (copied.size)
        await writeAdmittedRecord(
          this.#record(page),
          await seal(await draftKey(this.device), this.#scope(page), encodeRecord(kept)),
          check,
        );
      return copied;
    });
    for (const [target, edit] of done) if (!taken(target)) moved.set(target, edit);
    await navigator.locks.request(`colab-drafts:${oldName}`, async () => {
      const rest = await readOld();
      for (const [target, edit] of moved)
        if (rest.get(target)?.value === edit.value) rest.delete(target);
      if (rest.size)
        await writeAdmittedRecord(
          oldName,
          await seal(key!, this.#scope(page, from), encodeRecord(rest)),
          check,
        );
      else {
        check();
        await deleteRecord(oldName);
      }
    });
    return moved;
  }
}

/** Drafts that a Send had copied when the page went, and not yet taken out of their box. The copy
 * stands for the message, so the same words are not offered twice. */
export function copiedDrafts(drafts: ReadonlyMap<string, StoredDraft>): string[] {
  return [...drafts].flatMap(([key, copy]) => {
    const place = placeOf(key, copy);
    return place !== undefined && drafts.get(place)?.value === copy.value ? [place] : [];
  });
}

/**
 * One page's coalesced writes. `set` stores the latest value per target at once, or as soon as the
 * write before it allows: a page can go right after the last key. `flush` stores without a pause.
 * A failed flush keeps the changes queued so a later one retries, never claiming
 * durability it did not confirm.
 */
export class DraftSession {
  #pending = new Map<string, ComposerEdit | null>();
  /** Targets stored or queued for storage, so clearing an unsaved draft costs no write. */
  #present = new Set<string>();
  #timer: ReturnType<typeof setTimeout> | undefined;
  #next = 0;
  #chain: Promise<unknown> = Promise.resolve();
  #closed = false;
  constructor(
    readonly store: DraftStore,
    readonly page: string,
    readonly failed: (failed: boolean) => void,
  ) {}
  async load() {
    const saved = await this.store.load(this.page);
    for (const target of saved?.keys() ?? []) this.#present.add(target);
    const copied = saved ? copiedDrafts(saved) : [];
    if (!saved || !copied.length) return saved;
    const left = new Map(saved);
    for (const target of copied) {
      left.delete(target);
      if (!this.#pending.has(target)) this.set(target, null);
    }
    return left;
  }
  /** What an earlier pairing kept for this page, now this pairing's own. `owner` is the session in
   * which this device is proven to be the space owner's; without one nothing is even looked for. */
  async adopt(owner: () => object | undefined, taken: (target: string) => boolean) {
    const session = owner();
    if (!session) return undefined;
    await this.flush();
    const adopted = await this.store.adopt?.(
      this.page,
      () => {
        if (this.#closed || owner() !== session) throw new Error('Owner draft admission ended');
      },
      (target) => this.#pending.has(target) || taken(target),
    );
    for (const target of adopted?.keys() ?? []) this.#present.add(target);
    return adopted;
  }
  set(target: string, edit: ComposerEdit | null) {
    if (this.#closed) return;
    if (edit !== null && persistable(edit)) {
      this.#present.add(target);
      this.#pending.set(target, structuredClone(edit));
    } else {
      if (!this.#present.delete(target)) return;
      // A send can finish and the page reload before the typing delay expires.
      // Queue removal now, serialized behind any write already in flight.
      this.#pending.set(target, null);
      void this.flush();
      return;
    }
    this.#timer ??= setTimeout(
      () => void this.flush(),
      Math.max(0, this.#next - performance.now()),
    );
  }
  flush(): Promise<void> {
    clearTimeout(this.#timer);
    this.#timer = undefined;
    this.#chain = this.#chain.then(async () => {
      if (!this.#pending.size) return;
      const batch = this.#pending;
      this.#pending = new Map();
      const started = performance.now();
      const durable = await this.store.apply(this.page, batch);
      const ended = performance.now();
      this.#next = ended + Math.min((ended - started) * 10, WRITE_PAUSE_MAX_MS);
      if (!durable) {
        // Anything typed since the failed attempt is newer than the batch.
        for (const [target, edit] of batch)
          if (!this.#pending.has(target)) this.#pending.set(target, edit);
      }
      this.failed(!durable);
    });
    return this.#chain as Promise<void>;
  }
  /** Stops accepting changes after a final best-effort write. */
  close(): Promise<void> {
    const last = this.flush();
    this.#closed = true;
    return last;
  }
}
