import { validQuestionId } from './question-id.js';
import {
  attachment,
  decimal,
  exactKeys,
  generatedId,
  requireValue,
  spaceId,
  text,
} from '@tmt/colab-client';
import type { OwnState } from './fold-protocol.js';
import {
  foldThreadStatus,
  statusKey,
  validateStatus,
  type ThreadStatusRecord,
  type ThreadStatusView,
  type ThreadNotificationRecord,
} from './thread-status.js';

export const COMMENT_BYTES = 16 * 1024;
export interface QuoteSelector {
  exact: string;
  prefix: string;
  suffix: string;
}
/** A block reference is scoped to this page; its optional quote never retargets another block. */
export interface BlockAnchor {
  block: string;
  quote?: QuoteSelector;
}
export type ThreadAnchor = QuoteSelector | BlockAnchor;
export function anchorQuote(anchor: ThreadAnchor | null | undefined): QuoteSelector | undefined {
  return anchor ? ('block' in anchor ? anchor.quote : anchor) : undefined;
}
/** The block that a thread is about: the one it is anchored on, or the question that it answers, since
 * an answer's anchor is only that question's text. */
export function threadBlock({ anchor, comments }: ThreadView): string | undefined {
  return anchor && 'block' in anchor
    ? anchor.block
    : comments?.find(({ deviceAuthor, questionId }) => deviceAuthor === true && questionId)
        ?.questionId;
}
/** Inert context for an agent; a block identifier conveys location, not authority. */
export function anchorContext(anchor: ThreadAnchor | null | undefined): string {
  const quote = anchorQuote(anchor)?.exact ?? '';
  return anchor && 'block' in anchor ? `Block ${anchor.block}${quote ? `: ${quote}` : ''}` : quote;
}
export function sameAnchor(a: ThreadAnchor | null, b: ThreadAnchor | null): boolean {
  if (!a || !b) return a === b;
  if ('block' in a !== 'block' in b) return false;
  if ('block' in a && 'block' in b && a.block !== b.block) return false;
  const first = anchorQuote(a),
    second = anchorQuote(b);
  return first === undefined || second === undefined
    ? first === second
    : first.exact === second.exact &&
        first.prefix === second.prefix &&
        first.suffix === second.suffix;
}
export interface DiscussionScope {
  spaceId: string;
  pageId: string;
  epoch: string;
}
export interface DiscussionRef {
  writer: string;
  id: string;
}
export interface DiscussionRecordScope extends DiscussionScope {
  version: 1;
  senderDevice: string;
  revision: string;
  deleted: boolean;
  deviceName: string;
  at: string;
}
export interface ThreadRecord extends DiscussionRecordScope {
  kind: 'thread';
  threadId: string;
  anchor: ThreadAnchor | null;
  resolved: boolean;
}
export interface CommentRecord extends DiscussionRecordScope {
  kind: 'comment';
  /** Stable binding to one registered question; immutable across comment revisions. */
  questionId?: string;
  messageId: string;
  thread: DiscussionRef;
  body: string;
  /** Lamport position in the thread (#2442). Absent on a comment from before the field. */
  sequence?: string;
  attachments?: attachment.AttachmentDescriptor[];
  /** The page, and block, a Work page's Chat turn was said on (#7314); never the record's own. */
  fromPage?: FromPage;
}
/** Where a turn in a Work page's Chat was said (#7314). */
export interface FromPage {
  pageId: string;
  blockId?: string;
}
/** A Chat turn's origin: another page of the space, and optionally one of its blocks. */
export function validateFromPage(value: unknown, ownPage: string): asserts value is FromPage {
  requireValue(value !== null && typeof value === 'object' && !Array.isArray(value));
  const from = value as Record<string, unknown>;
  exactKeys(from, ['pageId', ...(Object.hasOwn(from, 'blockId') ? ['blockId'] : [])]);
  generatedId(from.pageId as string);
  requireValue(from.pageId !== ownPage);
  if (Object.hasOwn(from, 'blockId')) generatedId(from.blockId as string);
}
export type DiscussionRecord =
  | ThreadRecord
  | CommentRecord
  | ThreadStatusRecord
  | ThreadNotificationRecord;
