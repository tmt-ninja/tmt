import { useContext, useRef, useState, type ReactNode } from 'react';
import { AgentChip } from './components/agent-chip.js';
import { ConversationPresentation } from './components/conversation-presentation.js';
import { AskAgainAction, type AskAgainRetry } from './ask-again.js';
import type { AskBinding } from './ask-panel.js';
import { ThreadSendFailureContext, type MessageSendFailure } from './comment-send.js';
import { NoticeLine } from './components/notice-line.js';
import { FAILED_MARK, text } from './strings.js';

function requestKey(failure: MessageSendFailure) {
  const { message } = failure.input.context;
  return JSON.stringify([
    message.writer,
    message.id,
    failure.recipient.machine,
    failure.recipient.agent,
  ]);
}

/** The open page owns failed thread deliveries while its composers come and go. */
export function ThreadSendFailureProvider({ children }: { children: ReactNode }) {
  const [failures, setFailures] = useState<ReadonlyMap<string, MessageSendFailure>>(new Map());
  const pending = useRef(new Set<string>());
  const [, updatePending] = useState(0);
  return (
    <ThreadSendFailureContext
      value={{
        entries: [...failures.values()],
        record(failure) {
          setFailures((previous) => new Map(previous).set(requestKey(failure), failure));
        },
        retry(failure) {
          const key = requestKey(failure);
          return {
            pending: pending.current.has(key),
            begin() {
              if (pending.current.has(key)) return false;
              pending.current.add(key);
              updatePending((version) => version + 1);
              return true;
            },
            end() {
              if (pending.current.delete(key)) updatePending((version) => version + 1);
            },
          };
        },
        settle(failure, { adopted }) {
          if (adopted === false) return;
          const key = requestKey(failure);
          setFailures((previous) => {
            if (previous.get(key) !== failure) return previous;
            const next = new Map(previous);
            if (adopted === true) next.delete(key);
            else next.set(key, { ...failure, uncertain: true });
            return next;
          });
        },
      }}
    >
      {children}
    </ThreadSendFailureContext>
  );
}

const EMPTY_FAILURES: readonly MessageSendFailure[] = [];

/** Retained pre-adoption/uncertain failures for one Chat message. */
export function useChatSendFailures(message: MessageSendFailure['input']['context']['message']) {
  const owner = useContext(ThreadSendFailureContext);
  const chat = useContext(ConversationPresentation) === 'chat';
  if (!owner || !chat) return { owner: undefined, failures: EMPTY_FAILURES };
  const failures = owner.entries.filter(
    ({ input }) =>
      input.context.message.writer === message.writer && input.context.message.id === message.id,
  );
  return { owner, failures };
}

/** Retained pre-adoption/uncertain outcomes use the same explicit retry as annotations. */
export function ChatSendFailures({
  message,
  binding,
  blocked,
}: {
  message: MessageSendFailure['input']['context']['message'];
  binding?: AskBinding;
  blocked: boolean;
}) {
  const { owner, failures } = useChatSendFailures(message);
  if (!owner || !failures.length) return null;
  return (
    <div className="chat-send-failures">
      <CommentSendFailures
        failures={failures}
        binding={binding}
        blocked={blocked}
        retry={owner.retry}
        settled={owner.settle}
      />
    </div>
  );
}

export function CommentSendFailures({
  failures,
  binding,
  blocked,
  retry,
  settled,
}: {
  failures: readonly MessageSendFailure[];
  binding?: AskBinding;
  blocked: boolean;
  retry?(failure: MessageSendFailure): AskAgainRetry;
  settled(failure: MessageSendFailure, result: { adopted?: boolean }): void;
}) {
  const chat = useContext(ConversationPresentation) === 'chat';
  return (
    <>
      {failures.map((failure) => (
        <div
          role="status"
          data-testid="recipient-failure"
          data-message-id={failure.message}
          // One row per recipient of a message: a settled row leaves without renaming the rest.
          key={`${failure.message}:${failure.recipient.machine}:${failure.recipient.agent}`}
        >
          <NoticeLine
            more={
              failure.uncertain
                ? text.askUncertain
                : failure.stage === 'prepare'
                  ? text.askPrepareFailed
                  : text.askAdmissionFailed
            }
          >
            {chat && !failure.uncertain && <span aria-hidden="true">{FAILED_MARK} </span>}
            <AgentChip name={failure.agent} /> ·{' '}
            {failure.uncertain ? text.askUnconfirmed : text.askNotDelivered}
            {chat && !failure.uncertain && failure.stage && (
              <span className="failure-stage">
                {' '}
                · {failure.stage === 'prepare' ? text.askPrepareStage : text.askAdmissionStage}
              </span>
            )}
          </NoticeLine>
          {/* Beside the words, so a long agent name ends in an ellipsis and Ask again stays. */}
          {!failure.uncertain && (
            <AskAgainAction
              binding={binding}
              blocked={blocked}
              input={failure.input}
              recipient={failure.recipient}
              retryOf={null}
              retry={retry?.(failure)}
              settled={(outcome) => settled(failure, outcome)}
            />
          )}
        </div>
      ))}
    </>
  );
}
