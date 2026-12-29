import { OwnAppendRefused, OwnRecordConflict } from './own-publication.js';
import { StaleQuestionFormError } from './question-form.js';
import {
  readNeedsYouAcknowledgements,
  validateNeedsYouAcknowledgement,
  type NeedsYouTarget,
  type NeedsYouAcknowledgement,
} from './needs-you-acknowledgement.js';
import type { PageAsk } from './ask-panel.js';
import { capped } from './ask-intent.js';
import { requireValue } from '@tmt/colab-client';
import {
  AttachmentService,
  type AttachmentBinding,
  type StoredAttachment,
} from './attachment-service.js';
import type { Connection } from './connection.js';
import {
  OWN_RECORDS,
  UPDATE_BYTES,
  type JsonValue,
  type OwnRecord,
  type OwnState,
} from './fold-protocol.js';
import {
  byGuest,
  anchorContext,
  discussionKey,
  nextSequence,
  chatTime,
  isChatThread,
  topicChatId,
  topicOfChat,
  readThreads,
  validateDiscussionRecord,
  validateRef,
  type CommentView,
  type ThreadRecord,
  type CommentRecord,
  type DiscussionRef,
  type DiscussionScope,
  type FromPage,
  type QuoteSelector,
  type ThreadAnchor,
  type ThreadView,
} from './thread-records.js';
import {
  discussionRefKey,
  type ThreadRecipient,
  type ThreadStatusRecord,
  type ThreadStatusView,
  type ThreadNotificationRecord,
} from './thread-status.js';

/** Committed originals for one message. The caller allocates `messageId` before sealing
 * because every descriptor binds it; the message is published only with their records. */
export interface MessageAttachments {
  messageId: string;
  stored: readonly StoredAttachment[];
}

export type StatusChange = { changed: false } | { changed: true; status: ThreadStatusView };
export interface StatusRequest {
  thread: DiscussionRef;
  previous: DiscussionRef | null;
  resolved: boolean;
  recipients?: readonly ThreadRecipient[] | Promise<readonly ThreadRecipient[]>;
}
export type StatusOutcome = StatusChange | { error: unknown };

export interface CommentContext {
  thread: DiscussionRef;
  message: DiscussionRef;
  threadRevision: string;
  messageRevision: string;
  conversation?: {
    comments: { ref: DiscussionRef; revision: string; body: string; deviceName: string }[];
    replies: { writer: string; operationId: string; reply: string; agentName: string }[];
  };
}
/** The answer comments one Send recorded in the question threads of one `tmt-questions` group
 * (#2875): `answers` are in tab order, the first one's thread is the batch's canonical thread, and
 * each names the question it answers. A batch Ask is one signed Ask over all of these comments. */
export interface AnswerBatchContext {
  group: string;
  answers: readonly { question: string; context: CommentContext }[];
}
/** What a comment screen uses. An absent action is not offered: a shared page has no Chat, and a
 * visitor does not attach a comment to other words. */
export interface CommentBinding extends Pick<
  ThreadBinding,
  'deviceId' | 'inTopic' | 'scope' | 'attachments' | 'create' | 'reply' | 'edit'
> {
  readonly createChat?: ThreadBinding['createChat'];
  readonly updateThread?: ThreadBinding['updateThread'];
}
/** All that the owner's page can do with its discussions. */
export interface ThreadBinding {
  readonly deviceId: string;
  /** Its Chat is that of one topic of the page (`topic-alone.ts`). */
  readonly inTopic?: boolean;
  /** Explicit viewer attention acknowledgement; never a domain answer or decision. */
  acknowledgeNeedsYou?(items: readonly NeedsYouTarget[]): Promise<void>;
  /** Current admitted document scope, never derived from page HTML. */
  readonly scope?: DiscussionScope;
  /** Absent where this binding cannot upload or open attachments. */
  readonly attachments?: AttachmentBinding;
  create(
    body: string,
    anchor: ThreadAnchor | null,
    attach?: MessageAttachments,
    questionId?: string,
    expectedFormDigest?: string,
  ): Promise<CommentContext>;
  createChat(
    body: string,
    attach?: MessageAttachments,
    fromPage?: FromPage,
    /** The topic whose Chat it is (#9479), and not the page's. */
    topic?: string,
  ): Promise<CommentContext>;
  reply(
    thread: DiscussionRef,
    body: string,
    expectedRevision?: string,
    attach?: MessageAttachments,
    questionId?: string,
    expectedFormDigest?: string,
    fromPage?: FromPage,
  ): Promise<CommentContext>;
  edit(message: DiscussionRef, revision: string, body: string): Promise<void>;
  setStatus(
    thread: DiscussionRef,
    previous: DiscussionRef | null,
    resolved: boolean,
    recipients?: readonly ThreadRecipient[] | Promise<readonly ThreadRecipient[]>,
  ): Promise<StatusChange>;
  /** `setStatus` for many threads under one lock and admission, written in the fewest own
   * updates that fit. A recipient belongs to the first status in the batch that commits. One
   * outcome per request, in order; a refused request or update never fails the others. */
  setStatuses(requests: readonly StatusRequest[]): Promise<StatusOutcome[]>;
  notificationFailed(
    status: ThreadStatusView,
    operationId: string,
    reason: ThreadNotificationRecord['reason'],
  ): Promise<void>;
  updateThread(
    thread: DiscussionRef,
    revision: string,
    change: { anchor: QuoteSelector } | { deleted: true },
  ): Promise<void>;
}
export interface ThreadStoreOptions extends DiscussionScope {
  deviceId(): string;
  deviceName(): string;
  own(): OwnState;
  /** Only a projection of the exact current admitted own snapshot may be reused. */
  views?(connection: Connection): readonly ThreadView[] | undefined;
  connection(): Promise<Connection>;
  /** See `AttachmentServiceOptions.settled`. */
  settled?(): Promise<Connection>;
  /** See `AttachmentServiceOptions.line`. */
  line?(): Connection | undefined;
  /** See `AttachmentServiceOptions.reopen`. */
  reopen?(from: Connection): Promise<Connection>;
  publish(records: OwnRecord[]): Promise<void>;
  available(): boolean;
  /** Block anchors are accepted only while the admitted page is structured. */
  blockAnchors?(): boolean;
  currentQuestionForm?(id: string): string | undefined;
  sharing: string;
  scope?(): string;
}