export interface CommentView extends CommentRecord {
  /** Owner-local projection, never a field of the comment record. */
  formBinding?: { digest: string | null; prompt?: string } | 'superseded';
  /** Projection only: authenticated device provenance, never an author-supplied record field. */
  readonly deviceAuthor?: boolean;
  /** Projection only: the first revision's time, where a later revision has another. */
  readonly sentAt?: string;
  ref: DiscussionRef;
}
/** The latest time a record may carry, the last that a date can show. */
const LATEST_AT = 8_640_000_000_000_000;
/** When a message was sent, whatever was done to it since; for display order only. */
export const sentAt = (comment: Pick<CommentView, 'at' | 'sentAt'>) =>
  Number(comment.sentAt ?? comment.at);
export interface ThreadView extends ThreadRecord {
  /** Revision-1 author clock, for display ordering only; never a trust claim. */
  readonly createdAt: string;
  /** As a comment's: whether the owner started it. */
  readonly deviceAuthor?: boolean;
  ref: DiscussionRef;
  comments: CommentView[];
  status?: ThreadStatusView;
  statuses?: ThreadStatusView[];
  notifications?: ThreadNotificationRecord[];
  /** The Chat of the topic that is opened on its own (`aloneView`); never set on the page. */
  readonly chat?: true;
}

/** Whether a guest of the page wrote this, and not the owner. */
export const byGuest = (record: { readonly deviceAuthor?: boolean }) =>
  record.deviceAuthor === false;
export const guestName = (name: string) => `${name} (guest)`;

/** The same authenticated writer comparison used by the conversation's Yours controls. */
export const isOwnDiscussionWriter = (writer: string, deviceId: string | undefined) =>
  deviceId !== undefined && writer === deviceId;
export function validateSelector(value: unknown): asserts value is QuoteSelector {
  exactKeys(value, ['exact', 'prefix', 'suffix']);
  requireValue(typeof value.exact === 'string' && value.exact.length > 0);
  requireValue(text(value.exact).length <= COMMENT_BYTES);
  for (const context of [value.prefix, value.suffix])
    requireValue(
      typeof context === 'string' && [...context].length <= 32 && text(context).length <= 128,
    );
}
export function validateAnchor(value: unknown): asserts value is ThreadAnchor {
  requireValue(value !== null && typeof value === 'object' && !Array.isArray(value));
  if (!Object.hasOwn(value, 'block')) return validateSelector(value);
  const anchor = value as Record<string, unknown>;
  exactKeys(anchor, ['block', ...(Object.hasOwn(anchor, 'quote') ? ['quote'] : [])]);
  generatedId(anchor.block as string);
  if (Object.hasOwn(anchor, 'quote')) validateSelector(anchor.quote);
}
export function validateRef(value: unknown): asserts value is DiscussionRef {
  exactKeys(value, ['writer', 'id']);
  generatedId(value.writer as string);
  generatedId(value.id as string);
}
export function discussionKey(record: DiscussionRecord) {
  if (record.kind === 'thread-status' || record.kind === 'thread-notification')
    return statusKey(record);
  return `${record.kind === 'thread' ? record.threadId : record.messageId}:${record.revision}`;
}
/** Envelope verification belongs to Objects. This codec admits inert typed data,
 * never an author selected from a body or a publication capability. */
