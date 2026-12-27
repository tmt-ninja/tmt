import { sha256Hex } from './sha256.js';
import type { EarlierRound, Question } from './questions.js';
import type { BlockRecord } from './block-model.js';
import type { CommentView, ThreadView } from './thread-records.js';

/** A question block's earlier rounds (#7452), each as it was asked; none that cannot be read. */
function earlierRounds(value: unknown): EarlierRound[] {
  if (!Array.isArray(value)) return [];
  return value.flatMap((entry: unknown) => {
    if (!entry || typeof entry !== 'object') return [];
    const { round, title, kind, choices } = entry as Record<string, unknown>;
    if (typeof round !== 'number' || typeof title !== 'string') return [];
    const mode = kind === 'multiple' || kind === 'short' ? kind : 'single';
    return [
      {
        round,
        title,
        kind: mode,
        choices:
          mode !== 'short' && Array.isArray(choices)
            ? choices.filter((choice): choice is string => typeof choice === 'string')
            : [],
      },
    ];
  });
}

export function blockQuestion(block: Pick<BlockRecord, 'id' | 'props' | 'text'>): Question {
  const { kind, choices, agent, description, round, rounds } = block.props;
  const mode = kind === 'multiple' || kind === 'short' ? kind : 'single';
  const earlier = earlierRounds(rounds);
  return {
    id: block.id,
    title: block.text ?? '',
    ...(typeof description === 'string' && description.trim() && { description }),
    kind: mode,
    choices:
      mode !== 'short' && Array.isArray(choices)
        ? choices
            .filter((choice): choice is string => typeof choice === 'string')
            .slice(0, 20)
            .map((label) => ({ label }))
        : [],
    other: mode !== 'short',
    agent: typeof agent === 'string' ? agent : '',
    group: null,
    label: null,
    ...(typeof round === 'number' && round > 1 && { round }),
    ...(earlier.length > 0 && { rounds: earlier }),
  };
}

/** The built-in Other replaces legacy labels on the answer card. The authored form and digest
 * still include the original choices. */
export function blockAnswerChoices(question: Pick<Question, 'choices'>): string[] {
  return question.choices
    .map(({ label }) => label)
    .filter((label) => !/^other(?:…|\.\.\.)?$/i.test(label.trim()));
}

/** What a person answered (#7452): `[1,prompt,mode,choices]` for a first round, as every form was
 * before rounds, and `[2,round,prompt,mode,choices]` for a later one, so asking again with the same
 * words is still a new form. */
export type QuestionForm =
  | [1, string, Question['kind'], [string, string | null][]]
  | [2, number, string, Question['kind'], [string, string | null][]];

/** `[writer, id, digest, prompt]`, as the serve's `answer-bindings` variant names an answer. */
export type AnswerBinding = [string, string, string | null, string | null];

export class StaleQuestionFormError extends Error {}

export function answerApplies(recorded: string | null, current: string | null): boolean {
  return current === null || recorded === current;
}

export function commentApplies(comment: CommentView, current: string | null): boolean {
  if (comment.formBinding === 'superseded') return false;
  return !comment.formBinding || answerApplies(comment.formBinding.digest, current);
}

/** Marks each answer with the form the serve bound it to. The serve names only the answers that
 * still matter, so one it was asked about and left out is superseded. `asked` holds the answers
 * known when that read began: a later one is not judged by it, so an answer just recorded counts
 * while the next read is slow or fails. */
export function bindAnswers(
  threads: readonly ThreadView[],
  bindings: readonly AnswerBinding[],
  asked: ReadonlySet<string>,
) {
  const bound = new Map(
    bindings.map(([writer, id, digest, prompt]) => [
      `${writer}:${id}`,
      { digest, prompt: prompt ?? undefined },
    ]),
  );
  return threads.map((thread) => {
    if (!thread.comments.some((comment) => comment.deviceAuthor && comment.questionId))
      return thread;
    return {
      ...thread,
      comments: thread.comments.map((comment): CommentView => {
        if (!comment.deviceAuthor || !comment.questionId) return comment;
        const key = `${comment.ref.writer}:${comment.ref.id}`;
        return {
          ...comment,
          formBinding: bound.get(key) ?? (asked.has(key) ? 'superseded' : undefined),
        };
      }),
    };
  });
}

/** How an answer comment begins: `Answer to “<title>”: `, from round 2 on with the round after the
 * title (#7452). Display text: the serve's recorded form, never these words, says which round an
 * answer counts for. */
export const answerPrefix = (question: Pick<Question, 'title' | 'round'>) =>
  question.round && question.round > 1
    ? `Answer to “${question.title}” (round ${question.round}): `
    : `Answer to “${question.title}”: `;

/** Whether a device answer counts for `question` as asked now: its recorded form decides. Until the
 * page has the serve's recorded forms, an answer to a question asked again (#7452) counts only when
 * it was written to this round, so an earlier round's answer never shows as this one's. */
export function answerCounts(
  question: Pick<Question, 'title' | 'round'>,
  comment: CommentView,
  current: string | null,
): boolean {
  return (
    commentApplies(comment, current) &&
    (comment.formBinding !== undefined ||
      !question.round ||
      question.round < 2 ||
      comment.body.startsWith(answerPrefix(question)))
  );
}

export function askedForm(question: Question): QuestionForm {
  const choices = question.choices.map(
    ({ label, description }) => [label, description ?? null] as [string, string | null],
  );
  return question.round && question.round > 1
    ? [2, question.round, question.title, question.kind, choices]
    : [1, question.title, question.kind, choices];
}

export function formDigest(form: QuestionForm): string {
  return sha256Hex(new TextEncoder().encode(JSON.stringify(form)));
}
