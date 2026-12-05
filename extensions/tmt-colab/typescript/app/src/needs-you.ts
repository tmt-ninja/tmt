import { needsYouKey } from './needs-you-acknowledgement.js';
import { canonicalQuestionThread, currentAnswer, type Question } from './questions.js';
import type { ThreadView } from './thread-records.js';
import type { TerminalSend } from './ask-remote.js';

type Target = {
  id: string;
  title: string;
  agents: readonly string[];
  targetId?: string;
  version?: string;
};
export type NeedsYouCandidate = Target &
  (
    | { kind: 'reading'; state: 'unread' | 'read' }
    | {
        kind: 'answer';
        state: 'unanswered' | 'answered';
        questionCount?: { waiting: number; total: number };
      }
    | { kind: 'review'; state: 'waiting' | 'changes' | 'closed' }
    /** A line an agent asked to type into a terminal (#7184): its owner is Remote's terminal-send
     * state, and only Allow or Decline settles it, so it is never acknowledged or cleared. */
    | { kind: 'allow'; state: 'waiting'; send: TerminalSend }
  );

/** Each admitted owner supplies its existing state. The header adds no independent state. */
export function pendingNeedsYou(
  candidates: readonly NeedsYouCandidate[],
  registeredQuestions = false,
  handled: ReadonlySet<string> = new Set(),
): NeedsYouCandidate[] {
  const seen = new Set<string>();
  const pending = {
    reading: 'unread',
    answer: 'unanswered',
    review: 'waiting',
    allow: 'waiting',
  } as const;
  return (['allow', 'reading', 'answer', 'review'] as const).flatMap((kind) =>
    candidates.filter((item) => {
      // Registered questions retain their own target even when legacy markup reused an ID for
      // a reading/review. Other passage kinds keep their existing cross-kind dedup.
      const key = JSON.stringify([registeredQuestions && kind === 'answer', item.id]);
      if (
        item.kind !== kind ||
        item.state !== pending[kind] ||
        seen.has(key) ||
        (kind !== 'allow' && handled.has(needsYouKey(item)))
      )
        return false;
      seen.add(key);
      return true;
    }),
  );
}

/** Each waiting line an agent asked to type, as a Needs-you candidate on any page. */
export function allowCandidates(sends: readonly TerminalSend[], now: number): NeedsYouCandidate[] {
  return sends
    .filter((send) => send.state === 'pending' && now < send.expiresAtMs)
    .map((send) => ({
      kind: 'allow' as const,
      state: 'waiting' as const,
      id: send.sendId,
      title: send.line.length > 80 ? `${send.line.slice(0, 79)}…` : send.line,
      agents: [send.sender],
      send,
    }));
}

/** Shared by the chip's question count and the header's one-item-per-block projection. */
export function unansweredQuestions(
  questions: readonly Question[],
  associated: (id: string) => readonly Pick<ThreadView, 'ref' | 'comments'>[],
): Question[] {
  return questions.filter(
    (question) =>
      !currentAnswer(
        question,
        canonicalQuestionThread(question, associated(question.id))?.comments ?? [],
      ),
  );
}

/** Parent-drawn targets only; navigation never invokes their actions. */
export function focusNeedsYouTarget(target: HTMLElement | undefined): boolean {
  if (!target || !target.isConnected || !target.getClientRects().length) return false;
  target.scrollIntoView({ block: 'center', behavior: 'instant' });
  const action = [
    ...target.querySelectorAll<HTMLElement>(
      'button:not(:disabled), input:not(:disabled), textarea:not(:disabled), a[href]',
    ),
  ].find((node) => node.getClientRects().length);
  if (!action) target.tabIndex = -1;
  (action ?? target).focus({ preventScroll: true });
  return true;
}
