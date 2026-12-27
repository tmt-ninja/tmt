import { recipientId } from './message-recipient.js';
import {
  ChatAgentPlaceholder,
  ChatReplySlots,
  AgentActivityLine,
  isChatPending,
  useMessageStates,
} from './components/agent-activity.js';
import { ConversationPresentation } from './components/conversation-presentation.js';
import type { AnswerBatchContext, CommentContext } from './thread-store.js';
import { BrowserAction, BrowserIconAction } from '@tmt/browser-ui/react';
import { CircleAlert, Clock, Pause, RotateCw } from 'lucide-react';
import { useContext, useEffect, useRef, useState, type ReactNode } from 'react';
import type { PreviewAttempt } from './ask-preview.js';
import { sameMessageIds, type LedgerState } from './ask-records.js';
import { askedMessageIds } from './answer-batch.js';
import {
  ReadRefusedError,
  REMOTE_REFUSAL_CODES,
  TALK_NOT_ENABLED,
  provablyUnsent,
} from './ask-remote.js';
import { AskAgainAction, type AskAgainInput } from './ask-again.js';
import { ResendButton, resendable } from './ask-resend.js';
import type { RemoteAgent } from './ask-remote.js';
import type { AskDestination } from './ask-intent.js';
import type { AgentDirectoryObservation } from './live-ask.js';
import type { SendIdentityNotice } from './send-identity-notice.js';
import { FAILED_MARK, text } from './strings.js';
import { agentSentence } from './components/agent-chip.js';
import { MarkdownText } from './components/markdown-text.js';
import { ReplyText } from './components/reply-text.js';
import { ConversationTurn } from './components/conversation-turn.js';
import { conversationRecordKey } from './conversation-record-key.js';

/** Capabilities stay in trusted parent chrome. The mounted adapter owns current
 * page/member/grant admission and returns the existing frozen/signing attempt. */
export interface AskBinding {
  /** The binding in force now: a reconnect closes one and puts another in its place. Absent when
   * this one is never replaced. */
  current?(): AskBinding | undefined;
  /** How Remote attributed this page session's first send worth saying; absent when none. */
  identity?: SendIdentityNotice;
  /** Status-only read; never the effect-bearing Ask destination admission path. */
  observeDestinations?(use?: 'presentation'): Promise<AgentDirectoryObservation>;
  destinations(): Promise<(AskDestination & { presence?: RemoteAgent['presence'] })[]>;
  /** Whether the last `destinations()` read still stands; absent counts as fresh (#7087). */
  destinationsFresh?(): boolean;
  /** Called when the agents differ from the last `destinations()` read (#7087). */
  onDestinationsChanged?(listener: () => void): () => void;
  prepare(input: {
    quote: string;
    comment: string;
    title: string;
    url: string;
    destination: AskDestination;
    context?: CommentContext;
    /** Several answer comments of one question group, asked in one Ask (#2875); `context` is the
     * first of them, the batch's canonical thread. */
    batch?: AnswerBatchContext;
    /** Absent for Send; null for a trusted local pre-adoption failure; otherwise
     * the own refused operation. The store rechecks the recipient before adoption. */
    retryOf?: string | null;
  }): Promise<PreviewAttempt>;
  recheck(operationId: string): Promise<void>;
  /** Sends an unconfirmed Ask again under its own operation ID, which the machine takes once. */
  resend(operationId: string): Promise<void>;
  /** Asks Core to type an accepted message now (#4136); the page shows what came of it. */
  sendNow(operationId: string): Promise<void>;
  abandon(operationId: string): Promise<void>;
}
export interface PageAsk {
  thread?: string;
  messageIds?: readonly string[];
  operationId: string;
  writer: string;
  message: string;
  deliveredMessage?: string;
  agent: string;
  agentName: string;
  deviceName: string;
  issuedAt: number;
  machine: string;
  state: LedgerState;
  /** A signed intent exists, but no delivery state has been recorded. */
  intentOnly?: true;
  canTrack: boolean;
  reason?: string | null;
  requestId?: string | null;
  reply?: string;
  resultUnavailable?: boolean;
}

/** Presentation chooses a verified retry context for each operation; the binding rechecks it. */
export type AskRetryInput = AskAgainInput | ((record: PageAsk) => AskAgainInput | undefined);

