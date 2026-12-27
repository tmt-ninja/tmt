import {
  attachment,
  binary,
  decimal,
  digest,
  encodeBinary,
  equal,
  exactKeys,
  generatedId,
  requireValue,
  text,
} from '@tmt/colab-client';

import type { AttachmentHistorySource } from './attachment-history.js';
import {
  AttachmentReadError,
  NoObjectChannelError,
  attachmentNamespace,
  type CommittedObjectVerifier,
} from './attachments.js';

/** The person-facing reason for a wire error on a read; a retry cannot help `denied` or
 * `not-found`, may help `changed`, and `unavailable` is everything else. */
const refusedRead = (code: string): AttachmentReadError =>
  code === 'no-object-channel'
    ? new NoObjectChannelError()
    : new AttachmentReadError(
        code === 'denied' || code === 'not-found'
          ? code
          : code === 'conflict'
            ? 'changed'
            : 'unavailable',
      );

const POLICY_BYTES = 2048;
export const ATTACHMENT_CHUNK_BYTES = 32 * 1024;
/** The chunks of one object on their way at once (#9339). */
const CHUNKS_AT_ONCE = 5;
/** An answer within this lets one more go; one later than the second sends them singly again. */
const QUICK_MS = 1_500;
const SLOW_MS = 5_000;
/**
 * Asks for the chunks `from` to `to` several at once and takes each answer in its turn; the first
 * failure ends it. It starts with one: a line that is slow by its width gains nothing from more, and
 * each would wait for the ones before it within its own bound.
 */
export async function inTurn<T>(
  from: number,
  to: number,
  ask: (index: number) => Promise<T>,
  take: (answer: Promise<T>, index: number) => Promise<void>,
): Promise<void> {
  const sent: { at: number; answer: Promise<T> }[] = [];
  let next = from;
  let room = 1;
  for (let index = from; index < to; index++) {
    for (; next < to && sent.length < room; next++) {
      const answer = ask(next);
      // Taken in its turn; after an earlier one failed nobody takes it.
      answer.catch(() => {});
      sent.push({ at: performance.now(), answer });
    }
    const { at, answer } = sent.shift()!;
    await take(answer, index);
    const took = performance.now() - at;
    if (took < QUICK_MS) room = Math.min(room + 1, CHUNKS_AT_ONCE);
    else if (took > SLOW_MS) room = 1;
  }
}
function bounded(value: unknown): Uint8Array {
  const bytes = text(JSON.stringify(value));
  requireValue(bytes.length <= POLICY_BYTES);
  return bytes;
}
/** Exact minimal opaque binding persisted by Remote. Labels and the complete
 * descriptor remain in Colab's encrypted content/captured transfer owner. */
export async function uploadPolicy(raw: attachment.AttachmentDescriptor): Promise<Uint8Array> {
  const d = attachment.attachmentDescriptor(raw);
  return bounded({
    version: 1,
    space: d.space,
    page: d.page,
    epoch: d.epoch,
    target: d.source,
    attachmentId: d.attachmentId,
    descriptorHash: hex(await attachment.attachmentHash(d)),
    objectId: d.objectId,
    envelopeHash: d.envelopeHash,
    payloadSha256: d.payloadSha256,
    payloadBytes: d.payloadBytes,
    plaintextBytes: d.plaintextBytes,
  });
}
export function readPolicy(
  raw: attachment.AttachmentDescriptor,
  peerEpoch: string,
  selector: attachment.AttachmentSelector,
): Uint8Array {
  const d = attachment.attachmentDescriptor(raw),
    reference = attachment.attachmentSelector(selector);
  decimal(peerEpoch);
  return bounded({ version: 1, space: d.space, page: d.page, epoch: peerEpoch, reference });
}
function hex(bytes: Uint8Array) {
  return [...bytes].map((b) => b.toString(16).padStart(2, '0')).join('');
}
/** Immutable byte/target retention, not authority or proof of commit. The sync
 * peer and actual Session are freshly admitted by native callbacks for every call.
 * The caller allocates transferId once; uncertain recovery keeps this same owner. */
