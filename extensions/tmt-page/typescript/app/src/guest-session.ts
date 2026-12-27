import { attachment, exactKeys, generatedId, requireValue } from '@tmt/colab-client';
import type { PageAsk } from './ask-panel.js';
import {
  type AttachmentBinding,
  type AttachmentInput,
  AttachmentUploadError,
  type StoredAttachment,
} from './attachment-service.js';
import { BlockFileRefused } from './block-uploads.js';
import type { BlockOp } from './block-model.js';
import type { GuestDiscussion } from './guest-comments.js';
import type { GuestPage, GuestState } from './guest-app.js';
import {
  DISK_FULL,
  FROZEN,
  DISK_RETRY_MS,
  MessageParts,
  PageChannel,
  type PageLine,
} from './page-channel.js';
import type { CommentView, ThreadAnchor, ThreadView } from './thread-records.js';
import { attachmentDigest } from './hex.js';
import { guestText, nextShareDay } from './share-strings.js';
import { text } from './strings.js';
import type { PageBinding } from './transport.js';

/**
 * A connection to the one page that an address opens (#8980). The service says at every start
 * whether the address still stands, and nothing else tells "ended" from "offline".
 */

const PROTOCOL = 'colab-guest-v1';
/** How long to wait before the next try, by how many failed in a row. */
const WAITS_MS = [0, 1000, 2000, 5000, 10_000];
/** A page that never opened says so after this many tries. */
const TRIES = 3;
const ANSWER_MS = 30_000;
/** The service lets one upload take two minutes, and stores it after that. */
const UPLOAD_MS = 150_000;
/** It takes few files at once, from everybody together, so the same one is sent again. */
const UPLOAD_AGAIN_MS = 2_000;

/** How often a tab looks whether its person signed in again, beside each time they come back to it. */
const SIGN_IN_MS = 60_000;
/** So that a sign-in that has ended is refused, and not sent on to a page to sign in at. */
const ASKED = { 'X-Requested-With': 'XMLHttpRequest' };

/** The service's word for a refusal, or nothing where something else answered. */
async function code(response: Response): Promise<string | undefined> {
  try {
    const told = ((await response.json()) as { code?: unknown } | null)?.code;
    return typeof told === 'string' ? told : undefined;
  } catch {
    return undefined;
  }
}

interface WireComment {
  readonly writer: string;
  readonly id: string;
  readonly revision: string;
  readonly sequence: string;
  readonly deleted: boolean;
  readonly body: string;
  readonly deviceName: string;
  /** This browser wrote it. */
  readonly own?: boolean;
  readonly at: string;
}
interface WireThread {
  readonly writer: string;
  readonly id: string;
  readonly revision: string;
  readonly anchor: ThreadAnchor;
  readonly resolved: boolean;
  readonly deviceName: string;
  readonly at: string;
  readonly comments: readonly WireComment[];
}
interface WireReply {
  readonly writer: string;
  readonly id: string;
  readonly thread: string;
  readonly messageIds: readonly string[];
  readonly agentName: string;
  readonly at: string;
  readonly body: string;
}
interface Discussion {
  readonly page: string;
  readonly writer: string;
  readonly threads: readonly ThreadView[];
  readonly asks: readonly PageAsk[];
}

/** The page's comments as the serve sends them, in the form that the shared views read. */
export function guestDiscussion(value: unknown): Discussion {
  requireValue(value !== null && typeof value === 'object');
  const told = value as Record<string, unknown>;
  exactKeys(told, ['page', 'writer', 'threads', 'replies']);
  requireValue(Array.isArray(told.threads) && Array.isArray(told.replies));
  const page = told.page as string;
  generatedId(page);
  // Who only reads writes as nobody.
  if (told.writer !== '') generatedId(told.writer as string);
  const record = (from: WireThread | WireComment) => ({
    version: 1 as const,
    spaceId: '',
    pageId: page,
    epoch: '',
    senderDevice: from.writer,
    revision: from.revision,
    deviceName: from.deviceName,
    at: from.at,
    ref: { writer: from.writer, id: from.id },
  });
  return {
    page,
    writer: told.writer as string,
    threads: (told.threads as WireThread[]).map((thread): ThreadView => ({
      ...record(thread),
      kind: 'thread',
      threadId: thread.id,
      anchor: thread.anchor,
      resolved: thread.resolved,
      deleted: false,
      createdAt: thread.at,
      comments: thread.comments.map((comment): CommentView => ({
        ...record(comment),
        // Everyone with this address writes with its writer. Only this browser's own are "you".
        ref: {
          writer: comment.own || comment.writer !== told.writer ? comment.writer : '',
          id: comment.id,
        },
        kind: 'comment',
        messageId: comment.id,
        thread: { writer: thread.writer, id: thread.id },
        body: comment.body,
        deleted: comment.deleted,
        sequence: comment.sequence,
      })),
    })),
    asks: (told.replies as WireReply[]).map((reply): PageAsk => ({
      writer: reply.writer,
      operationId: reply.id,
      thread: reply.thread,
      messageIds: reply.messageIds,
      agentName: reply.agentName,
      issuedAt: Number(reply.at),
      reply: reply.body,
      state: 'accepted',
      canTrack: false,
      // What the agent was asked, and where it runs, is the owner's.
      message: '',
      agent: '',
      machine: '',
      deviceName: '',
    })),
  };
}

