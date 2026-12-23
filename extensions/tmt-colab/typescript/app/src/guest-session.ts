import { type attachment, exactKeys, generatedId, requireValue } from '@tmt/colab-client';
import type { PageAsk } from './ask-panel.js';
import type { AttachmentBinding } from './attachment-service.js';
import type { BlockOp } from './block-model.js';
import type { GuestDiscussion } from './guest-comments.js';
import type { GuestPage, GuestState } from './guest-app.js';
import { MessageParts, PageChannel, type PageLine } from './page-channel.js';
import type { CommentView, ThreadAnchor, ThreadView } from './thread-records.js';
import { remoteSdk } from './registration.js';
import type { PageBinding } from './transport.js';

/**
 * A guest's connection to the one page they share (#8764): "A guest" in colab-v1.md. It has no
 * key, no other page and no address of one. A hub that restarted has forgotten the browser's
 * session, not the person: only a sign-in tells "removed" from that and from "offline".
 */

const PROTOCOL = 'colab-guest-v1';
/** How long to wait before the next try, by how many failed in a row. */
const WAITS_MS = [0, 1000, 2000, 5000, 10_000];
/** A page that never opened says so after this many tries. */
const TRIES = 3;
const ANSWER_MS = 30_000;

interface WireComment {
  readonly writer: string;
  readonly id: string;
  readonly revision: string;
  readonly sequence: string;
  readonly deleted: boolean;
  readonly body: string;
  readonly deviceName: string;
  readonly guest?: boolean;
  readonly at: string;
}
interface WireThread {
  readonly writer: string;
  readonly id: string;
  readonly revision: string;
  readonly anchor: ThreadAnchor;
  readonly resolved: boolean;
  readonly deviceName: string;
  readonly guest?: boolean;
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
  generatedId(told.writer as string);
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
    deviceAuthor: from.guest !== true,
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
interface Pending {
  readonly comment: Comment;
  resolve(): void;
  reject(error: Error): void;
}

/** Opens a new session with the pairing that this browser has. */
type SignIn = (signal: AbortSignal) => Promise<void>;
async function loadSignIn(): Promise<SignIn> {
  const sdk = await remoteSdk();
  return async (signal) => {
    await sdk.reopenSession(undefined, { retry: 'bounded', signal });
  };
}

export class GuestSession {
  readonly #texts = new PageChannel().hold();
  #shownPage: PageChannel['page'];
  #told?: Discussion;
  #line?: PageLine & { readonly socket: WebSocket };
  /** The page and its comments are current on this connection. */
  #live = false;
  #failures = 0;
  #closed = false;
  #signIn?: SignIn;
  readonly #life = new AbortController();
  #wake?: () => void;
  readonly #pending = new Map<string, Pending>();
  readonly #images: AttachmentBinding;

  constructor(
    readonly mount: URL,
    readonly show: (state: GuestState) => void,
    readonly load: () => Promise<SignIn> = loadSignIn,
  ) {
    const refused = async (): Promise<never> => {
      throw new Error('Not available to a guest');
    };
    this.#images = {
      scope: () => 'guest',
      open: (_reference, descriptor) => this.#file(descriptor),
      limits: refused,
      upload: refused,
      resume: refused,
      discard: refused,
    };
  }

