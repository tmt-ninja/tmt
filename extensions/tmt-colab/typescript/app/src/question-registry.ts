/** Editor-owned metadata. Effective answered state comes from verified own records, never from
 * a content field supplied by a commenter. Mirrors question_registry.rs. */
import { coreIdentity, id, keys, nonempty, plain, requireValue } from './closed.js';
import { validateAttribution, type Attribution } from './summary-lines.js';
import {
  answerOf,
  QUESTION_LIMIT,
  QUESTION_TITLE_POINTS,
  readQuestions,
  type Question,
} from './questions.js';
import {
  answerCounts,
  askedForm,
  blockQuestion,
  commentApplies,
  formDigest,
} from './question-form.js';
import type { BlockEntry } from './blocks.js';
import { validQuestionId } from './question-id.js';
import { compareCommentOrder, type ThreadView } from './thread-records.js';
import { taskNumber } from './work.js';

export interface RegisteredAgent {
  id: string;
  name: string;
}
export interface PageCreator {
  agent: RegisteredAgent;
  machineId?: string;
  attribution: Attribution;
}
export interface RegisteredQuestion {
  id: string;
  agent?: RegisteredAgent;
  title?: string;
  group?: string;
  state: 'open' | 'handled';
  task?: string;
  attribution: Attribution;
}
export function validateRegisteredAgent(value: unknown): asserts value is RegisteredAgent {
  const agent = keys(value, ['id', 'name']);
  coreIdentity(agent.id);
  nonempty(agent.name, 128);
}
export function validatePageCreator(value: unknown): asserts value is PageCreator {
  const creator = keys(value, ['agent', 'attribution'], ['machineId']);
  validateRegisteredAgent(creator.agent);
  validateAttribution(creator.attribution);
  if (Object.hasOwn(creator, 'machineId')) id(creator.machineId);
}
export function validateQuestionRegistry(value: unknown): asserts value is RegisteredQuestion[] {
  requireValue(Array.isArray(value) && value.length <= QUESTION_LIMIT);
  const seen = new Set<string>();
  for (const entry of value) {
    const question = keys(
      entry,
      ['id', 'state', 'attribution'],
      ['agent', 'title', 'group', 'task'],
    );
    requireValue(typeof question.id === 'string' && validQuestionId(question.id));
    requireValue(!seen.has(question.id));
    seen.add(question.id);
    if (Object.hasOwn(question, 'agent')) validateRegisteredAgent(question.agent);
    validateAttribution(question.attribution);
    requireValue(question.state === 'open' || question.state === 'handled');
    if (Object.hasOwn(question, 'title')) {
      plain(question.title, QUESTION_TITLE_POINTS * 4);
      requireValue(
        question.title.length > 0 && [...question.title].length <= QUESTION_TITLE_POINTS,
      );
    }
    if (Object.hasOwn(question, 'group'))
      requireValue(typeof question.group === 'string' && validQuestionId(question.group));
    if (Object.hasOwn(question, 'task'))
      requireValue(
        question.state === 'handled' &&
          typeof question.task === 'string' &&
          taskNumber(question.task) !== undefined,
      );
  }
}

export type QuestionState = Omit<RegisteredQuestion, 'state'> & {
  state: 'open' | 'answered' | 'handled';
  answer?: string;
  answeredAt?: string;
  answerRef?: { writer: string; id: string; revision: string };
  earlierAnswer?: {
    prompt?: string;
    selection: string;
    answerRef: { writer: string; id: string; revision: string };
  };
};
/** Consumes verified readThreads output only. Ask success and publisher labels grant nothing. */
export function questionStates(
  registry: readonly RegisteredQuestion[],
  threads: readonly ThreadView[],
  forms: readonly Question[] = [],
): QuestionState[] {
  validateQuestionRegistry(registry);
  return registry.map((entry) => {
    const question = forms.find((form) => form.id === entry.id);
    const current = question ? formDigest(askedForm(question)) : null;
    const comments = threads
      .filter((thread) => !thread.deleted)
      .flatMap((thread) => thread.comments)
      .filter(
        (comment) =>
          !comment.deleted && comment.deviceAuthor === true && comment.questionId === entry.id,
      )
      .sort((a, b) =>
        compareCommentOrder(
          { sequence: Number(a.sequence ?? '0'), writer: a.ref.writer, id: a.ref.id },
          { sequence: Number(b.sequence ?? '0'), writer: b.ref.writer, id: b.ref.id },
        ),
      );
    const matches = (record: (typeof comments)[number]) =>
      question ? answerCounts(question, record, current) : commentApplies(record, current);
    comments.reverse();
    const answer = comments.find(matches);
    const earlier = comments.find(
      (comment) => comment.formBinding !== 'superseded' && !matches(comment),
    );
    const prompt =
      typeof earlier?.formBinding === 'object' ? earlier.formBinding.prompt : undefined;
    const history = earlier
      ? {
          earlierAnswer: {
            prompt,
            selection: prompt
              ? (answerOf({ title: prompt }, earlier.body) ?? earlier.body)
              : earlier.body,
            answerRef: { ...earlier.ref, revision: earlier.revision },
          },
        }
      : {};
    if (!answer) return { ...entry, ...history };
    return {
      ...entry,
      ...history,
      state: entry.state === 'handled' ? 'handled' : 'answered',
      answer: [
        ...(question ? (answerOf(question, answer.body) ?? answer.body) : answer.body)
          .replace(/\p{Cc}/gu, ' ')
          .split(/\p{White_Space}+/u)
          .filter(Boolean)
          .join(' '),
      ]
        .slice(0, 200)
        .join('')
        .replace(/\p{White_Space}+$/u, ''),
      answeredAt: answer.at,
      answerRef: { ...answer.ref, revision: answer.revision },
    };
  });
}

/** Missing discussion is still being verified; it must never become an unanswered projection. */
export function verifiedQuestionStates(
  view: {
    questions?: readonly RegisteredQuestion[];
    threads?: readonly ThreadView[];
    discussionPending?: boolean;
    source?: string;
    blocks?: Record<string, BlockEntry>;
  },
  admitted?: readonly Question[],
): QuestionState[] | undefined {
  if (view.questions === undefined || view.discussionPending || view.threads === undefined)
    return undefined;
  const blocks = view.blocks;
  const forms =
    admitted ??
    (blocks
      ? Object.entries(blocks)
          .filter(
            ([, block]) =>
              block.type === 'question' &&
              block.deleted === undefined &&
              blocks[block.parent]?.deleted === undefined,
          )
          .map(([id, block]) => blockQuestion({ id, props: block.props, text: block.text?.s }))
      : view.source
        ? readQuestions(view.source)
        : []);
  return questionStates(view.questions, view.threads, forms);
}

/** The page's one agent (#9439), as `PageOwner` in `colabschema` reads it: its Owner, and who gets
 * new questions, comments and Chat. A page from before may hold a creator or a creation recipient
 * instead; both read as the owner until the first owner write removes them. */
export function pageOwner(meta: {
  owner?: RegisteredAgent;
  creator?: PageCreator;
  creationRecipient?: { agentId: string };
  originalAuthor?: string;
}): RegisteredAgent | undefined {
  const id = meta.creationRecipient?.agentId;
  return (
    meta.owner ??
    meta.creator?.agent ??
    (id === undefined ? undefined : { id, name: meta.originalAuthor ?? id })
  );
}