export class FrozenAttachmentUpload {
  private constructor(
    readonly transferId: string,
    private readonly capturedDescriptor: attachment.AttachmentDescriptor,
    readonly base: string,
    private readonly ciphertext: Uint8Array,
    private readonly capturedPolicy: Uint8Array,
  ) {}
  static async capture(
    raw: attachment.AttachmentDescriptor,
    base: string,
    transferId: string,
    bytes: Uint8Array,
  ): Promise<FrozenAttachmentUpload> {
    generatedId(transferId);
    requireValue(/^v1:[0-9a-f]{64}$/.test(base));
    const descriptor = attachment.attachmentDescriptor(raw),
      ciphertext = bytes.slice();
    requireValue(
      ciphertext.length === Number(decimal(descriptor.payloadBytes)) &&
        ciphertext.length <= attachment.ATTACHMENT_PAYLOAD_BYTES,
    );
    requireValue(hex(await digest(ciphertext)) === descriptor.payloadSha256);
    return new FrozenAttachmentUpload(
      transferId,
      descriptor,
      base,
      ciphertext,
      await uploadPolicy(descriptor),
    );
  }
  get descriptor(): attachment.AttachmentDescriptor {
    return attachment.attachmentDescriptor(this.capturedDescriptor);
  }
  /** Returns a copy; a changed draft cannot rewrite an original's status input. */
  policy(): Uint8Array {
    return this.capturedPolicy.slice();
  }
  part(index: number): Uint8Array {
    requireValue(Number.isSafeInteger(index) && index >= 0);
    const start = index * ATTACHMENT_CHUNK_BYTES;
    requireValue(Number.isSafeInteger(start) && start < this.ciphertext.length);
    return this.ciphertext.slice(start, start + ATTACHMENT_CHUNK_BYTES);
  }
}

export type AttachmentObjectRequest =
  | { method: 'config' }
  | { method: 'httpread'; selector: attachment.AttachmentSelector }
  | { method: 'httpreadbatch'; selectors: readonly attachment.AttachmentSelector[] }
  | { method: 'history'; historyId: string; epoch: string }
  | { method: 'historynext' | 'historycancel'; historyId: string }
  | {
      method: 'begin' | 'status';
      transferId: string;
      descriptor: attachment.AttachmentDescriptor;
      base: string;
    }
  | { method: 'part'; transferId: string; index: number; bytes: string }
  | { method: 'commit' | 'discard'; transferId: string }
  | {
      method: 'verify';
      transferId: string;
      descriptor: attachment.AttachmentDescriptor;
      base: string;
      offset: number;
      count: number;
    }
  | { method: 'read'; selector: attachment.AttachmentSelector; offset: number; count: number };
export type UsageDetails =
  | {
      state: 'known';
      chargedBytes: number;
      entries: number;
      activeUploads: number;
      retainedIdentities: number;
    }
  | { state: 'unknown' }
  | { state: 'unsupported'; hint: string };
export type AttachmentObjectOutcome =
  | { ok: Record<string, unknown> }
  | { error: { code: string; limit?: string; usage?: UsageDetails } };
/** An exact correlated reply is still not a publication permit. Each consumer
 * checks its expected result/binding and the existing native/browser admission. */
