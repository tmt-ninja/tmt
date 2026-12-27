import type { TitleReadBudget } from './transport.js';
import {
  attachment,
  binary,
  decodeHeader,
  digest,
  encodeBinary,
  Envelope,
  equal,
  exactKeys,
  requireValue,
  text,
} from '@tmt/colab-client';
import {
  AttachmentObjectChannel,
  objectOutcome,
  type AttachmentObjectRequest,
  type MintProgress,
  type AttachmentObjectOutcome,
} from './attachment-channel.js';
import { attachmentHistory, type AttachmentSnapshot } from './attachment-history.js';
import type { Admission } from './admission.js';
import { Catchup } from './catchup.js';
import { Fold } from './fold.js';
import type { AdmittedUpdate, JsonValue, OwnRecord, Projection } from './fold-protocol.js';
import type { PageView } from './transport.js';
import {
  PAGE_STORE_PROTOCOL,
  type PageChannel,
  type PageLine,
  type TooLarge,
} from './page-channel.js';
import { Frames } from './frames.js';
import {
  classify,
  RECEIPT_TIMED_OUT,
  REPLY_TIMED_OUT,
  ResumeRejected,
  SYNC_DISCONNECTED,
} from './connection-state.js';
import { recoveryDiagnostics, type ClientDrop } from './recovery-diagnostics.js';
import { hex } from './hex.js';
import {
  JoinedEnvelope,
  Objects,
  position,
  UPDATE_ENVELOPE_BYTES,
  type ObjectEntry,
  type ReceivedEntry,
  type PreparedUpdate,
} from './objects.js';
import {
  compactReport,
  pageReply,
  pageUsage,
  UsageRefused,
  type CompactReport,
  type PageUsage,
} from './page-usage.js';
import {
  BLOCK_BATCH_OPS,
  blocksResult,
  SAVE_SOURCE_BYTES,
  SaveNotApplied,
  SaveRefused,
  SaveTooLarge,
  saveResult,
  admitsSubpageBatch,
  subpageBatchResult,
  workResult,
  type BlocksResult,
  type SaveResult,
  type SubpageBatchBody,
  type SubpageBatchResult,
  type WorkAction,
  type MetadataAction,
  type WorkResult,
} from './save.js';
import type { BlockOp } from './block-model.js';
import { BOARD_PROTOCOL, boardFrame, boardLine, type BoardLine } from './board/line.js';
import type { SaveHunk } from './save-hunks.js';
import { text as strings } from './strings.js';
import {
  OwnAppendRefused,
  OwnCheckpointRefused,
  OwnPublicationTimeout,
  type OwnPublicationReceipt,
} from './own-publication.js';

function sameValue(a: JsonValue | undefined, b: JsonValue): boolean {
  if (a === b) return true;
  if (a === null || b === null || typeof a !== 'object' || typeof b !== 'object') return false;
  if (Array.isArray(a) || Array.isArray(b))
    return (
      Array.isArray(a) &&
      Array.isArray(b) &&
      a.length === b.length &&
      a.every((value, index) => sameValue(value, b[index]))
    );
  const keys = Object.keys(b);
  return (
    Object.keys(a).length === keys.length &&
    keys.every((key) => Object.hasOwn(a, key) && sameValue(a[key], b[key]))
  );
}

const stateOf = (page: Pick<PageView, 'pageType' | 'pageState'>) =>
  page.pageType === 'shell' ? null : (page.pageState ?? 'todo');

const CHUNK_BYTES = 32 * 1024;
/** The most one sync frame may hold, either way; the serve's `WS_FRAME_BYTES`. */
const FRAME_BYTES = 64 * 1024;
type FrameScope = { space: string; page: string; epoch: string };
function encodeFrame(scope: FrameScope, type: string, fields: Record<string, unknown>) {
  return JSON.stringify({
    version: 1,
    type,
    space: scope.space,
    page: scope.page,
    epoch: scope.epoch,
    ...fields,
  });
}
/** A batch of a page without the page store goes out whole, in one frame. */
export function blocksOverFrame(scope: FrameScope, ops: readonly BlockOp[]): TooLarge | undefined {
  if (ops.length > BLOCK_BATCH_OPS)
    return { size: ops.length, most: BLOCK_BATCH_OPS, count: true, store: true };
  // All operation IDs sent by LivePage are UUIDs with the same encoded length.
  const size = text(
    encodeFrame(scope, 'blocks', { operationId: '00000000-0000-4000-8000-000000000000', ops }),
  ).length;
  return size > FRAME_BYTES ? { size, most: FRAME_BYTES, store: true } : undefined;
}
/** What the frame envelope (version, type, space, page, epoch) takes, with room to spare. */
const ENVELOPE_BYTES = 1024;
/** The whole reply budget for one save: upload window, native preparation and commit. */
export const SAVE_REPLY_MS = 30_000;
/** The reply budget for a usage or compact request: a combine decodes the page several times. */
const PAGE_REPLY_MS = 20_000;
/** Bytes the socket may hold unsent before the next chunk waits; keeps a 2 MiB save paced. */
const SAVE_BUFFER_BYTES = 256 * 1024;

/** The refusal codes a sync error frame may carry; the terminal card words each one. */
export const SYNC_ERROR_CODES = [
  'DENIED',
  'EXPIRED',
  'STALE_EPOCH',
  'INVALID',
  'GAP',
  'CAPACITY',
  'CONFLICT',
  'RESYNC_REQUIRED',
] as const;

/** A connection owns one reader/Worker. Queued messages and all local Worker
 * requests share one executor; no authority or keys enter the decoder. */
/** Same-tab state from an admitted, idle transport. It includes no socket work or epoch keys. */
function broadcastEntry(frame: Record<string, unknown>) {
  exactKeys(frame, [
    'version',
    'type',
    'space',
    'page',
    'epoch',
    'streamId',
    'seq',
    'envelopeHash',
    'envelope',
    ...(Object.hasOwn(frame, 'chains') ? ['chains'] : []),
  ]);
  const pos = { streamId: frame.streamId, seq: frame.seq, envelopeHash: frame.envelopeHash };
  position(pos);
  requireValue(
    typeof frame.streamId === 'string' &&
      (typeof frame.envelope === 'string' || frame.envelope instanceof JoinedEnvelope),
  );
  return {
    stream: frame.streamId,
    entry: { seq: pos.seq, envelopeHash: pos.envelopeHash, envelope: frame.envelope },
  };
}

