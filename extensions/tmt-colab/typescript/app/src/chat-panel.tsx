import { ThreadSendFailureProvider } from './comment-send-failures.js';
import { ThreadSendFailureContext } from './comment-send.js';
import type { ComposerConnectionPresentation } from './router.js';
import { ConversationPresentation } from './components/conversation-presentation.js';
import { Fragment, useContext, useMemo, useState, type ReactNode } from 'react';
import { ConversationWindow } from './components/conversation-window.js';
import { conversationRecordKey } from './conversation-record-key.js';
import { text } from './strings.js';
import { AnnotationInput, type QuickChatSend } from './annotation-input.js';
import { AskPanel, type AskBinding, type PageAsk } from './ask-panel.js';
import type {
  ComposerActivation,
  ComposerEdit,
  ComposerRecovery,
} from './components/message-composer-edit.js';
import type { CreatorTarget } from './creator-default.js';
import { CommentExchange, MessageEchoTurn, useMessageEcho } from './thread-panel.js';
import {
  ChatReplySlots,
  ChatAgentPlaceholder,
  isChatPending,
  useActivityPresentation,
  agentWorking,
} from './components/agent-activity.js';
import { recipientId } from './message-recipient.js';
import { MessageEchoContext } from './message-echo.js';
import { SendIdentityLine } from './send-identity-line.js';
import {
  isChatThread,
  type CommentView,
  type FromPage,
  type ThreadView,
} from './thread-records.js';
import { conversationAsks, type ThreadBinding } from './thread-store.js';
import { TerminalSendCard, type TerminalSends } from './terminal-send-card.js';

/** All chat history is page-visible; only this device's designated thread receives its next turn. */
/** Chat turns mounted on open, and in each batch as the reader scrolls up. */
export const CHAT_TURN_BATCH = 50;

const EMPTY_SLOTS: ReadonlySet<string> = new Set();
const EMPTY_ASKS: readonly PageAsk[] = [];
const EMPTY_FAILED_MESSAGES: ReadonlySet<string> = new Set();
const dayFormat = new Intl.DateTimeFormat(undefined, {
  month: 'short',
  day: 'numeric',
  year: 'numeric',
});

/** A Chat turn's identity in history order, as its row's React key. */
const turnKey = (comment: CommentView) => `${comment.ref.writer}:${comment.messageId}`;

export function ChatPanel(props: Parameters<typeof ChatContents>[0]) {
  return (
    <ThreadSendFailureProvider>
      <ChatContents {...props} />
    </ThreadSendFailureProvider>
  );
}

