import { QuestionBlock, QuestionBlockEditor } from '@tmt/browser-ui/blocks';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { AskBinding, PageAsk } from './ask-panel.js';
import { QuestionRecipientPicker } from './question-recipient-picker.js';
import { useQuestionRecipient } from './use-question-recipient.js';
import type { PageBinding, PageView } from './transport.js';
import type { BlockRecord } from './block-model.js';
import { QUESTION_CHOICES, type QuestionEdit } from './block-ops.js';
import {
  questionCreator,
  type RegisteredQuestion,
  verifiedQuestionStates,
} from './question-registry.js';
import { answerOf, draftOf, type QuestionGroup } from './questions.js';
import { blockAnswerChoices, blockQuestion } from './question-form.js';
export { blockQuestion } from './question-form.js';
import { text } from './strings.js';
import type { ThreadBinding } from './thread-store.js';
import type { ThreadView } from './thread-records.js';
import { emptyDraft, useQuestionAnswers } from './use-question-answers.js';
import type { PageCreator } from './question-registry.js';

/** What a page of blocks gives its question blocks to answer through: the page's registry and
 * discussion, as the HTML page's question layer has them. */
export interface QuestionPage {
  title: string;
  questions?: readonly RegisteredQuestion[];
  threads?: readonly ThreadView[];
  discussionPending?: boolean;
  creator?: PageCreator;
  creationRecipient?: { agentId: string };
  originalAuthor?: string;
  asks?: readonly PageAsk[];
  discussion?: ThreadBinding;
  ask?: AskBinding;
  /** No answer can be sent now (the page is not live, or this device may not write). */
  blocked: boolean;
  /** What a question's recipient is chosen through (the owner device's metadata frame): the page's
   * view and its live binding. Absent, the editor shows the recipient and offers no choice. */
  metadata?: { view: PageView; binding: PageBinding };
}

/**
 * A question block on a page of blocks (#6005): DS `QuestionBlock` drawn over the same answer path
 * as an HTML page's question card (`useQuestionAnswers`). The serve registered the question when
 * the block was inserted (`meta.questions`, keyed by the block ID), so the registry's agent, else
 * the page's creator, is the default recipient, and the answer is an ordinary discussion record
 * bound to the question.
 */