type StatusDraft = {
  value: Omit<ThreadStatusRecord, 'at'>;
  depth: number;
};
const recipientKey = (value: { machine: string; agent: string }) =>
  `${value.machine}:${value.agent}`;
/** An upper bound on a status record's share of a prepared own update: its key and JSON form
 * (lib0 encodes no larger) plus Yjs item overhead. */
const statusBytes = (value: Omit<ThreadStatusRecord, 'at'>) =>
  new TextEncoder().encode(`${value.actionId}:thread-status${JSON.stringify(value)}`).length + 128;
const STATUS_BATCH_BYTES = UPDATE_BYTES - 4096;
/** How long a tab waits for a thread that another tab has just recorded. */
const ARRIVAL_MS = 5_000;
/** How long a message is tried from its first write on: 10 s for a receipt that never comes, and
 * 30 s without a connection. A try that has begun is not cut short. */
const RECORD_MS = 40_000;
async function becomes(holds: () => boolean): Promise<boolean> {
  for (const until = performance.now() + ARRIVAL_MS; !holds();) {
    if (performance.now() > until) return false;
    await new Promise((resolve) => setTimeout(resolve, 50));
  }
  return true;
}

/** Discussion records never leave Colab. The existing own envelope authenticates
 * each record, while current connection admission gates every publication. */