export function objectOutcome(
  raw: unknown,
  method: AttachmentObjectRequest['method'],
): AttachmentObjectOutcome {
  requireValue(raw !== null && typeof raw === 'object' && !Array.isArray(raw));
  const result = raw as Record<string, unknown>;
  if (Object.hasOwn(result, 'error')) {
    exactKeys(result, ['error']);
    requireValue(
      result.error !== null && typeof result.error === 'object' && !Array.isArray(result.error),
    );
    const error = result.error as Record<string, unknown>;
    requireValue(
      [
        'denied',
        'unavailable',
        'no-object-channel',
        'invalid',
        'conflict',
        'capacity',
        'not-found',
        'unknown',
      ].includes(error.code as string),
    );
    exactKeys(
      error,
      error.code === 'capacity'
        ? // An earlier serve names no limit for its own bound on unfinished uploads.
          ['code', 'limit', 'usage'].filter((key) => key === 'code' || key in error)
        : ['code'],
    );
    if ('usage' in error) {
      requireValue(
        error.usage !== null && typeof error.usage === 'object' && !Array.isArray(error.usage),
      );
      const usage = error.usage as Record<string, unknown>;
      if (usage.state === 'known') {
        exactKeys(usage, [
          'state',
          'chargedBytes',
          'entries',
          'activeUploads',
          'retainedIdentities',
        ]);
        for (const key of ['chargedBytes', 'entries', 'activeUploads', 'retainedIdentities'])
          requireValue(
            typeof usage[key] === 'number' &&
              Number.isSafeInteger(usage[key]) &&
              (usage[key] as number) >= 0,
          );
        for (const key of ['entries', 'activeUploads', 'retainedIdentities'])
          requireValue((usage[key] as number) <= 0xffff_ffff);
      } else if (usage.state === 'unsupported') {
        exactKeys(usage, ['state', 'hint']);
        requireValue(
          typeof usage.hint === 'string' && usage.hint.length > 0 && usage.hint.length <= 1024,
        );
      } else {
        exactKeys(usage, ['state']);
        requireValue(usage.state === 'unknown');
      }
    }
    if ('limit' in error)
      requireValue(
        [
          'namespace-bytes',
          'extension-bytes',
          'installation-bytes',
          'namespace-entries',
          'extension-entries',
          'installation-entries',
          'active-intents',
          'retained-extension',
          'retained-installation',
          'requests',
        ].includes(error.limit as string),
      );
    requireValue(
      error.code !== 'unknown' || ['begin', 'part', 'commit', 'discard'].includes(method),
    );
    requireValue(
      error.code !== 'not-found' ||
        ['read', 'verify', 'httpread', 'httpreadbatch'].includes(method),
    );
    return { error: error as { code: string; limit?: string; usage?: UsageDetails } };
  }
  exactKeys(result, ['ok']);
  requireValue(result.ok !== null && typeof result.ok === 'object' && !Array.isArray(result.ok));
  const ok = result.ok as Record<string, unknown>;
  const allowed: Record<AttachmentObjectRequest['method'], readonly string[]> = {
    config: ['config'],
    history: ['history'],
    historynext: ['history'],
    historycancel: ['history-end'],
    begin: ['pending', 'committed'],
    part: ['progress'],
    commit: ['committed'],
    status: ['pending', 'committed', 'state'],
    discard: ['state'],
    read: ['read'],
    httpread: ['minted-read', 'http-unavailable'],
    httpreadbatch: ['mint-end', 'http-unavailable'],
    verify: ['read'],
  };
  requireValue(allowed[method].includes(ok.result as string));
  switch (ok.result) {
    case 'minted-read':
      exactKeys(ok, ['result', 'id', 'proof']);
      requireValue(typeof ok.id === 'string' && typeof ok.proof === 'string');
      generatedId(ok.id);
      generatedId(ok.proof);
      break;
    case 'mint-end':
    case 'http-unavailable':
      exactKeys(ok, ['result']);
      break;
    case 'history':
      exactKeys(ok, ['result', 'frame', 'more']);
      requireValue(
        ok.frame !== null &&
          typeof ok.frame === 'object' &&
          !Array.isArray(ok.frame) &&
          typeof ok.more === 'boolean',
      );
      requireValue(text(JSON.stringify(ok.frame)).length <= 64 * 1024);
      break;
    case 'history-end':
      exactKeys(ok, ['result']);
      break;
    case 'pending':
      exactKeys(ok, [
        'result',
        'nextIndex',
        'received',
        ...(method === 'status' ? ['expiresAtMs'] : []),
      ]);
      if (method === 'status')
        requireValue(Number.isSafeInteger(ok.expiresAtMs) && (ok.expiresAtMs as number) > 0);
    // fall through: both forms carry canonical progress counters.
    case 'progress':
      if (ok.result === 'progress') exactKeys(ok, ['result', 'nextIndex', 'received']);
      requireValue(
        Number.isSafeInteger(ok.nextIndex) &&
          (ok.nextIndex as number) >= 0 &&
          (ok.nextIndex as number) <= 0xffff_ffff &&
          Number.isSafeInteger(ok.received) &&
          (ok.received as number) >= 0 &&
          (ok.received as number) <= attachment.ATTACHMENT_PAYLOAD_BYTES,
      );
      break;
    case 'committed':
      exactKeys(ok, ['result', 'opaqueKey', 'payloadSha256', 'payloadBytes']);
      binary(ok.opaqueKey, 32, 32);
      requireValue(
        typeof ok.payloadSha256 === 'string' &&
          /^[0-9a-f]{64}$/.test(ok.payloadSha256) &&
          Number.isSafeInteger(ok.payloadBytes) &&
          (ok.payloadBytes as number) > 0 &&
          (ok.payloadBytes as number) <= attachment.ATTACHMENT_PAYLOAD_BYTES,
      );
      break;
    case 'state':
      exactKeys(ok, ['result', 'state']);
      requireValue(
        ['expired', 'discarded', 'unavailable', 'unknown', 'notObserved'].includes(
          ok.state as string,
        ),
      );
      break;
    case 'read':
      exactKeys(ok, ['result', 'offset', 'totalBytes', 'bytes']);
      requireValue(
        Number.isSafeInteger(ok.offset) &&
          (ok.offset as number) >= 0 &&
          Number.isSafeInteger(ok.totalBytes) &&
          (ok.totalBytes as number) > 0 &&
          (ok.totalBytes as number) <= attachment.ATTACHMENT_PAYLOAD_BYTES,
      );
      binary(ok.bytes, ATTACHMENT_CHUNK_BYTES);
      break;
    case 'config':
      exactKeys(ok, ['result', 'projection', 'backend', 'capabilities', 'limits']);
      requireValue(ok.projection === 'browser');
      exactKeys(ok.backend, ['id', 'source', 'editable']);
      exactKeys(ok.capabilities, ['immutableCreate', 'chunkedRead', 'recoverByOriginalId']);
      exactKeys(ok.limits, ['payloadBytes', 'chunkBytes']);
      break;
  }
  return { ok };
}