/** What a comment frame holds. */
type Comment =
  | { block: string; quote?: object; body: string }
  | { thread: { writer: string; id: string }; body: string }
  | { message: string; revision: string; body: string };
/** What this tab knows of its address. */
export interface GuestLink {
  readonly page: string;
  /** None at a hosted service: there a person signs in, and it knows who they are. */
  readonly bearer?: {
    readonly secret: string;
    /** This browser, among all that have the same address: whose comment it is. */
    readonly person: string;
  };
  /** What this person calls themselves, or nothing yet. */
  name: string;
}
interface Pending {
  readonly comment: Comment;
  /** Until it goes out again, or its answer is too late. */
  timer?: ReturnType<typeof setTimeout>;
  resolve(): void;
  reject(error: Error): void;
}

const refused = async (): Promise<never> => {
  throw new Error('Not available to a guest');
};

export class GuestSession {
  /** Made once the service said whether this address edits, which never changes. */
  #texts!: PageChannel;
  #right?: 'edit' | 'view';
  #shownPage: PageChannel['page'];
  #told?: Discussion;
  #line?: PageLine & { readonly socket: WebSocket };
  /** The page and its comments are current on this connection. */
  #live = false;
  /** The service refused a comment because its disk is full. */
  #full = false;
  /** It refused the last connection for that. */
  #noRoom = false;
  #stream = false;
  /** When a service that has used up its day answers again. */
  #daily: number | undefined;
  /** A closed trial asks this person to sign in again before it answers. */
  #signedOut = false;
  #failures = 0;
  #closed = false;
  #wake?: () => void;
  readonly #pending = new Map<string, Pending>();
  readonly #images: AttachmentBinding;