export class ThreadStore implements ThreadBinding {
  readonly attachments: AttachmentService;
  constructor(private options: ThreadStoreOptions) {
    this.attachments = new AttachmentService(options);
  }
  get deviceId() {
    return this.options.deviceId();
  }
  get scope(): DiscussionScope {
    const { spaceId, pageId, epoch } = this.options;
    return { spaceId, pageId, epoch };
  }
  async #admit() {
    const c = await this.options.connection();
    await c.run(async () => {
      requireValue(this.options.available() && c.active);
      const a = c.admission;
      requireValue(a.head !== null && a.root !== null);
      a.validatePage(this.options.sharing);
      a.author(this.deviceId, a.head.revision.toString());
    });
    return c;
  }
  #views(c: Connection) {
    return (
      this.options.views?.(c) ??
      readThreads(
        this.options.own(),
        this.options,
        (writer) => c.objects.ownSigningKey(writer),
        (writer) => c.objects.statusWriter(writer),
      )
    );
  }
  #thread(c: Connection, ref: DiscussionRef) {
    validateRef(ref);
    const thread = this.#views(c).find((v) => v.ref.writer === ref.writer && v.ref.id === ref.id);
    requireValue(thread !== undefined && !thread.deleted);
    return thread;
  }
  #comment(c: Connection, ref: DiscussionRef): CommentView {
    validateRef(ref);
    requireValue(ref.writer === this.deviceId);
    const comment = this.#views(c)
      .flatMap((v) => v.comments)
      .find((v) => v.ref.writer === ref.writer && v.ref.id === ref.id);
    requireValue(comment !== undefined && !comment.deleted);
    return comment;
  }
  #scope() {
    const { spaceId, pageId, epoch } = this.options;
    return {
      version: 1 as const,
      spaceId,
      pageId,
      epoch,
      senderDevice: this.deviceId,
      deviceName: this.options.deviceName(),
    };
  }
  async #write(
    records: (
      | Omit<ThreadRecord, 'at'>
      | Omit<CommentRecord, 'at'>
      | Omit<ThreadStatusRecord, 'at'>
      | Omit<ThreadNotificationRecord, 'at'>
    )[],
    prefix: readonly OwnRecord[] = [],
    at = String(Date.now()),
  ) {
    requireValue(this.options.available());
    const values = records.map((record) => ({ ...record, at }));
    const entries = values.map((value) => {
      const root = value.kind === 'thread' ? ('threads' as const) : ('messages' as const);
      const key = discussionKey(value);
      validateDiscussionRecord(root, key, value);
      return { root, key, value: structuredClone(value) as unknown as JsonValue };
    });
    await this.options.publish([...prefix, ...entries]);
    return values;
  }
  /** A Chat turn's time, after all that this Chat has; nothing for any other thread. */
  #chatTime(c: Connection, thread: Pick<ThreadView, 'threadId' | 'anchor' | 'ref'>) {
    const topic = topicOfChat(thread);
    if (!topic && thread.threadId !== thread.ref.writer) return undefined;
    const chat = this.#views(c).filter((view) =>
      topic ? topicOfChat(view) === topic : isChatThread(view),
    );
    return String(chatTime(chat, Date.now()));
  }
  async #exclusive(action: (connection: Connection) => Promise<void>) {
    const { spaceId, pageId, epoch } = this.options;
    await navigator.locks.request(
      `discussion:${spaceId}:${pageId}:${epoch}:${this.deviceId}`,
      async () => {
        await action(await this.#admit());
      },
    );
  }
  async acknowledgeNeedsYou(items: readonly NeedsYouTarget[]) {
    await this.#exclusive(async () => {
      const handled = readNeedsYouAcknowledgements(this.options.own(), this.options, this.deviceId);
      const pending = items.filter(
        (item) => !handled.has(JSON.stringify([item.kind, item.id, item.version])),
      );
      if (!pending.length) return;
      const actionId = crypto.randomUUID();
      const value: NeedsYouAcknowledgement = {
        version: 1,
        kind: 'needs-you-handled',
        spaceId: this.options.spaceId,
        pageId: this.options.pageId,
        epoch: this.options.epoch,
        senderDevice: this.deviceId,
        actionId,
        at: String(Date.now()),
        items: structuredClone(pending),
      };
      const key = `${actionId}:needs-you-handled`;
      validateNeedsYouAcknowledgement(key, value);
      await this.options.publish([{ root: 'messages', key, value: value as unknown as JsonValue }]);
    });
  }
  async create(
    body: string,
    anchor: ThreadAnchor | null,
    attach?: MessageAttachments,
    questionId?: string,
    expectedFormDigest?: string,
  ) {
    if (anchor && 'block' in anchor) requireValue(this.options.blockAnchors?.() === true);
    const threadId = crypto.randomUUID();
    requireValue(threadId !== this.deviceId);
    const captured = structuredClone(anchor),
      messageId = attach?.messageId ?? crypto.randomUUID();
    return this.#once(messageId, body, async (c) => {
      await this.#open(
        c,
        body,
        captured,
        threadId,
        messageId,
        attach,
        questionId,
        expectedFormDigest,
      );
      return { thread: { writer: this.deviceId, id: threadId }, revision: '1' };
    });
  }
  /** The first turn of this device's Chat thread, the page's or one topic's; a turn said on a page
   * under a Work page names it (#7314). When another tab's first turn was recorded meanwhile, this
   * one follows it (#9350). */
  async createChat(body: string, attach?: MessageAttachments, fromPage?: FromPage, topic?: string) {
    const ref = {
        writer: this.deviceId,
        id: topic ? topicChatId(this.deviceId, topic) : this.deviceId,
      },
      messageId = attach?.messageId ?? crypto.randomUUID();
    return this.#once(messageId, body, async (c) => {
      const stands = () =>
        this.#views(c).some((view) => view.ref.writer === ref.writer && view.ref.id === ref.id);
      if (!stands())
        try {
          await this.#open(
            c,
            body,
            topic ? { block: topic } : null,
            ref.id,
            messageId,
            attach,
            undefined,
            undefined,
            fromPage,
          );
          return { thread: ref, revision: '1' };
        } catch (error) {
          // Refused before anything was stored: the other tab's thread has not come in here yet.
          if (!(error instanceof OwnRecordConflict) || !(await becomes(stands))) throw error;
        }
      const view = this.#thread(c, ref);
      await this.#say(c, view, body, messageId, attach, undefined, undefined, fromPage);
      return { thread: ref, revision: view.revision };
    });
  }
  /** The page's connection after `lost`, once it has the discussion; nothing when the page ended or
   * none stands in time. */
  async #after(lost: Connection, until: number): Promise<Connection | undefined> {
    while (this.options.scope?.() !== 'blocked') {
      const next = this.options.available() ? this.options.line?.() : undefined;
      if (next && next !== lost) {
        const admitted = await this.#admit().catch(() => undefined);
        if (admitted && admitted !== lost) return admitted;
      }
      if (performance.now() >= until) break;
      await new Promise((resolve) => setTimeout(resolve, 100));
    }
    return undefined;
  }
  /** Writes one message, once: a retry keeps its message's ID (#9419), so when the first try did
   * arrive the retry stores nothing and ends with that message. A connection lost under the write
   * is no answer: the serve may hold the message, so the next connection is asked in the same way
   * (#9800). */
  async #once(
    messageId: string,
    body: string,
    write: (c: Connection) => Promise<{ thread: DiscussionRef; revision: string }>,
  ): Promise<CommentContext> {
    const message = { writer: this.deviceId, id: messageId };
    let origin: { thread: DiscussionRef; revision: string } | undefined;
    await this.#exclusive(async (c) => {
      let line = c;
      const arrived = () => {
        const thread = this.#views(line).find((view) =>
          view.comments.some(
            ({ ref, body: said, deleted }) =>
              ref.writer === message.writer && ref.id === messageId && !deleted && said === body,
          ),
        );
        if (thread) origin = { thread: { ...thread.ref }, revision: thread.revision };
        return !!thread;
      };
      const until = performance.now() + RECORD_MS;
      while (!origin)
        try {
          origin = await write(line);
        } catch (error) {
          if (error instanceof OwnRecordConflict) {
            if (await becomes(arrived)) return;
            throw error;
          }
          if (line.active || error instanceof OwnAppendRefused) throw error;
          const next = await this.#after(line, until);
          if (!next) throw error;
          line = next;
          if (arrived()) return;
        }
    });
    const { thread, revision } = origin!;
    return { thread, message, threadRevision: revision, messageRevision: '1' };
  }
  /** The message record's attachment list and the verified publication records for it.
   * Preparation runs under the discussion lock, so the batch is checked against the
   * same admission it is written with. */
  async #attached(attach: MessageAttachments | undefined) {
    if (!attach?.stored.length) return { records: [] as OwnRecord[], list: {} };
    const descriptors = attach.stored.map(({ original }) => original.descriptor);
    requireValue(
      descriptors.every(
        (d) =>
          d.source.kind === 'message' &&
          d.source.messageId === attach.messageId &&
          d.source.writerId === this.deviceId &&
          d.source.messageRevision === '1',
      ),
    );
    return {
      records: await this.attachments.publication(attach.stored),
      list: { attachments: descriptors },
    };
  }
  /** A new thread and its opening message, in one batch; runs under the discussion lock. */
  async #open(
    c: Connection,
    body: string,
    anchor: ThreadAnchor | null,
    threadId: string,
    messageId: string,
    attach?: MessageAttachments,
    questionId?: string,
    expectedFormDigest?: string,
    fromPage?: FromPage,
  ) {
    if (anchor && 'block' in anchor) requireValue(this.options.blockAnchors?.() === true);
    const attached = await this.#attached(attach);
    if (
      expectedFormDigest &&
      questionId &&
      this.options.currentQuestionForm?.(questionId) !== expectedFormDigest
    )
      throw new StaleQuestionFormError();
    requireValue(
      !this.#views(c).some(
        (thread) => thread.ref.writer === this.deviceId && thread.threadId === threadId,
      ),
    );
    await this.#write(
      [
        {
          ...this.#scope(),
          kind: 'thread',
          threadId,
          revision: '1',
          anchor,
          resolved: false,
          deleted: false,
        },
        {
          ...this.#scope(),
          kind: 'comment',
          ...(questionId === undefined ? {} : { questionId }),
          messageId,
          revision: '1',
          thread: { writer: this.deviceId, id: threadId },
          body,
          sequence: '1',
          ...attached.list,
          ...(fromPage ? { fromPage: structuredClone(fromPage) } : {}),
          deleted: false,
        },
      ],
      attached.records,
      this.#chatTime(c, { threadId, anchor, ref: { writer: this.deviceId, id: threadId } }),
    );
  }
  /** One more message in a thread that stands; runs under the discussion lock. */
  async #say(
    c: Connection,
    view: ThreadView,
    body: string,
    messageId: string,
    attach?: MessageAttachments,
    questionId?: string,
    expectedFormDigest?: string,
    fromPage?: FromPage,
  ) {
    const attached = await this.#attached(attach);
    if (
      expectedFormDigest &&
      questionId &&
      this.options.currentQuestionForm?.(questionId) !== expectedFormDigest
    )
      throw new StaleQuestionFormError();
    await this.#write(
      [
        {
          ...this.#scope(),
          kind: 'comment',
          ...(questionId === undefined ? {} : { questionId }),
          messageId,
          revision: '1',
          thread: { ...view.ref },
          body,
          sequence: nextSequence(view.comments),
          ...attached.list,
          ...(fromPage ? { fromPage: structuredClone(fromPage) } : {}),
          deleted: false,
        },
      ],
      attached.records,
      this.#chatTime(c, view),
    );
  }
  async reply(
    thread: DiscussionRef,
    body: string,
    expectedRevision?: string,
    attach?: MessageAttachments,
    questionId?: string,
    expectedFormDigest?: string,
    fromPage?: FromPage,
  ) {
    const ref = structuredClone(thread),
      messageId = attach?.messageId ?? crypto.randomUUID();
    return this.#once(messageId, body, async (c) => {
      const view = this.#thread(c, ref);
      requireValue(expectedRevision === undefined || view.revision === expectedRevision);
      await this.#say(c, view, body, messageId, attach, questionId, expectedFormDigest, fromPage);
      return { thread: ref, revision: view.revision };
    });
  }
  async edit(message: DiscussionRef, revision: string, body: string) {
    const ref = structuredClone(message);
    await this.#exclusive(async (c) => {
      const previous = this.#comment(c, ref);
      requireValue(previous.revision === revision);
      // Mutate the admitted record, never its projection (which carries provenance).
      const stored: unknown = this.options.own()[ref.writer]?.messages[`${ref.id}:${revision}`];
      validateDiscussionRecord('messages', `${ref.id}:${revision}`, stored);
      requireValue(stored.kind === 'comment');
      const { attachments, ...record } = stored;
      // A descriptor binds its message revision, so an edit never carries one forward.
      requireValue(!attachments?.length);
      await this.#write([{ ...record, revision: String(BigInt(revision) + 1n), body }]);
    });
  }
  async updateThread(
    thread: DiscussionRef,
    revision: string,
    change: Parameters<ThreadBinding['updateThread']>[2],
  ) {
    const ref = structuredClone(thread),
      captured = structuredClone(change);
    await this.#exclusive(async (c) => {
      const previous = this.#thread(c, ref);
      requireValue(previous.revision === revision);
      // Anchor/deletion stay restricted to the originating stream and never copy
      // folded metadata. Status has its own action: setStatus.
      requireValue(ref.writer === this.deviceId);
      const record: unknown = this.options.own()[this.deviceId]?.threads[`${ref.id}:${revision}`];
      validateDiscussionRecord('threads', `${ref.id}:${revision}`, record);
      requireValue(record.kind === 'thread');
      await this.#write([
        {
          ...record,
          ...captured,
          revision: String(BigInt(revision) + 1n),
          ...('deleted' in captured ? { anchor: null } : {}),
        },
      ]);
    });
  }
  /** A status needs an anchored or Chat-reply thread, and the exact previous status. */
  #requirePrevious(view: ThreadView, previous: DiscussionRef | null) {
    requireValue(!(view.threadId === view.ref.writer && view.anchor === null));
    const current = view.status?.ref ?? null;
    requireValue(
      current === null
        ? previous === null
        : previous !== null && discussionRefKey(current) === discussionRefKey(previous),
    );
  }
  #statusDraft(
    previous: ThreadView,
    resolved: boolean,
    recipients: readonly ThreadRecipient[],
  ): StatusDraft {
    const actionId = crypto.randomUUID();
    const value = {
      ...this.#scope(),
      kind: 'thread-status' as const,
      actionId,
      thread: { ...previous.ref },
      previous: previous.status?.ref ?? null,
      revision: '1',
      deleted: false,
      resolved,
      actor: 'person' as const,
      agentName: null,
      recipients: structuredClone([...recipients]),
    };
    // A refused record stays this request's failure instead of failing its batch.
    validateDiscussionRecord('messages', `${actionId}:thread-status`, { ...value, at: '0' });
    return { value, depth: (previous.status?.depth ?? 0) + 1 };
  }
  #statusChange(draft: StatusDraft, value: unknown): StatusChange {
    const { actionId } = draft.value;
    validateDiscussionRecord('messages', `${actionId}:thread-status`, value);
    requireValue(value.kind === 'thread-status');
    return {
      changed: true,
      status: { ...value, ref: { writer: this.deviceId, id: actionId }, depth: draft.depth },
    };
  }
  async setStatus(
    thread: DiscussionRef,
    previous: DiscussionRef | null,
    resolved: boolean,
    recipients: readonly ThreadRecipient[] | Promise<readonly ThreadRecipient[]> = [],
  ): Promise<StatusChange> {
    const captured = structuredClone({ thread, previous });
    const frozen =
      recipients instanceof Promise
        ? recipients.then((values) => structuredClone([...values]))
        : Promise.resolve(structuredClone([...recipients]));
    let result: StatusChange = { changed: false };
    await Promise.all([
      this.#exclusive(async (c) => {
        const recipients = await frozen;
        const view = this.#thread(c, captured.thread);
        this.#requirePrevious(view, captured.previous);
        if (view.resolved === resolved) return;
        const draft = this.#statusDraft(view, resolved, recipients);
        const [value] = await this.#write([draft.value]);
        result = this.#statusChange(draft, value);
      }),
      frozen,
    ]);
    return result;
  }
  async setStatuses(requests: readonly StatusRequest[]): Promise<StatusOutcome[]> {
    const captured = requests.map(({ thread, previous, resolved }) =>
      structuredClone({ thread, previous, resolved }),
    );
    const frozen = Promise.all(
      requests.map(async (request) => structuredClone([...((await request.recipients) ?? [])])),
    );
    const outcomes: StatusOutcome[] = [];
    await Promise.all([
      this.#exclusive(async (c) => {
        const recipients = await frozen;
        // One admitted view for the whole batch; each request still checks its exact previous.
        const views = new Map(this.#views(c).map((view) => [discussionRefKey(view.ref), view]));
        const seen = new Set<string>();
        const assigned = new Set<string>();
        let batch: { index: number; record: StatusDraft; bytes: number }[] = [];
        const flush = async () => {
          const written = batch;
          batch = [];
          if (!written.length) return;
          try {
            const values = await this.#write(written.map((item) => item.record.value));
            for (const [i, { index, record }] of written.entries()) {
              outcomes[index] = this.#statusChange(record, values[i]);
              for (const recipient of record.value.recipients)
                assigned.add(recipientKey(recipient));
            }
          } catch (error) {
            for (const { index } of written) outcomes[index] = { error };
          }
        };
        for (const [index, request] of captured.entries()) {
          try {
            validateRef(request.thread);
            const key = discussionRefKey(request.thread);
            const view = views.get(key);
            requireValue(view !== undefined && !view.deleted && !seen.has(key));
            seen.add(key);
            this.#requirePrevious(view, request.previous);
            if (view.resolved === request.resolved) {
              outcomes[index] = { changed: false };
              continue;
            }
            if (batch.length === OWN_RECORDS) await flush();
            // Recipients are chosen against committed and pending statuses only after any flush.
            const draft = () => {
              const pending = new Set(
                batch.flatMap((item) => item.record.value.recipients.map(recipientKey)),
              );
              const record = this.#statusDraft(
                view,
                request.resolved,
                recipients[index].filter(
                  (recipient) =>
                    !assigned.has(recipientKey(recipient)) && !pending.has(recipientKey(recipient)),
                ),
              );
              return { record, bytes: statusBytes(record.value) };
            };
            let { record, bytes } = draft();
            if (batch.reduce((total, item) => total + item.bytes, bytes) > STATUS_BATCH_BYTES) {
              await flush();
              ({ record, bytes } = draft());
            }
            batch.push({ index, record, bytes });
          } catch (error) {
            outcomes[index] = { error };
          }
        }
        await flush();
      }),
      frozen,
    ]);
    return outcomes;
  }
  async notificationFailed(
    status: ThreadStatusView,
    operationId: string,
    reason: ThreadNotificationRecord['reason'],
  ) {
    const captured = structuredClone(status);
    await this.#exclusive(async () => {
      requireValue(
        captured.senderDevice === this.deviceId &&
          captured.ref.writer === this.deviceId &&
          captured.ref.id === captured.actionId &&
          captured.recipients.some((recipient) => recipient.operationId === operationId),
      );
      const stored =
        this.options.own()[this.deviceId]?.messages[`${captured.actionId}:thread-status`];
      requireValue(stored !== undefined);
      validateDiscussionRecord('messages', `${captured.actionId}:thread-status`, stored);
      requireValue(
        stored.kind === 'thread-status' &&
          stored.senderDevice === this.deviceId &&
          stored.spaceId === this.options.spaceId &&
          stored.pageId === this.options.pageId &&
          stored.epoch === this.options.epoch &&
          stored.recipients.some((recipient) => recipient.operationId === operationId),
      );
      const existing: unknown =
        this.options.own()[this.deviceId]?.messages[`${operationId}:thread-notification`];
      if (existing !== undefined) {
        validateDiscussionRecord('messages', `${operationId}:thread-notification`, existing);
        requireValue(
          existing.kind === 'thread-notification' &&
            discussionRefKey(existing.status) === discussionRefKey(captured.ref) &&
            existing.reason === reason,
        );
        return;
      }
      await this.#write([
        {
          ...this.#scope(),
          kind: 'thread-notification',
          operationId,
          status: { ...captured.ref },
          reason,
          revision: '1',
          deleted: false,
        },
      ]);
    });
  }
}