export const MINT_BATCH = 16;
// Prepared permits are only for the initial viewport fetch pass.
const MINT_REUSE_MS = 5_000;

export type MintProgress = (index: number, item: AttachmentObjectOutcome) => void;
export type AttachmentObjectCall = (
  request: AttachmentObjectRequest,
  deadline: number,
  progress?: MintProgress,
) => Promise<AttachmentObjectOutcome>;
/** No upload replay or replacement identity: uncertain callers ask status using
 * this same frozen original. Commit returns data only, never publishes content. */
export class AttachmentObjectChannel {
  #legacyHttp = false;
  #mints = new Map<string, { issued: number; result: Promise<AttachmentObjectOutcome> }>();

  constructor(
    private readonly call: AttachmentObjectCall,
    private readonly http?: { mount: URL; signal: AbortSignal; batchMint?(): boolean },
  ) {}
  historySource(): AttachmentHistorySource {
    const call = this.call;
    return {
      async *frames(epoch, deadline) {
        decimal(epoch);
        const historyId = crypto.randomUUID();
        let finished = false;
        try {
          let request: AttachmentObjectRequest = { method: 'history', historyId, epoch };
          for (;;) {
            requireValue(performance.now() < deadline);
            const result = await call(request, deadline);
            requireValue(
              performance.now() < deadline &&
                'ok' in result &&
                result.ok.result === 'history' &&
                typeof result.ok.more === 'boolean',
            );
            finished = result.ok.more === false;
            yield JSON.stringify(result.ok.frame);
            if (finished) return;
            request = { method: 'historynext', historyId };
          }
        } finally {
          // Best-effort explicit release; native also expires the original
          // absolute stream deadline and joins it on peer/channel close.
          if (!finished && performance.now() < deadline) {
            try {
              await call({ method: 'historycancel', historyId }, deadline);
            } catch {}
          }
        }
      },
    };
  }
  config(deadline: number) {
    return this.call({ method: 'config' }, deadline);
  }
  begin(original: FrozenAttachmentUpload, deadline: number) {
    return this.call(
      {
        method: 'begin',
        transferId: original.transferId,
        descriptor: original.descriptor,
        base: original.base,
      },
      deadline,
    );
  }
  status(original: FrozenAttachmentUpload, deadline: number) {
    return this.call(
      {
        method: 'status',
        transferId: original.transferId,
        descriptor: original.descriptor,
        base: original.base,
      },
      deadline,
    );
  }
  part(original: FrozenAttachmentUpload, index: number, deadline: number) {
    return this.call(
      {
        method: 'part',
        transferId: original.transferId,
        index,
        bytes: encodeBinary(original.part(index)),
      },
      deadline,
    );
  }
  commit(original: FrozenAttachmentUpload, deadline: number) {
    return this.call({ method: 'commit', transferId: original.transferId }, deadline);
  }
  discard(original: FrozenAttachmentUpload, deadline: number) {
    return this.call({ method: 'discard', transferId: original.transferId }, deadline);
  }
  verifier(original: FrozenAttachmentUpload): CommittedObjectVerifier {
    return this.reader(original.descriptor, (offset, count) => ({
      method: 'verify',
      transferId: original.transferId,
      descriptor: original.descriptor,
      base: original.base,
      offset,
      count,
    }));
  }
  canBatchMint(): boolean {
    return !this.#legacyHttp && Boolean(this.http?.batchMint?.()) && !this.http?.signal.aborted;
  }

