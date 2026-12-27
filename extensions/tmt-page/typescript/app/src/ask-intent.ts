import {
  copy,
  coreId,
  decimal,
  decodeText,
  digest,
  encodeBinary,
  frame,
  generatedId,
  idList,
  requireValue,
  sign,
  spaceId,
  text,
  time,
  type Bytes,
} from '@tmt/colab-client';

import { shortPageUrl } from './short-links.js';
import { entryFragment } from './entry.js';
import { ownerPageHint } from './reading-link.js';

import { todoSection } from './ask-todo.js';

export const REQUEST_BYTES = 1024 * 1024;
const HOUR = 60 * 60 * 1000;

/** Trusted parent input after page/role, source/render and member admission.
 * A renderer message or a claimed member name is never this admission. */
export interface AdmittedSelection {
  space: string;
  page: string;
  thread: string;
  messageIds: readonly string[];
  senderDevice: string;
  quote: string;
  comment: string;
  title: string;
  url: string;
  /** Supplied only by admitted page composition, never renderer geometry. */
  shortId?: string;
  /** A block page's comment Ask names the to-do it becomes once sent (#6474). */
  todo?: import('./ask-todo.js').AskTodo;
  /** A Work page's Chat turn said on a page under it (#7314). */
  from?: import('./thread-records.js').FromPage;
}
/** Caller-verified machine/grant snapshot; this primitive creates no authority.
 * Revision and session expiry reference the verified Remote grant; unavailable policy stays null. */
export interface AskDestination {
  machine: string;
  machineName: string;
  online: 'online' | 'offline' | 'unknown';
  agent: string;
  agentName: string;
  grantExpiresAt: number | null;
  deviceName: string;
  grantRevision: string;
  mode: 'direct' | 'hold' | null;
}
export interface SignedAsk {
  readonly operationId: string;
  readonly senderDevice: string;
  readonly input: string;
  readonly signature: string;
  readonly finalBytes: string;
}

/** Display and capture use the same framing; callers own mounted URL admission. */
export function formatAskMessage(
  input: Pick<AdmittedSelection, 'title' | 'url' | 'quote' | 'comment'> &
    Partial<Pick<AdmittedSelection, 'page' | 'todo' | 'from'>>,
) {
  const todo = input.todo && input.page ? todoSection(input.page, input.todo) : '';
  // Said on a page under this Work page (#7314): the agent edits there, not here.
  const from = input.from
    ? `\nSaid on: ${input.from.blockId ? `colab://block/${input.from.pageId}/${input.from.blockId}` : `page ${input.from.pageId}`}`
    : '';
  return `Page: ${input.title}\nLink: ${input.url}${from}\n\nQuote:\n${capped(input.quote, QUOTE_POINTS)}\n\nComment:\n${input.comment}${todo}`;
}

/** The most code points of an anchored passage an Ask quotes (#6002); the thread keeps it whole. */
export const QUOTE_POINTS = 2000;
/** `text` cut to `points` code points, marked when cut. */
export function capped(text: string, points: number) {
  const chars = [...text];
  return chars.length <= points ? text : `${chars.slice(0, points).join('')}… (truncated)`;
}

/** No capability crosses into the renderer. Strings are immutable; byte getters
 * return copies. Signing never rereads live source or a mutable selection. */