export function validateDiscussionRecord(
  root: string,
  key: string,
  value: unknown,
): asserts value is DiscussionRecord {
  requireValue(value !== null && typeof value === 'object' && !Array.isArray(value));
  const r = value as Record<string, unknown>;
  const scope = [
    'version',
    'kind',
    'spaceId',
    'pageId',
    'epoch',
    'senderDevice',
    'revision',
    'deleted',
    'deviceName',
    'at',
  ];
  if (r.kind === 'thread') {
    exactKeys(r, [...scope, 'threadId', 'anchor', 'resolved']);
    requireValue(root === 'threads' && typeof r.resolved === 'boolean');
    generatedId(r.threadId as string);
    if (r.anchor !== null) validateAnchor(r.anchor);
    requireValue(!r.deleted || r.anchor === null);
  } else if (r.kind === 'thread-status' || r.kind === 'thread-notification') {
    requireValue(root === 'messages');
    validateStatus(r);
  } else {
    exactKeys(r, [
      ...scope,
      'messageId',
      'thread',
      'body',
      ...(Object.hasOwn(r, 'sequence') ? ['sequence'] : []),
      ...(Object.hasOwn(r, 'questionId') ? ['questionId'] : []),
      ...(Object.hasOwn(r, 'attachments') ? ['attachments'] : []),
      ...(Object.hasOwn(r, 'fromPage') ? ['fromPage'] : []),
    ]);
    requireValue(root === 'messages' && r.kind === 'comment');
    generatedId(r.messageId as string);
    validateRef(r.thread);
    if (Object.hasOwn(r, 'sequence')) validateSequence(r.sequence);
    if (Object.hasOwn(r, 'questionId'))
      requireValue(typeof r.questionId === 'string' && validQuestionId(r.questionId));
    if (Object.hasOwn(r, 'fromPage')) validateFromPage(r.fromPage, r.pageId as string);
    requireValue(typeof r.body === 'string' && text(r.body).length <= COMMENT_BYTES);
    const attachments = Object.hasOwn(r, 'attachments')
      ? attachment.attachmentList(
          r.attachments,
          attachment.MESSAGE_ATTACHMENTS,
          r.spaceId as string,
          r.pageId as string,
        )
      : [];
    requireValue(
      r.deleted
        ? r.body === '' && attachments.length === 0
        : (r.body as string).length > 0 || attachments.length > 0,
    );
  }
  requireValue(r.version === 1 && typeof r.deleted === 'boolean');
  spaceId(r.spaceId as string);
  generatedId(r.pageId as string);
  generatedId(r.senderDevice as string);
  decimal(r.epoch as string);
  decimal(r.revision as string);
  requireValue(typeof r.deviceName === 'string' && text(r.deviceName).length <= 128);
  requireValue(decimal(r.at as string, true) <= BigInt(LATEST_AT));
  requireValue(key === discussionKey(r as unknown as DiscussionRecord));
}
export const MAX_SEQUENCE = Number.MAX_SAFE_INTEGER;
/** A canonical decimal in 1..2^53-1: display order only, never authority. */
function validateSequence(value: unknown): asserts value is string {
  requireValue(typeof value === 'string' && /^[1-9][0-9]*$/.test(value));
  requireValue(BigInt(value) <= BigInt(MAX_SEQUENCE));
}
const sequenceOf = (comment: Pick<CommentRecord, 'sequence'>) => Number(comment.sequence ?? 0);
export interface CommentOrderKey {
  sequence: number;
  writer: string;
  id: string;
}
/** The one comment order for live, reload, Chat, export and the Ask context: Lamport
 * sequence, then writer and ID bytes (identifiers are ASCII, so UTF-16 order is byte
 * order). A comment without a sequence reads as 0. Timestamps never decide. */
export function compareCommentOrder(a: CommentOrderKey, b: CommentOrderKey) {
  return (
    a.sequence - b.sequence ||
    (a.writer < b.writer ? -1 : a.writer > b.writer ? 1 : 0) ||
    (a.id < b.id ? -1 : a.id > b.id ? 1 : 0)
  );
}
const orderKey = (comment: CommentView): CommentOrderKey => ({
  sequence: sequenceOf(comment),
  writer: comment.ref.writer,
  id: comment.ref.id,
});
const compareComments = (a: CommentView, b: CommentView) =>
  compareCommentOrder(orderKey(a), orderKey(b));
/** The sequence a new comment takes: one past the highest in the thread, tombstones included.
 * A writer who claimed the maximum cannot block replies; they tie at it and fall to ID order. */
