import type { BrowserThreadListItem } from '@tmt/browser-ui/thread-list';
import type { PageAsk } from './ask-panel.js';
import { text } from './strings.js';
import {
  byGuest,
  guestName,
  anchorQuote,
  isChatThread,
  isOwnDiscussionWriter,
  type CommentView,
  type ThreadView,
} from './thread-records.js';
import { isOpenThread } from './thread-status-view.js';
import { presentationOf, type ThreadPresentation } from './thread-status-presentation.js';

export const threadKey = (thread: ThreadView) => `${thread.ref.writer}:${thread.threadId}`;
export type ThreadFilter = 'open' | 'needs' | 'resolved' | 'all';

/** Needs-you is the existing authenticated attention projection, never a new read. */
export function threadNeedsYou(thread: ThreadView, presentations?: readonly ThreadPresentation[]) {
  return isOpenThread(thread) && !!presentationOf(presentations, thread.ref)?.status.unseen;
}

/** When a thread last moved: its newest comment, or an agent's reply to it. */
function lastActivity(thread: ThreadView, asks: readonly PageAsk[]) {
  let at = Number(thread.at) || 0;
  for (const comment of thread.comments)
    if (!comment.deleted) at = Math.max(at, Number(comment.at) || 0);
  for (const ask of asks)
    if (ask.thread === thread.threadId && ask.reply !== undefined) at = Math.max(at, ask.issuedAt);
  return at;
}

/** Needs-you retains the selected thread after acknowledgement; Open excludes resolved threads,
 * and Resolved lists only them (#6725). In number order: the thread view's position and arrows
 * walk it. */
export function listedThreads(
  threads: readonly ThreadView[],
  numbers: ReadonlyMap<string, number>,
  filter: ThreadFilter,
  viewed: string | null,
  presentations?: readonly ThreadPresentation[],
) {
  return threads
    .filter(
      (thread) =>
        !thread.deleted &&
        !isChatThread(thread) &&
        (filter === 'all' ||
          (filter === 'needs'
            ? threadKey(thread) === viewed || threadNeedsYou(thread, presentations)
            : filter === 'resolved'
              ? !isOpenThread(thread)
              : isOpenThread(thread))),
    )
    .sort(
      (a, b) => (numbers.get(threadKey(a)) ?? Infinity) - (numbers.get(threadKey(b)) ?? Infinity),
    );
}

/** The list's cards (m3, #7089): open threads first, newest activity first; resolved ones after. */
export function cardOrder(listed: readonly ThreadView[], asks: readonly PageAsk[] = []) {
  return listed
    .map((thread) => ({ thread, open: isOpenThread(thread), at: lastActivity(thread, asks) }))
    .sort((a, b) => Number(b.open) - Number(a.open) || b.at - a.at)
    .map(({ thread }) => thread);
}

/** A thread as its card in the list (m3): what it is about, its latest message and a quiet line
 * with the message count, who replied last when an agent did, or that it is resolved. */
export function threadCard(
  thread: ThreadView,
  {
    asks,
    presentations,
    ownDevice,
    blockText,
  }: {
    asks: readonly PageAsk[];
    presentations?: readonly ThreadPresentation[];
    ownDevice?: string;
    blockText?(id: string): string | undefined;
  },
): BrowserThreadListItem {
  const anchor = thread.anchor;
  const quote =
    anchorQuote(anchor)?.exact ??
    (anchor && 'block' in anchor ? blockText?.(anchor.block) : undefined) ??
    text.threadCardBlock;
  const comments = thread.comments.filter((comment) => !comment.deleted);
  const latest = comments.reduce<CommentView | undefined>(
    (last, comment) => (!last || Number(comment.at) >= Number(last.at) ? comment : last),
    undefined,
  );
  const replies = asks.filter((ask) => ask.thread === thread.threadId && ask.reply !== undefined);
  const reply = replies.reduce<PageAsk | undefined>(
    (last, ask) => (!last || ask.issuedAt >= last.issuedAt ? ask : last),
    undefined,
  );
  // An agent's reply answers a comment, so it is the latest once it was asked at or after that one.
  const replied = !!reply && (!latest || reply.issuedAt >= Number(latest.at));
  const count = comments.length + replies.length;
  return {
    id: threadKey(thread),
    quote,
    author: replied
      ? reply!.agentName
      : latest && isOwnDiscussionWriter(latest.ref.writer, ownDevice)
        ? text.askYou
        : latest && byGuest(latest)
          ? guestName(latest.deviceName)
          : latest?.deviceName || text.commentDevice,
    message: replied ? reply!.reply! : (latest?.body ?? ''),
    meta: !isOpenThread(thread)
      ? text.threadCardResolved(count)
      : replied
        ? text.threadCardReplied(reply!.agentName, count)
        : text.threadCardCount(count),
    resolved: !isOpenThread(thread) || undefined,
    unseen: presentationOf(presentations, thread.ref)?.status.unseen || undefined,
  };
}
