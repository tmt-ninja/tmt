import {
  binary,
  checkAnchor,
  digest,
  encodeBinary,
  frame,
  streamCut,
  text,
  decimal,
  decodeHeader,
  Envelope,
  equal,
  exactKeys,
  FOLD,
  generatedId,
  MAX_ENVELOPE_BYTES,
  requireValue,
  signatureInput,
  strictVerify,
} from '@tmt/colab-client';
import { Admission } from './admission.js';
import { ResumeRejected } from './connection-state.js';
import {
  READ_TAIL_UPDATES,
  STATE_BYTES,
  UPDATE_BYTES,
  type AdmittedUpdate,
} from './fold-protocol.js';
export interface Position {
  seq: string;
  envelopeHash: string;
}
export interface ObjectEntry extends Position {
  envelope: string;
}
/** An object a peer sent in chunks, joined and parsed once by `Frames`: its JSON bytes are never
 * re-encoded to base64url only to be decoded again here. Only `Frames` makes one; no wire JSON
 * can, so an inline envelope is always a string. It never crosses a clone or persist boundary: it
 * lives only between `Frames` and admission on one connection, while the writer, IndexedDB and
 * worker messages carry strings or bytes. */
export class JoinedEnvelope {
  constructor(
    readonly envelope: Envelope,
    readonly bytes: number,
  ) {}
}
/** An entry as a frame delivers it: inline, or joined from chunks. */
export interface ReceivedEntry extends Position {
  envelope: string | JoinedEnvelope;
}
/** The one parse of a received envelope, under the same byte bound either way. */
export function receivedEnvelope(value: unknown, limit: number): Envelope {
  if (!(value instanceof JoinedEnvelope)) return Envelope.fromBytes(binary(value, limit));
  requireValue(value.bytes <= limit);
  return value.envelope;
}
export function position(value: unknown): asserts value is Position {
  exactKeys(value, ['streamId', 'seq', 'envelopeHash']);
  requireValue(typeof value.streamId === 'string' && typeof value.seq === 'string');
  generatedId(value.streamId);
  decimal(value.seq);
  binary(value.envelopeHash, 32, 32);
}
/** The most bytes a v2 envelope of one update holds: the update and the binary overhead (tag,
 * header and signature). It is also a cloud log row's envelope bound (native `LOG_ENVELOPE_BYTES`). */
export const UPDATE_ENVELOPE_BYTES = UPDATE_BYTES + 2048;
type Namespace = 'content' | 'own';
interface Head {
  seq: bigint;
  hash: Uint8Array;
}
export type PreparedUpdate = () => Promise<AdmittedUpdate>;
function priorCutKey(epoch: string, cut: ReturnType<typeof streamCut.decode>): string {
  return [
    epoch,
    cut.streamId,
    cut.namespace,
    cut.checkpointSeq,
    cut.checkpointHash ? encodeBinary(cut.checkpointHash) : '',
    cut.tailHeadSeq,
    encodeBinary(cut.tailHeadHash),
  ].join(':');
}
/** Shared author chain; checkpoint hashes are namespace cursors, not update heads.
 * Authenticated plaintext carries its namespace and writer into the isolated fold. */
