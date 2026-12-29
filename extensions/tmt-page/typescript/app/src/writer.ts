import {
  binary,
  decimal,
  encodeBinary,
  Envelope,
  equal,
  exactKeys,
  generatedId,
  requireValue,
} from '@tmt/colab-client';
import { Connection } from './connection.js';
import {
  type JsonValue,
  type OwnRoot,
  type OwnRecord,
  OWN_RECORDS,
  UPDATE_BYTES,
} from './fold-protocol.js';
import type { ObjectEntry } from './objects.js';
import { citedRevision } from './admission.js';
import { currentEntry, sealOwnUpdate, sealedKind, sealedRevision } from './own-seal.js';
import { record as durableRecord } from './storage.js';
import {
  OwnAppendRefused,
  OwnCheckpointRefused,
  OwnRecordConflict,
  publicationSequence,
  type OwnPublicationReceipt,
} from './own-publication.js';
interface SavedWriter {
  pending: { id: string; entry: ObjectEntry } | null;
  completed: string[];
}
/** What combining this device's own stream did: `merged` updates now sit in one checkpoint at
 * `through`, nothing was there to combine, or the stream could not be combined (its state would
 * not fit one checkpoint, did not decode back identically, or the serve did not take it). */
export type OwnCompaction =
  | { outcome: 'combined'; merged: number; through: number }
  | { outcome: 'nothing' }
  | { outcome: 'not-combined' };
function ownCompaction(value: unknown): OwnCompaction {
  requireValue(typeof value === 'object' && value !== null && !Array.isArray(value));
  const raw = value as Record<string, unknown>;
  if (raw.outcome === 'combined') {
    exactKeys(raw, ['outcome', 'merged', 'through']);
    requireValue(
      Number.isSafeInteger(raw.merged) &&
        (raw.merged as number) > 0 &&
        Number.isSafeInteger(raw.through) &&
        (raw.through as number) >= (raw.merged as number),
    );
    return { outcome: 'combined', merged: raw.merged as number, through: raw.through as number };
  }
  exactKeys(raw, ['outcome']);
  requireValue(raw.outcome === 'nothing' || raw.outcome === 'not-combined');
  return { outcome: raw.outcome as 'nothing' | 'not-combined' };
}
const COMPACT_RELAY_MS = 30_000;
/** Covers one append whose receipt is lost (10 s) and its settlement on the next connection. */
const SUBMIT_RELAY_MS = 30_000;
/** What a sender is told when its edit was not accepted. */
const notAccepted = (refused: boolean, conflict = false) =>
  conflict
    ? new OwnRecordConflict()
    : refused
      ? new OwnAppendRefused('CONFLICT')
      : new Error('Edit was not accepted; reconnect before retrying');

/** Where a writer keeps its state: the app's durable records, or, for a link session that stores
 * nothing in the owner app's records, memory that lasts as long as the tab. */
export interface WriterRecords {
  <T>(key: string): Promise<T | undefined>;
  <T>(key: string, value: T): Promise<void>;
}
export function memoryRecords(): WriterRecords {
  const kept = new Map<string, unknown>();
  return (async (key: string, ...values: unknown[]) => {
    if (values.length === 0) return kept.get(key);
    kept.set(key, structuredClone(values[0]));
  }) as WriterRecords;
}

/** A lifetime Web Lock owns this device stream. Other tabs relay plaintext
 * update bytes; the leader validates them before signing, and persists exact
 * ciphertext before send. Interrupted appends retry stored bytes, never reseal. */