export function nextSequence(comments: readonly Pick<CommentRecord, 'sequence'>[]) {
  return String(Math.min(Math.max(0, ...comments.map(sequenceOf)) + 1, MAX_SEQUENCE));
}
function latest<T extends ThreadRecord | CommentRecord>(records: T[]): T | undefined {
  records.sort((a, b) => (BigInt(a.revision) < BigInt(b.revision) ? -1 : 1));
  const first = records[0];
  if (!first || first.revision !== '1' || first.deleted) return;
  let previous = first;
  for (const record of records.slice(1)) {
    if (BigInt(record.revision) !== BigInt(previous.revision) + 1n || previous.deleted) return;
    if (
      record.kind === 'comment' &&
      previous.kind === 'comment' &&
      (record.thread.writer !== previous.thread.writer ||
        record.thread.id !== previous.thread.id ||
        sequenceOf(record) !== sequenceOf(previous) ||
        record.questionId !== previous.questionId)
    )
      return;
    previous = record;
  }
  return previous;
}
const refKey = (ref: DiscussionRef) => `${ref.writer}:${ref.id}`;
/** One cosmetic numbering map, before status/anchor/list filtering. Deletion renumbers. */
export function threadNumbers(threads: readonly ThreadView[]): ReadonlyMap<string, number> {
  const ordered = threads
    .filter((thread) => !thread.deleted)
    .sort((a, b) => {
      const first = BigInt(a.createdAt),
        second = BigInt(b.createdAt);
      return (
        (first < second ? -1 : first > second ? 1 : 0) ||
        (a.ref.writer < b.ref.writer ? -1 : a.ref.writer > b.ref.writer ? 1 : 0) ||
        (a.ref.id < b.ref.id ? -1 : a.ref.id > b.ref.id ? 1 : 0)
      );
    });
  return new Map(ordered.map((thread, index) => [refKey(thread.ref), index + 1]));
}
/** Only authenticated per-writer projections and historical envelope keys reach
 * this reader. An expired/revoked writer can remain readable, never writable.
 * `statusWriter` says whether a writer may resolve threads (an owner-member device). */