export class Objects {
  #heads = new Map<string, Head>();
  #preparing = new Map<string, Head>();
  #ownSigningKeys = new Map<string, Uint8Array>();
  #ownerWriters = new Map<string, boolean>();
  #ownerOnlyContent = true;
  #seen = new Map<string, Uint8Array>();
  #positions = new Map<
    string,
    { streamId: string; namespace: Namespace; seq: string; envelopeHash: string }
  >();
  #prefixes = new Map<string, { head: Head; checkpoints: Map<Namespace, Uint8Array> }>();
  /** The covered stream's update envelope at n that a fold is checked against (colab-v1, "Planned
   * owner fold"): admitted as an anchor, applied to nothing, and used only to verify a fold. */
  #anchors = new Map<string, { seq: bigint; envelope: Envelope }>();
  #priorAnchors = new Map<string, ReceivedEntry>();
  #priorProven = new Set<string>();
  /** This view goes on from a retired connection's, so its streams were applied before. */
  #continued = false;
  ownData = false;
  constructor(
    readonly admission: Admission,
    readonly epoch = admission.epoch,
  ) {}
  /** Move the last applied stream state to the new admission without changing the retired
   * connection's authority. The new transport owns future writes. */
  continueWith(admission: Admission): Objects {
    const next = new Objects(admission);
    next.#continued = true;
    next.#heads = new Map(this.#heads);
    next.#ownSigningKeys = new Map(this.#ownSigningKeys);
    next.#ownerWriters = new Map(this.#ownerWriters);
    next.#ownerOnlyContent = this.#ownerOnlyContent;
    next.#seen = new Map(this.#seen);
    next.#positions = new Map(this.#positions);
    for (const [stream, prefix] of this.#prefixes)
      next.#prefixes.set(stream, { head: prefix.head, checkpoints: new Map(prefix.checkpoints) });
    next.#anchors = new Map(this.#anchors);
    next.#priorAnchors = new Map(this.#priorAnchors);
    next.#priorProven = new Set(this.#priorProven);
    next.#unseen = new Map(this.#unseen);
    next.ownData = this.ownData;
    return next;
  }
  head(stream: string) {
    const h = this.#heads.get(stream);
    return { seq: h?.seq ?? 0n, hash: h?.hash.slice() ?? new Uint8Array(32) };
  }
  /** Display verification only: this key came from a cut-admitted, authenticated
   * own envelope. It does not grant current publication or Remote authority. */
  ownSigningKey(writer: string): Uint8Array | undefined {
    return this.#ownSigningKeys.get(writer)?.slice();
  }
  /** Whether every own envelope admitted from this writer came from an owner-member device,
   * the browser's form of native `status_writers`. A bridge's records are visible, but only
   * an owner device can resolve a thread. */
  statusWriter(writer: string): boolean {
    return this.#ownerWriters.get(writer) === true;
  }
  /** False permanently for this epoch once any admitted content came from a non-owner. */
  get ownerOnlyContent(): boolean {
    return this.#ownerOnlyContent;
  }
  /** The updates a stream holds after its checkpoints (all of them when it has none): the ones
   * only the device that wrote the stream can combine into a checkpoint. */
  tail(stream: string): number {
    return Number(this.head(stream).seq - (this.#prefixes.get(stream)?.head.seq ?? 0n));
  }
  /** This device sealed a checkpoint over its own stream's `own` namespace at the stream's head
   * and the serve receipted it: the cut moves exactly as admitting it at catch-up would move it,
   * so the revision this device computes stays the serve's. */
  recordCheckpoint(stream: string, entry: ObjectEntry, head: Uint8Array) {
    const seq = decimal(entry.seq),
      current = this.head(stream),
      hash = binary(entry.envelopeHash, 32, 32),
      prior = this.#prefixes.get(stream);
    // The same checkpoint again (a retry after a restart) changes nothing.
    if (
      prior &&
      prior.head.seq === seq &&
      equal(prior.checkpoints.get('own') ?? new Uint8Array(), hash)
    )
      return;
    requireValue(
      seq > 0n &&
        seq === current.seq &&
        equal(head, current.hash) &&
        seq > (this.#prefixes.get(stream)?.head.seq ?? 0n),
    );
    this.#prefixes.set(stream, {
      head: { seq, hash: head.slice() },
      checkpoints: new Map([['own', hash]]),
    });
    this.#positions.set(`${stream}:own`, {
      streamId: stream,
      namespace: 'own',
      seq: entry.seq,
      envelopeHash: entry.envelopeHash,
    });
  }
  /** Checkpoints the serve says it holds that this view has not recorded: the latest notice per
   * stream and namespace. A notice grants nothing; it only says the revision computed here may
   * not be the serve's until a catch-up admits that checkpoint. */
  #unseen = new Map<
    string,
    { stream: string; namespace: Namespace; seq: bigint; hash: Uint8Array }
  >();
  /** The serve announced a stored checkpoint of `stream`. It is recorded as unseen unless this
   * view already holds that cut or a later one; nothing else changes. */
  noteCut(stream: string, namespace: Namespace, entry: Position) {
    generatedId(stream);
    const seq = decimal(entry.seq),
      hash = binary(entry.envelopeHash, 32, 32),
      key = `${stream}:${namespace}`,
      held = this.#unseen.get(key);
    requireValue(seq > 0n);
    if (this.#holds(stream, namespace, seq, hash) || (held && held.seq >= seq)) return;
    requireValue(held !== undefined || this.#unseen.size < 256);
    this.#unseen.set(key, { stream, namespace, seq, hash });
  }
  /** Whether the serve announced a content checkpoint of `stream` at `seq` or later that this
   * view has not admitted: only a catch-up brings that content here (#6735). */
  noticeCovers(stream: string, seq: bigint): boolean {
    const notice = this.#unseen.get(`${stream}:content`);
    return notice !== undefined && notice.seq >= seq && this.head(stream).seq < seq;
  }
  /** Whether the serve holds a checkpoint this view has not recorded. Notices that a catch-up
   * has since admitted, or a later cut has passed, no longer count. */
  hasUnseenCut(): boolean {
    for (const [key, cut] of this.#unseen)
      if (this.#holds(cut.stream, cut.namespace, cut.seq, cut.hash)) this.#unseen.delete(key);
    return this.#unseen.size > 0;
  }
  #holds(stream: string, namespace: Namespace, seq: bigint, hash: Uint8Array) {
    const cut = this.#prefixes.get(stream);
    return (
      cut !== undefined &&
      (cut.head.seq > seq ||
        (cut.head.seq === seq && equal(cut.checkpoints.get(namespace) ?? new Uint8Array(), hash)))
    );
  }
  cursors() {
    return [...this.#positions]
      .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0))
      .map(([, v]) => ({ ...v }));
  }
  /** The ordered page cuts without the space-wide membership head. */
  cuts(): string {
    return JSON.stringify([...this.#cuts('content'), ...this.#cuts('own')].map(({ cut }) => cut));
  }
  #cuts(namespace: 'content' | 'own') {
    return [...this.#heads.keys()].sort().map((streamId) => {
      const prefix = this.#prefixes.get(streamId),
        checkpointHash = prefix?.checkpoints.get(namespace) ?? null,
        checkpointSeq = checkpointHash ? prefix!.head.seq.toString() : '0',
        position = this.#positions.get(`${streamId}:${namespace}`),
        atCheckpoint =
          position !== undefined && checkpointHash !== null && position.seq === checkpointSeq,
        tailHeadSeq = position?.seq ?? '0';
      const cut = streamCut.input({
        streamId,
        namespace,
        checkpointHash,
        checkpointSeq,
        tailHeadSeq,
        tailHeadHash: atCheckpoint
          ? prefix!.head.hash
          : position
            ? binary(position.envelopeHash, 32, 32)
            : new Uint8Array(32),
      });
      return {
        written: tailHeadSeq !== '0',
        cut: { pageId: this.admission.page, epoch: this.epoch, namespace, cut: encodeBinary(cut) },
      };
    });
  }
  /** Native page::token parity: namespace order, stream order and exact cuts,
   * including the empty namespace of a shared per-device author chain. */
  revision(): Promise<string> {
    return this.#token(this.cuts());
  }
  /** Native `ContentRevision` parity: the page without what is said about it. It moves with any
   * writer's content, the epoch and the membership head, and not with a comment or an answer. A
   * stream that never wrote content is left out. */
  contentRevision(): Promise<string> {
    const written = this.#cuts('content').filter((value) => value.written);
    return this.#token(JSON.stringify(written.map(({ cut }) => cut)));
  }
  async #token(cuts: string): Promise<string> {
    const a = this.admission,
      head = a.pageHead;
    requireValue(head !== null);
    const bytes = await digest(
      frame(
        text('tmt-colab-page-revision-v1'),
        text(a.space),
        text(a.page),
        text(head.revision.toString()),
        head.hash.slice(),
        text(this.epoch),
        text(cuts),
      ),
    );
    return `v1:${[...bytes].map((b) => b.toString(16).padStart(2, '0')).join('')}`;
  }
  finish() {
    for (const { cut } of this.admission.cuts(undefined, this.epoch)) {
      const seq = decimal(cut.tailHeadSeq, true);
      if (seq === 0n) continue;
      const exact = this.#seen.get(`${cut.streamId}:${seq}`);
      requireValue(exact !== undefined && equal(exact, cut.tailHeadHash));
    }
  }
  async admit(
    stream: string,
    entry: ReceivedEntry,
    kind: 'update' | 'checkpoint' = 'update',
    namespace?: Namespace,
  ): Promise<AdmittedUpdate | null> {
    const prepared = await this.#prepare(stream, entry, kind, namespace);
    return prepared ? prepared() : null;
  }
  /** Prepare an in-order live broadcast without committing any stream state. A previous
   * authenticated envelope can prove the next link while its plaintext is still opening. */
  prepareBroadcast(stream: string, entry: ReceivedEntry, signal: AbortSignal) {
    return this.#prepare(stream, entry, 'update', undefined, signal);
  }
  async #prepare(
    stream: string,
    entry: ReceivedEntry,
    kind: 'update' | 'checkpoint',
    namespace?: Namespace,
    signal?: AbortSignal,
  ): Promise<PreparedUpdate | null> {
    signal?.throwIfAborted();
    exactKeys(entry, ['seq', 'envelopeHash', 'envelope']);
    generatedId(stream);
    const seq = decimal(entry.seq),
      hash = binary(entry.envelopeHash, 32, 32);
    const env = receivedEnvelope(
      entry.envelope,
      kind === 'checkpoint' ? MAX_ENVELOPE_BYTES : UPDATE_ENVELOPE_BYTES,
    );
    const { context: c, coveredDevice } = decodeHeader(env.header()),
      a = this.admission;
    // A checkpoint slot holds a checkpoint of the stream's own device, or an owner fold of it,
    // which another owner device signs and which names the stream as its covered device.
    const fold = kind === 'checkpoint' && c.kind === FOLD;
    requireValue(
      c.space === a.space &&
        c.page === a.page &&
        c.epoch === this.epoch &&
        (fold ? coveredDevice === stream : c.authorDevice === stream && c.kind === kind) &&
        c.streamSeq === entry.seq &&
        (namespace === undefined || c.namespace === namespace) &&
        equal(await env.hash(), hash),
    );
    let key: Uint8Array,
      coveredKey: Uint8Array | undefined,
      ownerDevice = false;
    if (fold) {
      // The anchor is the covered device's own update at n: a fold names a head that device
      // signed, never one its signer asserts. Without it the fold is refused and applies nothing.
      const anchor = this.#anchors.get(stream);
      requireValue(anchor !== undefined && anchor.seq === seq);
      const keys = a.readFold(c, stream, hash);
      await checkAnchor(env, anchor.envelope, keys.covered);
      key = keys.signer;
      coveredKey = keys.covered;
      ownerDevice = true;
    } else {
      const author = a.readAuthor(c, hash);
      key = author.key;
      ownerDevice = author.ownerDevice;
    }
    requireValue(
      await strictVerify(
        key,
        env.signature(),
        await signatureInput(env.header(), env.ciphertext()),
      ),
    );
    const ns = c.namespace;
    const name = `${stream}:${seq}`,
      head = (signal && this.#preparing.get(stream)) || this.head(stream);
    let replay = false;
    if (kind === 'checkpoint') {
      const prefix = this.#prefixes.get(stream);
      // The serve combined updates that this view had applied one by one. The retained state
      // cannot take their checkpoint; the full catch-up that follows reads it from the start.
      if (
        this.#continued &&
        this.#heads.has(stream) &&
        (prefix?.head.seq !== seq || head.seq !== seq)
      )
        throw new ResumeRejected('Retained history was combined');
      if (prefix) {
        requireValue(
          seq === prefix.head.seq && equal(c.prevHash, prefix.head.hash) && head.seq === seq,
        );
        const prior = prefix.checkpoints.get(ns);
        if (prior) {
          requireValue(equal(prior, hash));
          replay = true;
        }
      } else
        requireValue(
          head.seq === 0n && this.#heads.size < 256 && this.#seen.size < READ_TAIL_UPDATES + 256,
        );
    } else {
      const prior = this.#seen.get(name);
      if (prior) {
        requireValue(equal(prior, hash));
        replay = true;
      } else {
        // A notice can be a duplicate of a prepared but not committed broadcast.
        // Resolve such a notice on the ordinary ordered path.
        if (signal && seq <= head.seq) return null;
        requireValue(
          seq === head.seq + 1n &&
            equal(c.prevHash, head.hash) &&
            this.#seen.size < READ_TAIL_UPDATES + 256 &&
            (this.#heads.has(stream) || this.#heads.size < 256),
        );
      }
    }
    if (replay) {
      if (!signal && ns === 'own') this.ownData = true;
      return null;
    }
    requireValue(this.#positions.has(`${stream}:${ns}`) || this.#positions.size < 256);
    signal?.throwIfAborted();
    const opening = env.open(c, a.readRoot(this.epoch), key, fold ? stream : undefined);
    const preparedHead = { seq, hash };
    const consumed = new AbortController();
    if (signal) {
      this.#preparing.set(stream, preparedHead);
      // WebCrypto cannot cancel an open already submitted. Wipe its result on shutdown,
      // including when the ordered consumer never reaches this entry.
      void opening.then(
        (plaintext) => {
          if (signal.aborted) plaintext.fill(0);
          else
            signal.addEventListener('abort', () => plaintext.fill(0), {
              once: true,
              signal: consumed.signal,
            });
        },
        () => {},
      );
    }
    return async () => {
      const plaintext = await opening;
      consumed.abort();
      try {
        signal?.throwIfAborted();
        if (signal) {
          const committed = this.head(stream);
          requireValue(
            seq === committed.seq + 1n &&
              equal(c.prevHash, committed.hash) &&
              this.#seen.size < READ_TAIL_UPDATES + 256 &&
              (this.#heads.has(stream) || this.#heads.size < 256) &&
              (this.#positions.has(`${stream}:${ns}`) || this.#positions.size < 256),
          );
          if (this.#preparing.get(stream) === preparedHead) this.#preparing.delete(stream);
        }
        if (plaintext.length > (kind === 'checkpoint' ? STATE_BYTES : UPDATE_BYTES))
          throw new Error('Checkpoint decoder capacity');
        if (kind === 'checkpoint') {
          let prefix = this.#prefixes.get(stream);
          if (!prefix) {
            prefix = { head: { seq, hash: c.prevHash.slice() }, checkpoints: new Map() };
            this.#prefixes.set(stream, prefix);
            this.#heads.set(stream, prefix.head);
            this.#seen.set(name, prefix.head.hash);
          }
          prefix.checkpoints.set(ns, hash);
        } else {
          this.#seen.set(name, hash);
          this.#heads.set(stream, { seq, hash });
        }
        this.#positions.set(`${stream}:${ns}`, {
          streamId: stream,
          namespace: ns,
          seq: entry.seq,
          envelopeHash: entry.envelopeHash,
        });
        if (ns === 'content' && !ownerDevice) this.#ownerOnlyContent = false;
        if (ns === 'own') {
          this.ownData = true;
          // The writer of an own record is the covered device, so its key is the one that vouches.
          this.#ownSigningKeys.set(stream, (coveredKey ?? key).slice());
          this.#ownerWriters.set(stream, (this.#ownerWriters.get(stream) ?? true) && ownerDevice);
        }
        return { namespace: ns, writer: stream, update: plaintext };
      } catch (error) {
        plaintext.fill(0);
        throw error;
      }
    };
  }
  /** An anchor frame: the covered stream's update envelope at n, which a fold that follows is
   * checked against. It is signed by an owner-member device within what its revoke cut allows,
   * and applies to nothing: it moves no head, cut or cursor. */
  async #admitAnchor(stream: string, entry: ReceivedEntry, namespace: Namespace) {
    exactKeys(entry, ['seq', 'envelopeHash', 'envelope']);
    const seq = decimal(entry.seq),
      hash = binary(entry.envelopeHash, 32, 32),
      env = receivedEnvelope(entry.envelope, UPDATE_ENVELOPE_BYTES);
    const { context: c, coveredDevice } = decodeHeader(env.header()),
      a = this.admission;
    requireValue(
      seq > 0n &&
        c.space === a.space &&
        c.page === a.page &&
        c.epoch === this.epoch &&
        c.kind === 'update' &&
        coveredDevice === undefined &&
        c.authorDevice === stream &&
        c.streamSeq === entry.seq &&
        c.namespace === namespace &&
        equal(await env.hash(), hash) &&
        (this.#anchors.has(stream) || this.#anchors.size < 256),
    );
    const author = a.readAuthor(c, hash);
    requireValue(
      author.ownerDevice &&
        (await strictVerify(
          author.key,
          env.signature(),
          await signatureInput(env.header(), env.ciphertext()),
        )),
    );
    this.#anchors.set(stream, { seq, envelope: env });
  }
  /** Verify retained prior-cut evidence without applying it or advancing a current-epoch head. */
  async verifyPriorCutAnchor(
    epoch: string,
    cut: ReturnType<typeof streamCut.decode>,
    entry: ReceivedEntry,
  ): Promise<boolean> {
    try {
      exactKeys(entry, ['seq', 'envelopeHash', 'envelope']);
      const seq = decimal(entry.seq);
      const hash = binary(entry.envelopeHash, 32, 32);
      const emptyTail =
        cut.checkpointHash !== null &&
        cut.tailHeadSeq === cut.checkpointSeq &&
        cut.tailHeadHash.every((byte) => byte === 0);
      const env = receivedEnvelope(
        entry.envelope,
        emptyTail ? MAX_ENVELOPE_BYTES : UPDATE_ENVELOPE_BYTES,
      );
      const { context, coveredDevice } = decodeHeader(env.header());
      const expectedHash = emptyTail ? cut.checkpointHash! : cut.tailHeadHash;
      requireValue(
        seq > 0n &&
          context.space === this.admission.space &&
          context.page === this.admission.page &&
          context.epoch === epoch &&
          context.authorDevice === cut.streamId &&
          context.streamSeq === entry.seq &&
          entry.seq === cut.tailHeadSeq &&
          coveredDevice === undefined &&
          (emptyTail
            ? context.kind === 'checkpoint' && context.namespace === cut.namespace
            : context.kind === 'update') &&
          equal(hash, expectedHash) &&
          equal(await env.hash(), expectedHash),
      );
      const author = this.admission.readAuthor(context, hash);
      return (
        author.ownerDevice &&
        (await strictVerify(
          author.key,
          env.signature(),
          await signatureInput(env.header(), env.ciphertext()),
        ))
      );
    } catch {
      return false;
    }
  }
  /** A fold is signed by its signer, so its covered device must also sign the retained anchor. */
  async verifyPriorFoldCut(
    epoch: string,
    cut: ReturnType<typeof streamCut.decode>,
    checkpoint: ReceivedEntry,
    anchor?: ReceivedEntry,
  ): Promise<boolean> {
    try {
      requireValue(anchor !== undefined && cut.checkpointHash !== null);
      exactKeys(checkpoint, ['seq', 'envelopeHash', 'envelope']);
      exactKeys(anchor, ['seq', 'envelopeHash', 'envelope']);
      const fold = receivedEnvelope(checkpoint.envelope, MAX_ENVELOPE_BYTES);
      const covered = receivedEnvelope(anchor.envelope, UPDATE_ENVELOPE_BYTES);
      const { context, coveredDevice } = decodeHeader(fold.header());
      const hash = binary(checkpoint.envelopeHash, 32, 32);
      requireValue(
        context.space === this.admission.space &&
          context.page === this.admission.page &&
          context.epoch === epoch &&
          context.kind === FOLD &&
          context.namespace === cut.namespace &&
          coveredDevice === cut.streamId &&
          checkpoint.seq === cut.checkpointSeq &&
          cut.tailHeadSeq === cut.checkpointSeq &&
          cut.tailHeadHash.every((byte) => byte === 0) &&
          context.streamSeq === checkpoint.seq &&
          anchor.seq === checkpoint.seq &&
          equal(hash, cut.checkpointHash) &&
          equal(await fold.hash(), hash) &&
          equal(await covered.hash(), binary(anchor.envelopeHash, 32, 32)),
      );
      const keys = this.admission.readFold(context, cut.streamId, hash);
      requireValue(
        await strictVerify(
          keys.signer,
          fold.signature(),
          await signatureInput(fold.header(), fold.ciphertext()),
        ),
      );
      await checkAnchor(fold, covered, keys.covered);
      return true;
    } catch {
      return false;
    }
  }
  priorCutVerified(epoch: string, cut: ReturnType<typeof streamCut.decode>): boolean {
    return this.#priorProven.has(priorCutKey(epoch, cut));
  }
  /** An owner catchup may carry historical proof objects in existing anchor/fold frames.
   * They are compared to signed cuts and never applied to the current page. */
  async admitPriorEvidence(value: unknown): Promise<boolean> {
    if (!Array.isArray(value) || value.length !== 1) return false;
    const row = value[0] as Record<string, unknown> | null;
    if (!row || typeof row !== 'object' || typeof row.streamId !== 'string') return false;
    const anchored = Object.hasOwn(row, 'anchor');
    const entry = (anchored ? row.anchor : row.checkpoint) as ReceivedEntry | null;
    if (!entry || typeof entry !== 'object' || typeof entry.seq !== 'string') return false;
    const candidates = this.admission
      .priorContentCuts()
      .filter(({ cut }) => cut.streamId === row.streamId && cut.tailHeadSeq === entry.seq);
    let context: ReturnType<typeof decodeHeader>;
    try {
      context = decodeHeader(
        receivedEnvelope(
          entry.envelope,
          anchored ? UPDATE_ENVELOPE_BYTES : MAX_ENVELOPE_BYTES,
        ).header(),
      );
    } catch {
      if (!candidates.length) return false;
      this.admission.invalidatePriorEpochProof();
      return true;
    }
    if (context.context.epoch === this.epoch) return false;
    try {
      requireValue(decimal(context.context.epoch) < decimal(this.epoch));
      exactKeys(
        row,
        anchored
          ? ['streamId', 'namespace', 'checkpoint', 'anchor', 'tail']
          : ['streamId', 'namespace', 'checkpoint', 'tail'],
      );
      requireValue(Array.isArray(row.tail) && row.tail.length === 0);
      if (anchored) requireValue(row.checkpoint === null);
      requireValue(row.namespace === context.context.namespace);
      const matching = candidates.filter(({ epoch }) => epoch === context.context.epoch);
      requireValue(matching.length > 0);
      const key = `${context.context.epoch}:${row.streamId}:${entry.seq}`;
      if (anchored && context.context.kind === 'update') {
        // A fold's update anchor arrives before its checkpoint; it grants nothing on its own.
        requireValue(
          this.#priorAnchors.has(key) || this.#anchors.size + this.#priorAnchors.size < 256,
        );
        this.#priorAnchors.set(key, entry);
      }
      for (const { epoch, cut } of matching) {
        const ok =
          !anchored && context.context.kind === FOLD
            ? await this.verifyPriorFoldCut(epoch, cut, entry, this.#priorAnchors.get(key))
            : await this.verifyPriorCutAnchor(epoch, cut, entry);
        if (ok) this.#priorProven.add(priorCutKey(epoch, cut));
        else if (
          !(
            anchored &&
            context.context.kind === 'update' &&
            cut.checkpointHash &&
            cut.tailHeadSeq === cut.checkpointSeq &&
            cut.tailHeadHash.every((byte) => byte === 0)
          )
        )
          this.admission.invalidatePriorEpochProof();
      }
    } catch {
      this.admission.invalidatePriorEpochProof();
    }
    return true;
  }
  async streams(
    value: unknown,
  ): Promise<{ checkpoints: AdmittedUpdate[]; updates: AdmittedUpdate[] }> {
    requireValue(Array.isArray(value) && value.length <= 256);
    const updates: AdmittedUpdate[] = [],
      checkpoints: AdmittedUpdate[] = [];
    let count = 0;
    for (const stream of value) {
      // An anchor frame carries one more key, so a reader that does not know folds refuses it.
      const anchored =
        typeof stream === 'object' && stream !== null && Object.hasOwn(stream, 'anchor');
      exactKeys(
        stream,
        anchored
          ? ['streamId', 'namespace', 'checkpoint', 'anchor', 'tail']
          : ['streamId', 'namespace', 'checkpoint', 'tail'],
      );
      requireValue(
        typeof stream.streamId === 'string' &&
          ['content', 'own'].includes(stream.namespace as string),
      );
      generatedId(stream.streamId);
      requireValue(Array.isArray(stream.tail) && stream.tail.length <= 256);
      count += stream.tail.length + (stream.checkpoint === null && !anchored ? 0 : 1);
      requireValue(count <= 1);
      if (anchored) {
        requireValue(stream.checkpoint === null && stream.tail.length === 0);
        await this.#admitAnchor(
          stream.streamId,
          stream.anchor as ReceivedEntry,
          stream.namespace as Namespace,
        );
        continue;
      }
      if (stream.checkpoint !== null) {
        const update = await this.admit(
          stream.streamId,
          stream.checkpoint as ReceivedEntry,
          'checkpoint',
          stream.namespace as Namespace,
        );
        if (update) checkpoints.push(update);
      }
      for (const entry of stream.tail) {
        const update = await this.admit(
          stream.streamId,
          entry as ReceivedEntry,
          'update',
          stream.namespace as Namespace,
        );
        if (update) updates.push(update);
      }
    }
    return { checkpoints, updates };
  }
}
