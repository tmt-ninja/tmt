import { ThreadSendFailureProvider, type SendFailureStore } from './comment-send-failures.js';
import type { ComposerConnectionPresentation } from './page-notices.js';
import { ConversationPresentation } from './components/conversation-presentation.js';
import { Fragment, useCallback, useContext, useMemo, useState, type ReactNode } from 'react';
import { ConversationWindow } from './components/conversation-window.js';
import { conversationRecordKey } from './conversation-record-key.js';
import { text } from './strings.js';
import { AnnotationInput, type QuickChatSend } from './annotation-input.js';
import { AgentsOffered } from './agent-directory.js';
import { AskPanel, type AskBinding, type PageAsk } from './ask-panel.js';
import type {
  ComposerActivation,
  ComposerEdit,
  ComposerRecovery,
} from './components/message-composer-edit.js';
import type { RegisteredAgent } from './question-registry.js';
import { ChatSendFailures, useMessageSendFailures } from './comment-send-failures.js';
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
  sentAt,
  type CommentView,
  type FromPage,
  type ThreadView,
} from './thread-records.js';
import { conversationAsks, type ThreadBinding } from './thread-store.js';
import { TerminalSendCard, type TerminalSends } from './terminal-send-card.js';

/** All chat history is page-visible; only this device's designated thread receives its next turn. */
/** Chat turns mounted on open, and in each batch as the reader scrolls up. */
export const CHAT_TURN_BATCH = 50;

/** A Chat turn's identity in history order, as its row's React key. */
const turnKey = (comment: CommentView) => `${comment.ref.writer}:${comment.messageId}`;

/** Every device's turns as one conversation, by their time (#9369). A device's own turns keep their
 * order whatever its clock says, and turns of one moment stay in the order of their threads. */
export function chatRows(chats: readonly ThreadView[]) {
  return chats
    .flatMap((thread) => {
      let at = 0;
      return thread.comments.map((comment) => ({
        thread,
        comment,
        at: (at = Math.max(at, sentAt(comment))),
      }));
    })
    .sort((left, right) => left.at - right.at);
}

/** Chat that comes with a page leaves the focus where the reader is, as on the tab just chosen
 * (#8815). Chat the reader opens already has the focus in its panel. */