export function readThreads(
  own: OwnState,
  scope: DiscussionScope,
  signingKey: (writer: string) => Uint8Array | undefined,
  statusWriter: (writer: string) => boolean,
): ThreadView[] {
  const threads = new Map<string, ThreadView>();
  const comments: CommentView[] = [];
  const statuses: Omit<ThreadStatusView, 'depth'>[] = [];
  const notifications: ThreadNotificationRecord[] = [];
  for (const [writer, roots] of Object.entries(own)) {
    // A signing key exists only for a writer admitted by Admission.readAuthor. Threads and
    // comments count from any such writer, a bridge included. Status actions count only
    // from a writer with owner-member provenance, native `status_writers`.
    if (!signingKey(writer)) continue;
    const groups = new Map<string, (ThreadRecord | CommentRecord)[]>();
    for (const root of ['threads', 'messages'] as const) {
      for (const [key, value] of Object.entries(roots[root])) {
        if (
          !value ||
          typeof value !== 'object' ||
          Array.isArray(value) ||
          !['thread', 'comment', 'thread-status', 'thread-notification'].includes(
            String(value.kind),
          )
        )
          continue;
        try {
          validateDiscussionRecord(root, key, value);
          requireValue(
            value.senderDevice === writer &&
              value.spaceId === scope.spaceId &&
              value.pageId === scope.pageId &&
              value.epoch === scope.epoch,
          );
          if (value.kind === 'thread-notification') {
            notifications.push(structuredClone(value));
            continue;
          }
          if (value.kind === 'thread-status') {
            if (!statusWriter(writer)) continue;
            statuses.push({ ...structuredClone(value), ref: { writer, id: value.actionId } });
            continue;
          }
          if (value.kind !== 'thread' && value.kind !== 'comment') continue;
          const id = value.kind === 'thread' ? value.threadId : value.messageId;
          const group = `${value.kind}:${id}`;
          const records = groups.get(group);
          if (records) records.push(structuredClone(value));
          else groups.set(group, [structuredClone(value)]);
        } catch {
          // The containing stream grants no authority for a substituted scope.
        }
      }
    }
    for (const records of groups.values()) {
      const record = latest(records);
      if (!record) continue;
      if (record.kind === 'thread') {
        const ref = { writer, id: record.threadId };
        threads.set(refKey(ref), {
          ...record,
          deviceAuthor: statusWriter(writer),
          createdAt: records[0].at,
          ref,
          comments: [],
        });
      } else
        comments.push({
          ...record,
          deviceAuthor: statusWriter(writer),
          ...(records.length > 1 ? { sentAt: records[0].at } : {}),
          ref: { writer, id: record.messageId },
        });
    }
  }
  for (const comment of comments) threads.get(refKey(comment.thread))?.comments.push(comment);
  for (const thread of threads.values()) thread.comments.sort(compareComments);
  // Group statuses by thread and notifications by status once, so each thread folds only its own.
  const statusesByThread = new Map<string, Omit<ThreadStatusView, 'depth'>[]>();
  for (const status of statuses) {
    const key = refKey(status.thread);
    const group = statusesByThread.get(key);
    if (group) group.push(status);
    else statusesByThread.set(key, [status]);
  }
  const notificationsByStatus = new Map<string, ThreadNotificationRecord[]>();
  for (const notification of notifications) {
    const key = refKey(notification.status);
    const group = notificationsByStatus.get(key);
    if (group) group.push(notification);
    else notificationsByStatus.set(key, [notification]);
  }
  for (const thread of threads.values()) {
    Object.assign(
      thread,
      foldThreadStatus(
        thread,
        thread.ref.writer,
        statusesByThread.get(refKey({ writer: thread.ref.writer, id: thread.threadId })) ?? [],
      ),
    );
    const matched = new Set<ThreadNotificationRecord>();
    for (const status of thread.statuses ?? [])
      for (const notification of notificationsByStatus.get(refKey(status.ref)) ?? [])
        if (
          status.recipients.some((recipient) => recipient.operationId === notification.operationId)
        )
          matched.add(notification);
    // Kept in record order, as before indexing.
    if (matched.size)
      thread.notifications = notifications.filter((notification) => matched.has(notification));
  }
  return [...threads.values()].sort((a, b) => refKey(a.ref).localeCompare(refKey(b.ref)));
}

/** The earliest time a new Chat message may carry: just after the newest one this device has, from
 * any device. Chat is in the order of these times, so a slow clock puts no message above what its
 * sender had read (#9369). Two that cross on the way may stand either way round. A writer who claimed
 * the latest time blocks nobody: a message ties at it. */
export function chatTime(threads: readonly ThreadView[], now: number) {
  const known = threads.flatMap(({ comments }) => comments.map(sentAt));
  return Math.min(
    known.reduce((latest, at) => Math.max(latest, at + 1), now),
    LATEST_AT,
  );
}
/** Chat is a designated writer-owned page thread, not a separate record kind. */
export function isChatThread(thread: ThreadView) {
  return thread.chat === true || (thread.threadId === thread.ref.writer && thread.anchor === null);
}
/** The ID of a writer's Chat thread of a topic (#9479): the digits of both IDs, one XOR the other, as
 * a version 4 UUID. The service knows it by the same rule (`TopicChatID`). */
export function topicChatId(writer: string, topic: string): string {
  return [...writer]
    .map((digit, i) => {
      if (digit === '-' || i === 14) return digit;
      const value = parseInt(digit, 16) ^ parseInt(topic[i]!, 16);
      return (i === 19 ? value | 8 : value).toString(16);
    })
    .join('');
}
/** The topic whose Chat a thread is. On the page it is a comment on the topic, as an older app has it. */
export function topicOfChat({
  threadId,
  anchor,
  ref,
}: Pick<ThreadView, 'threadId' | 'anchor' | 'ref'>): string | undefined {
  return anchor && 'block' in anchor && threadId === topicChatId(ref.writer, anchor.block)
    ? anchor.block
    : undefined;
}
