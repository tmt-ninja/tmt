import { QuestionBlock, QuestionBlockEditor } from '@tmt/browser-ui/blocks';
import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { AskBinding, PageAsk } from './ask-panel.js';
import { QuestionRecipientPicker } from './question-recipient-picker.js';
import { useQuestionRecipient } from './use-question-recipient.js';
import type { PageBinding } from './transport.js';
import type { BlockRecord } from './block-model.js';
import {
  QUESTION_CHOICES,
  QUESTION_DESCRIPTION_BYTES,
  QUESTION_TITLE_POINTS,
  type QuestionDraft,
  type QuestionEdit,
} from './block-ops.js';
import {
  type RegisteredAgent,
  type RegisteredQuestion,
  verifiedQuestionStates,
} from './question-registry.js';
import { answerOf, draftOf, earlierRoundAnswers, type QuestionGroup } from './questions.js';
import { useQuestionDiscussion } from './components/question-discussion.js';
import { CommentExchange } from './thread-panel.js';
import { MarkdownText } from './components/markdown-text.js';
import { CommentSendFailures } from './comment-send-failures.js';
import { blockAnswerChoices, blockQuestion } from './question-form.js';
export { blockQuestion } from './question-form.js';
import { text } from './strings.js';
import { usePageFact } from './page-facts.js';
import type { ThreadBinding } from './thread-store.js';
import type { ThreadView } from './thread-records.js';
import { emptyDraft, useQuestionAnswers } from './use-question-answers.js';

/** A question's description in its Markdown subset (#7452): paragraphs and lists, with code, bold,
 * italic and links. Plain text, line breaks included, reads as it always did. */
export const renderedDescription = (value: string | undefined) =>
  value ? <MarkdownText description value={value} /> : undefined;

/** What a page of blocks gives its question blocks to answer through: the page's registry and
 * discussion, as the HTML page's question layer has them. */
export interface QuestionPage {
  title: string;
  questions?: RegisteredQuestion[];
  threads?: readonly ThreadView[];
  discussionPending?: boolean;
  owner?: RegisteredAgent;
  asks?: readonly PageAsk[];
  discussion?: ThreadBinding;
  ask?: AskBinding;
  /** No answer can be sent now (the page is not live, or this device may not write). */
  blocked: boolean;
  archived?: boolean;
  /** What a question's recipient is chosen through (the owner device's metadata frame): the page's
   * live binding. Absent, the editor shows the recipient and offers no choice. */
  metadata?: PageBinding;
}

/** The page's facts for a question in a topic with an agent of its own: it stands for the page's owner. */
export function useQuestionPage(topicAgent?: RegisteredAgent): QuestionPage | undefined {
  const page = usePageFact('questionPage');
  return useMemo(
    () => (page && topicAgent ? { ...page, owner: topicAgent } : page),
    [page, topicAgent],
  );
}

/**
 * A question block on a page of blocks (#6005): DS `QuestionBlock` drawn over the same answer path
 * as an HTML page's question card (`useQuestionAnswers`). The serve registered the question when
 * the block was inserted (`meta.questions`, keyed by the block ID), so the registry's agent, else
 * the page's owner, is the default recipient, and the answer is an ordinary discussion record
 * bound to the question.
 */