export class Writer {
  #channel: BroadcastChannel;
  #controller = new AbortController();
  #release!: () => void;
  #leader = false;
  #closed = false;
  /** A write of this page is sealed and not known to be stored. */
  #unfinished = false;
  get unfinished() {
    return this.#unfinished;
  }
  #tasks = Promise.resolve();
  #working = new Map<string, Promise<void>>();
  /** A tab that asked is answered from here when its answer was lost and it asks again. */
  #combined = new Map<string, OwnCompaction>();
  #compactions = new Map<
    string,
    {
      resolve(result: OwnCompaction): void;
      reject(error: Error): void;
      timer: ReturnType<typeof setTimeout>;
    }
  >();
  #pending = new Map<
    string,
    {
      seq: string | null;
      /** The leader said the serve refused this append because its sequence was taken. */
      refused: boolean;
      /** The leader said a key of this write already holds a different value. */
      conflict: boolean;
      resolve(receipt: OwnPublicationReceipt): void;
      reject(error: Error): void;
      timer: ReturnType<typeof setTimeout>;
    }
  >();
  constructor(
    readonly key: string,
    readonly connection: () => Promise<Connection>,
    private readonly record: WriterRecords = durableRecord,
    /** The connection after `lost`: it can take a moment until the page has one. */
    private readonly after: (lost: Connection) => Promise<Connection> = connection,
    /** Whether a write that was left unfinished is finished at once, not by the next write. */
    private readonly finishes: () => Promise<boolean> = async () => false,
  ) {
    this.#channel = new BroadcastChannel(key);
    this.#channel.onmessage = (event) => {
      try {
        const value = event.data;
        if (value?.type === 'submit' && this.#leader) {
          exactKeys(value, ['type', 'id', 'update']);
          void this.#accept(value.id, value.update);
        } else if (value?.type === 'compact' && this.#leader) {
          exactKeys(value, ['type', 'id']);
          requireValue(typeof value.id === 'string');
          generatedId(value.id);
          void this.#acceptCompact(value.id);
        } else if (value?.type === 'compacted') {
          exactKeys(value, ['type', 'id', 'result']);
          requireValue(typeof value.id === 'string');
          generatedId(value.id);
          const pending = this.#compactions.get(value.id);
          if (!pending) return;
          const result = ownCompaction(value.result);
          this.#compactions.delete(value.id);
          clearTimeout(pending.timer);
          pending.resolve(result);
        } else if (value?.type === 'publication-receipt') {
          // Diagnostic metadata never acknowledges a write or changes admission. The ordinary
          // result stays unchanged, including for a tab still running the previous app assets.
          exactKeys(value, ['type', 'id', 'seq']);
          requireValue(typeof value.id === 'string' && publicationSequence(value.seq));
          const pending = this.#pending.get(value.id);
          if (pending) pending.seq = value.seq;
        } else if (value?.type === 'append-refused') {
          // Like the receipt above, a hint that rides ahead of the ordinary result: a tab still
          // running the previous app assets ignores it and reads a plain failure.
          exactKeys(value, ['type', 'id']);
          requireValue(typeof value.id === 'string');
          const pending = this.#pending.get(value.id);
          if (pending) pending.refused = true;
        } else if (value?.type === 'record-conflict') {
          // The same kind of hint: a tab still running the previous app assets reads a plain failure.
          exactKeys(value, ['type', 'id']);
          requireValue(typeof value.id === 'string');
          const pending = this.#pending.get(value.id);
          if (pending) pending.conflict = true;
        } else if (value?.type === 'result') {
          exactKeys(value, ['type', 'id', 'ok']);
          requireValue(typeof value.id === 'string');
          generatedId(value.id);
          requireValue(typeof value.ok === 'boolean');
          const pending = this.#pending.get(value.id);
          if (!pending) return;
          this.#pending.delete(value.id);
          clearTimeout(pending.timer);
          if (value.ok) {
            pending.resolve({ seq: pending.seq });
          } else pending.reject(notAccepted(pending.refused, pending.conflict));
        }
      } catch {
        /* Untrusted relay messages never become signed updates. */
      }
    };
    const lifetime = new Promise<void>((resolve) => {
      this.#release = resolve;
    });
    void navigator.locks
      .request(key, { signal: this.#controller.signal }, async () => {
        if (this.#closed) return;
        this.#leader = true;
        this.#tasks = this.#tasks.then(() => this.#finishInterrupted()).catch(() => {});
        await lifetime;
        await this.#tasks; // No second leader until outstanding durable work has settled.
        this.#leader = false;
      })
      .catch(() => {
        if (!this.#closed) this.close();
      });
  }
  #accept(id: unknown, bytes: unknown): Promise<void> {
    try {
      requireValue(typeof id === 'string');
      generatedId(id);
      requireValue(
        bytes instanceof Uint8Array && bytes.length <= UPDATE_BYTES && this.#working.size < 8,
      );
    } catch {
      return Promise.resolve();
    }
    const name = id as string,
      update = (bytes as Uint8Array).slice();
    const existing = this.#working.get(name);
    if (existing) {
      update.fill(0);
      return existing;
    }
    const task = this.#tasks.then(() => this.#write(name, update));
    this.#tasks = task.then(
      () => {},
      () => {},
    );
    const completed = task
      .then(
        (seq) => this.#result(name, true, seq),
        (error) =>
          this.#result(
            name,
            false,
            null,
            error instanceof OwnAppendRefused,
            error instanceof OwnRecordConflict,
          ),
      )
      .finally(() => {
        update.fill(0);
        this.#working.delete(name);
      });
    this.#working.set(name, completed);
    return completed;
  }
  #result(id: string, ok: boolean, seq: string | null = null, refused = false, conflict = false) {
    if (this.#closed) return;
    if (ok && seq !== null) this.#channel.postMessage({ type: 'publication-receipt', id, seq });
    if (refused) this.#channel.postMessage({ type: 'append-refused', id });
    if (conflict) this.#channel.postMessage({ type: 'record-conflict', id });
    this.#channel.postMessage({ type: 'result', id, ok });
    const pending = this.#pending.get(id);
    if (pending) {
      this.#pending.delete(id);
      clearTimeout(pending.timer);
      if (ok) pending.resolve({ seq });
      else pending.reject(notAccepted(refused, conflict));
    }
  }
  /** Finishes a write that an earlier connection or page left: what waits for it, such as asking
   * an agent again, may have nothing else to write (#9795). A failure leaves the exact bytes. */
  async #finishInterrupted() {
    if (!(await this.record<SavedWriter>(this.key))?.pending || !(await this.finishes())) return;
    this.#unfinished = true;
    await this.#surviving(async (c) => {
      await c.ready;
      requireValue(!this.#closed);
      await this.#settled(c);
    });
    this.#unfinished = false;
  }
  /** The saved writer state with any interrupted append finished first: exact stored bytes are
   * retried, never resealed. */
  async #settled(c: Connection, current?: string): Promise<SavedWriter> {
    const state = (await this.record<SavedWriter>(this.key)) ?? { pending: null, completed: [] };
    exactKeys(state, ['pending', 'completed']);
    requireValue(
      Array.isArray(state.completed) &&
        state.completed.length <= 64 &&
        (state.pending === null ||
          (typeof state.pending === 'object' && !Array.isArray(state.pending))),
    );
    state.completed.forEach(generatedId);
    if (state.pending) {
      exactKeys(state.pending, ['id', 'entry']);
      generatedId(state.pending.id);
      state.pending.entry = currentEntry(state.pending.entry);
      const mine = c.objects.head(c.admission.registration.deviceId);
      if (
        mine.seq === decimal(state.pending.entry.seq) &&
        equal(mine.hash, binary(state.pending.entry.envelopeHash, 32, 32))
      ) {
        // It landed and only its receipt was lost: the catch-up of this session shows exactly these
        // bytes at the stream's head. Nothing is sent again, whatever the membership log says now,
        // and a retry of the same write finds it done.
        state.completed.push(state.pending.id);
        state.completed = state.completed.slice(-64);
        state.pending = null;
        await this.record(this.key, state);
        return state;
      }
      const sealed = sealedRevision(state.pending.entry);
      try {
        // Includes signature/scope/authority checks on restored data.
        await this.#append(c, state, state.pending.entry);
      } catch (error) {
        // A checkpoint saved before the serve's fold refused it (#4275) is replayed here by every
        // later write. It was never stored and covers no update that is not already in the
        // stream, so it is dropped and the write that found it goes on at the stream's head.
        // Only a checkpoint is dropped, never an update.
        if (
          error instanceof OwnCheckpointRefused &&
          sealedKind(state.pending.entry) === 'checkpoint'
        ) {
          state.pending = null;
          await this.record(this.key, state);
          return state;
        }
        // The serve admits an append sealed under an earlier revision when the statements it missed
        // only concern other pages (colab-v1, "Append at an earlier membership revision"), so these
        // bytes are always offered first. It answers `RESYNC_REQUIRED` for any other change; once
        // this session has caught up past the revision they cite, no retry can change that answer,
        // because the revision is part of the signed header. Whoever still waits on it is told it
        // was refused, as for a taken sequence; the next write seals at the stream's head under the
        // current revision, and a retry of the same write is that next write.
        if (
          !(
            error instanceof Error &&
            error.message === 'RESYNC_REQUIRED' &&
            sealed < citedRevision(c.admission)
          )
        )
          throw error;
        const dropped = state.pending.id;
        state.pending = null;
        await this.record(this.key, state);
        if (dropped !== current) this.#result(dropped, false, null, true);
        throw error;
      }
      state.completed.push(state.pending.id);
      state.completed = state.completed.slice(-64);
      state.pending = null;
      await this.record(this.key, state);
    }
    return state;
  }
  /** Append a sealed entry. When the serve answers that its sequence is taken (`OwnAppendRefused`),
   * it was never stored, so it leaves the saved state and the refusal goes to its sender, whose
   * next write seals at the stream's new head. Every other failure leaves the exact bytes to be
   * retried: the serve may hold them. */
  async #append(c: Connection, state: SavedWriter, entry: ObjectEntry) {
    try {
      await c.append(entry);
    } catch (error) {
      if (error instanceof OwnAppendRefused) {
        state.pending = null;
        await this.record(this.key, state);
      }
      throw error;
    }
  }
  /** Runs one step of a write, once more on the replacement when its connection is replaced. What
   * the step fails with does not matter: closing a connection wipes its keys, so a step caught
   * halfway can fail on any of its checks. Only a refusal is an answer, which closes a link
   * session's connection too: its sender is told, and nothing is sent for them. */
  async #surviving<T>(step: (c: Connection) => Promise<T>): Promise<T> {
    const c = await this.connection();
    try {
      return await step(c);
    } catch (error) {
      if (c.active || error instanceof OwnAppendRefused) throw error;
      const replacement = await this.after(c);
      if (replacement === c) throw error;
      return await step(replacement);
    }
  }
  /** The serve may hold the append of a replaced connection: the replacement's catch-up says so at
   * the stream's head, and otherwise the same saved bytes go once more, which the serve admits at
   * most once at that sequence. A write that was not sealed yet starts on the replacement. */
  async #write(id: string, update: Uint8Array) {
    requireValue(!this.#closed && this.#leader);
    return this.#surviving((c) => this.#writeOn(c, id, update));
  }
  async #writeOn(c: Connection, id: string, update: Uint8Array) {
    await c.ready;
    requireValue(!this.#closed);
    const state = await this.#settled(c, id);
    this.#unfinished = false;
    if (state.completed.includes(id)) return null;
    const entry = await c.run(async () => {
      // Own records are immutable and this leader orders every append of the stream, so a write
      // to a key the stream already holds with a different value is refused here, before
      // anything is sealed, whichever tab wrote the first value. Two tabs are two Yjs clients:
      // admitting the second value would let the higher client ID win, not the first write. The
      // admitted document is current here: writes run one at a time and `append` resolves only
      // after the connection has admitted its receipt, ahead of the next write in `c.run`.
      const held = await c.fold.run({
        type: 'own-conflict',
        writer: c.admission.registration.deviceId,
        update,
      });
      if (held.update.length > 0) throw new OwnRecordConflict();
      await c.fold.run({
        type: 'check',
        updates: [],
        own: [{ writer: c.admission.registration.deviceId, update }],
      });
      const a = c.admission,
        head = c.objects.head(a.registration.deviceId);
      const entry = await sealOwnUpdate(a, head, update, (_device, revision) =>
        a.ownAuthor(revision),
      );
      requireValue(c.active && !this.#closed);
      return entry;
    });
    state.pending = { id, entry };
    await this.record(this.key, state);
    this.#unfinished = true;
    requireValue(!this.#closed);
    await this.#append(c, state, entry);
    this.#unfinished = false;
    state.pending = null;
    state.completed.push(id);
    state.completed = state.completed.slice(-64);
    await this.record(this.key, state);
    return entry.seq;
  }
  /** Combine this device's own stream into a checkpoint at its head. Only the leader tab runs it,
   * in the same queue as this device's writes, so no update of its own can land in between. */
  async #compactOwn(): Promise<OwnCompaction> {
    requireValue(!this.#closed && this.#leader);
    const c = await this.connection();
    await c.ready;
    const state = await this.#settled(c);
    const device = c.admission.registration.deviceId;
    const merged = c.objects.tail(device);
    if (merged === 0) return { outcome: 'nothing' };
    const entry = await c.run(async () => {
      const encoded = await c.fold.run({ type: 'encode-own', writer: device });
      try {
        // An empty encoding means the worker would not vouch for it: publish nothing.
        if (encoded.update.length === 0) return null;
        const a = c.admission,
          head = c.objects.head(device);
        requireValue(a.root !== null && c.objects.tail(device) === merged);
        const membershipRevision = citedRevision(a).toString();
        await a.ownAuthor(membershipRevision);
        const envelope = await Envelope.seal(
          {
            space: a.space,
            page: a.page,
            epoch: a.epoch,
            kind: 'checkpoint',
            namespace: 'own',
            authorDevice: device,
            membershipRevision,
            streamSeq: head.seq.toString(),
            prevHash: head.hash,
          },
          a.root,
          a.registration.keys.sign,
          encoded.update,
        );
        requireValue(c.active && !this.#closed);
        return {
          seq: head.seq.toString(),
          envelopeHash: encodeBinary(await envelope.hash()),
          envelope: encodeBinary(envelope.toBytes()),
        };
      } finally {
        encoded.update.fill(0);
      }
    });
    if (!entry) return { outcome: 'not-combined' };
    const id = crypto.randomUUID();
    state.pending = { id, entry };
    await this.record(this.key, state);
    requireValue(!this.#closed);
    try {
      await this.#append(c, state, entry);
    } catch (error) {
      if (!(error instanceof OwnCheckpointRefused)) throw error;
      // The serve already holds a different checkpoint of this stream at its head (an owner fold
      // of it, signed by the serve). Ours was never stored: it must not stay saved, or every
      // later write would replay it first and be refused the same way.
      state.pending = null;
      await this.record(this.key, state);
      return { outcome: 'not-combined' };
    }
    state.pending = null;
    state.completed.push(id);
    state.completed = state.completed.slice(-64);
    await this.record(this.key, state);
    return { outcome: 'combined', merged, through: Number(entry.seq) };
  }
  #acceptCompact(id: string): Promise<void> {
    const done = this.#combined.get(id);
    if (done) {
      this.#compactResult(id, done);
      return Promise.resolve();
    }
    const existing = this.#working.get(id);
    if (existing) return existing;
    if (this.#working.size >= 8) return Promise.resolve();
    const task = this.#tasks.then(() => this.#compactOwn());
    this.#tasks = task.then(
      () => {},
      () => {},
    );
    const completed = task
      .then(
        (result) => {
          this.#combined.set(id, result);
          if (this.#combined.size > 8) this.#combined.delete(this.#combined.keys().next().value!);
          this.#compactResult(id, result);
        },
        () => this.#compactResult(id, { outcome: 'not-combined' }),
      )
      .finally(() => this.#working.delete(id));
    this.#working.set(id, completed);
    return completed;
  }
  #compactResult(id: string, result: OwnCompaction) {
    if (this.#closed) return;
    this.#channel.postMessage({ type: 'compacted', id, result });
    const pending = this.#compactions.get(id);
    if (pending) {
      this.#compactions.delete(id);
      clearTimeout(pending.timer);
      pending.resolve(result);
    }
  }
  /** Combine this device's own stream, from any tab: the leader tab does the work. A relay that
   * finds no leader in time rejects, and the caller says the stream could not be combined. */
  compact(): Promise<OwnCompaction> {
    requireValue(!this.#closed);
    const id = crypto.randomUUID(),
      deadline = Date.now() + COMPACT_RELAY_MS;
    return new Promise<OwnCompaction>((resolve, reject) => {
      const send = () => {
        if (this.#closed || Date.now() >= deadline) {
          this.#compactions.delete(id);
          reject(new Error('Writer relay timed out'));
          return;
        }
        if (this.#leader) void this.#acceptCompact(id);
        else this.#channel.postMessage({ type: 'compact', id });
        const pending = this.#compactions.get(id);
        if (pending) pending.timer = setTimeout(send, 500);
      };
      this.#compactions.set(id, { resolve, reject, timer: setTimeout(send, 0) });
    });
  }
  submit(update: Uint8Array): Promise<OwnPublicationReceipt> {
    requireValue(!this.#closed && update.length <= UPDATE_BYTES && this.#pending.size < 8);
    const id = crypto.randomUUID(),
      bytes = update.slice(),
      deadline = Date.now() + SUBMIT_RELAY_MS;
    return new Promise<OwnPublicationReceipt>((resolve, reject) => {
      const send = () => {
        if (this.#closed || Date.now() >= deadline) {
          this.#pending.delete(id);
          bytes.fill(0);
          reject(new Error('Writer relay timed out'));
          return;
        }
        if (this.#leader) void this.#accept(id, bytes);
        else this.#channel.postMessage({ type: 'submit', id, update: bytes });
        const pending = this.#pending.get(id);
        if (pending) pending.timer = setTimeout(send, 500);
      };
      this.#pending.set(id, {
        seq: null,
        refused: false,
        conflict: false,
        resolve: (receipt) => {
          bytes.fill(0);
          resolve(receipt);
        },
        reject: (error) => {
          bytes.fill(0);
          reject(error);
        },
        timer: setTimeout(send, 0),
      });
    });
  }
  async submitOwn(root: OwnRoot, key: string, value: JsonValue) {
    return this.submitOwnRecords([{ root, key, value }]);
  }
  /** A thread and its opening comment share one admitted envelope. `fits` may refuse the prepared
   * update by throwing, before it is submitted. */
  async submitOwnRecords(records: OwnRecord[], fits?: (update: number) => void) {
    records = structuredClone(records);
    requireValue(records.length > 0 && records.length <= OWN_RECORDS);
    requireValue(
      records.every((record) =>
        ['threads', 'intents', 'messages', 'replies'].includes(record.root),
      ),
    );
    const prepared = await this.#surviving(async (c) => {
      await c.ready;
      return c.run(() =>
        c.fold.run({
          type: 'prepare-own',
          writer: c.admission.registration.deviceId,
          records: structuredClone(records),
        }),
      );
    });
    if (prepared.update.length === 0) throw new OwnRecordConflict();
    try {
      // A refusal here is before anything is sealed, stored or sent.
      fits?.(prepared.update.length);
      const receipt = await this.submit(prepared.update);
      await this.#surviving((c) => c.waitForOwnRecords(records, receipt));
    } finally {
      prepared.update.fill(0);
    }
  }
  close() {
    if (this.#closed) return;
    this.#closed = true;
    this.#controller.abort();
    this.#release();
    this.#channel.close();
    for (const pending of this.#pending.values()) {
      clearTimeout(pending.timer);
      pending.reject(new Error('Page writer closed'));
    }
    this.#pending.clear();
    for (const pending of this.#compactions.values()) {
      clearTimeout(pending.timer);
      pending.reject(new Error('Page writer closed'));
    }
    this.#compactions.clear();
  }
}