/** A selected comment is rechecked in the parent's verified projection before
 * Ask captures it. Duplicate UUIDs cannot select another writer's origin. */
export function commentForAsk(threads: ThreadView[], context: CommentContext) {
  validateRef(context.thread);
  validateRef(context.message);
  const matches = threads.filter((v) => v.threadId === context.thread.id);
  requireValue(matches.length === 1);
  const thread = matches[0];
  requireValue(
    thread.ref.writer === context.thread.writer &&
      !thread.deleted &&
      thread.revision === context.threadRevision,
  );
  const comments = threads
    .flatMap((v) => v.comments)
    .filter((v) => v.messageId === context.message.id);
  requireValue(comments.length === 1);
  const comment = comments[0];
  requireValue(
    !comment.deleted &&
      comment.ref.writer === context.message.writer &&
      comment.revision === context.messageRevision &&
      comment.thread.id === thread.threadId &&
      comment.thread.writer === thread.ref.writer,
  );
  return {
    thread: thread.threadId,
    messageIds: [comment.messageId],
    quote: anchorContext(thread.anchor),
    comment:
      (byGuest(comment)
        ? `A guest of the page, ${inert(comment.deviceName)}, wrote this comment, not the owner. The owner sends it to you:\n\n`
        : '') + messageText(comment, anchorContext(thread.anchor), true),
    // Chat makes no to-do (live-ask.ts).
    ...(topicOfChat(thread) && { topicChat: true }),
    // A Work page's Chat turn names the page it was said on to the agent (#7314).
    ...(comment.fromPage ? { from: structuredClone(comment.fromPage) } : {}),
  };
}