const chatMayFocus = () => {
  const held = document.activeElement;
  return !held || held === document.body || !!held.closest('.tmt-side-panel');
};
export function ChatPanel({
  failures,
  ...props
}: Parameters<typeof ChatContents>[0] & {
  /** The failed deliveries of the page this Chat belongs to; without it they end with the panel. */
  failures?: SendFailureStore;
}) {
  return (
    <ThreadSendFailureProvider store={failures}>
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
  owner,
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
  owner?: RegisteredAgent;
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
  const agentsOffered = useContext(AgentsOffered);
  const chats = useMemo(() => threads.filter(isChatThread), [threads]);
  const own = chats.find((thread) => thread.ref.writer === discussion?.deviceId);
  const legacy = useMemo(() => asks.filter((ask) => !ask.thread), [asks]);
  const [echoes, echoHost, held] = useMessageEcho(own?.comments ?? [], asks);
  const failuresOf = useMessageSendFailures();
  const presentation = useActivityPresentation();
  const messageStates = presentation.messages;
  const visibleEchoes = useMemo(() => echoes.filter((echo) => !echo.awaitingRetention), [echoes]);
  // Each thread's Asks, matched once per change rather than once per turn drawn (#7489).
  const threadAsks = useMemo(
    () => new Map(chats.map((thread) => [thread, conversationAsks(thread, asks, true)] as const)),
    [chats, asks],
  );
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
    const failed = new Set(
      message && failuresOf(message).map((failure) => recipientId(failure.recipient)),
    );
    for (const recipient of echo.recipients) {
      const key = recipientId(recipient);
      // Its failure is on the message already, while the others are still asked.
      if (failed.has(key)) continue;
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
  const working = [...placeholders.values()].flatMap(({ record }) =>
    record && agentWorking(presentation, record) !== undefined
      ? [conversationRecordKey('reply', record.writer, record.operationId)]
      : [],
  );
  // The slots are a context every mounted turn reads: a new set on each render would redraw them all.
  const workingKey = working.join('\n');
  const slots = useMemo(() => new Set(workingKey ? workingKey.split('\n') : []), [workingKey]);
  // A stable binding can advance disclosure: attachment readers must dispose and reread then.
  const attachmentScope = discussion?.attachments?.scope?.();
  const today = new Date().toDateString();
  // Opening mounts the newest turns; older ones mount in batches as the reader scrolls up, and stay
  // (gui-smooth). Every turn's ID still counts, so a batch is never taken for new messages.
  const rows = useMemo(
    () => chatRows(chats).filter(({ comment }) => !held(comment)),
    [chats, held],
  );
  const turns = useMemo(() => rows.map(({ comment }) => turnKey(comment)), [rows]);
  // The window's top is a turn, not a count from the end: arrivals add below it, so a drawn turn is
  // never unmounted while the Chat is open (#7489). It is set when the Chat first has turns, and only
  // a scroll to the top moves it; a top that leaves the list falls back to the newest batch.
  const [top, setTop] = useState<string>();
  const at = top === undefined ? -1 : turns.indexOf(top);
  const newest = Math.max(0, turns.length - CHAT_TURN_BATCH);
  if (at < 0 && turns.length > 0 && top !== turns[newest]) setTop(turns[newest]);
  const unmounted = at < 0 ? newest : at;
  // Changes only when a batch mounts, so the window's top-edge observer is made anew only then.
  const earlier = useCallback(
    () => setTop(turns[Math.max(0, unmounted - CHAT_TURN_BATCH)]),
    [turns, unmounted],
  );
  // A turn's element outlives echo and delivery updates, and the mounting of older batches: React
  // keeps an identical element as it is, so a send redraws its own row and not every turn above it
  // (#7489), and a batch draws only its own turns (#8489). Each is made the first time it is drawn.
  const exchange = useMemo(() => {
    // Descendant attachment readers consult the binding themselves; invalidate their cached JSX.
    void attachmentScope;
    // By thread, then turn: a turn's element reads its thread (revision, retry context).
    const made = new WeakMap<ThreadView, WeakMap<CommentView, ReactNode>>();
    return (thread: ThreadView, comment: CommentView) => {
      let drawn = made.get(thread);
      if (!drawn) made.set(thread, (drawn = new WeakMap()));
      let element = drawn.get(comment);
      if (element === undefined)
        drawn.set(
          comment,
          (element = (
            <CommentExchange
              readOnly={archived}
              key={turnKey(comment)}
              comment={comment}
              thread={thread}
              binding={discussion}
              ask={binding}
              asks={asks}
              threadAsks={threadAsks.get(thread)}
              blocked={blocked || archived}
              allowEdit={false}
              title={title}
            />
          )),
        );
      return element;
    };
  }, [discussion, binding, asks, threadAsks, blocked, archived, title, attachmentScope]);
  // Every record's ID, mounted or not: a batch of older turns is never taken for new messages.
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
          <MessageEchoTurn
            echo={echo}
            writer={discussion?.deviceId}
            failures={
              echo.message && (
                <ChatSendFailures
                  message={echo.message}
                  binding={binding}
                  blocked={blocked || archived}
                />
              )
            }
          />
        </Fragment>
      ));
    let previousDay: string | undefined;
    const dayHeading = (at: string | number) => {
      // A message may carry another device's clock; its day is never one that has not come yet.
      const [sent, now] = [new Date(Number(at)), new Date()];
      const date = sent > now ? now : sent;
      const day = date.toDateString();
      if (day === previousDay) return null;
      previousDay = day;
      return (
        <p className="chat-day">
          <time dateTime={date.toISOString()}>
            {day === today
              ? text.chatToday
              : date.toLocaleDateString(undefined, {
                  month: 'short',
                  day: 'numeric',
                  year: 'numeric',
                })}
          </time>
        </p>
      );
    };
    // The oldest `unmounted` turns, in history order, are not drawn yet. One flat list: a turn that
    // comes in between two others moves neither into another parent, which would draw it anew.
    const history = (rows.length > 0 || visibleEchoes.length > 0) && (
      <section data-testid="chat-history">
        {rows.slice(unmounted).map(({ thread, comment }) => (
          <Fragment key={turnKey(comment)}>
            {dayHeading(sentAt(comment))}
            {saidOn?.(comment)}
            {exchange(thread, comment)}
          </Fragment>
        ))}
        {echoTurn()}
      </section>
    );
    const legacyDays = legacy.map((record) => dayHeading(record.issuedAt));
    return { history, legacyDays };
  }, [
    rows,
    legacy,
    visibleEchoes,
    discussion,
    binding,
    blocked,
    archived,
    exchange,
    today,
    saidOn,
    unmounted,
  ]);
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
        earlier={unmounted ? earlier : undefined}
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
              owner={owner}
              initialEdit={initialEdit}
              activation={activation}
              quickChatSend={quickChatSend}
              mayFocus={chatMayFocus}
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
                <p>{agentsOffered ? text.chatEmptyHint : text.chatEmptyHintComment}</p>
              )}
            </div>
          )}
        <ChatReplySlots value={slots}>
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
        </ChatReplySlots>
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