export interface RetainedFold {
  readonly objects: Objects;
  readonly fold: Fold;
  readonly baseline: string | null;
  readonly projection: Projection;
  /** The size of the updates the fold holds. */
  readonly bytes: number;
}

interface SaveRequest {
  readonly operationId: string;
  readonly batch: boolean;
  readonly send: () => Promise<void>;
  readonly timer: ReturnType<typeof setTimeout>;
  resolve(value: SaveResult): void;
  reject(error: Error): void;
}

/** The serve takes eight object requests of one page at once. It gives a place back just after its
 * answer left, so the page asks for one less. */
const OBJECT_REQUESTS = 7;

export class Connection {
  get ownerOnlyContent(): boolean {
    return (
      this.#complete &&
      !this.#stopped &&
      !this.#baselineUnproven &&
      this.objects.ownerOnlyContent === true
    );
  }
  /** Work bundles may additionally prove the baseline's prior authors. */
  get ownerOnlyWorkBundle(): boolean {
    return (
      this.#complete &&
      !this.#stopped &&
      this.objects.ownerOnlyContent === true &&
      (!this.#baselineUnproven ||
        this.admission.ownerOnlyPriorEpoch((epoch, cut) =>
          this.objects.priorCutVerified(epoch, cut),
        ))
    );
  }
  #baselineUnproven = false;
  readonly objects: Objects;
  readonly fold: Fold;
  /** Work of this tab, and all work with the frames that came in. */
  #local = 0;
  #running = 0;
  #resume: RetainedFold | undefined;
  #foldBytes = 0;
  #retain: ((state: RetainedFold) => void) | undefined;
  #reuseView: ((previous: Admission) => boolean) | undefined;
  #objectFetch = new AbortController();
  readonly attachmentObjects: AttachmentObjectChannel;
  #objectReplies = new Map<
    string,
    {
      method: AttachmentObjectRequest['method'];
      mint?: { size: number; next: number; progress: MintProgress };
      resolve(value: AttachmentObjectOutcome): void;
      reject(error: Error): void;
      /** Absent for a read that has no deadline of its own. */
      timer: ReturnType<typeof setTimeout> | undefined;
    }
  >();
  #objectPlaces = 0;
  /** Object requests that wait for a place, in the order they were asked. */
  #objectWaits: (() => void)[] = [];
  readonly ready: Promise<Projection>;
  #socket: WebSocket;
  #frames: Frames;
  #prepared: Promise<void> = Promise.resolve();
  #catchup: Catchup;
  #tasks = Promise.resolve();
  #queued = 0;
  #complete = false;
  #projection: PageView = { source: '', title: '' };
  #stopped = false;
  #line?: PageLine;
  #drop: ReturnType<typeof recoveryDiagnostics.drop> | undefined;
  #intentionalClose = false;
  #ownPublications = new Set<{
    records: readonly OwnRecord[];
    resolve(): void;
    reject(error: Error): void;
    timer: ReturnType<typeof setTimeout>;
  }>();
  /** Save-family frames and chunks share one wire slot, separate from the inbound executor. */
  #reply: SaveRequest | null = null;
  #waitingReplies = new Set<SaveRequest>();
  /** At most one usage or compact request is in flight per connection. */
  #pageReply: {
    kind: 'usage' | 'compact';
    resolve(value: PageUsage | CompactReport): void;
    reject(error: Error): void;
    timer: ReturnType<typeof setTimeout>;
  } | null = null;
  #receipts = new Map<
    string,
    {
      entry: ObjectEntry;
      /** What the device sealed: a checkpoint is recorded, never admitted again as an update. */
      checkpoint: { head: Uint8Array } | null;
      resolve(): void;
      reject(error: Error): void;
      timer: ReturnType<typeof setTimeout>;
    }
  >();
  #resolve!: (value: Projection) => void;
  #reject!: (error: Error) => void;
  constructor(
    readonly admission: Admission,
    mount: URL,
    private readonly sharing: string | readonly string[],
    readonly publish: (value: PageView) => void,
    readonly failed: (error: Error) => void,
    /** Offered subprotocols; the server selects only `colab-sync-v2`. A reader appends its ticket. */
    protocols: readonly string[] = ['colab-sync-v2'],
    /** Only the paired page owner enables archive-capable read catch-up. */
    reading = false,
    readonly readBudget?: TitleReadBudget,
    readonly diagnostics = false,
    reconnect?: {
      readonly resume?: RetainedFold;
      retain(state: RetainedFold): void;
      reuseView?(previous: Admission): boolean;
    },
    /** The page's content where the page store has it; it outlives this connection. */
    readonly page?: PageChannel,
  ) {
    this.attachmentObjects = new AttachmentObjectChannel(
      (request, deadline, progress) => this.objectRequest(request, deadline, progress),
      {
        mount,
        signal: this.#objectFetch.signal,
        batchMint: () => this.#socket.protocol === 'colab-sync-v2-mint-batch',
      },
    );
    this.objects = reconnect?.resume?.objects.continueWith(admission) ?? new Objects(admission);
    this.fold = reconnect?.resume?.fold ?? new Fold();
    this.#resume = reconnect?.resume;
    this.#foldBytes = this.#resume?.bytes ?? 0;
    this.#retain = reconnect?.retain;
    this.#reuseView = reconnect?.reuseView;
    this.#catchup = new Catchup(admission, sharing, this.objects, admission.epoch, reading);
    this.#frames = new Frames(admission);
    this.ready = new Promise((resolve, reject) => {
      this.#resolve = resolve;
      this.#reject = reject;
    });
    const url = new URL('sync', mount);
    url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
    const socket = (this.#socket = new WebSocket(admission.registration.syncUrl ?? url, [
      ...protocols,
      ...(page ? [PAGE_STORE_PROTOCOL, BOARD_PROTOCOL] : []),
      'colab-sync-v2-mint-batch',
    ]));
    socket.binaryType = 'arraybuffer';
    socket.onopen = () => {
      try {
        if (!['colab-sync-v2', 'colab-sync-v2-mint-batch'].includes(socket.protocol))
          throw new Error('Invalid sync protocol');
        this.send('hello', {
          device: admission.reader?.principal ?? admission.registration.deviceId,
          membershipRevision: admission.head?.revision.toString() ?? '0',
          cursors: this.#resume ? this.objects.cursors() : [],
        });
      } catch (error) {
        this.close(error instanceof Error ? error : new Error('Sync unavailable'));
      }
    };
    socket.onmessage = (event) => {
      if (this.#stopped) return;
      // Control frames are text; chunk bytes arrive as binary messages (#5876).
      const raw: string | Uint8Array =
        event.data instanceof ArrayBuffer ? new Uint8Array(event.data) : event.data;
      const size = typeof raw === 'string' ? text(raw).length : raw.length;
      if (
        (typeof raw !== 'string' && !(raw instanceof Uint8Array)) ||
        size > FRAME_BYTES ||
        ++this.#queued > 8
      )
        return this.close(new Error('Sync message capacity'));
      if (this.readBudget) {
        this.readBudget.remainingBytes -= size;
        if (this.readBudget.remainingBytes < 0)
          return this.close(new Error('Title read byte budget exhausted'));
      }
      let frame: ReturnType<Frames['receive']>;
      try {
        frame = this.#frames.receive(raw);
      } catch (error) {
        this.close(error instanceof Error ? error : new Error('Invalid sync message'));
        return;
      }
      // Only consecutive live broadcasts share a preparation window; any other frame is a barrier.
      // The existing ordered queue still commits, folds, publishes and sends ACKs.
      const prepared =
        this.#complete && frame?.type === 'broadcast'
          ? this.#prepared.then(async () => {
              this.#objectFetch.signal.throwIfAborted();
              const { stream, entry } = broadcastEntry(frame);
              if (Object.hasOwn(frame, 'chains')) await this.admission.chains(frame.chains);
              return this.objects.prepareBroadcast(stream, entry, this.#objectFetch.signal);
            })
          : undefined;
      const applied = this.#enqueue(async () => {
        if (frame) await this.#receive(frame, await prepared);
        // Partial chunks acknowledge only earlier admitted cursors. ACK grants
        // no application authority and never treats incomplete bytes as an object.
        this.send('ack', { cursors: this.objects.cursors() });
      })
        .catch((error) =>
          this.close(error instanceof Error ? error : new Error('Invalid sync message')),
        )
        .finally(() => this.#queued--);
      if (frame)
        this.#prepared = prepared
          ? prepared.then(
              (entry) => (entry ? undefined : applied),
              () => applied,
            )
          : applied;
    };
    if (diagnostics) {
      socket.addEventListener(
        'close',
        (event) => {
          if (this.#intentionalClose) return;
          const drop = (this.#drop ??=
            globalThis.navigator?.onLine === false
              ? recoveryDiagnostics.drop('client', 'offline')
              : recoveryDiagnostics.drop('unknown', 'close-event'));
          if (event.code >= 1000 && event.code < 5000) drop.code = event.code;
        },
        { once: true },
      );
    }
    socket.onerror = () => {
      if (diagnostics)
        this.#drop ??=
          globalThis.navigator?.onLine === false
            ? recoveryDiagnostics.drop('client', 'offline')
            : recoveryDiagnostics.drop('unknown', 'socket-error');
      this.close(new Error(SYNC_DISCONNECTED));
    };
    socket.onclose = () => this.close(new Error(SYNC_DISCONNECTED));
  }
  get active() {
    return !this.#stopped;
  }
  run<T>(fn: () => Promise<T>): Promise<T> {
    this.#local++;
    const result = this.#enqueue(fn, () => this.#local--);
    // A local operation may advance the writer or change admission state.
    this.#prepared = this.#tasks;
    return result;
  }
  #enqueue<T>(fn: () => Promise<T>, done?: () => void): Promise<T> {
    this.#running++;
    const result = this.#tasks
      .then(async () => {
        requireValue(!this.#stopped);
        return fn();
      })
      .finally(() => {
        this.#running--;
        done?.();
        this.#tell();
      });
    this.#tasks = result.then(
      () => {},
      () => {},
    );
    return result;
  }
  /** Internal attachment owner: only this executor's authenticated Worker
   * projection and Objects cuts enter a capture. Historical bootstrap is supplied
   * by the object adapter, never substituted with the current projection. */
  async attachmentSnapshot(
    epoch = this.admission.epoch,
    deadline = Number.POSITIVE_INFINITY,
  ): Promise<AttachmentSnapshot> {
    if (epoch !== this.admission.epoch) {
      // The detached source awaits outside run(): its responses arrive through
      // that same executor. It never mutates the live Worker or peer scope.
      return attachmentHistory(
        () => this.attachmentSnapshot(this.admission.epoch, deadline),
        this.attachmentObjects.historySource(),
        epoch,
        this.sharing,
        deadline,
      );
    }
    return this.run(async () => {
      requireValue(this.#complete && performance.now() < deadline);
      return {
        admission: this.admission,
        objects: this.objects,
        projection: structuredClone(this.#projection),
        revision: await this.objects.revision(),
        contentRevision: await this.objects.contentRevision(),
      };
    });
  }
  /** Await outside the Worker executor: inbound replies use that executor too. */
  private async objectRequest(
    request: AttachmentObjectRequest,
    deadline: number,
    progress?: MintProgress,
  ): Promise<AttachmentObjectOutcome> {
    await this.ready;
    if (this.#objectPlaces < OBJECT_REQUESTS) this.#objectPlaces++;
    else await new Promise<void>((go) => this.#objectWaits.push(go));
    try {
      return await this.#sendObject(request, deadline, progress);
    } finally {
      // A place goes straight to the one that waits longest: an upload's parts keep their order.
      const next = this.#objectWaits.shift();
      if (next) next();
      else this.#objectPlaces--;
    }
  }
  #sendObject(
    request: AttachmentObjectRequest,
    deadline: number,
    progress?: MintProgress,
  ): Promise<AttachmentObjectOutcome> {
    requireValue(!this.#stopped && !Number.isNaN(deadline) && performance.now() < deadline);
    const mint =
      request.method === 'httpreadbatch' && progress
        ? { size: request.selectors.length, next: 0, progress }
        : undefined;
    requireValue(request.method !== 'httpreadbatch' || mint !== undefined);
    const requestId = crypto.randomUUID();
    return new Promise((resolve, reject) => {
      // The caller's own bound is the only deadline. A read that has none (an infinite deadline)
      // ends with its reply or the connection closing, however long a large object takes.
      const timer = Number.isFinite(deadline)
        ? setTimeout(
            () => this.close(new Error('Storage unavailable')),
            deadline - performance.now(),
          )
        : undefined;
      this.#objectReplies.set(requestId, { method: request.method, mint, resolve, reject, timer });
      try {
        this.send('object', { requestId, request });
      } catch (error) {
        clearTimeout(timer);
        this.#objectReplies.delete(requestId);
        reject(error instanceof Error ? error : new Error('Object channel unavailable'));
      }
    });
  }
  send(type: string, fields: Record<string, unknown>) {
    requireValue(!this.#stopped && this.#socket.readyState === WebSocket.OPEN);
    const raw = encodeFrame(this.admission, type, fields);
    requireValue(text(raw).length <= FRAME_BYTES && this.#socket.bufferedAmount <= 1024 * 1024);
    this.#socket.send(raw);
  }
  #emit(projection: PageView) {
    this.#projection = { ...projection, state: stateOf(projection) };
    if (this.page?.waits) return;
    this.publish({
      ...this.#projection,
      ...this.page?.over(projection),
      ownData: this.objects.ownData,
      ownerOnlyContent: this.ownerOnlyContent,
      ownerOnlyWorkBundle: this.ownerOnlyWorkBundle,
      // An archived topic is a page that is only read (#9479).
      archived: projection.topicOf ? true : this.admission.archived,
    });
    for (const pending of this.#ownPublications) {
      if (!this.#containsOwn(pending.records)) continue;
      this.#ownPublications.delete(pending);
      clearTimeout(pending.timer);
      pending.resolve();
    }
  }
  #containsOwn(records: readonly OwnRecord[]) {
    const own = this.#projection.own?.[this.admission.registration.deviceId];
    return records.every(({ root, key, value }) => sameValue(own?.[root][key], value));
  }
  /** Relay success proves the leader appended, not that this reader has admitted
   * the broadcast. Dependent reads wait for this connection's verified fold. */
  waitForOwnRecords(records: readonly OwnRecord[], receipt?: OwnPublicationReceipt): Promise<void> {
    requireValue(!this.#stopped && records.length > 0 && records.length <= 32);
    if (this.#containsOwn(records)) return Promise.resolve();
    requireValue(this.#ownPublications.size < 8);
    return new Promise<void>((resolve, reject) => {
      const pending = {
        records: structuredClone(records),
        resolve,
        reject,
        timer: setTimeout(() => {
          const stream = this.admission.registration.deviceId;
          const missing = pending.records.find((record) => !this.#containsOwn([record]))!;
          this.close(
            new OwnPublicationTimeout(
              missing,
              stream,
              this.objects.head(stream).seq.toString(),
              receipt,
            ),
          );
        }, 10_000),
      };
      this.#ownPublications.add(pending);
    });
  }
  #batch(values: AdmittedUpdate[]) {
    return {
      updates: values.filter((v) => v.namespace === 'content').map((v) => v.update),
      own: values
        .filter((v) => v.namespace === 'own')
        .map(({ writer, update }) => ({ writer, update })),
    };
  }
  /** The latest apply: a commit whose stream position the objects already show may still be
   * folding, and `applied()` waits for it. */
  #applying: Promise<boolean> = Promise.resolve(true);
  #apply(stream: string, entry: ReceivedEntry, prepared?: PreparedUpdate): Promise<void> {
    const run = this.#applyNow(stream, entry, prepared);
    this.#applying = run.then(
      () => !this.#stopped,
      () => false,
    );
    return run;
  }
  async #applyNow(stream: string, entry: ReceivedEntry, prepared?: PreparedUpdate) {
    const update = await (prepared ? prepared() : this.objects.admit(stream, entry));
    if (!update) {
      if (!this.#stopped) this.#emit(this.#projection);
      return;
    }
    this.#foldBytes += update.update.length;
    try {
      const projection = await this.fold.run({ type: 'apply', ...this.#batch([update]) }, true);
      if (!this.#stopped) this.#emit(projection);
    } finally {
      update.update.fill(0);
    }
  }
  /** Resolves once every entry admitted so far has been folded: whether the binding has them. A
   * connection that ended first published nothing of them, and the next one brings them. */
  async applied(): Promise<boolean> {
    const caughtUp = await this.ready.then(
      () => true,
      () => false,
    );
    // On a new connection the page store's page and what is signed show together.
    return caughtUp && (await this.#applying) && !this.page?.waits;
  }
  async #receive(frame: Record<string, unknown>, prepared?: PreparedUpdate | null) {
    if (frame.type === 'error') {
      exactKeys(frame, ['version', 'type', 'space', 'page', 'epoch', 'code']);
      requireValue(
        typeof frame.code === 'string' &&
          (SYNC_ERROR_CODES as readonly string[]).includes(frame.code),
      );
      // The serve cannot go on from the kept positions, or finds them wrong.
      if (this.#resume && ['RESYNC_REQUIRED', 'INVALID', 'GAP'].includes(frame.code))
        throw new ResumeRejected('Retained sync position unavailable');
      // A `CONFLICT` while the only append waiting for its receipt is this device's own
      // checkpoint is the serve's answer to it: it holds another checkpoint at that position. It
      // is refused alone; the connection and every other write go on.
      if (frame.code === 'CONFLICT' && this.#receipts.size === 1) {
        const [[seq, pending]] = [...this.#receipts];
        if (pending.checkpoint) {
          this.#receipts.delete(seq!);
          clearTimeout(pending.timer);
          pending.reject(new OwnCheckpointRefused());
          return;
        }
      }
      // A link session sends nothing but appends, so while one is waiting for its receipt the
      // serve's `CONFLICT` is its answer: the sequence is taken, and the original was not stored.
      throw frame.code === 'CONFLICT' && this.admission.reader && this.#receipts.size > 0
        ? new OwnAppendRefused(frame.code)
        : new Error(frame.code);
    }
    if (!this.#complete) {
      requireValue(frame.type === 'catchup');
      let whole;
      try {
        whole = await this.#catchup.admitValue(frame);
      } catch (error) {
        // What does not fit the kept data says nothing about the page: it is read from the start.
        // An error that names its reason (the page is gone, access ended) keeps it.
        if (!this.#resume || !(error instanceof Error) || classify(error).cause !== 'generic')
          throw error;
        throw new ResumeRejected('Retained state does not fit', { cause: error });
      } finally {
        // Closed meanwhile: what was opened since is wiped too.
        if (this.#stopped) this.#catchup.close();
      }
      // Left meanwhile, the kept state is no longer this connection's.
      requireValue(!this.#stopped);
      if (!whole) return;
      if (!this.admission.root) throw new Error(strings.noWraps);
      const updates = this.#catchup.updates;
      try {
        const baseline = this.#catchup.baseline;
        const resume = this.#resume;
        if (resume && !this.fold.idle) throw new ResumeRejected('Retained decoder ended');
        this.#foldBytes += this.#catchup.bytes;
        if (resume && this.#catchup.baselineIdentity !== resume.baseline)
          throw new ResumeRejected('Retained page baseline changed');
        // The retained fold stops being restartable when this attempt begins mutating it.
        this.#resume = undefined;
        if (baseline) this.#baselineUnproven = true;
        if (resume && updates.length === 0 && this.#catchup.checkpoints.length === 0) {
          this.#projection = resume.projection;
          this.#complete = true;
          const previous = resume.objects.admission;
          const before = previous.head,
            after = this.admission.head;
          if (
            !before ||
            !after ||
            before.revision !== after.revision ||
            !equal(before.hash, after.hash) ||
            !this.#reuseView?.(previous)
          )
            this.#emit(this.#projection);
          this.#resolve(this.#projection);
          return;
        }
        const projection = await this.fold.run({ type: 'apply', ...this.#batch(updates) }, false, {
          baseline: resume ? null : baseline,
          checkpoints: this.#catchup.checkpoints,
        });
        requireValue(!this.#stopped);
        this.#complete = true;
        this.#emit(projection);
        this.#resolve(projection);
      } finally {
        this.#catchup.baseline?.update.fill(0);
        this.#catchup.baseline = null;
        this.#catchup.checkpoints.forEach((v) => v.update.fill(0));
        this.#catchup.checkpoints = [];
        updates.forEach((v) => v.update.fill(0));
        this.#catchup.updates = [];
      }
      return;
    }
    if (frame.type === 'broadcast') {
      const { stream, entry } = broadcastEntry(frame);
      if (prepared === undefined && Object.hasOwn(frame, 'chains'))
        await this.admission.chains(frame.chains);
      await this.#apply(stream, entry, prepared ?? undefined);
    } else if (frame.type === 'checkpoint') {
      // The serve stored a checkpoint. The notice names it and grants nothing: no cut moves, no
      // cursor advances and nothing is decoded. A read that needs the page revision settles it.
      exactKeys(frame, [
        'version',
        'type',
        'space',
        'page',
        'epoch',
        'streamId',
        'namespace',
        'seq',
        'envelopeHash',
      ]);
      const namespace = frame.namespace;
      requireValue(
        typeof frame.streamId === 'string' && (namespace === 'content' || namespace === 'own'),
      );
      const pos = { streamId: frame.streamId, seq: frame.seq, envelopeHash: frame.envelopeHash };
      position(pos);
      this.objects.noteCut(frame.streamId, namespace, pos);
    } else if (frame.type === 'receipt') {
      exactKeys(frame, [
        'version',
        'type',
        'space',
        'page',
        'epoch',
        'streamId',
        'seq',
        'envelopeHash',
      ]);
      position({ streamId: frame.streamId, seq: frame.seq, envelopeHash: frame.envelopeHash });
      requireValue(
        frame.streamId === this.admission.registration.deviceId && typeof frame.seq === 'string',
      );
      const pending = this.#receipts.get(frame.seq);
      requireValue(pending !== undefined && pending.entry.envelopeHash === frame.envelopeHash);
      if (pending.checkpoint) {
        // The serve holds this device's checkpoint now; the updates it covers are already in the
        // view, so only the local cut moves.
        this.objects.recordCheckpoint(frame.streamId, pending.entry, pending.checkpoint.head);
        if (!this.#stopped) this.#emit(this.#projection);
      } else await this.#apply(frame.streamId, pending.entry);
      this.#receipts.delete(frame.seq);
      clearTimeout(pending.timer);
      pending.resolve();
    } else if (frame.type === 'object-result') {
      const indexed = Object.hasOwn(frame, 'index');
      const keys = ['version', 'type', 'space', 'page', 'epoch', 'requestId', 'result'];
      exactKeys(frame, indexed ? [...keys, 'index'] : keys);
      requireValue(typeof frame.requestId === 'string');
      const pending = this.#objectReplies.get(frame.requestId);
      requireValue(pending !== undefined);
      if (indexed) {
        const mint = pending.mint;
        requireValue(mint !== undefined && frame.index === mint.next && mint.next < mint.size);
        const result = objectOutcome(frame.result, 'httpread');
        requireValue('error' in result || result.ok.result === 'minted-read');
        mint.progress(mint.next++, result);
      } else {
        const result = objectOutcome(frame.result, pending.method);
        if (pending.mint && 'ok' in result) {
          const { size, next } = pending.mint;
          requireValue(result.ok.result === 'mint-end' ? next === size : next === 0);
        }
        this.#objectReplies.delete(frame.requestId);
        clearTimeout(pending.timer);
        pending.resolve(result);
      }
    } else if (
      frame.type === 'saveresult' ||
      frame.type === 'workresult' ||
      frame.type === 'metadataresult' ||
      frame.type === 'blocksresult'
    ) {
      const pending = this.#reply;
      requireValue(pending !== null);
      if (pending.batch) requireValue(frame.type === 'workresult' || frame.type === 'saveresult');
      const result = pending.batch
        ? subpageBatchResult(frame, pending.operationId)
        : frame.type === 'workresult'
          ? workResult(frame, pending.operationId)
          : frame.type === 'blocksresult'
            ? blocksResult(frame, pending.operationId)
            : saveResult(frame, pending.operationId);
      this.#reply = null;
      clearTimeout(pending.timer);
      pending.resolve(result);
      this.#sendNextRequest();
    } else if (frame.type === 'usageresult' || frame.type === 'compactresult') {
      const pending = this.#pageReply;
      requireValue(pending !== null && frame.type === `${pending.kind}result`);
      // A malformed reply throws from here and closes the connection, which rejects the request;
      // only a well-formed answer, or the serve's own refusal, settles it.
      let value: PageUsage | CompactReport;
      try {
        value =
          pending.kind === 'usage'
            ? pageReply(frame, 'usage', pageUsage)
            : pageReply(frame, 'report', compactReport);
      } catch (error) {
        if (!(error instanceof UsageRefused)) throw error;
        this.#pageReply = null;
        clearTimeout(pending.timer);
        pending.reject(error);
        return;
      }
      this.#pageReply = null;
      clearTimeout(pending.timer);
      pending.resolve(value);
    } else if (frame.type === 'page-ready' && this.page) {
      exactKeys(frame, ['version', 'type', 'space', 'page', 'epoch', 'on']);
      requireValue(typeof frame.on === 'boolean');
      const socket = this.#socket;
      this.#line = {
        // On a socket that is ending nothing is sent, and the end tells the page.
        send: (type, fields) => {
          if (!this.#stopped && socket.readyState === WebSocket.OPEN) this.send(type, fields);
        },
        busy: () => socket.bufferedAmount > SAVE_BUFFER_BYTES,
        shown: () => {
          if (!this.#stopped) this.#emit(this.#projection);
        },
        writable: () => {
          try {
            this.admission.validatePage(this.sharing);
            return true;
          } catch {
            return false;
          }
        },
        lost: () => this.close(new Error(REPLY_TIMED_OUT)),
      };
      this.page.connect(this.#line, frame.on);
    } else if (String(frame.type).startsWith('page-') && this.page) this.page.receive(frame);
    else if (frame.type === 'board-ready') {
      const socket = this.#socket;
      this.#boards = {
        keeps: frame.keeps === true,
        send: (type, fields) => {
          if (!this.#stopped && socket.readyState === WebSocket.OPEN) this.send(type, fields);
        },
      };
      this.#boardPage = frame.page as string;
      boardLine(this.#boardPage, this.#boards);
    } else if (this.#boards && String(frame.type).startsWith('board-'))
      boardFrame(this.#boardPage, frame);
    else throw new Error('Unexpected sync message');
  }
  #boards?: BoardLine;
  #boardPage = '';
  /** How full the page is, from the serve's own snapshot. Owner devices only. */
  async usage(): Promise<PageUsage> {
    return (await this.#pageRequest('usage')) as PageUsage;
  }
  /** Combine the serve's root-local stream and report what changed. Owner devices only; the
   * reply is the only answer, and a lost one closes this connection. */
  async compact(): Promise<CompactReport> {
    return (await this.#pageRequest('compact')) as CompactReport;
  }
  async #pageRequest(kind: 'usage' | 'compact'): Promise<PageUsage | CompactReport> {
    await this.ready;
    this.admission.validatePage(this.sharing);
    requireValue(!this.#stopped && this.#pageReply === null);
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => this.close(new Error('Page reply timed out')), PAGE_REPLY_MS);
      this.#pageReply = { kind, resolve, reject, timer };
      try {
        this.send(kind, {});
      } catch (error) {
        this.close(error instanceof Error ? error : new Error('Page request unavailable'));
      }
    });
  }
  /** Publish the whole source through native preparation. The reply says what happened; a lost
   * reply closes this connection and is settled by one `saveStatus` on the next. `hunks` are the
   * edit anchored to `base`, for the serve to merge when the page moved meanwhile; they ride only
   * when the frame still fits, and never with an attachment change. */
  async save(
    operationId: string,
    base: string,
    source: string,
    attachments?: attachment.DocumentChange,
    hunks?: readonly SaveHunk[],
  ): Promise<SaveResult> {
    await this.ready;
    this.admission.validatePage(this.sharing);
    const bytes = text(source);
    if (bytes.length > SAVE_SOURCE_BYTES) throw new SaveTooLarge(bytes.length, SAVE_SOURCE_BYTES);
    const [baseHash, sourceHash] = await Promise.all([digest(text(base)), digest(bytes)]);
    const change = attachments === undefined ? undefined : attachment.documentChange(attachments);
    const fields = {
      operationId,
      baseSha256: encodeBinary(baseHash),
      sourceSha256: encodeBinary(sourceHash),
      // A typed set/remove of document references, bound to this source by native preparation.
      ...(change && !attachment.emptyDocumentChange(change) ? { attachments: change } : {}),
    };
    const inline = bytes.length <= CHUNK_BYTES;
    const objectId = hex(sourceHash);
    const reference = inline ? encodeBinary(bytes) : { objectId };
    const carried =
      hunks &&
      !('attachments' in fields) &&
      text(JSON.stringify({ ...fields, hunks, source: reference })).length + ENVELOPE_BYTES <=
        FRAME_BYTES
        ? { hunks }
        : {};
    return this.#request(operationId, async () => {
      if (inline) return this.send('save', { ...fields, ...carried, source: reference });
      const count = Math.ceil(bytes.length / CHUNK_BYTES);
      this.send('save', { ...fields, ...carried, source: reference });
      for (let index = 0; index < count; index++) {
        while (!this.#stopped && this.#socket.bufferedAmount > SAVE_BUFFER_BYTES)
          await new Promise((resolve) => setTimeout(resolve, 10));
        this.send('chunk', {
          objectId,
          envelopeHash: fields.sourceSha256,
          index,
          count,
          bytes: encodeBinary(bytes.slice(index * CHUNK_BYTES, (index + 1) * CHUNK_BYTES)),
        });
      }
    });
  }
  /** One closed work action of the page, prepared and committed natively. The reply says what
   * happened; a lost one closes this connection and is settled by one `saveStatus` on the next. */
  async work(
    operationId: string,
    action: WorkAction,
    body: Record<string, unknown>,
    timeoutMs = SAVE_REPLY_MS,
  ): Promise<WorkResult> {
    let sending = false;
    try {
      return (await this.#request(
        operationId,
        async () => {
          await this.ready;
          this.admission.validatePage(this.sharing);
          // Once send begins, a failure cannot prove the frame did not leave the browser.
          sending = true;
          this.send('work', { operationId, action, body });
        },
        timeoutMs,
      )) as WorkResult;
    } catch (error) {
      if (!sending) throw new SaveNotApplied(operationId);
      throw error;
    }
  }
  /** One owner batch; retries retain the same batch ID and body. */
  async subpageBatch(
    operationId: string,
    body: SubpageBatchBody,
    timeoutMs = SAVE_REPLY_MS,
  ): Promise<SubpageBatchResult> {
    requireValue(admitsSubpageBatch(body));
    let sending = false;
    try {
      return (await this.#request(
        operationId,
        async () => {
          await this.ready;
          this.admission.validatePage(this.sharing);
          sending = true;
          this.send('work', { operationId, action: 'subpage.createBatch', body });
        },
        timeoutMs,
        true,
      )) as SubpageBatchResult;
    } catch (error) {
      if (!sending) throw new SaveNotApplied(operationId);
      throw error;
    }
  }
  async subpageBatchStatus(
    operationId: string,
    timeoutMs = SAVE_REPLY_MS,
  ): Promise<SubpageBatchResult> {
    return (await this.#request(
      operationId,
      async () => {
        await this.ready;
        this.send('savestatus', { operationId });
      },
      timeoutMs,
      true,
    )) as SubpageBatchResult;
  }
  /** One block batch of a structured page (#6004), merged and committed natively; the reply carries
   * its receipt. A lost reply settles like a save's, by one `saveStatus`. `attachments` is a typed
   * change to the page's attachment list judged with the ops (#6190); a batch has no ops only when
   * it carries one. */
  async blocks(
    operationId: string,
    ops: readonly BlockOp[],
    attachments?: attachment.DocumentChange,
  ): Promise<BlocksResult> {
    await this.ready;
    this.admission.validatePage(this.sharing);
    const change = attachments === undefined ? undefined : attachment.documentChange(attachments);
    const changes = !!change && !attachment.emptyDocumentChange(change);
    requireValue(ops.length >= 1 || changes);
    const over = blocksOverFrame(this.admission, ops);
    if (over) throw new SaveRefused('COLAB_CAPACITY', strings.blockEdit.tooLarge(over));
    return this.#request(operationId, async () =>
      this.send('blocks', { operationId, ops, ...(changes ? { attachments: change } : {}) }),
    );
  }
  async metadata(
    operationId: string,
    action: MetadataAction,
    body: Record<string, unknown>,
    expectedRevision: string,
  ): Promise<SaveResult> {
    await this.ready;
    this.admission.validatePage(this.sharing);
    return this.#request(operationId, async () =>
      this.send('metadata', { operationId, action, body, expectedRevision }),
    );
  }
  /** What the page recorded for an operation ID; the one request that settles a lost reply. */
  async saveStatus(operationId: string): Promise<SaveResult> {
    await this.ready;
    return this.#request(operationId, async () => this.send('savestatus', { operationId }));
  }
  #request(
    operationId: string,
    send: () => Promise<void>,
    timeoutMs = SAVE_REPLY_MS,
    batch = false,
  ): Promise<SaveResult> {
    if (this.#stopped) return Promise.reject(new SaveNotApplied(operationId));
    return new Promise<SaveResult>((resolve, reject) => {
      const timer = setTimeout(() => {
        if (this.#waitingReplies.delete(request)) reject(new SaveNotApplied(operationId));
        else if (this.#reply === request) this.close(new Error(REPLY_TIMED_OUT));
      }, timeoutMs);
      const request = { operationId, batch, send, timer, resolve, reject };
      this.#waitingReplies.add(request);
      this.#sendNextRequest();
    });
  }
  #sendNextRequest() {
    if (this.#reply || this.#stopped) return;
    const request = this.#waitingReplies.values().next().value;
    if (!request) return;
    this.#waitingReplies.delete(request);
    this.#reply = request;
    request.send().catch((error) => {
      if (this.#reply === request)
        this.close(error instanceof Error ? error : new Error('Save unavailable'));
    });
  }
  async append(entry: ObjectEntry): Promise<void> {
    await this.ready;
    this.admission.validatePage(this.sharing);
    exactKeys(entry, ['seq', 'envelopeHash', 'envelope']);
    const a = this.admission,
      bytes = binary(entry.envelope, UPDATE_ENVELOPE_BYTES),
      env = Envelope.fromBytes(bytes),
      h = decodeHeader(env.header());
    const checkpoint = h.context.kind === 'checkpoint';
    requireValue(
      h.context.space === a.space &&
        h.context.page === a.page &&
        h.context.epoch === a.epoch &&
        (h.context.kind === 'update' || (checkpoint && h.context.namespace === 'own')) &&
        (h.context.namespace === 'content' || h.context.namespace === 'own') &&
        h.context.authorDevice === a.registration.deviceId &&
        h.context.streamSeq === entry.seq &&
        equal(await env.hash(), binary(entry.envelopeHash, 32, 32)),
    );
    const plaintext = await env.open(
      h.context,
      a.root!,
      await a.ownAuthor(h.context.membershipRevision),
    );
    plaintext.fill(0);
    requireValue(!this.#receipts.has(entry.seq));
    await new Promise<void>((resolve, reject) => {
      const timer = setTimeout(() => this.close(new Error(RECEIPT_TIMED_OUT)), 10_000);
      this.#receipts.set(entry.seq, {
        entry,
        checkpoint: checkpoint ? { head: h.context.prevHash.slice() } : null,
        resolve,
        reject,
        timer,
      });
      try {
        this.send('append', {
          streamId: a.registration.deviceId,
          seq: entry.seq,
          envelopeHash: entry.envelopeHash,
          envelope: bytes.length > 32 * 1024 ? { objectId: h.objectId } : entry.envelope,
        });
        if (bytes.length > 32 * 1024) {
          const count = Math.ceil(bytes.length / (32 * 1024));
          for (let index = 0; index < count; index++)
            this.send('chunk', {
              objectId: h.objectId,
              envelopeHash: entry.envelopeHash,
              index,
              count,
              bytes: encodeBinary(bytes.slice(index * 32768, (index + 1) * 32768)),
            });
        }
      } catch (error) {
        this.close(error instanceof Error ? error : new Error('Append unavailable'));
      }
    });
  }
  /** Read-only callers join queued admission work before opening the next page. */
  async closeAndJoin(): Promise<void> {
    const socket = this.#socket;
    const closed =
      socket.readyState === WebSocket.CLOSED
        ? Promise.resolve()
        : new Promise<void>((resolve, reject) => {
            const finish = (error?: Error) => {
              clearTimeout(timer);
              socket.removeEventListener('close', onClose);
              if (error) reject(error);
              else resolve();
            };
            const onClose = () => finish();
            const timer = setTimeout(
              () => finish(new Error('Title read cleanup unconfirmed')),
              2_000,
            );
            socket.addEventListener('close', onClose, { once: true });
          });
    this.close();
    await Promise.all([this.#tasks, closed]);
  }
  closeForRecovery(category: ClientDrop, error?: Error) {
    if (!this.#stopped) this.#recordClientDrop(category);
    this.close(error);
  }

  #recordClientDrop(category: ClientDrop) {
    if (this.diagnostics)
      this.#drop ??= recoveryDiagnostics.drop(
        'client',
        globalThis.navigator?.onLine === false ? 'offline' : category,
      );
  }

  /** What this tab changed or asked for is not answered yet. */
  get #unanswered(): boolean {
    return (
      !this.#stopped &&
      (this.#local > 0 ||
        this.#receipts.size > 0 ||
        this.#reply !== null ||
        this.#waitingReplies.size > 0 ||
        this.#pageReply !== null ||
        this.page?.idle === false)
    );
  }
  /** This live page cannot be left whole at once. */
  get busy(): boolean {
    return !this.#stopped && this.#complete && (this.#running > 0 || this.#unanswered);
  }
  #waiters: (() => void)[] = [];
  #tell() {
    for (const resolve of this.#waiters.splice(0)) resolve();
  }
  /** Until this tab's work is answered, or the connection ended: an answer that does not come ends
   * it. Then nothing more is taken in, however much others write: the few frames that are here are
   * applied, and the next connection reads on from there. */
  async settled(): Promise<void> {
    while (this.#unanswered) await new Promise<void>((resolve) => this.#waiters.push(resolve));
    if (this.#stopped) return;
    this.#socket.onmessage = null;
    while (!this.#stopped && this.#running > 0)
      await new Promise<void>((resolve) => this.#waiters.push(resolve));
  }
  /** The reader leaves the page: the connection ends, and its applied state goes to the caller, who
   * closes it. Nothing where the state is not whole, by the same rule as after a lost connection. */
  leave(): RetainedFold | null {
    // A return that has not touched its kept state yet hands the same state on.
    const state = this.#stopped ? null : (this.#resume ?? this.#applied());
    if (state) this.#retain = undefined;
    this.#left = state !== null;
    this.close();
    return state;
  }
  #left = false;
  /** Only an idle, fully applied state can pair these stream positions with this fold. A close
   * during admission or apply, outstanding writes or a decoder failure bootstraps again. */
  #applied(): RetainedFold | null {
    const cursors = this.#retain && this.#complete ? this.objects.cursors() : [];
    return !this.admission.reader &&
      this.fold.idle &&
      this.#running === 0 &&
      cursors.length > 0 &&
      cursors.length <= 256 &&
      this.#receipts.size === 0 &&
      this.#reply === null &&
      this.#pageReply === null
      ? {
          objects: this.objects,
          fold: this.fold,
          baseline: this.#catchup.baselineIdentity,
          projection: this.#projection,
          bytes: this.#foldBytes,
        }
      : null;
  }

  close(error?: Error) {
    if (this.#stopped) return;
    if (error) this.#recordClientDrop('connection-failure');
    this.#intentionalClose = error === undefined && !this.#drop;
    error ??= new Error('Page closed');
    this.#stopped = true;
    this.page?.disconnect(this.#line);
    if (this.#boards) boardLine(this.#boardPage, this.#boards, true);
    this.#tell();
    this.#objectFetch.abort();
    this.#frames.close();
    this.#catchup.close();
    if (this.#retain && this.#resume && error.message === SYNC_DISCONNECTED) {
      // A retry that dropped before touching the worker can return the original snapshot.
      this.#retain(this.#resume);
    } else {
      const state = error.message === SYNC_DISCONNECTED ? this.#applied() : null;
      if (state) this.#retain!(state);
      else if (!this.#left) this.fold.close();
    }
    this.#resume = undefined;
    this.#socket.onopen =
      this.#socket.onmessage =
      this.#socket.onerror =
      this.#socket.onclose =
        null;
    this.#socket.close();
    this.admission.closeKeys();
    this.#reject(error);
    for (const pending of this.#receipts.values()) {
      clearTimeout(pending.timer);
      pending.reject(error);
    }
    this.#receipts.clear();
    for (const pending of this.#objectReplies.values()) {
      clearTimeout(pending.timer);
      pending.reject(error);
    }
    this.#objectReplies.clear();
    if (this.#reply) {
      clearTimeout(this.#reply.timer);
      this.#reply.reject(error);
      this.#reply = null;
    }
    for (const request of this.#waitingReplies) {
      clearTimeout(request.timer);
      request.reject(new SaveNotApplied(request.operationId));
    }
    this.#waitingReplies.clear();
    if (this.#pageReply) {
      clearTimeout(this.#pageReply.timer);
      this.#pageReply.reject(error);
      this.#pageReply = null;
    }
    for (const pending of this.#ownPublications) {
      clearTimeout(pending.timer);
      pending.reject(error);
    }
    this.#ownPublications.clear();
    this.failed(error);
  }
}