const refusals: Record<string, string> = {
  REMOTE_SCOPE_DENIED: text.askScopeDenied,
  REMOTE_INPUT_INVALID: text.askInputInvalid,
  REMOTE_RATE_LIMITED: text.askRateLimited,
  REMOTE_INTENT_CONFLICT: text.askIntentConflict,
  REMOTE_CLOSED: text.askRemoteClosed,
  REMOTE_SESSION_ENDED: text.askSessionEnded,
  REMOTE_INPUT_TOO_LARGE: text.askInputTooLarge,
  REMOTE_STATE_UNAVAILABLE: text.askStateUnavailable,
  REMOTE_CORE_UNAVAILABLE: text.askCoreUnavailable,
};

/** Only admitted sync records enter this view. Responses to Send/retry/abandon
 * never create a page row or reply; the signed own stream remains its owner. */
export function AskPanel({
  records,
  binding,
  blocked,
  readOnly = false,
  inline = false,
  dayHeadings,
  renderUser,
  retryInput: suppliedRetryInput,
}: {
  records: readonly PageAsk[];
  binding?: AskBinding;
  blocked: boolean;
  readOnly?: boolean;
  inline?: boolean;
  dayHeadings?: readonly ReactNode[];
  /** Inline only: draws the person's message once, in the first exchange. It is drawn even before
   * any Ask records, in the same element, so a first record never remounts it (#5911). */
  renderUser?(status: ReactNode, delivery: ReactNode, actions?: ReactNode): ReactNode;
  retryInput?: AskRetryInput;
}) {
  const chat = useContext(ConversationPresentation) === 'chat';
  const messageStates = useMessageStates();
  const slots = useContext(ChatReplySlots);
  const [pending, setPending] = useState<Set<string>>(new Set());
  const [errors, setErrors] = useState<Map<string, string>>(new Map());
  const busy = useRef(new Set<string>());
  const active = useRef(true);
  const currentBinding = useRef(binding);
  useEffect(() => {
    active.current = true;
    return () => {
      active.current = false;
    };
  }, []);
  // A new binding drops the old one's actions. Mounting has none to drop: resetting then drew every
  // turn of a mounted batch twice (#8489).
  useEffect(() => {
    if (currentBinding.current === binding) return;
    currentBinding.current = binding;
    busy.current.clear();
    setPending(new Set());
    setErrors(new Map());
  }, [binding]);
  // An action's error stays until its record changes state or leaves; a re-render with the same
  // records is no answer to it (#5911: it used to clear on every render).
  const recordStates = records.map((record) => `${record.operationId}:${record.state}`).join('\n');
  const errorStates = useRef(new Map<string, string>());
  useEffect(() => {
    const now = new Map(records.map((record) => [record.operationId, record.state as string]));
    setErrors((previous) => {
      const kept = [...previous].filter(
        ([id]) => now.has(id) && now.get(id) === errorStates.current.get(id),
      );
      return kept.length === previous.size ? previous : new Map(kept);
    });
    // records changes identity on every render; its states are what this depends on.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [recordStates]);
  async function action(record: PageAsk, kind: 'recheck' | 'resend' | 'abandon' | 'sendNow') {
    if (!binding || blocked || !record.canTrack || busy.current.has(record.operationId)) return;
    busy.current.add(record.operationId);
    setPending(new Set(busy.current));
    setErrors((previous) => new Map([...previous].filter(([id]) => id !== record.operationId)));
    try {
      await binding[kind](record.operationId);
    } catch (error) {
      const copy =
        error instanceof ReadRefusedError
          ? (refusals[error.code] ?? text.askActionFailed)
          : text.askActionFailed;
      if (active.current && currentBinding.current === binding)
        setErrors((previous) => {
          errorStates.current.set(record.operationId, record.state);
          return new Map(previous).set(record.operationId, copy);
        });
    } finally {
      if (active.current && currentBinding.current === binding) {
        busy.current.delete(record.operationId);
        setPending(new Set(busy.current));
      }
    }
  }
  const states = {
    dispatching: text.askDispatching,
    accepted: text.askAccepted,
    held: text.askHeld,
    uncertain: text.askUncertain,
    failed: text.askOperationFailed,
    refused: text.askRefused,
    cancelled: text.askCancelled,
    expired: text.askExpiredState,
    abandoned: text.askAbandoned,
  };

  const recipientKey = (record: PageAsk) => `${record.writer}:${record.machine}:${record.agent}`;
  const latest = new Map(records.map((record) => [recipientKey(record), record]));
  function recheckable(record: PageAsk) {
    const shared = record.state === 'accepted' ? messageStates?.[record.operationId] : undefined;
    // "Do not resend" is the answer: a state read beside it would read as the way to resend.
    return (
      ['uncertain', 'held', 'dispatching', 'accepted'].includes(record.state) &&
      record.reply === undefined &&
      !record.resultUnavailable &&
      shared?.state !== 'unconfirmed'
    );
  }
  // Only the current operation for each recipient participates. Each keeps its own retry fence.
  // Asking again reads the state first, so Check again stands only where Ask again does not (#9404).
  const rechecks = [...latest.values()].filter(
    (record) => record.canTrack && recheckable(record) && !resendable(record),
  );
  const turns = records.map((record) => {
    const retryInput =
      typeof suppliedRetryInput === 'function' ? suppliedRetryInput(record) : suppliedRetryInput;
    const stateCopy =
      record.state === 'refused'
        ? record.reason === TALK_NOT_ENABLED
          ? text.askTalkNotEnabled(record.writer)
          : (refusals[record.reason ?? ''] ?? states.refused)
        : record.state === 'accepted' && (record.reply !== undefined || record.resultUnavailable)
          ? text.askDeliveryAccepted
          : resendable(record)
            ? text.askUncertainAgain
            : states[record.state];
    const agent = record.agentName || text.askAgentLabel;
    const waitingForAgent =
      ['dispatching', 'accepted'].includes(record.state) && !record.resultUnavailable;
    const deliveryState: { mark: ReactNode; tone: string; label: ReactNode } = waitingForAgent
      ? { mark: <Clock />, tone: 'waiting', label: agentSentence(text.askWaiting, agent) }
      : record.state === 'held'
        ? { mark: <Pause />, tone: 'held', label: text.askApproval }
        : {
            mark: <CircleAlert />,
            tone: 'problem',
            label: record.resultUnavailable
              ? text.askResultUnavailable
              : record.state === 'uncertain'
                ? text.askUnconfirmed
                : record.state === 'abandoned'
                  ? text.askTrackingAbandoned
                  : text.askNotDelivered,
          };
    // Core's state of a message it accepted, drawn on the line below (#4317).
    const shared =
      record.state === 'accepted' && !record.resultUnavailable
        ? messageStates?.[record.operationId]
        : undefined;
    const targets = renderUser
      ? rechecks
      : recheckable(record) && !resendable(record)
        ? [record]
        : [];
    const canRecheck = targets[0] === record;
    const disabled = !binding || blocked || !record.canTrack || pending.has(record.operationId);
    // Send now is Core's answer and nothing else (#4136): a message of the owner's own device that
    // Core says may be sent now. Colab's approval hold has no Core state, so it never has it, and
    // one that may already have been typed is never offered again.
    const progress = shared?.sendNow;
    const canSendNow =
      shared?.canSendNow === true &&
      !(progress?.phase === 'outcome' && progress.outcome === 'unconfirmed');
    const recipientRecords = records.filter(
      (value) =>
        value.writer === record.writer &&
        value.machine === record.machine &&
        value.agent === record.agent,
    );
    // The retry is of exactly the comments that Ask was about: one answer, or the whole batch.
    const retryable =
      retryInput !== undefined &&
      sameMessageIds(record.messageIds ?? [], askedMessageIds(retryInput));
    const canAskAgain =
      retryable &&
      retryInput.context.message.writer === record.writer &&
      record.canTrack &&
      recipientRecords.every(provablyUnsent) &&
      recipientRecords.at(-1) === record;
    // ChatPanel owns in-flight status. The actions still belong to the operation they act on.
    const chatPending = chat && isChatPending(record, shared);
    const canAbandon = record.state === 'uncertain';
    const canResend = resendable(record);
    const actions = !readOnly && (canSendNow || canRecheck || canAbandon || canResend) && (
      <span
        className="conversation-status-actions"
        data-paired={(canSendNow && canRecheck) || undefined}
      >
        {canSendNow && (
          <BrowserAction
            type="button"
            variant="text"
            label={progress?.phase === 'outcome' ? text.sendNowTryAgain : text.sendNow}
            disabled={disabled || progress?.phase === 'sending'}
            onActivate={(event) => {
              if (event.isTrusted && record.canTrack) void action(record, 'sendNow');
            }}
          />
        )}
        {canResend && (
          <ResendButton
            busy={pending.has(record.operationId)}
            disabled={disabled}
            onResend={() => void action(record, 'resend')}
          />
        )}
        {canRecheck && (
          <BrowserIconAction
            type="button"
            variant="text"
            label={text.askRecheck}
            icon={<RotateCw />}
            disabled={
              !binding ||
              blocked ||
              targets.every((target) => !target.canTrack) ||
              targets.some((target) => pending.has(target.operationId))
            }
            onActivate={(event) => {
              if (!event.isTrusted) return;
              for (const target of targets) void action(target, 'recheck');
            }}
          />
        )}
        {canAbandon && (
          <button
            className="ask-status-action"
            disabled={disabled}
            onClick={(event) => {
              if (event.isTrusted) void action(record, 'abandon');
            }}
          >
            {text.askAbandon}
          </button>
        )}
      </span>
    );
    const quiet =
      waitingForAgent &&
      !canSendNow &&
      shared?.state !== 'batched' &&
      shared?.state !== 'not_sent' &&
      shared?.state !== 'unconfirmed';
    const status = record.reply === undefined && !chatPending && (
      <span
        className="conversation-status"
        aria-label={`Ask ${agent}`}
        data-quiet-delivery={quiet || undefined}
        data-message-state={shared?.state}
      >
        <span
          className={quiet ? 'tmt-ui-visually-hidden' : undefined}
          role="status"
          data-testid="ask-state"
          data-state={record.state}
        >
          <span className="ask-state" data-tone={deliveryState.tone}>
            {!(
              (record.state === 'accepted' && !record.resultUnavailable) ||
              record.state === 'dispatching'
            ) && (
              <span className="ask-state-mark" aria-hidden>
                {chat && deliveryState.label === text.askNotDelivered
                  ? FAILED_MARK
                  : deliveryState.mark}
              </span>
            )}
            {record.state === 'accepted' && !record.resultUnavailable ? (
              <AgentActivityLine record={record} />
            ) : record.state === 'dispatching' ? (
              <span className="tmt-ui-visually-hidden">{text.askDispatching}</span>
            ) : (
              <>
                {records.length > 1 && !waitingForAgent
                  ? agentSentence(text.askRecipientPrefix, agent)
                  : ''}
                {deliveryState.label}
              </>
            )}
          </span>
        </span>
        {!readOnly && canAskAgain && (
          <AskAgainAction
            key={recipientRecords
              .map((value) => value.operationId)
              .sort()
              .join(':')}
            binding={binding}
            blocked={disabled}
            input={retryInput!}
            recipient={record}
            retryOf={record.operationId}
          />
        )}
        {actions}
      </span>
    );
    // Only the page-level ask list carries identities; no surface shows the delivered bytes on demand.
    const details = inline ? null : (
      <details>
        <summary>{text.askDetails}</summary>
        <dl className="ask-identities">
          <dt>{text.askAgent}</dt>
          <dd>{record.agent}</dd>
          <dt>{text.askDeviceLabel}</dt>
          <dd>{record.writer}</dd>
          <dt>{text.askMachine}</dt>
          <dd>{record.machine}</dd>
          <dt>{text.askOperation}</dt>
          <dd>{record.operationId}</dd>
        </dl>
      </details>
    );
    const supporting = record.resultUnavailable
      ? `${text.askDeliveryAccepted} ${text.askFinalUnavailable}`
      : !chatPending &&
          record.reply === undefined &&
          !['dispatching', 'accepted'].includes(record.state)
        ? stateCopy
        : undefined;
    const controls = (
      <>
        {supporting && (
          <p className="ask-supporting">
            {records.length > 1 ? agentSentence(text.askRecipientPrefix, agent) : ''}
            {supporting}
          </p>
        )}
        {record.reply === undefined &&
          record.state === 'refused' &&
          REMOTE_REFUSAL_CODES.some((code) => code === record.reason) &&
          !retryable && (
            <p className="ask-supporting">{agentSentence(text.messageAskAgain, agent)}</p>
          )}
        {record.state === 'uncertain' &&
          ['REMOTE_SESSION_ENDED', 'REMOTE_SEQUENCE_UNAVAILABLE'].includes(record.reason ?? '') && (
            <p className="ask-supporting">{text.askSessionEnded}</p>
          )}
        {errors.has(record.operationId) && <p role="alert">{errors.get(record.operationId)}</p>}
      </>
    );
    const reply = record.reply !== undefined && (
      <ReplyText value={record.reply} name={record.agentName}>
        {({ body, references }) => (
          <ConversationTurn
            role="agent"
            data-conversation-record={conversationRecordKey(
              'reply',
              record.writer,
              record.operationId,
            )}
            author={record.agentName || text.askAgentLabel}
            at={record.issuedAt}
            authorTitle={record.agent}
            bylineTestId="ask-reply-attribution"
            aria-label={text.askReply}
            references={references}
          >
            {body}
            {record.reply === '' && <p>{text.askEmptyReply}</p>}
          </ConversationTurn>
        )}
      </ReplyText>
    );
    const pendingActions = chatPending && record.canTrack && actions && (
      <span
        className="conversation-status"
        aria-label={`Ask ${agent}`}
        data-message-state={shared?.state}
        data-chat-recheck-only={!canSendNow && canRecheck ? '' : undefined}
      >
        {actions}
      </span>
    );
    const delivery =
      supporting ||
      details ||
      errors.has(record.operationId) ||
      record.state === 'refused' ||
      record.state === 'uncertain' ? (
        <>
          {controls}
          {details}
        </>
      ) : undefined;
    return { record, status, delivery, pendingActions, reply, chatPending };
  });
  // Ask again replaces the previous operation for its recipient (#5911).
  const current = turns.filter((turn) => latest.get(recipientKey(turn.record)) === turn.record);
  // One list, so the person's message keeps its element (key `user`) when a record arrives.
  const exchanges =
    renderUser && turns.length === 0
      ? [
          // The same child positions as an exchange with records: day heading, message, reply.
          <div className="conversation-exchange" key="user">
            {null}
            {renderUser(undefined, undefined)}
            {null}
          </div>,
        ]
      : turns.map(({ record, status, delivery, pendingActions, reply, chatPending }, index) => {
          return (
            <div
              className="conversation-exchange"
              data-testid="ask-entry"
              data-operation-id={record.operationId}
              data-ledger-state={record.state}
              data-writer={record.writer}
              tabIndex={-1}
              key={renderUser && index === 0 ? 'user' : `${record.writer}:${record.operationId}`}
              aria-label={`${text.ask} ${record.operationId}`}
            >
              {dayHeadings?.[index]}
              {renderUser ? (
                index === 0 &&
                renderUser(
                  current.some((turn) => turn.status) ? (
                    <>
                      {current.map((turn) =>
                        turn.status ? (
                          <span key={recipientKey(turn.record)}>{turn.status}</span>
                        ) : null,
                      )}
                    </>
                  ) : undefined,
                  current.some((turn) => turn.delivery) ? (
                    <>
                      {current.map(
                        (turn) =>
                          turn.delivery && (
                            <div key={recipientKey(turn.record)}>{turn.delivery}</div>
                          ),
                      )}
                    </>
                  ) : undefined,
                  current.some((turn) => turn.pendingActions) ? (
                    <>
                      {current.map(
                        (turn) =>
                          turn.pendingActions && (
                            <span key={recipientKey(turn.record)}>{turn.pendingActions}</span>
                          ),
                      )}
                    </>
                  ) : undefined,
                )
              ) : (
                <ConversationTurn
                  role="user"
                  writer={record.writer}
                  author={record.deviceName || text.commentDevice}
                  at={record.issuedAt}
                  authorTitle={record.writer}
                  status={status}
                  actions={pendingActions}
                  delivery={delivery}
                >
                  <MarkdownText value={record.message} names={[record.agentName]} />
                </ConversationTurn>
              )}
              {reply ||
                (chatPending &&
                  slots.has(conversationRecordKey('reply', record.writer, record.operationId)) && (
                    <ChatAgentPlaceholder
                      record={record}
                      name={record.agentName}
                      recipient={recipientId(record)}
                      state={
                        record.state === 'held' || record.state === 'dispatching'
                          ? record.state
                          : 'accepted'
                      }
                    />
                  ))}
            </div>
          );
        });
  // A person's message is one exchange in its conversation, not a region of its own: Chat draws a
  // thousand of them, and a wrapper per turn was an element and an "Asks" landmark each (#8489).
  if (renderUser) return <>{exchanges}</>;
  return (
    <section className="ask-panel" aria-label={text.asks} data-testid="ask-panel">
      {!inline && (
        <>
          <h2>{text.asks}</h2>
          <p>{text.askVisible}</p>
        </>
      )}
      {!inline && records.length === 0 && <p>{text.askEmpty}</p>}
      {exchanges}
    </section>
  );
}