/** The comment an Ask of one comment was sent for (#6474), as written, from the admitted thread;
 * nothing for a deleted or missing comment. */
export function askedComment(
  threads: readonly ThreadView[],
  thread: string,
  messageIds: readonly string[],
): string | undefined {
  if (messageIds.length !== 1) return undefined;
  const view = threads.find((value) => value.threadId === thread);
  const comment = view?.comments.find((value) => value.messageId === messageIds[0]);
  if (!view || !comment || comment.deleted) return undefined;
  return comment.body;
}

// Invisible and direction-changing characters JSON quoting leaves as they are.
const INVISIBLE = /[\u00ad\u200b-\u200f\u2028-\u202e\u2060-\u206f\ufeff]/g;
/** JSON-quoted untrusted text with invisible characters escaped, so it cannot open a line or a
 * section. */
const inert = (value: string) =>
  JSON.stringify(value).replace(
    INVISIBLE,
    (c) => `\\u${c.charCodeAt(0).toString(16).padStart(4, '0')}`,
  );
/** How much of the anchor's quoted text names where a comment sits; the Ask carries it whole. */
const ANCHOR_CHARS = 60;
/** What an agent is told about a message's files (#2464): name, type, size and a short ID,
 * never bytes. A name is untrusted text, so it is quoted inert. Where a file sits is what the
 * admitted records say and no more: it came with this comment (files carry no position inside
 * the text), and the comment sits on the thread's quoted text, or in the page chat when the
 * thread has no anchor. `read` adds the one command that fetches one. */