export function StructuredQuestion({
  block,
  page,
  onDescribe,
}: {
  block: BlockRecord;
  page: QuestionPage;
  /** A page writer opens the editor of a question that has no description yet. */
  onDescribe?(): void;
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
          ((thread.anchor &&
            'block' in thread.anchor &&
            thread.anchor.block === id &&
            thread.anchor.quote?.exact === question.title) ||
            thread.comments.some(
              (comment) =>
                !comment.deleted && comment.deviceAuthor === true && comment.questionId === id,
            )),
      ),
    [threads, question.title],
  );
  // A new answer thread is anchored on the question's own text.
  const selectors = useMemo(
    () => new Map([[question.id, { exact: question.title, prefix: '', suffix: '' }]]),
    [question.id, question.title],
  );
  const owner = page.owner;
  const entry = page.questions?.find((value) => value.id === question.id);
  const states = verifiedQuestionStates(page, members);
  const answers = useQuestionAnswers({
    group,
    members,
    selected: question.id,
    registry: page.questions,
    states,
    owner,
    associated,
    selectors,
    attached: true,
    discussion: page.discussion,
    ask: page.ask,
    asks: page.asks ?? [],
    title: page.title,
    // A page-only answer needs a registered question to bind its comment to.
    blocked: page.blocked || (!owner && !entry),
    readOnly: !page.discussion,
  });
  const row = answers.rows[0]!;
  const target = entry?.agent ?? owner;
  const { choiceAction, renderDiscussion } = useQuestionDiscussion({
    anchor: { block: question.id, quote: selectors.get(question.id) },
    thread: row.thread,
    recipient: target,
    discussion: page.discussion,
    ask: page.ask,
    asks: page.asks ?? [],
    title: page.title,
    blocked: answers.disabled || !!page.discussionPending || row.unsent,
    passing: !page.archived,
  });
  // The part owns its selection until Send; the draft takes it, and the Send goes once the hook's
  // rows show that draft.
  const [sendNext, setSendNext] = useState(false);
  const { send } = answers;
  useEffect(() => {
    if (!sendNext || !row.eligible) return;
    setSendNext(false);
    void send();
  }, [sendNext, row.eligible, send]);
  const effective = states?.find((value) => value.id === question.id);
  const state = effective?.state;
  // While discussion is still verifying on page load, honor the block's own display-only
  // `props.state` so already-answered questions render compact immediately without jumping (#8043).
  // Verified discussion state takes over as soon as `discussionPending` clears.
  const pendingDisplayState =
    page.discussionPending &&
    (block.props.state === 'answered' || block.props.state === 'dismissed')
      ? block.props.state
      : undefined;
  const pendingDisplayAnswer =
    pendingDisplayState === 'answered' && typeof block.props.answer === 'string'
      ? block.props.answer
      : undefined;
  const answered =
    row.echo ??
    (row.answer ? (answerOf(question, row.answer.body) ?? row.answer.body) : pendingDisplayAnswer);
  // The answer on show, recorded but not delivered (#8111). A changed answer leaves the failure of
  // the one it replaced behind: asking again would send the old answer.
  const current = row.draft.pending?.message.id ?? row.answer?.messageId;
  const undelivered = answers.undelivered.filter((failure) => failure.message === current);
  // The form a change opens with: the answer's choices, Other text or short text (#6749).
  const given = answered === undefined ? undefined : draftOf(question, answered);
  const choices = blockAnswerChoices(question);
  const saved = given && {
    choices: given.choices.filter((choice) => choices.includes(choice)),
    ...(given.other ? { other: given.value } : {}),
    ...(question.kind === 'short' || question.kind === 'long' ? { text: given.value } : {}),
  };
  // The answer goes to the registry's agent, else the page's owner (the serve registered the
  // block with no agent of its own). Without either, the answer stays on the page.
  const recipient = answers.recipients[0]?.agentName ?? entry?.agent?.name ?? owner?.name;
  const shown =
    state === 'handled' || pendingDisplayState === 'dismissed'
      ? 'dismissed'
      : (answered !== undefined || pendingDisplayState === 'answered') && !row.draft.changing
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
    host
      .querySelector<HTMLElement>('.tmt-block-question-change, .tmt-block-question-answered')
      ?.focus({ preventScroll: true });
  }, [shown]);
  // A question asked again shows its earlier rounds in its own fold, in place of the history line.
  const earlierRounds = useMemo(
    () =>
      earlierRoundAnswers(
        question,
        (threads ?? []).filter((thread) => !thread.deleted).flatMap((thread) => thread.comments),
      ),
    [question, threads],
  );
  return (
    <>
      {state === 'open' && effective?.earlierAnswer && earlierRounds.length === 0 && (
        <p className="question-history" title={effective.earlierAnswer.prompt}>
          {text.questionEarlierVersion(effective.earlierAnswer.selection)}
        </p>
      )}
      <QuestionBlock
        title={question.title}
        description={renderedDescription(question.description)}
        onDescribe={question.description ? undefined : onDescribe}
        round={question.round}
        earlierRounds={earlierRounds}
        agent={recipient ?? text.questionPageOnly}
        kind={question.kind === 'long' ? 'short' : question.kind}
        choices={choices}
        choiceAction={choiceAction}
        renderDiscussion={
          renderDiscussion &&
          ((apply) =>
            renderDiscussion(
              apply,
              <div className="question-history">
                {row.threads.map((thread) =>
                  thread.comments.map((comment) => (
                    <CommentExchange
                      key={comment.ref.writer + ':' + comment.ref.id}
                      comment={comment}
                      thread={thread}
                      binding={page.discussion}
                      ask={page.ask}
                      asks={page.asks ?? []}
                      title={page.title}
                      blocked={answers.disabled}
                      retryInput={answers.retryInput}
                    />
                  )),
                )}
              </div>,
            ))
        }
        other={question.other}
        state={shown}
        answer={answered}
        sending={row.unsent}
        undelivered={row.undelivered}
        saved={saved}
        busy={
          answers.sending.includes(question.id) || answers.resolvingDefaults || answers.retrying
        }
        error={
          row.draft.failed
            ? 'Could not confirm this answer. Your draft is kept for the next Send.'
            : answers.error
        }
        onSend={
          answers.disabled || !answers.decision.allowed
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
        onRetry={row.draft.failed ? () => answers.retrySend() : undefined}
        onFollowUp={
          !renderDiscussion && answered !== undefined
            ? () =>
                answers.setDrafts((previous) => ({
                  ...previous,
                  [question.id]: { ...(previous[question.id] ?? emptyDraft()), changing: true },
                }))
            : undefined
        }
      />
      {undelivered.length > 0 && (
        <div className="question-undelivered">
          <CommentSendFailures
            failures={undelivered}
            binding={page.ask}
            blocked={answers.disabled}
            retry={answers.retryFailure}
            settled={answers.settleFailure}
          />
        </div>
      )}
    </>
  );
}

