import { askMountUrl } from './short-links.js';
import {
  type SetStateAction,
  useContext,
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
} from 'react';
import { AnswerCopies } from './answer-copies.js';
import {
  answerSendsEnded,
  holdAnswerSend,
  noteKey,
  openHandovers,
  readNote,
  writeNote,
  type Handover,
  type HandoverNote,
} from './answer-handover.js';
import { AnswerFiles } from './answer-files.js';
import { text } from './strings.js';
import { askedForm } from './question-form.js';
import { askedMessageIds, sendAnswers, type BatchAnswer } from './answer-batch.js';
import type { AskAgainInput } from './ask-again.js';
import type { AskBinding, PageAsk } from './ask-panel.js';
import { sameMessageIds } from './ask-records.js';
import { useAgentDirectory } from './agent-directory.js';
import { ThreadSendFailureContext, type MessageSendFailure } from './comment-send.js';
import { PendingMessageContext } from './draft-store.js';
import type { AgentDestination } from './live-ask.js';
import {
  messageRecipient,
  recipientEdit,
  recipientId,
  MESSAGE_RECIPIENT_LIMIT,
} from './message-recipient.js';
import {
  answerComment,
  answerOf,
  canonicalQuestionThread,
  currentAnswer,
  type Question,
  type QuestionGroup,
} from './questions.js';
import type { QuestionState, RegisteredAgent, RegisteredQuestion } from './question-registry.js';
import type { QuestionDraft } from './components/question-card.js';
import { captureConversation, type CommentContext, type ThreadBinding } from './thread-store.js';
import {
  anchorQuote,
  isOwnDiscussionWriter,
  type CommentView,
  type QuoteSelector,
  type ThreadView,
} from './thread-records.js';

export interface Draft extends QuestionDraft {
  pending?: CommentContext;
  failed?: boolean;
}
export const emptyDraft = (): Draft => ({ choices: [], other: false, value: '', changing: false });
interface RecipientState {
  recipients: AgentDestination[];
  initialized: boolean;
  defaults?: string;
  manual?: boolean;
}
interface BlockState {
  recipients: RecipientState;
  error?: string;
  failures: MessageSendFailure[];
}
const emptyBlock = (): BlockState => ({
  recipients: { recipients: [], initialized: false },
  failures: [],
});

/** How long a press of Retry waits for a connection that knows its agents. */
const RETRY_WAIT_MS = 30_000;

/** What the caller does around a Send: before it goes, when answers are recorded, after it. */
export interface SendHooks {
  before?(): void;
  recorded?(questionIds: readonly string[]): void;
  done?(): void;
}

export interface QuestionAnswersInput {
  group: QuestionGroup;
  members: readonly Question[];
  /** The member whose physical block owns the Send (a split group sends one at a time). */
  selected: string;
  registry?: readonly RegisteredQuestion[];
  states?: readonly QuestionState[];
  owner?: RegisteredAgent;
  associated(id: string): readonly ThreadView[];
  /** Where each question's answer thread is anchored when it has none yet. */
  selectors: ReadonlyMap<string, QuoteSelector>;
  attached: boolean;
  discussion?: ThreadBinding;
  ask?: AskBinding;
  asks: readonly PageAsk[];
  title: string;
  blocked: boolean;
  readOnly?: boolean;
  /** Called after an explicit Send recorded answers, with the recorded comments. */
  onRecorded?(questionIds: readonly string[], contexts: readonly CommentContext[]): void;
}

const storedAnswer = (question: string, thread: ThreadView, comment: CommentView) => ({
  question,
  thread,
  comment,
  context: {
    thread: thread.ref,
    threadRevision: thread.revision,
    message: comment.ref,
    messageRevision: comment.revision,
  },
});

/**
 * The parent's answer path for one question group (#6005): its drafts and answer files, its
 * visible recipients and their defaults (the registry's agent, else the page's owner), the
 * Send that records the answers and asks the recipients (`sendAnswers`), its failures and the
 * retry of a frozen batch. The HTML page's question card and a page of blocks' question block
 * both answer through this one hook; each draws its own look around it.
 */