export function attachmentBlock(comment: CommentView, read = false, anchor = '') {
  const files = comment.deleted ? [] : (comment.attachments ?? []);
  if (!files.length) return '';
  const chars = [...anchor];
  const place = anchor
    ? `on ${inert(chars.length > ANCHOR_CHARS ? `${chars.slice(0, ANCHOR_CHARS).join('')}…` : anchor)}`
    : 'in the page chat';
  const rows = files.map(
    (file, index) =>
      `- [${index + 1} of ${files.length}] ${file.attachmentId.slice(0, 8)} ${inert(file.filename)} (${file.mediaType}, ${file.plaintextBytes} bytes)`,
  );
  return [
    '',
    '',
    `Attachments sent with this comment ${place}:`,
    ...rows,
    ...(read ? [`Read one: tmt page attachment read ${comment.pageId} <id>`] : []),
  ].join('\n');
}
/** A comment's text followed by its files; a message that is only files says so. */
function messageText(comment: CommentView, anchor: string, read: boolean) {
  const block = attachmentBlock(comment, read, anchor);
  return `${comment.body === '' && block ? '(no text; only the attachments below)' : comment.body}${block}`;
}

/** Context comes only from the admitted discussion and verified Ask projections.
 * Display labels/times never decide ownership or record ordering. */
