import type { BlockRecord } from './block-model.js';
import { askedForm, blockQuestion } from './question-form.js';
import type { QuestionState } from './question-registry.js';
import { needsYouKey } from './needs-you-acknowledgement.js';
import { canonicalQuestionThread, currentAnswer, type Question } from './questions.js';
import type { ThreadView } from './thread-records.js';

type Target = {
  id: string;
  title: string;
  agents: readonly string[];
  targetId?: string;
  blockId?: string;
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
  );

/** Work uses registered question state and the admitted block form for each waiting item. */
export function workQuestionAttention(
  blocks: readonly BlockRecord[],
  questions: readonly QuestionState[] | undefined,
  creator: string | undefined,
): NeedsYouCandidate[] {
  const open = new Map(
    questions
      ?.filter((question) => question.state === 'open')
      .map((question) => [question.id, question]),
  );
  if (!open.size) return [];
  return blocks.flatMap((block) => {
    const state = open.get(block.id);
    if (block.type !== 'question' || !state) return [];
    const question = blockQuestion(block);
    const agent = state.agent?.name ?? creator;
    return [
      {
        kind: 'answer',
        state: 'unanswered',
        id: block.id,
        blockId: block.id,
        title: question.title || state.title || block.id,
        agents: agent ? [agent] : [],
        version: JSON.stringify([askedForm(question), state, agent]),
      },
    ];
  });
}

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
  } as const;
  return (['reading', 'answer', 'review'] as const).flatMap((kind) =>
    candidates.filter((item) => {
      // Registered questions retain their own target even when legacy markup reused an ID for
      // a reading/review. Other passage kinds keep their existing cross-kind dedup.
      const key = JSON.stringify([registeredQuestions && kind === 'answer', item.id]);
      if (
        item.kind !== kind ||
        item.state !== pending[kind] ||
        seen.has(key) ||
        handled.has(needsYouKey(item))
      )
        return false;
      seen.add(key);
      return true;
    }),
  );
}

/** The page's More and document-tab indicators share this ready, unhandled count. */
export function pendingNeedsYouCount(ready: boolean, items: readonly NeedsYouCandidate[]): number {
  return ready ? items.length : 0;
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
  // A question's disclosure comes before its answer. Only focus that button when the
  // answer is folded away. An open question still takes you straight to the answer.
  const action = [
    ...target.querySelectorAll<HTMLElement>(
      'button:not(:disabled, .tmt-block-question-fold[aria-expanded="true"]), input:not(:disabled), textarea:not(:disabled), a[href]',
    ),
  ].find((node) => node.getClientRects().length);
  if (!action) target.tabIndex = -1;
  (action ?? target).focus({ preventScroll: true });
  return true;
}