  /** Register a bounded mint for the visible entries before their individual reads. */
  prepareMints(selectors: readonly attachment.AttachmentSelector[], deadline: number): void {
    if (!this.canBatchMint()) return;
    const now = performance.now();
    for (const [key, entry] of this.#mints) {
      if (now - entry.issued >= MINT_REUSE_MS) this.#mints.delete(key);
    }
    if (this.#mints.size >= MINT_BATCH) return;
    const waiting = new Map<string, attachment.AttachmentSelector>();
    for (const selector of selectors) {
      const key = JSON.stringify(selector);
      if (!this.#mints.has(key)) waiting.set(key, selector);
      if (waiting.size + this.#mints.size === MINT_BATCH) break;
    }
    if (!waiting.size) return;
    const settle: ((value: AttachmentObjectOutcome) => void)[] = [];
    for (const key of waiting.keys()) {
      const result = new Promise<AttachmentObjectOutcome>((resolve) => {
        settle.push(resolve);
      });
      this.#mints.set(key, { issued: now, result });
    }
    const unavailable = { error: { code: 'unavailable' } };
    void this.call(
      { method: 'httpreadbatch', selectors: [...waiting.values()] },
      deadline,
      (index, item) => settle[index](item),
    )
      .then((outcome) => {
        const fallback = 'ok' in outcome && outcome.ok.result === 'http-unavailable';
        if (fallback) this.#legacyHttp = true;
        // An indexed result already settled its promise; only pending entries use this outcome.
        for (const resolve of settle)
          resolve(fallback || 'error' in outcome ? outcome : unavailable);
      })
      .catch(() => {
        for (const resolve of settle) resolve(unavailable);
      });
  }

  read(
    raw: attachment.AttachmentSelector,
    descriptor: attachment.AttachmentDescriptor,
  ): CommittedObjectVerifier {
    const selector = attachment.attachmentSelector(raw);
    const legacy = this.reader(descriptor, (offset, count) => ({
      method: 'read',
      selector,
      offset,
      count,
    }));
    const http = this.http;
    if (!http) return legacy;
    return {
      readCommitted: async (namespace, key, deadline) => {
        requireValue(
          equal(namespace, await attachmentNamespace(descriptor.space, descriptor.page)) &&
            hex(key) === descriptor.objectId,
        );
        requireValue(!http.signal.aborted && performance.now() < deadline);
        const selectorKey = JSON.stringify(selector);
        const prepared = this.#mints.get(selectorKey);
        this.#mints.delete(selectorKey);
        const mint =
          prepared && performance.now() - prepared.issued < MINT_REUSE_MS
            ? await prepared.result
            : this.#legacyHttp
              ? undefined
              : await this.call({ method: 'httpread', selector }, deadline);
        requireValue(!http.signal.aborted && performance.now() < deadline);
        if (mint) {
          if ('error' in mint) throw refusedRead(mint.error.code);
          if (mint.ok.result === 'minted-read')
            return readCiphertext(http, mint.ok, descriptor, deadline);
          requireValue(mint.ok.result === 'http-unavailable');
          this.#legacyHttp = true;
        }
        return legacy.readCommitted(namespace, key, deadline);
      },
    };
  }
  private reader(
    raw: attachment.AttachmentDescriptor,
    request: (offset: number, count: number) => AttachmentObjectRequest,
  ): CommittedObjectVerifier {
    const descriptor = attachment.attachmentDescriptor(raw);
    return {
      readCommitted: async (namespace, key, deadline) => {
        requireValue(
          equal(namespace, await attachmentNamespace(descriptor.space, descriptor.page)) &&
            hex(key) === descriptor.objectId,
        );
        const length = Number(decimal(descriptor.payloadBytes));
        requireValue(length > 0 && length <= attachment.ATTACHMENT_PAYLOAD_BYTES);
        const bytes = new Uint8Array(length);
        const start = (index: number) => index * ATTACHMENT_CHUNK_BYTES;
        const size = (index: number) => Math.min(ATTACHMENT_CHUNK_BYTES, length - start(index));
        await inTurn(
          0,
          Math.ceil(length / ATTACHMENT_CHUNK_BYTES),
          async (index) => {
            requireValue(performance.now() < deadline);
            return this.call(request(start(index), size(index)), deadline);
          },
          async (answer, index) => {
            const outcome = await answer;
            if ('error' in outcome) throw refusedRead(outcome.error.code);
            const ok = outcome.ok;
            exactKeys(ok, ['result', 'offset', 'totalBytes', 'bytes']);
            requireValue(
              ok.result === 'read' && ok.offset === start(index) && ok.totalBytes === length,
            );
            bytes.set(binary(ok.bytes, size(index), size(index)), start(index));
          },
        );
        requireValue(
          performance.now() < deadline && hex(await digest(bytes)) === descriptor.payloadSha256,
        );
        return bytes;
      },
    };
  }
}

/** The encrypted object is buffered within its authenticated descriptor's exact size. The
 * attachment opener still owns creator and AEAD verification and the final page-scope recheck. */
async function readCiphertext(
  http: { mount: URL; signal: AbortSignal },
  mint: Record<string, unknown>,
  descriptor: attachment.AttachmentDescriptor,
  deadline: number,
): Promise<Uint8Array> {
  const { id, proof } = mint;
  requireValue(typeof id === 'string' && typeof proof === 'string');
  generatedId(id);
  generatedId(proof);
  const url = new URL(`objects/read/${id}`, http.mount);
  requireValue(url.origin === location.origin && performance.now() < deadline);
  const length = Number(decimal(descriptor.payloadBytes));
  requireValue(length > 0 && length <= attachment.ATTACHMENT_PAYLOAD_BYTES);
  const controller = new AbortController();
  const abort = () => controller.abort();
  http.signal.addEventListener('abort', abort, { once: true });
  const timer = Number.isFinite(deadline)
    ? setTimeout(abort, Math.max(0, deadline - performance.now()))
    : undefined;
  if (http.signal.aborted) abort();
  try {
    const response = await fetch(url, {
      mode: 'same-origin',
      cache: 'no-store',
      redirect: 'error',
      referrerPolicy: 'no-referrer',
      headers: { 'tmt-object-proof': proof },
      signal: controller.signal,
    });
    // A refusal gives no reason: the opener says the page changed when it did (#8747).
    if (response.status === 404) throw new AttachmentReadError('unavailable');
    requireValue(
      response.status === 200 &&
        response.headers.get('content-type') === 'application/octet-stream' &&
        response.headers.get('content-length') === String(length) &&
        response.headers.get('etag') === `"${descriptor.payloadSha256}"` &&
        response.body !== null,
    );
    const incoming = response.body.getReader();
    const bytes = new Uint8Array(length);
    let offset = 0;
    try {
      for (;;) {
        const { value, done } = await incoming.read();
        if (done) break;
        requireValue(value.length <= length - offset);
        bytes.set(value, offset);
        offset += value.length;
      }
      requireValue(
        !controller.signal.aborted &&
          performance.now() < deadline &&
          offset === length &&
          hex(await digest(bytes)) === descriptor.payloadSha256,
      );
      return bytes;
    } finally {
      incoming.releaseLock();
    }
  } finally {
    abort();
    clearTimeout(timer);
    http.signal.removeEventListener('abort', abort);
  }
}