export function conversationForAsk(
  threads: ThreadView[],
  context: CommentContext,
  asks: readonly PageAsk[],
  pageId: string,
) {
  const current = commentForAsk(threads, context);
  const thread = threads.find(
    (value) => value.ref.writer === context.thread.writer && value.threadId === context.thread.id,
  )!;
  const captured = context.conversation;
  requireValue(captured !== undefined);
  const earlier = captured.comments.map(({ ref, revision, body, deviceName }) => {
    validateRef(ref);
    const matches = thread.comments.filter(
      (value) => value.ref.writer === ref.writer && value.ref.id === ref.id,
    );
    requireValue(
      matches.length === 1 &&
        !matches[0].deleted &&
        matches[0].revision === revision &&
        matches[0].body === body &&
        matches[0].deviceName === deviceName &&
        ref.id !== context.message.id,
    );
    return matches[0];
  });
  const replies = captured.replies.map(({ writer, operationId, reply, agentName }) => {
    const matches = asks.filter(
      (value) => value.writer === writer && value.operationId === operationId,
    );
    requireValue(
      matches.length === 1 && matches[0].reply === reply && matches[0].agentName === agentName,
    );
    return matches[0];
  });
  return {
    ...current,
    comment: conversationText(
      earlier,
      pageId,
      thread.threadId,
      current.comment,
      replies,
      anchorContext(thread.anchor),
    ),
  };
}
export function conversationText(
  earlier: readonly CommentView[],
  pageId: string,
  threadId: string,
  body: string,
  asks: readonly PageAsk[],
  anchor = '',
) {
  const blocks = earlier
    .filter((comment) => !comment.deleted)
    .map((comment) => {
      const replies = asks.filter(
        (ask) =>
          ask.thread === threadId &&
          ask.messageIds?.includes(comment.messageId) &&
          ask.reply !== undefined,
      );
      return [
        `${byGuest(comment) ? 'Guest, not the owner' : 'User'} (${comment.deviceName || comment.ref.writer}):\n${messageText(comment, anchor, false)}`,
        ...replies.map((ask) => `Agent (${ask.agentName}):\n${ask.reply}`),
      ].join('\n\n');
    });
  if (!blocks.length) return body;
  // Only the previous turn is quoted, capped, so a long conversation never fills the Ask or the
  // agent's context (#6002); the rest stays in the thread, which the pointer names.
  const previous = capped(blocks.at(-1)!, PREVIOUS_TURN_POINTS);
  const omitted = blocks.length - 1;
  const pointer =
    `Thread ${threadId}${omitted ? ` has ${omitted} earlier turn${omitted === 1 ? '' : 's'} not quoted here` : ''}. ` +
    `Read it with: tmt page threads ${pageId} --thread ${threadId}`;
  return `Previous turn (quoted data):\n${previous}\n\n${pointer}\n\nCurrent user turn:\n${body}`;
}