/**
 * Turn into question… (#7452): the question editor over a text block that is not a question yet,
 * with the block's text as its title (one line, cut at the limit). Nothing is written while it is
 * open: Done hands back the whole question, Esc and focus leaving hand back nothing. The answers
 * will go to the page's owner, as a new question's do.
 */
export function TurnIntoQuestion({
  title,
  topicAgent,
  onDone,
}: {
  title: string;
  topicAgent?: RegisteredAgent;
  onDone(draft?: QuestionDraft): void;
}) {
  const page = useQuestionPage(topicAgent);
  const [draft, setDraft] = useState<QuestionDraft>(() => ({
    title: Array.from(title.replace(/\s*\n\s*/g, ' ').trim())
      .slice(0, QUESTION_TITLE_POINTS)
      .join(''),
    description: '',
    kind: 'single',
    choices: [],
  }));
  // The editor commits its fields and then closes in one turn: Done reads them from here.
  const latest = useRef(draft);
  const change = (next: Partial<QuestionDraft>) => {
    latest.current = { ...latest.current, ...next };
    setDraft(latest.current);
  };
  const recipient = page?.owner?.name;
  return (
    <QuestionBlockEditor
      title={draft.title}
      description={draft.description}
      kind={draft.kind}
      choices={draft.choices}
      recipient={recipient ?? text.questionPageRecipient}
      maxChoices={QUESTION_CHOICES}
      maxTitle={QUESTION_TITLE_POINTS}
      maxDescriptionBytes={QUESTION_DESCRIPTION_BYTES}
      onTitle={(title) => change({ title })}
      onDescription={(description) => change({ description })}
      onKind={(kind) => change({ kind })}
      onChoices={(choices) => change({ choices })}
      onDone={(asked) => onDone(asked ? latest.current : undefined)}
    />
  );
}

/**
 * A question block's editor (#6194), open for a page writer: title, description, kind and choices,
 * each change one gesture through the same ops and serve validator as the CLI. The description's
 * gesture reports whether the serve took it, so a refused one stays in the editor (#7436). The answers go where the answer
 * card sends them: the registry's agent, else the page's owner. The owner device picks that agent
 * on the recipient line (#6197); every other writer sees it as text.
 */
export function QuestionEditor({
  block,
  topicAgent,
  onEdit,
  onDone,
}: {
  block: BlockRecord;
  topicAgent?: RegisteredAgent;
  onEdit(edit: QuestionEdit): void | Promise<boolean>;
  onDone(): void;
}) {
  const page = useQuestionPage(topicAgent);
  const question = blockQuestion(block);
  const entry = page?.questions?.find((value) => value.id === question.id);
  const owner = page?.owner;
  const recipient = (entry?.agent ?? owner)?.name;
  const recipients = useQuestionRecipient(page?.metadata && page, page?.metadata);
  return (
    <QuestionBlockEditor
      title={question.title}
      description={question.description}
      kind={question.kind === 'long' ? 'short' : question.kind}
      choices={question.choices.map(({ label }) => label)}
      recipient={recipient ?? text.questionPageRecipient}
      recipientControl={
        entry && recipients.enabled ? (
          <QuestionRecipientPicker
            bare
            question={entry}
            ownerName={owner?.name}
            topicAgent={topicAgent?.name}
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
      maxChoices={QUESTION_CHOICES}
      maxTitle={QUESTION_TITLE_POINTS}
      maxDescriptionBytes={QUESTION_DESCRIPTION_BYTES}
      onTitle={(title) => void onEdit({ title })}
      onDescription={(description) => onEdit({ description })}
      onKind={(kind) => void onEdit({ kind })}
      onChoices={(choices) => void onEdit({ choices })}
      onDone={onDone}
    />
  );
}