  constructor(
    readonly mount: URL,
    readonly link: GuestLink,
    readonly show: (state: GuestState) => void,
  ) {
    this.#images = {
      scope: () => 'guest',
      open: (_reference, descriptor) => this.#file(descriptor),
      limits: refused,
      // One after the other.
      upload: (input) => {
        const upload = this.#uploading.then(() => this.#upload(input, Date.now() + UPLOAD_MS));
        this.#uploading = upload.catch(() => {});
        return upload;
      },
      resume: refused,
      discard: refused,
    };
  }

  start(): void {
    addEventListener('online', this.#online);
    addEventListener('focus', this.#back);
    void this.#run();
  }
  close(): void {
    if (this.#closed) return;
    this.#closed = true;
    for (const go of this.#waiting.splice(0)) go();
    removeEventListener('online', this.#online);
    removeEventListener('focus', this.#back);
    this.#wake?.();
    this.#line?.socket.close();
    this.#texts?.close();
    for (const { reject } of this.#pending.values()) reject(new Error('Access ended'));
    this.#pending.clear();
  }
  readonly #online = () => this.#wake?.();
  readonly #back = () => {
    if (this.#signedOut) this.#wake?.();
  };

  async #run(): Promise<void> {
    this.#show();
    while (!this.#closed) {
      this.#noRoom = false;
      const standing = await this.#standing();
      if (this.#closed) return;
      if (standing === 'ended') {
        this.close();
        this.show({ kind: 'ended' });
        return;
      }
      if (standing === 'open') await this.#connection();
      if (this.#closed) return;
      if (this.#daily) {
        this.#show();
        await this.#pause(this.#daily - Date.now());
        continue;
      }
      this.#show();
      if (this.#signedOut) {
        await this.#pause(SIGN_IN_MS);
        continue;
      }
      if (!this.#told && this.#failures >= TRIES) {
        await new Promise<void>((resolve) => {
          this.#wake = resolve;
          this.show({ kind: 'failed', full: this.#noRoom, retry: resolve });
        });
        this.#failures = 0;
        this.#show();
      } else await this.#pause(WAITS_MS[Math.min(this.#failures, WAITS_MS.length - 1)]!);
      this.#failures++;
    }
  }
  #pause(ms: number): Promise<void> {
    return new Promise((resolve) => {
      const timer = setTimeout(resolve, ms);
      this.#wake = () => {
        clearTimeout(timer);
        resolve();
      };
    });
  }

  async #standing(): Promise<'open' | 'ended' | 'away'> {
    try {
      this.#daily = undefined;
      const response = await this.#fetch('', 10_000);
      const refusal = response.ok ? undefined : await code(response);
      // Only the service itself says that a link has ended. What stands before it can refuse too.
      if (refusal === 'SHARE_ENDED') return 'ended';
      this.#signedOut = response.status === 401 || refusal === 'SIGN_IN';
      if (response.status === 429 && refusal === 'SHARE_DAILY_LIMIT') {
        const seconds = Number(response.headers.get('Retry-After'));
        this.#daily = Date.now() + 1000 * (seconds > 0 && seconds <= 86400 ? seconds : 60);
        return 'away';
      }
      if (response.status !== 200) return 'away';
      const { right, stream, name } = (await response.json()) as {
        right: 'edit' | 'view';
        stream?: boolean;
        name?: string;
      };
      if (!this.link.bearer) {
        requireValue(typeof name === 'string' && name !== '');
        this.link.name = name;
      }
      this.#stream = stream === true;
      requireValue(right === 'edit' || right === 'view');
      this.#right = right;
      this.#texts ??= new PageChannel(right === 'view').hold();
      return 'open';
    } catch {
      this.#signedOut = false;
      return 'away';
    }
  }

  /** A sign-in goes along by itself, and nothing else opens a page there. */
  #headers(): Record<string, string> {
    const { bearer } = this.link;
    return { ...(bearer && { authorization: `Bearer ${bearer.secret}` }), ...ASKED };
  }
  #fetch(path: string, patience: number, form?: FormData): Promise<Response> {
    return fetch(new URL(`api/guest/${this.link.page}${path}`, this.mount), {
      cache: 'no-store',
      headers: this.#headers(),
      signal: AbortSignal.timeout(patience),
      ...(form && { method: 'POST', body: form }),
    });
  }

  /** One connection, until it ends. */
  #connection(): Promise<void> {
    const url = new URL(`api/guest/${this.link.page}`, this.mount);
    url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:';
    const socket = new WebSocket(url, PROTOCOL);
    const parts = new MessageParts();
    const line = {
      socket,
      send: (type: string, fields: Record<string, unknown>) => {
        // A guest always gets the whole page, and does not say what they have of it.
        const { from: _from, ...rest } = fields;
        socket.send(JSON.stringify({ type, ...rest }));
      },
      busy: () => socket.bufferedAmount > 256 * 1024,
      shown: () => this.#shown(),
      writable: () => this.#right === 'edit',
      lost: () => socket.close(),
    };
    return new Promise((resolve) => {
      socket.onopen = () => {
        this.#line = line;
        const { bearer } = this.link;
        if (bearer) socket.send(JSON.stringify({ type: 'open', ...bearer }));
        this.#texts.connect(line);
      };
      socket.onmessage = ({ data }) => {
        try {
          const frame = JSON.parse(data as string) as Record<string, unknown>;
          exactKeys(frame, ['type', 'index', 'count', 'bytes']);
          const whole = parts.add(frame);
          if (whole) this.#take(frame.type as string, whole);
        } catch {
          socket.close();
        }
      };
      socket.onclose = (event) => {
        if (event?.code === 1013 && event.reason === 'SHARE_DAILY_LIMIT') {
          this.#daily = nextShareDay();
        }
        this.#texts.disconnect(line);
        this.#line = undefined;
        this.#live = false;
        // Whether an edit of a comment was stored shows once the page is back. A new comment goes
        // out again under its operation, which is stored once.
        for (const [operation, { comment, reject }] of this.#pending)
          if ('message' in comment) {
            this.#pending.delete(operation);
            reject(new Error('Connection ended'));
          }
        resolve();
      };
    });
  }

  #take(type: string, whole: unknown): void {
    if (type === 'threads') {
      this.#told = guestDiscussion(whole);
      if (!this.#live && this.#line) {
        this.#live = true;
        for (const go of this.#waiting.splice(0)) go();
        this.#failures = 0;
        for (const [operation, pending] of this.#pending) this.#say(operation, pending);
      }
      this.#show();
    } else if (type === 'commented') {
      const { operation, code } = whole as { operation: string; code?: string };
      const pending = this.#pending.get(operation);
      if (pending && code === DISK_FULL) {
        this.#full = true;
        clearTimeout(pending.timer);
        pending.timer = setTimeout(() => this.#say(operation, pending), DISK_RETRY_MS);
        return this.#show();
      }
      this.#full = false;
      this.#pending.delete(operation);
      if (code === undefined) pending?.resolve();
      else pending?.reject(new Error(code));
      this.#show();
    } else if (type === 'page-refused' && !('number' in (whole as object))) {
      // Not a change: the page itself. The service ends the connection.
      this.#noRoom = (whole as { code: string }).code === DISK_FULL;
    } else {
      requireValue(['page-joined', 'page-changed', 'page-refused'].includes(type));
      this.#texts.deliver(type, whole);
    }
  }
  #say(operation: string, pending: Pending) {
    const line = this.#line;
    clearTimeout(pending.timer);
    // No answer: the next connection tells.
    pending.timer = setTimeout(() => line?.lost(), ANSWER_MS);
    line?.send('comment', {
      operation,
      ...(this.link.bearer && { name: this.link.name }),
      comment: pending.comment,
    });
  }
  /** Resolves once the serve stored it. */
  #comment(comment: Comment, operation: string = crypto.randomUUID()): Promise<void> {
    return new Promise((resolve, reject) => {
      if (!this.#live) return reject(new Error('Not connected'));
      const pending: Pending = {
        comment,
        resolve: () => {
          clearTimeout(pending.timer);
          resolve();
        },
        reject: (error) => {
          clearTimeout(pending.timer);
          reject(error);
        },
      };
      this.#pending.set(operation, pending);
      this.#say(operation, pending);
    });
  }

  readonly #discussion: Omit<GuestDiscussion, 'writer'> = {
    create: async (body, anchor) => {
      requireValue('block' in anchor);
      const { block, quote } = anchor;
      const operation = crypto.randomUUID();
      await this.#comment({ block, ...(quote && { quote }), body }, operation);
      // The serve names the thread by the operation that made it.
      return { writer: this.#told!.writer, id: operation };
    },
    reply: ({ writer, id }, body) => this.#comment({ thread: { writer, id }, body }),
    edit: ({ id }, revision, body) => this.#comment({ message: id, revision, body }),
  };
  /** The page is there, so its channel is. */
  readonly #binding = (): PageBinding =>
    (this.#bound ??= {
      texts: this.#texts,
      blocks: async (ops: readonly BlockOp[]) => {
        await this.#texts.change(ops);
        return { droppedHunks: [], seq: this.#texts.order };
      },
      blocksOver: (ops: readonly BlockOp[]) => this.#texts.tooLarge(ops),
      // The service lists a file when it takes it, so its block is a change like any other.
      files: {
        attachments: this.#images,
        epoch: '',
        target: () => ({ kind: 'document', source: '' }),
        add: refused,
        remove: refused,
        addToBlocks: (_stored, ops) => this.#binding().blocks!(ops),
      },
      subscribe: () => () => {},
    } satisfies Partial<PageBinding> as unknown as PageBinding);
  #bound?: PageBinding;

  /** The ID of a file stays with it, so that a repeated upload adds nothing twice. */
  readonly #fileIds = new WeakMap<AttachmentInput, string>();
  #uploading: Promise<unknown> = Promise.resolve();
  async #upload(input: AttachmentInput, until: number, again = true): Promise<StoredAttachment> {
    if (this.#closed) throw new Error('Page closed');
    const id = this.#fileIds.get(input) ?? crypto.randomUUID();
    this.#fileIds.set(input, id);
    const form = new FormData();
    if (!this.#stream) form.append(id, new Blob([new Uint8Array(input.bytes)]), input.filename);
    // A refusal can also reach the browser as a broken connection.
    const response = await (
      this.#stream
        ? fetch(new URL('api/guest/' + this.link.page + '/files/' + id, this.mount), {
            method: 'PUT',
            cache: 'no-store',
            redirect: 'error',
            signal: AbortSignal.timeout(UPLOAD_MS),
            headers: {
              ...this.#headers(),
              'X-Colab-Name': encodeURIComponent(input.filename),
              'X-Content-SHA256': await attachmentDigest(input.bytes),
            },
            body: new Uint8Array(input.bytes),
          })
        : this.#fetch('/files', UPLOAD_MS, form)
    ).catch(() => undefined);
    if ((!response || response.status === 503) && Date.now() < until) {
      await new Promise((resolve) => setTimeout(resolve, UPLOAD_AGAIN_MS));
      return this.#upload(input, until, again);
    }
    if (!response) throw new AttachmentUploadError({ kind: 'refused', reason: 'unavailable' });
    if (response.ok)
      return {
        original: { descriptor: { attachmentId: id } },
        filename: input.filename,
        size: input.bytes.length,
      } as StoredAttachment;
    const refusal = await code(response);
    if (refusal === 'SHARE_EXISTS' && again) {
      // The service stopped in the middle of the upload, which used the ID up.
      this.#fileIds.delete(input);
      return this.#upload(input, until, false);
    }
    if (refusal === 'FILES_FULL') throw new BlockFileRefused(text.guest.filesFull);
    if (refusal === 'SHARE_VIEW_ONLY') throw new BlockFileRefused(guestText.fileViewOnly);
    if (refusal === 'SHARE_DAILY_LIMIT') throw new BlockFileRefused(guestText.daily);
    if (refusal === FROZEN) throw new BlockFileRefused(guestText.frozen);
    if (refusal === 'SHARE_DISK') throw new BlockFileRefused(guestText.fileDisk);
    throw new AttachmentUploadError({ kind: 'refused', reason: 'unavailable' });
  }

  /** Files that are asked for while the service is away. */
  readonly #waiting: (() => void)[] = [];
  async #file(descriptor: attachment.AttachmentDescriptor): Promise<Uint8Array> {
    if (!this.#live) await new Promise<void>((resolve) => this.#waiting.push(resolve));
    if (this.#closed) throw new Error('Page closed');
    const response = await this.#fetch(`/files/${descriptor.attachmentId}`, ANSWER_MS);
    requireValue(response.ok);
    const bytes = new Uint8Array(await response.arrayBuffer());
    requireValue(bytes.length === Number(descriptor.plaintextBytes));
    return bytes;
  }

  #shown(): void {
    if (this.#shownPage !== this.#texts.page) {
      this.#shownPage = this.#texts.page;
      this.#texts.order++;
    }
    this.#show();
  }
  /** Comments made from now on carry this name. */
  readonly #rename = (name: string) => {
    this.link.name = name;
    this.#show();
  };
  #discussed?: { writer: string; value: GuestDiscussion };
  #show(): void {
    if (this.#closed) return;
    const page = this.#shownPage;
    const told = this.#told;
    if (!page || !told)
      return this.show(
        this.#signedOut
          ? { kind: 'signed-out' }
          : this.#daily
            ? { kind: 'daily', until: this.#daily }
            : { kind: 'opening' },
      );
    const { writer } = told;
    if (this.#discussed?.writer !== writer)
      this.#discussed = { writer, value: { writer, ...this.#discussion } };
    const held = !this.#live;
    const shown: GuestPage = {
      id: told.page,
      title: typeof page.meta.title === 'string' ? page.meta.title : '',
      blocks: this.#texts.blocks,
      seq: this.#texts.order,
      threads: told.threads,
      asks: told.asks,
    };
    this.show({
      kind: 'ready',
      held,
      daily: this.#daily,
      signedOut: this.#signedOut,
      full: this.#full || this.#texts.full,
      frozen: this.#texts.frozen,
      right: this.#right!,
      name: this.link.name,
      ...(this.link.bearer && { rename: this.#rename }),
      page: shown,
      session: {
        binding: this.#binding(),
        discussion: this.#discussed.value,
        images: {
          binding: this.#images,
          descriptors: (page.meta.attachments ?? []) as attachment.AttachmentDescriptor[],
          // Also while the service is away: what is drawn stays, and the rest waits.
          ready: true,
        },
      },
    });
  }
}