export class FrozenAsk {
  readonly view: Readonly<
    AskDestination & { message: string; deliveredMessage: string; operationId: string }
  >;
  readonly expiresAt: number;
  #scope: Readonly<AdmittedSelection>;
  #ids: Bytes;
  #final: Bytes;
  #issuedAt: number;
  private constructor(
    selection: AdmittedSelection,
    destination: AskDestination,
    operationId: string,
    issuedAt: number,
    validityMs: number,
    inputLimit: number,
  ) {
    spaceId(selection.space);
    for (const id of [
      selection.page,
      selection.thread,
      selection.senderDevice,
      destination.machine,
      operationId,
    ])
      generatedId(id);
    coreId(destination.agent);
    decimal(destination.grantRevision);
    time(issuedAt);
    requireValue(Number.isSafeInteger(validityMs) && validityMs > 0 && validityMs <= 24 * HOUR);
    this.expiresAt = issuedAt + validityMs;
    time(this.expiresAt);
    requireValue(destination.mode === null || ['direct', 'hold'].includes(destination.mode));
    if (destination.grantExpiresAt !== null) time(destination.grantExpiresAt);
    requireValue(['online', 'offline', 'unknown'].includes(destination.online));
    for (const value of [
      selection.quote,
      selection.comment,
      selection.title,
      selection.url,
      destination.agentName,
      destination.machineName,
      destination.deviceName,
    ])
      text(value);
    requireValue(
      text(destination.agentName).length <= 128 && text(destination.deviceName).length <= 128,
    );
    const url = new URL(selection.url);
    requireValue(['http:', 'https:'].includes(url.protocol) && !url.username && !url.password);
    // The link is the page's own mounted URL, derived from the admitted selection. A fragment
    // or query that is not exactly that or one display target of a short public link (a thread,
    // a reading) is refused, never kept: a reader seed or a stray secret never rides.
    const pageFragment = `#space=${selection.space}&path=${encodeURIComponent(`/pages/${selection.page}`)}`;
    requireValue(
      (entryFragment(url.hash) ||
        url.hash === pageFragment ||
        ownerPageHint(url, selection.space, selection.page) !== undefined) &&
        url.search === '' &&
        !url.pathname.endsWith('/read'),
    );
    url.hash = pageFragment;
    const pageUrl = shortPageUrl(url.origin, selection.page, selection.shortId ?? selection.page);
    const message = formatAskMessage({ ...selection, url: pageUrl });
    requireValue(Number.isSafeInteger(inputLimit) && inputLimit > 0 && inputLimit <= REQUEST_BYTES);
    this.#final = text(message);
    requireValue(this.#final.length <= inputLimit);
    this.#ids = idList(selection.messageIds);
    this.#scope = Object.freeze({
      ...selection,
      url: pageUrl,
      messageIds: Object.freeze([...selection.messageIds]),
    });
    this.#issuedAt = issuedAt;
    const deliveredMessage = `[remote: ${destination.deviceName}]\n${message}`;
    requireValue(text(deliveredMessage).length <= inputLimit);
    this.view = Object.freeze({ ...destination, operationId, message, deliveredMessage });
    Object.freeze(this);
  }
  static capture(
    selection: AdmittedSelection,
    destination: AskDestination,
    options: {
      operationId?: string;
      issuedAt?: number;
      validityMs?: number;
      inputLimit?: number;
    } = {},
  ) {
    return new FrozenAsk(
      selection,
      destination,
      options.operationId ?? crypto.randomUUID(),
      options.issuedAt ?? Date.now(),
      options.validityMs ?? HOUR,
      options.inputLimit ?? REQUEST_BYTES,
    );
  }
  deliveredBytes(): Bytes {
    return text(this.view.deliveredMessage);
  }
  finalBytes(): Bytes {
    return copy(this.#final);
  }
  async signed(key: CryptoKey, now = Date.now()): Promise<SignedAsk> {
    time(now);
    requireValue(now >= this.#issuedAt && now < this.expiresAt);
    const s = this.#scope,
      d = this.view;
    const input = frame(
      text('tmt-colab-send-v1'),
      text('1'),
      text(s.space),
      text(s.page),
      text(s.thread),
      this.#ids,
      text(d.machine),
      text(d.agent),
      text(d.operationId),
      await digest(this.#final),
      text(s.senderDevice),
      text(d.grantRevision),
      text(d.grantExpiresAt === null ? 'none' : String(d.grantExpiresAt)),
      text(String(this.#issuedAt)),
      text(String(this.expiresAt)),
    );
    return Object.freeze({
      operationId: d.operationId,
      senderDevice: s.senderDevice,
      input: encodeBinary(input),
      signature: encodeBinary(await sign(key, input)),
      finalBytes: encodeBinary(this.#final),
    });
  }
}

/** Separate escaped view exposes controls and Unicode formatting characters;
 * it never replaces the exact signed UTF-8 message. */
export function escapedPreview(bytes: Uint8Array): string {
  return decodeText(bytes).replace(
    /[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/gu,
    (c) => `\\u{${c.codePointAt(0)!.toString(16)}}`,
  );
}