/** The most code points of the previous turn an Ask quotes. */
export const PREVIOUS_TURN_POINTS = 2000;

/** Whether `ask` is about `comment` of `thread`. An Ask is a thread's own when it names that thread and
 * lists the comment, whoever wrote it (a single Ask may be about another writer's comment). A batch
 * Ask (several answer comments, #2875) is also about each comment it lists in another of the group's
 * question threads, but only a comment its own writer wrote: batch comments are the asking device's. */
export function asksAbout(
  ask: PageAsk,
  thread: Pick<ThreadView, 'threadId'>,
  comment: Pick<CommentView, 'messageId' | 'ref'>,
) {
  if (!ask.messageIds?.includes(comment.messageId)) return false;
  if (ask.thread === thread.threadId) return true;
  return ask.messageIds.length > 1 && ask.writer === comment.ref.writer;
}

/** One admitted comment/Ask association used by display, reply routing and immutable context capture.
 * A batch Ask is returned for every question thread it covers; its agent reply belongs to the
 * canonical thread, the one it names (`ask.thread`). */
export function conversationAsks(
  thread: ThreadView | undefined,
  asks: readonly PageAsk[],
  includeDeleted = false,
) {
  if (!thread) return [];
  // `asksAbout` for every pair, in one pass over each side: a long Chat stays linear (#7489).
  const writers = new Map<string, Set<string>>();
  for (const comment of thread.comments) {
    if (!includeDeleted && comment.deleted) continue;
    const known = writers.get(comment.messageId);
    if (known) known.add(comment.ref.writer);
    else writers.set(comment.messageId, new Set([comment.ref.writer]));
  }
  return asks.filter((ask) =>
    ask.messageIds?.some((id) => {
      const wrote = writers.get(id);
      return (
        wrote !== undefined &&
        (ask.thread === thread.threadId || (ask.messageIds!.length > 1 && wrote.has(ask.writer)))
      );
    }),
  );
}

export function captureConversation(
  thread: ThreadView | undefined,
  asks: readonly PageAsk[],
): NonNullable<CommentContext['conversation']> {
  const comments = thread?.comments.filter((value) => !value.deleted) ?? [];
  return {
    comments: comments.map((value) => ({
      ref: { ...value.ref },
      revision: value.revision,
      body: value.body,
      deviceName: value.deviceName,
    })),
    replies: conversationAsks(thread, asks)
      .filter((value) => value.reply !== undefined && value.thread === thread?.threadId)
      .map((value) => ({
        writer: value.writer,
        operationId: value.operationId,
        reply: value.reply!,
        agentName: value.agentName,
      })),
  };
}