function ChatContents({
  threads,
  asks,
  binding,
  discussion,
  title,
  creationRecipient,
  blocked,
  recoveryRequired = false,
  connectionPresentation,
  archived = false,
  observationUnavailable,
  composerKey,
  initialEdit,
  activation,
  quickChatSend,
  onDraft,
  onBusy,
  onUnsent,
  unsaved = false,
  recovery,
  recovered,
  terminalSends,
  close,
  escape = close,
  fromPage,
  teamNotice,
  saidOn,
}: {
  /** A Work page's Chat opened on a page under it: the page each turn is said on (#7314). */
  fromPage?: FromPage;
  /** Whose Chat this is when it is a Work page's, or why it stayed on this page (#7314). */
  teamNotice?: ReactNode;
  /** "Said on ‹page›" for a turn said on a page under the Work page; nothing otherwise. */
  saidOn?(comment: CommentView): ReactNode;
  threads: readonly ThreadView[];
  asks: readonly PageAsk[];
  binding?: AskBinding;
  discussion?: ThreadBinding;
  title: string;
  creationRecipient?: CreatorTarget;
  blocked: boolean;
  recoveryRequired?: boolean;
  connectionPresentation?: ComposerConnectionPresentation;
  archived?: boolean;
  observationUnavailable?: boolean;
  /** Changes when the composer should remount for newly loaded drafts without remounting history. */
  composerKey?: string;
  /** A draft kept for this composer; read once when it mounts. */
  initialEdit?: ComposerEdit;
  activation?: ComposerActivation;
  quickChatSend?: QuickChatSend;
  onDraft?(edit: ComposerEdit): void;
  onBusy?(busy: boolean): void;
  onUnsent?(unsent: boolean): void;
  /** Device storage failed, so the draft lives in this tab only. */
  unsaved?: boolean;
  recovery?: ReactNode;
  recovered?: ComposerRecovery;
  /** The owner's waiting terminal lines (#7184); absent for every other session. */
  terminalSends?: TerminalSends;
  close(): void;
  escape?(): void;
}) {
  const chats = useMemo(() => threads.filter(isChatThread), [threads]);
  const own = chats.find((thread) => thread.ref.writer === discussion?.deviceId);
  const legacy = useMemo(() => asks.filter((ask) => !ask.thread), [asks]);
  const [echoes, echoHost, held] = useMessageEcho(own?.comments ?? [], asks);
  const presentation = useActivityPresentation();
  const messageStates = presentation.messages;
  const visibleEchoes = useMemo(() => echoes.filter((echo) => !echo.awaitingRetention), [echoes]);
  // Each thread's Asks, matched once per change rather than once per turn drawn (#7489).
  const threadAsks = useMemo(
    () => new Map(chats.map((thread) => [thread, conversationAsks(thread, asks, true)] as const)),
    [chats, asks],
  );
  // Index each thread's Asks by message ID once so per-turn lookup is O(1) (#8489).
  const asksByMessage = useMemo(() => {
    const byThread = new Map<ThreadView, Map<string, PageAsk[]>>();
    for (const [thread, records] of threadAsks) {
      if (!records.length) continue;
      const byMessage = new Map<string, PageAsk[]>();
      for (const record of records) {
        for (const id of record.messageIds ?? []) {
          const list = byMessage.get(id);
          if (list) list.push(record);
          else byMessage.set(id, [record]);
        }
      }
      byThread.set(thread, byMessage);
    }
    return byThread;
  }, [threadAsks]);
  const sendFailureOwner = useContext(ThreadSendFailureContext);
  const failedMessages = useMemo(() => {
    const entries = sendFailureOwner?.entries;
    if (!entries?.length) return EMPTY_FAILED_MESSAGES;
    return new Set(
      entries.map(({ input }) => `${input.context.message.writer}:${input.context.message.id}`),
    );
  }, [sendFailureOwner?.entries]);
  const chatRecords = useMemo(
    () => [...chats.flatMap((thread) => threadAsks.get(thread)!), ...legacy],
    [chats, threadAsks, legacy],
  );
  // A line an agent asked to type shows once, in the Chat with that agent on this page.
  const senderSends = useMemo(() => {
    const agents = new Set(chatRecords.map((record) => record.agent));
    return (terminalSends?.sends ?? []).filter((send) => agents.has(send.senderId));
  }, [chatRecords, terminalSends]);
  type Placeholder = {
    name: string;
    at: number;
    state: 'dispatching' | 'held' | 'accepted';
    record?: PageAsk;
  };
  const placeholders = new Map<string, Placeholder>();
  function showPlaceholder(id: string, placeholder: Placeholder) {
    const current = placeholders.get(id);
    if (!current || placeholder.at >= current.at) placeholders.set(id, placeholder);
  }
  for (const record of chatRecords) {
    if (!isChatPending(record, messageStates?.[record.operationId])) continue;
    const state =
      record.state === 'held' || record.state === 'dispatching' ? record.state : 'accepted';
    showPlaceholder(recipientId(record), {
      name: record.agentName,
      at: record.issuedAt,
      state,
      record,
    });
  }
  for (const echo of echoes) {
    if (echo.failure) continue;
    const message = echo.message;
    for (const recipient of echo.recipients) {
      const key = recipientId(recipient);
      const delivery = echo.deliveries.find((value) => recipientId(value.recipient) === key);
      // An intent without a state can appear between adoption and dispatch. A live echo still
      // owns Sending then. Once a state is admitted it owns presentation, including a reply
      // that beats the send response.
      if (
        message &&
        chatRecords.some(
          (record) =>
            record.writer === message.writer &&
            (!record.intentOnly || !echo.sending) &&
            (record.operationId === delivery?.operationId ||
              (recipientId(record) === key && record.messageIds?.includes(message.id))),
        )
      )
        continue;
      const state = delivery?.state ?? (echo.sending ? 'dispatching' : undefined);
      if (state !== 'dispatching' && state !== 'held' && state !== 'accepted') continue;
      showPlaceholder(key, { name: recipient.agentName, at: echo.at, state });
    }
  }
  // Keep transient approval/dispatch notices at the tail. Only an observed
  // working operation draws dots in the slot its own reply will replace.
  // Stabilize the set identity by content so loading older batches never notifies ChatReplySlots
  // consumers across already-mounted turns (#8489).
  const workingKey = [...placeholders.values()]
    .flatMap(({ record }) =>
      record && agentWorking(presentation, record) !== undefined
        ? [conversationRecordKey('reply', record.writer, record.operationId)]
        : [],
    )
    .join('\n');
  const slots = useMemo(
    () => (workingKey ? new Set(workingKey.split('\n')) : EMPTY_SLOTS),
    [workingKey],
  );
  // A stable binding can advance disclosure: attachment readers must dispose and reread then.
  const attachmentScope = discussion?.attachments?.scope?.();
  const today = new Date().toDateString();
  // Opening mounts the newest turns; older ones mount in batches as the reader scrolls up, and stay
  // (gui-smooth). Every turn's ID still counts, so a batch is never taken for new messages.
  const turns = useMemo(
    () => chats.flatMap((thread) => thread.comments.filter((c) => !held(c)).map(turnKey)),
    [chats, held],
  );
  // The window's top is a turn, not a count from the end: arrivals add below it, so a drawn turn is
  // never unmounted while the Chat is open (#7489). It is set when the Chat first has turns, and only
  // a scroll to the top moves it; a top that leaves the list falls back to the newest batch.
  const [top, setTop] = useState<string>();
  const at = top === undefined ? -1 : turns.indexOf(top);
  const newest = Math.max(0, turns.length - CHAT_TURN_BATCH);
  if (at < 0 && turns.length > 0 && top !== turns[newest]) setTop(turns[newest]);
  const unmounted = at < 0 ? newest : at;
  // Cache each turn's element across `unmounted` changes so loading an older batch creates elements
  // only for the newly revealed turns and React bails out on every already-mounted turn (#8489).
  const exchangeFor = useMemo(() => {
    // Descendant attachment readers consult the binding themselves; invalidate their cached JSX.
    void attachmentScope;
    const cache = new Map<CommentView, ReactNode>();
    return (thread: ThreadView, comment: CommentView) => {
      let element = cache.get(comment);
      if (element === undefined) {
        element = (
          <CommentExchange
            readOnly={archived}
            key={turnKey(comment)}
            comment={comment}
            thread={thread}
            binding={discussion}
            ask={binding}
            asks={asks}
            commentAsks={asksByMessage.get(thread)?.get(comment.messageId) ?? EMPTY_ASKS}
            hasSendFailures={failedMessages.has(turnKey(comment))}
            blocked={blocked || archived}
            allowEdit={false}
            title={title}
          />
        );
        cache.set(comment, element);
      }
      return element;
    };
  }, [
    archived,
    discussion,
    binding,
    asks,
    asksByMessage,
    failedMessages,
    blocked,
    title,
    attachmentScope,
  ]);
  const messageIds = useMemo(
    () => [
      ...visibleEchoes.map((echo) => `echo:${echo.local}`),
      ...chats.flatMap((thread) => [
        ...thread.comments
          .filter((comment) => !held(comment))
          .map((comment) =>
            conversationRecordKey('comment', comment.ref.writer, comment.messageId),
          ),
        ...threadAsks
          .get(thread)!
          .filter((record) => record.reply !== undefined)
          .map((record) => conversationRecordKey('reply', record.writer, record.operationId)),
      ]),
      ...legacy.flatMap((record) => [
        conversationRecordKey('ask', record.writer, record.operationId),
        ...(record.reply !== undefined
          ? [conversationRecordKey('reply', record.writer, record.operationId)]
          : []),
      ]),
    ],
    [visibleEchoes, chats, held, threadAsks, legacy],
  );
  const { history, legacyDays } = useMemo(() => {
    // Called where the verified record will render, so it takes the same day heading.
    const echoTurn = () =>
      visibleEchoes.map((echo) => (
        <Fragment key={echo.local}>
          {dayHeading(echo.at)}
          <MessageEchoTurn echo={echo} writer={discussion?.deviceId} />
        </Fragment>
      ));
    let previousDay: string | undefined;
    const dayHeading = (at: string | number) => {
      const date = new Date(Number(at));
      const day = date.toDateString();
      if (day === previousDay) return null;
      previousDay = day;
      return (
        <p className="chat-day">
          <time dateTime={date.toISOString()}>
            {day === today ? text.chatToday : dayFormat.format(date)}
          </time>
        </p>
      );
    };
    // The oldest `unmounted` turns, in history order, are not drawn yet.
    let skip = unmounted;
    const history = chats.map((thread) => {
      const comments = thread.comments.filter((comment) => !held(comment));
      const drawn = comments.slice(Math.min(skip, comments.length));
      skip = Math.max(0, skip - comments.length);
      return (
        <section
          key={
            thread === own
              ? `own:${discussion?.deviceId}`
              : `${thread.ref.writer}:${thread.threadId}`
          }
          data-testid="chat-thread"
          data-thread-id={thread.threadId}
          data-writer={thread.ref.writer}
        >
          {drawn.map((comment) => (
            <Fragment key={turnKey(comment)}>
              {dayHeading(comment.at)}
              {saidOn?.(comment)}
              {exchangeFor(thread, comment)}
            </Fragment>
          ))}
          {thread === own && echoTurn()}
        </section>
      );
    });
    if (!own && visibleEchoes.length > 0)
      history.push(
        <section key={`own:${discussion?.deviceId}`} data-testid="chat-thread">
          {echoTurn()}
        </section>,
      );
    const legacyDays = legacy.map((record) => dayHeading(record.issuedAt));
    return { history, legacyDays };
  }, [chats, own, legacy, visibleEchoes, held, discussion, exchangeFor, today, saidOn, unmounted]);
  const earlier = useMemo(
    () => (unmounted ? () => setTop(turns[Math.max(0, unmounted - CHAT_TURN_BATCH)]) : undefined),
    [unmounted, turns],
  );
  return (
    <ConversationPresentation value="chat">
      <ConversationWindow
        notificationDestination="Chat"
        waitForFonts
        className="chat-panel"
        data-testid="chat-panel"
        aria-label="Page chat"
        historyLabel="Chat"
        messageIds={messageIds}
        typing={slots}
        ownWriter={discussion?.deviceId}
        earlier={earlier}
        historyClassName="chat-messages"
        notice={
          <>
            {teamNotice}
            {recovery}
            {observationUnavailable && (
              <p role="status" className="annotation-hint">
                {text.askObservationUnavailable}
              </p>
            )}
            {unsaved && (
              <p role="status" className="annotation-hint">
                {text.draftsNotSaved}
              </p>
            )}
          </>
        }
        composer={
          <MessageEchoContext value={echoHost}>
            <AnnotationInput
              key={composerKey}
              connectionPresentation={connectionPresentation}
              archived={archived}
              onBusy={onBusy}
              onUnsent={onUnsent}
              binding={binding}
              discussion={discussion}
              anchor={null}
              fromPage={fromPage}
              thread={own}
              asks={asks}
              title={title}
              creationRecipient={creationRecipient}
              initialEdit={initialEdit}
              activation={activation}
              quickChatSend={quickChatSend}
              recovery={recovered}
              onDraft={(_value, edit) => onDraft?.(edit)}
              blocked={blocked || !!own?.deleted}
              recoveryRequired={recoveryRequired && !own?.deleted}
              cancel={escape}
              committed={() => {}}
            />
            {binding?.identity && <SendIdentityLine notice={binding.identity} />}
          </MessageEchoContext>
        }
      >
        {!chats.length &&
          !legacy.length &&
          !visibleEchoes.length &&
          !placeholders.size &&
          !recovery && (
            <div className="chat-empty">
              <span aria-hidden="true">○</span>
              <h3>{text.chatEmpty}</h3>
              {!archived && !blocked && !!discussion && !recoveryRequired && (
                <p>{text.chatEmptyHint}</p>
              )}
            </div>
          )}
        {(history.length > 0 || legacy.length > 0) && (
          <ChatReplySlots value={slots}>
            <div className="ask-panel" data-testid="ask-panel">
              {history}
              {legacy.length > 0 && (
                <AskPanel
                  readOnly={archived}
                  dayHeadings={legacyDays}
                  records={legacy}
                  binding={binding}
                  blocked={blocked}
                  inline
                />
              )}
            </div>
          </ChatReplySlots>
        )}
        {senderSends.map((send) => (
          <TerminalSendCard
            key={send.sendId}
            send={send}
            answer={terminalSends!.answer}
            now={terminalSends!.now}
          />
        ))}
        <div className="chat-agent-tail">
          {[...placeholders.entries()]
            .filter(
              ([, { record }]) =>
                !record ||
                !slots.has(conversationRecordKey('reply', record.writer, record.operationId)),
            )
            .sort(([, left], [, right]) => left.at - right.at)
            .map(([key, placeholder]) => (
              <ChatAgentPlaceholder key={key} recipient={key} {...placeholder} />
            ))}
        </div>
      </ConversationWindow>
    </ConversationPresentation>
  );
}