export function StructuredQuestion({
  block,
  page,
}: {
  block: BlockRecord;
  page: QuestionPage;
  /** A writer opens the question's editor. */
}) {
  const question = useMemo(() => blockQuestion(block), [block]);
  const group = useMemo<QuestionGroup>(
    () => ({ id: question.id, title: null, questions: [question.id] }),
    [question.id],
  );
  const members = useMemo(() => [question], [question]);
  const threads = page.threads;
  const associated = useCallback(
    (id: string) =>
      (threads ?? []).filter(
        (thread) =>
          !thread.deleted &&
          thread.comments.some(
            (comment) =>
              !comment.deleted && comment.deviceAuthor === true && comment.questionId === id,
          ),
      ),
    [threads],
  );
  // A new answer thread is anchored on the question's own text.
  const selectors = useMemo(
    () => new Map([[question.id, { exact: question.title, prefix: '', suffix: '' }]]),
    [question.id, question.title],
  );
  const creator = questionCreator(page, text.unknownAuthor);
  const states = verifiedQuestionStates(page, members);
  const answers = useQuestionAnswers({
    group,
    members,
    selected: question.id,
    registry: page.questions,
    states,
    creator,
    associated,
    selectors,
    attached: true,
    discussion: page.discussion,
    ask: page.ask,
    asks: page.asks ?? [],
    title: page.title,
    blocked: page.blocked,
    readOnly: !page.discussion,
  });
  const row = answers.rows[0]!;
  // The part owns its selection until Send; the draft takes it, and the Send goes once the hook's
  // rows show that draft.
  const [sendNext, setSendNext] = useState(false);
  const { send } = answers;
  useEffect(() => {
    if (!sendNext || !row.eligible) return;
    setSendNext(false);
    void send();
  }, [sendNext, row.eligible, send]);
  const entry = page.questions?.find((value) => value.id === question.id);
  const effective = states?.find((value) => value.id === question.id);
  const state = effective?.state;
  const answered =
    row.echo ?? (row.answer ? (answerOf(question, row.answer.body) ?? row.answer.body) : undefined);
  // The form a change opens with: the answer's choices, Other text or short text (#6749).
  const given = answered === undefined ? undefined : draftOf(question, answered);
  const choices = blockAnswerChoices(question);
  const saved = given && {
    choices: given.choices.filter((choice) => choices.includes(choice)),
    ...(given.other ? { other: given.value } : {}),
    ...(question.kind === 'short' || question.kind === 'long' ? { text: given.value } : {}),
  };
  // The answer goes to the registry's agent, else the page's creator (the serve registered the
  // block with no agent of its own). With neither, nothing can be asked: an error, never a blank.
  const recipient = answers.recipients[0]?.agentName ?? entry?.agent?.name ?? creator?.name;
  const shown =
    state === 'handled'
      ? 'dismissed'
      : answered !== undefined && !row.draft.changing
        ? 'answered'
        : 'waiting';
  // The block whose Send the person just used. Its answered strip takes the focus the form leaves
  // behind, so the next key starts at the question, not at a block selected elsewhere (#7419).
  const sentFrom = useRef<Element | null>(null);
  const failed = row.draft.failed;
  useEffect(() => {
    if (failed) sentFrom.current = null;
  }, [failed]);
  useEffect(() => {
    const host = sentFrom.current;
    if (shown !== 'answered' || !host) return;
    sentFrom.current = null;
    const active = document.activeElement;
    // Focus the person has since put on another control stays there.
    if (
      active instanceof HTMLElement &&
      !host.contains(active) &&
      active.matches('input, textarea, select, button, a[href], [contenteditable="true"]')
    )
      return;
    host.querySelector<HTMLElement>('.tmt-block-question-answered')?.focus({ preventScroll: true });
  }, [shown]);
  return (
    <>
      {state === 'open' && effective?.earlierAnswer && (
        <p className="question-history" title={effective.earlierAnswer.prompt}>
          {text.questionEarlierVersion(effective.earlierAnswer.selection)}
        </p>
      )}
      <QuestionBlock
        title={question.title}
        agent={recipient ?? text.questionNoAgent}
        kind={question.kind === 'long' ? 'short' : question.kind}
        choices={choices}
        other={question.other}
        state={shown}
        answer={answered}
        saved={saved}
        busy={answers.sending.includes(question.id) || answers.resolvingDefaults}
        error={
          recipient === undefined
            ? text.questionNoRecipient
            : row.draft.failed
              ? 'Could not confirm this answer. Your draft is kept for the next Send.'
              : answers.error
        }
        onSend={
          recipient === undefined || answers.disabled || !answers.decision.allowed
            ? undefined
            : (answer) => {
                sentFrom.current = document.activeElement?.closest('[data-block-id]') ?? null;
                answers.setDrafts((previous) => ({
                  ...previous,
                  [question.id]: {
                    ...(previous[question.id] ?? emptyDraft()),
                    choices: answer.choices,
                    other: answer.other !== undefined,
                    value: answer.other ?? answer.text ?? '',
                    changing: answered !== undefined || !!previous[question.id]?.changing,
                    failed: false,
                  },
                }));
                setSendNext(true);
              }
        }
        onRetry={row.draft.failed ? () => void send() : undefined}
        onFollowUp={
          answered !== undefined
            ? () =>
                answers.setDrafts((previous) => ({
                  ...previous,
                  [question.id]: { ...(previous[question.id] ?? emptyDraft()), changing: true },
                }))
            : undefined
        }
      />
    </>
  );
}

/**
 * A question block's editor (#6194), open for a page writer: title, kind and choices, each change
 * one gesture through the same ops and serve validator as the CLI. The answers go where the answer
 * card sends them: the registry's agent, else the page's creator. The owner device picks that agent
 * on the recipient line (#6197); every other writer sees it as text.
 */
export function QuestionEditor({
  block,
  page,
  onEdit,
  onDone,
}: {
  block: BlockRecord;
  page?: QuestionPage;
  onEdit(edit: QuestionEdit): void;
  onDone(): void;
}) {
  const question = blockQuestion(block);
  const entry = page?.questions?.find((value) => value.id === question.id);
  const creator = page && questionCreator(page, text.unknownAuthor);
  const recipient = (entry?.agent ?? creator)?.name;
  const recipients = useQuestionRecipient(page?.metadata?.view, page?.metadata?.binding);
  return (
    <QuestionBlockEditor
      title={question.title}
      kind={question.kind === 'long' ? 'short' : question.kind}
      choices={question.choices.map(({ label }) => label)}
      recipient={recipient}
      recipientControl={
        entry && recipients.enabled ? (
          <QuestionRecipientPicker
            bare
            question={entry}
            creatorName={creator?.name}
            agents={recipients.agents}
            directory={recipients.directory}
            hasDirectory={recipients.hasDirectory}
            retry={recipients.retry}
            pending={recipients.pending === entry.id}
            error={recipients.error(entry.id)}
            onChoose={(agent) => void recipients.choose(entry, agent)}
          />
        ) : undefined
      }
      error={recipient === undefined ? text.questionNoRecipient : undefined}
      maxChoices={QUESTION_CHOICES}
      onTitle={(title) => onEdit({ title })}
      onKind={(kind) => onEdit({ kind })}
      onChoices={(choices) => onEdit({ choices })}
      onDone={onDone}
    />
  );
}