  start(): void {
    addEventListener('online', this.#online);
    void this.#run();
  }
  close(): void {
    if (this.#closed) return;
    this.#closed = true;
    this.#life.abort();
    removeEventListener('online', this.#online);
    this.#wake?.();
    this.#line?.socket.close();
    this.#texts.close();
    for (const { reject } of this.#pending.values()) reject(new Error('Access ended'));
    this.#pending.clear();
  }
  readonly #online = () => this.#wake?.();

  async #run(): Promise<void> {
    this.#show();
    while (!this.#closed) {
      const standing = await this.#standing();
      if (this.#closed) return;
      if (standing === 'ended') {
        this.close();
        this.show({ kind: 'ended' });
        return;
      }
      if (standing === 'open') await this.#connection();
      if (this.#closed) return;
      this.#show();
      if (!this.#told && this.#failures >= TRIES) {
        await new Promise<void>((resolve) => {
          this.#wake = resolve;
          const retry = () => (this.#signIn ? resolve() : location.reload());
          this.show({ kind: 'failed', retry });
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
    const ask = async () => {
      const { status } = await fetch(new URL('api/guest', this.mount), {
        cache: 'no-store',
        signal: AbortSignal.timeout(10_000),
      });
      return status;
    };
    try {
      // Loaded before the first connection and kept: a browser remembers a script that it could not
      // load while the hub was away, and would then never sign in again.
      const signIn = (this.#signIn ??= await this.load());
      let status = await ask();
      if (status === 401 || status === 403 || status === 404) {
        await signIn(this.#life.signal);
        status = await ask();
        // The sign-in went through, so this refusal is the page's own.
        if (status === 403) return 'ended';
      }
      return status === 204 ? 'open' : 'away';
    } catch (error) {
      const { reason } = error as { reason?: unknown };
      return reason === 'revoked' || reason === 'expired' ? 'ended' : 'away';
    }
  }

  /** One connection, until it ends. */
  #connection(): Promise<void> {
    const url = new URL('api/guest', this.mount);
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
      shown: () => this.#shown(),
      writable: () => true,
      lost: () => socket.close(),
    };
    return new Promise((resolve) => {
      socket.onopen = () => {
        this.#line = line;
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
      socket.onclose = () => {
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
        this.#failures = 0;
        for (const [operation, { comment }] of this.#pending) this.#say(operation, comment);
      }
      this.#show();
    } else if (type === 'commented') {
      const { operation, code } = whole as { operation: string; code?: string };
      const pending = this.#pending.get(operation);
      this.#pending.delete(operation);
      if (code === undefined) pending?.resolve();
      else pending?.reject(new Error(code));
    } else {
      requireValue(['page-joined', 'page-changed', 'page-refused'].includes(type));
      this.#texts.deliver(type, whole);
    }
  }
  #say(operation: string, comment: Comment) {
    this.#line?.send('comment', { operation, comment });
  }
  /** Resolves once the serve stored it. */
  #comment(comment: Comment, operation: string = crypto.randomUUID()): Promise<void> {
    return new Promise((resolve, reject) => {
      if (!this.#live) return reject(new Error('Not connected'));
      const line = this.#line;
      // No answer: the next connection tells.
      const late = setTimeout(() => line?.lost(), ANSWER_MS);
      const settle = (done: () => void) => () => {
        clearTimeout(late);
        done();
      };
      this.#pending.set(operation, {
        comment,
        resolve: settle(resolve),
        reject: (error) => settle(() => reject(error))(),
      });
      this.#say(operation, comment);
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
  readonly #binding = {
    texts: this.#texts,
    blocks: async (ops: readonly BlockOp[]) => {
      await this.#texts.change(ops);
      return { droppedHunks: [], seq: this.#texts.order };
    },
    subscribe: () => () => {},
  } satisfies Partial<PageBinding> as unknown as PageBinding;

  async #file(descriptor: attachment.AttachmentDescriptor): Promise<Uint8Array> {
    const response = await fetch(
      new URL(`api/guest/files/${descriptor.attachmentId}`, this.mount),
      { signal: AbortSignal.timeout(ANSWER_MS) },
    );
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
  #discussed?: { writer: string; value: GuestDiscussion };
  #show(): void {
    if (this.#closed) return;
    const page = this.#shownPage;
    const told = this.#told;
    if (!page || !told) return this.show({ kind: 'opening' });
    const { writer } = told;
    if (this.#discussed?.writer !== writer)
      this.#discussed = { writer, value: { writer, ...this.#discussion } };
    const held = !this.#live;
    const shown: GuestPage = {
      id: told.page,
      title: typeof page.meta.title === 'string' ? page.meta.title : '',
      blocks: page.blocks,
      seq: this.#texts.order,
      threads: told.threads,
      asks: told.asks,
    };
    this.show({
      kind: 'ready',
      held,
      page: shown,
      session: {
        binding: this.#binding,
        discussion: this.#discussed.value,
        images: {
          binding: this.#images,
          descriptors: (page.meta.attachments ?? []) as attachment.AttachmentDescriptor[],
          ready: !held,
        },
      },
    });
  }
}