export function useQuestionAnswers({
  group,
  members,
  selected,
  registry,
  states,
  owner,
  associated,
  selectors,
  attached,
  discussion,
  ask,
  asks,
  title,
  blocked,
  readOnly = false,
  onRecorded,
}: QuestionAnswersInput) {
  const [drafts, setDrafts] = useState<Record<string, Draft>>({});
  // The attachment drafts live beside the text drafts and leave with the group.
  const attachments = useRef(discussion?.attachments);
  useEffect(() => {
    attachments.current = discussion?.attachments;
  }, [discussion?.attachments]);
  const [answerFiles] = useState(() => new AnswerFiles(() => attachments.current));
  useSyncExternalStore(answerFiles.subscribe, answerFiles.getSnapshot, answerFiles.getSnapshot);
  useEffect(() => () => answerFiles.dispose(), [answerFiles]);
  const filesOf = (question: string) =>
    discussion?.attachments ? answerFiles.draft(question) : undefined;
  const scopeMembers = group.split
    ? members.filter((question) => question.id === selected)
    : members;
  const blockId = group.split ? selected : group.id;
  const [blocks, setBlocks] = useState<Record<string, BlockState>>({});
  const block = blocks[blockId] ?? emptyBlock();
  function updateBlock<K extends keyof BlockState>(
    field: K,
    action: SetStateAction<BlockState[K]>,
  ) {
    setBlocks((previous) => {
      const old = previous[blockId] ?? emptyBlock();
      const value =
        typeof action === 'function'
          ? (action as (old: BlockState[K]) => BlockState[K])(old[field])
          : action;
      return { ...previous, [blockId]: { ...old, [field]: value } };
    });
  }
  const recipientState = block.recipients;
  const setRecipientState = (value: SetStateAction<RecipientState>) =>
    updateBlock('recipients', value);
  const recipients = recipientState.recipients;
  const error = block.error;
  const setError = (value: SetStateAction<string | undefined>) => updateBlock('error', value);
  const displayed = JSON.stringify(members.map((question) => [question.id, askedForm(question)]));
  const [lastDisplayed, setLastDisplayed] = useState(displayed);
  if (lastDisplayed !== displayed) {
    setLastDisplayed(displayed);
    const earlier = new Map<string, unknown>(JSON.parse(lastDisplayed));
    const changed = members.filter(
      (question) =>
        drafts[question.id] &&
        JSON.stringify(earlier.get(question.id)) !== JSON.stringify(askedForm(question)),
    );
    // A question asked again (#7452) is a new round, not an edit of the one being answered: its
    // form starts empty and nothing asks for a review.
    const round = (form: unknown) => (Array.isArray(form) && form[0] === 2 ? form[1] : 1);
    const asked = changed.filter(
      (question) => round(earlier.get(question.id)) !== round(askedForm(question)),
    );
    if (changed.length) {
      if (changed.length > asked.length) setError(text.questionFormChanged);
      setDrafts((previous) => {
        const next = { ...previous };
        for (const question of changed) {
          const draft = next[question.id];
          if (asked.includes(question)) {
            next[question.id] = emptyDraft();
            continue;
          }
          next[question.id] = {
            ...draft,
            choices: draft.choices.filter((label) =>
              question.choices.some((choice) => choice.label === label),
            ),
            other: draft.other && question.other,
          };
        }
        return next;
      });
    }
  }
  const failures = block.failures;
  const setFailures = (value: SetStateAction<MessageSendFailure[]>) =>
    updateBlock('failures', value);
  // An admitted Ask for the same comments and recipient replaces the failure it retried.
  const failed = failures.filter(
    (failure) =>
      !asks.some(
        (record) =>
          record.agent === failure.recipient.agent &&
          record.machine === failure.recipient.machine &&
          sameMessageIds(record.messageIds ?? [], askedMessageIds(failure.input)),
      ),
  );
  /** The page keeps a retry and why it failed: a reconnect replaces what this card draws. */
  const retryFailure = useContext(ThreadSendFailureContext)?.retry;
  /** What an explicit retry came to: adopted, not sent after all, or unknown (never sent again). */
  const settleFailure = (
    failure: MessageSendFailure,
    outcome: { adopted?: boolean; state?: string },
  ) => {
    if (outcome.adopted === false) return;
    if (outcome.adopted === true && outcome.state !== 'uncertain')
      for (const { question, answer } of rows)
        if (answer && askedMessageIds(failure.input).includes(answer.messageId))
          keepNote(question.id, {
            body: answer.body,
            agents: (notes.get(question.id)?.agents ?? []).filter(
              (agent) => recipientId(agent) !== recipientId(failure.recipient),
            ),
          });
    setFailures((previous) => {
      const others = previous.filter((item) => item !== failure);
      return outcome.adopted === true ? others : [...others, { ...failure, uncertain: true }];
    });
  };
  /** The answers whose agents are not all asked yet, as this device noted them. */
  const [notes, setNotes] = useState<ReadonlyMap<string, HandoverNote>>(new Map());
  const device = discussion?.deviceId;
  const noteOf = (question: string) =>
    noteKey(device ?? '', discussion?.scope?.pageId ?? '', question);
  const keepNote = (question: string, note: HandoverNote) => {
    setNotes((previous) => new Map(previous).set(question, note));
    return writeNote(noteOf(question), note);
  };
  /** Answers that no tab still sends, so what is open for them stays open. */
  const [ended, setEnded] = useState<ReadonlySet<string>>(new Set());
  const [sending, setSending] = useState<readonly string[]>([]);
  const busy = useRef(false);
  const pendingMessages = useContext(PendingMessageContext);
  const copyStore = useRef(pendingMessages);
  useEffect(() => {
    copyStore.current = pendingMessages;
  }, [pendingMessages]);
  const [copies] = useState(() => new AnswerCopies());
  useEffect(() => {
    copies.opened();
    return () => copies.closed(copyStore.current, busy.current);
  }, [copies]);
  const { directory, retry } = useAgentDirectory(ask);
  const agents = directory.state === 'ready' ? directory.agents : undefined;
  // Commit the defaults in the same render as the resolved directory: an effect
  // would briefly expose an enabled comment-only Send before its chips appear.
  const defaultKey = JSON.stringify(
    scopeMembers.map((question) => {
      const entry = registry?.find((entry) => entry.id === question.id);
      return [question.id, registry === undefined ? question.agent : (entry?.agent ?? owner)?.id];
    }),
  );
  const hasDraft = scopeMembers.some((question) => {
    const draft = drafts[question.id];
    return (
      !!draft &&
      (!!draft.value ||
        draft.choices.length > 0 ||
        draft.other ||
        !!draft.pending ||
        !!draft.changing)
    );
  });
  // Only untouched empty draft defaults may refresh. Sent recipients belong to immutable
  // comments/Ask records, not this convenience state for a future Send.
  const defaultsReady = registry === undefined || states !== undefined;
  if (
    agents &&
    defaultsReady &&
    (!recipientState.initialized ||
      (!recipientState.manual &&
        recipientState.defaults !== defaultKey &&
        !hasDraft &&
        !busy.current))
  ) {
    const defaults: AgentDestination[] = [];
    for (const question of scopeMembers) {
      const entry = registry?.find((entry) => entry.id === question.id);
      const target = entry?.agent ?? owner;
      const matches = agents.filter((agent) =>
        registry === undefined
          ? agent.agentName === question.agent
          : // The page's owner is only a default, and the person is never a default.
            target !== undefined && agent.agent === target.id && (!!entry?.agent || !agent.person),
      );
      if (matches.length !== 1) continue;
      const agent = matches[0];
      if (!defaults.some((other) => recipientId(other) === recipientId(agent)))
        defaults.push(agent);
      if (defaults.length === MESSAGE_RECIPIENT_LIMIT) break;
    }
    setRecipientState({ recipients: defaults, initialized: true, defaults: defaultKey });
  }
  const resolvingDefaults =
    !!ask && (!defaultsReady || (!recipientState.initialized && directory.state === 'loading'));
  // A recorded answer is released once its verified comment is in the discussion. The comment can
  // arrive before `pending` is set (the Ask is still being prepared when the record lands), so
  // the check follows the drafts as well as the discussion.
  useEffect(() => {
    setDrafts((previous) => {
      const verified = members.filter((question) => {
        const context = previous[question.id]?.pending;
        return (
          context &&
          associated(question.id).some((thread) =>
            thread.comments.some(
              (comment) =>
                !comment.deleted &&
                comment.deviceAuthor === true &&
                comment.ref.writer === context.message.writer &&
                comment.ref.id === context.message.id,
            ),
          )
        );
      });
      if (!verified.length) return previous;
      const next = { ...previous };
      for (const question of verified) next[question.id] = emptyDraft();
      return next;
    });
  }, [members, associated, drafts, setDrafts]);
  const edit = recipientEdit(recipients);
  const decision = messageRecipient({
    writable: !readOnly && !blocked && !!discussion,
    edit,
    destinations: agents,
  });
  const audience = recipients.map((agent) => `@${agent.agentName}`).join(', ');
  const rows = members.map((question) => {
    const draft = drafts[question.id] ?? emptyDraft();
    const threads = associated(question.id);
    const thread = canonicalQuestionThread(question, threads);
    const answer = currentAnswer(question, thread?.comments ?? []);
    const body = answerComment(
      question,
      draft.choices,
      draft.value,
      draft.other,
      title,
      edit.value,
    );
    // A file still being read or uploading holds back this answer alone.
    const eligible =
      !!body &&
      (!answer || draft.changing || draft.failed) &&
      !draft.pending &&
      !answerFiles.underWay(question.id);
    // From Send until the verified record arrives, the answer being sent stands on its line and
    // the card is folded: the page moves once, at Send, and the record and the Ask move nothing.
    // Display only: nothing here is a record, and a failure drops it, re-opening the card.
    const echo =
      !readOnly && (sending.includes(question.id) || !!draft.pending) && body !== undefined
        ? answerOf(question, body)
        : undefined;
    // The echo is an answer only once the discussion holds it; until then it is not sent (#8921).
    const unstored = echo !== undefined && (!answer || answerOf(question, answer.body) !== echo);
    // Stored is not told: its agents are asked after it (#9353).
    const open =
      answer &&
      !readOnly &&
      states?.find((state) => state.id === question.id)?.state !== 'handled' &&
      isOwnDiscussionWriter(answer.ref.writer, discussion?.deviceId)
        ? openHandovers(answer, notes.get(question.id), asks)
        : [];
    const reported = failed.some((failure) =>
      askedMessageIds(failure.input).includes(answer?.messageId ?? ''),
    );
    const lost = !!answer && !sending.includes(question.id) && ended.has(answer.messageId);
    const undelivered = !unstored && (reported || (lost && open.length > 0));
    const unsent = unstored || (!undelivered && open.length > 0);
    return {
      question,
      draft,
      threads,
      thread,
      answer,
      body,
      eligible,
      echo,
      /** On its way: not stored yet, or its agents are not asked yet. */
      unsent,
      /** Stored, and an agent that it names was not told or may not have been. */
      undelivered:
        undelivered && !reported && open.every(({ state }) => state === 'unconfirmed')
          ? ('unconfirmed' as const)
          : undelivered,
      open: lost ? open : [],
    };
  });
  // What an earlier page, or another tab, left on this device about the answers on show.
  const notedKey = JSON.stringify(
    rows.flatMap(({ question, answer }) =>
      answer && !readOnly && isOwnDiscussionWriter(answer.ref.writer, device)
        ? [[noteOf(question.id), question.id, answer.messageId]]
        : [],
    ),
  );
  useEffect(() => {
    let current = true;
    for (const [key, question] of JSON.parse(notedKey) as string[][])
      void readNote(key).then((note) => {
        // A Send of this page holds the newer note already.
        if (current && note && !busy.current)
          setNotes((previous) => new Map(previous).set(question, note));
      });
    return () => {
      current = false;
    };
  }, [notedKey]);
  const waiting = rows.filter(
    (row) => row.unsent && row.answer && !ended.has(row.answer.messageId),
  );
  const waitingKey = JSON.stringify(
    waiting.map(({ question, answer }) => [question.id, answer!.messageId]),
  );
  useEffect(() => {
    const answers = JSON.parse(waitingKey) as [question: string, message: string][];
    if (!answers.length || device === undefined) return;
    const stop = new AbortController();
    answerSendsEnded(
      device,
      answers.map(([question]) => question),
      stop.signal,
    ).then(
      () => {
        if (!stop.signal.aborted)
          setEnded((previous) => new Set([...previous, ...answers.map(([, message]) => message)]));
      },
      () => {},
    );
    return () => stop.abort();
  }, [waitingKey, device]);
  // A write whose confirmation was lost can still arrive: its answer needs no copy any more.
  useEffect(() => {
    for (const { question, answer } of rows)
      if (answer) copies.arrived(copyStore.current, question.id, answer.body);
  });
  const pending = rows.filter(
    (row) => row.eligible && scopeMembers.some((question) => question.id === row.question.id),
  );
  const sendingCount = sending.length || pending.length;
  const sendLabel =
    scopeMembers.length === 1
      ? 'Send answer'
      : sendingCount === 0
        ? 'Send answers'
        : `Send ${sendingCount} ${sendingCount === 1 ? 'answer' : 'answers'}`;
  const disabled = blocked || readOnly || !!sending.length || !discussion;
  const sendable =
    !disabled && !resolvingDefaults && decision.allowed && pending.length > 0 && attached;
  // A new connection reads its agents first. Retry pressed in that moment is kept and goes out once
  // they are here; the card is busy until then (#9798).
  const agentsComing =
    blocked || resolvingDefaults || (recipients.length > 0 && directory.state === 'loading');
  const [retryPressed, setRetryPressed] = useState<SendHooks>();
  const retrying = !!retryPressed && agentsComing;
  function retrySend(ui: SendHooks = {}) {
    if (sendable) void send(ui);
    else if (agentsComing) setRetryPressed(ui);
  }
  useEffect(() => {
    if (!retryPressed) return;
    if (agentsComing) {
      // Then the failed row stands again, with its Retry.
      const timer = setTimeout(() => setRetryPressed(undefined), RETRY_WAIT_MS);
      return () => clearTimeout(timer);
    }
    setRetryPressed(undefined);
    if (sendable) void send(retryPressed);
  }, [retryPressed, agentsComing]); // eslint-disable-line react-hooks/exhaustive-deps
  // The page has the failed answers after all: only their confirmation was lost. The same send goes on
  // from there, once: it stores nothing again, and its agents are asked. A draft beside them that
  // nobody has sent holds it back, and Retry stays (#9800).
  const wentOn = useRef(new Set<string>());
  useEffect(() => {
    if (!sendable || busy.current) return;
    const found = pending.map(({ question, draft, body }) =>
      draft.failed ? copies.unconfirmed(question.id, body) : undefined,
    );
    if (found.some((id) => id === undefined || wentOn.current.has(id))) return;
    for (const id of found) wentOn.current.add(id!);
    void send();
  });
  async function send(ui: SendHooks = {}) {
    if (busy.current || !sendable) return;
    const answers: BatchAnswer[] = [];
    for (const row of pending) {
      const selector = selectors.get(row.question.id);
      if (!selector) return;
      answers.push({
        question: structuredClone(row.question),
        body: row.body!,
        selector: structuredClone(selector),
        ...(row.thread ? { thread: structuredClone(row.thread) } : {}),
        files: filesOf(row.question.id),
      });
    }
    ui.before?.();
    busy.current = true;
    for (const { files, body } of answers) files?.saying(body);
    const release = holdAnswerSend(
      discussion!.deviceId,
      answers.map((answer) => answer.question.id),
    );
    setSending(answers.map((answer) => answer.question.id));
    setError(undefined);
    try {
      await copies.keep(
        copyStore.current,
        answers.map(({ question, body, thread, selector }) => {
          const files = filesOf(question.id)?.getSnapshot();
          return {
            question: question.id,
            body,
            destination: thread?.ref ?? selector,
            ...(files?.chips.length && { message: files.messageId }),
          };
        }),
        !!ask && decision.agents.length > 0,
      );
      const agents = (ask ? decision.agents : []).map(({ machine, agent, agentName }) => ({
        machine,
        agent,
        agentName,
      }));
      await Promise.all(
        answers.map(({ question, body }) => keepNote(question.id, { body, agents })),
      );
      const result = await sendAnswers(
        { discussion: discussion!, ask },
        {
          group: structuredClone(group),
          answers: answers.map((answer) => ({
            ...answer,
            message: copies.message(answer.question.id),
          })),
          recipients: structuredClone(decision.agents),
          title,
          url: askMountUrl(),
        },
        asks,
      );
      if ('refused' in result) {
        setError('These answers are too long to send together. Send fewer answers.');
        return;
      }
      if (result.answers.some((outcome) => outcome.staleForm)) setError(text.questionFormChanged);
      setDrafts((previous) => {
        const next = { ...previous };
        for (const outcome of result.answers)
          next[outcome.question] = {
            ...(previous[outcome.question] ?? emptyDraft()),
            pending: outcome.state === 'recorded' ? outcome.context : undefined,
            failed: outcome.state === 'failed' && !outcome.staleForm,
            ...(outcome.state === 'failed' ? { changing: true } : {}),
          };
        return next;
      });
      setFailures((previous) => [...previous, ...result.failures]);
      const recorded = result.answers.filter((outcome) => outcome.state === 'recorded');
      // An answer that was not confirmed can still arrive, and no agent was asked about it.
      for (const { question } of recorded)
        void keepNote(question, {
          body: answers.find((answer) => answer.question.id === question)!.body,
          agents: agents.filter((agent) =>
            [
              ...result.failures.map(({ recipient }) => recipient),
              ...(result.unconfirmed ?? []),
            ].some((recipient) => recipientId(recipient) === recipientId(agent)),
          ),
        });
      for (const outcome of recorded) copies.confirmed(copyStore.current, outcome.question);
      if (recorded.length)
        onRecorded?.(
          recorded.map((outcome) => outcome.question),
          recorded.map((outcome) => outcome.context!),
        );
      if (recorded.length) ui.recorded?.(recorded.map((outcome) => outcome.question));
      ui.done?.();
    } catch {
      setError('Could not confirm these answers. Your drafts are kept.');
    } finally {
      busy.current = false;
      release();
      copies.ended(copyStore.current);
      setSending([]);
    }
  }
  /** Reload derives the same batch from admitted records and verified own answer comments. */
  function retryInput(record: PageAsk): AskAgainInput | undefined {
    if (!record.messageIds || record.messageIds.length < 2) return;
    const answers = rows.flatMap(({ question, threads }) =>
      threads.flatMap((thread) =>
        thread.comments
          .filter(
            (comment) =>
              !comment.deleted &&
              comment.deviceAuthor === true &&
              comment.ref.writer === record.writer &&
              record.messageIds!.includes(comment.messageId) &&
              (comment.questionId === question.id ||
                (comment.questionId === undefined &&
                  answerOf(question, comment.body) !== undefined)),
          )
          .map((comment) => storedAnswer(question.id, thread, comment)),
      ),
    );
    if (answers.length !== record.messageIds.length) return;
    const canonical = answers.find((answer) => answer.thread.threadId === record.thread);
    if (
      !canonical ||
      canonical !== answers[0] ||
      !sameMessageIds(record.messageIds, answers.map((answer) => answer.context.message.id).sort())
    )
      return;
    return askInput(answers);
  }
  /** The Ask of stored answers, in tab order: one as its comment, more as one batch. */
  function askInput(answers: readonly ReturnType<typeof storedAnswer>[]): AskAgainInput {
    const [{ thread, comment, context }] = answers;
    return {
      context:
        answers.length > 1
          ? context
          : {
              ...context,
              conversation: captureConversation(
                { ...thread, comments: thread.comments.slice(0, thread.comments.indexOf(comment)) },
                asks,
              ),
            },
      quote: anchorQuote(thread.anchor)?.exact ?? '',
      comment: comment.body,
      title,
      url: askMountUrl(),
      ...(answers.length > 1 && {
        batch: {
          group: group.id,
          answers: answers.map(({ question, context }) => ({ question, context })),
        },
      }),
    };
  }
  // What an earlier page left open is one notice for each agent, beside this page's own failures.
  const left = (state: Handover) => {
    const found = new Map<
      string,
      {
        agent: HandoverNote['agents'][number];
        record?: PageAsk;
        answers: ReturnType<typeof storedAnswer>[];
      }
    >();
    for (const { question, thread, answer, open } of rows) {
      if (!scopeMembers.some((member) => member.id === question.id)) continue;
      for (const { agent, record } of open.filter((item) => item.state === state)) {
        if (
          failed.some(
            (failure) =>
              recipientId(failure.recipient) === recipientId(agent) &&
              askedMessageIds(failure.input).includes(answer!.messageId),
          )
        )
          continue;
        const key = record?.operationId ?? recipientId(agent);
        const entry = found.get(key) ?? { agent, record, answers: [] };
        entry.answers.push(storedAnswer(question.id, thread!, answer!));
        found.set(key, entry);
      }
    }
    return [...found.values()].map(({ agent, record, answers }): MessageSendFailure => ({
      agent: agent.agentName,
      message: answers[0].context.message.id,
      uncertain: state === 'unconfirmed',
      stage: state === 'missing' ? 'prepare' : undefined,
      recipient: { machine: agent.machine, agent: agent.agent },
      input: askInput(answers),
      record,
    }));
  };
  const undelivered = [...failed, ...left('missing'), ...left('unconfirmed')];
  return {
    drafts,
    setDrafts,
    filesOf,
    answerFiles,
    scopeMembers,
    recipients,
    setRecipientState,
    error,
    undelivered,
    settleFailure,
    retryFailure,
    sending,
    directory,
    retryDirectory: retry,
    agents,
    resolvingDefaults,
    edit,
    decision,
    audience,
    rows,
    pending,
    sendLabel,
    disabled,
    send,
    retrySend,
    retrying,
    retryInput,
  };
}
