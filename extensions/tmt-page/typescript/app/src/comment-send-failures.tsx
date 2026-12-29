import {
  useContext,
  useState,
  useSyncExternalStore,
  type ContextType,
  type ReactNode,
} from 'react';
import { AgentChip } from './components/agent-chip.js';
import { AskAgainAction, type AskAgainRetry } from './ask-again.js';
import { ResendAction, resendable } from './ask-resend.js';
import type { AskBinding, PageAsk } from './ask-panel.js';
import { ThreadSendFailureContext, type MessageSendFailure } from './comment-send.js';
import type { UnaskedAgent } from './unasked-agents.js';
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

type SendFailures = NonNullable<ContextType<typeof ThreadSendFailureContext>>;

/** The failed deliveries of one page's comments, and the sends whose agents are still asked. */
export class SendFailureStore {
  #failures: ReadonlyMap<string, MessageSendFailure> = new Map();
  #pending = new Set<string>();
  /** Why the last retry of a failure did not go out. */
  #errors = new Map<string, string>();
  #asking: ReadonlyMap<string, Promise<void>> = new Map();
  #listeners = new Set<() => void>();
  #value = this.#read();
  readonly subscribe = (listener: () => void) => {
    this.#listeners.add(listener);
    return () => this.#listeners.delete(listener);
  };
  readonly value = () => this.#value;
  #changed(failures = this.#failures) {
    this.#failures = failures;
    this.#value = this.#read();
    for (const listener of this.#listeners) listener();
  }
  #read(): SendFailures {
    return {
      entries: [...this.#failures.values()],
      asking: this.#asking,
      ask: (discussion, send) => {
        this.#asking = new Map(this.#asking).set(discussion, send);
        this.#changed();
        void send.finally(() => {
          if (this.#asking.get(discussion) !== send) return;
          const next = new Map(this.#asking);
          next.delete(discussion);
          this.#asking = next;
          this.#changed();
        });
      },
      record: (failure) => this.#changed(new Map(this.#failures).set(requestKey(failure), failure)),
      retry: (failure) => {
        const key = requestKey(failure);
        return {
          pending: this.#pending.has(key),
          error: this.#errors.get(key),
          begin: () => {
            if (this.#pending.has(key)) return false;
            this.#pending.add(key);
            this.#errors.delete(key);
            this.#changed();
            return true;
          },
          end: (error) => {
            if (!this.#pending.delete(key)) return;
            if (error) this.#errors.set(key, error);
            this.#changed();
          },
        };
      },
      settle: (failure, { adopted }) => {
        const key = requestKey(failure);
        if (adopted === false || this.#failures.get(key) !== failure) return;
        const next = new Map(this.#failures);
        if (adopted === true) next.delete(key);
        else next.set(key, { ...failure, uncertain: true });
        this.#changed(next);
      },
    };
  }
}

const stores = new WeakMap<object, Map<string, SendFailureStore>>();
/** One store for each page of an open Colab, in memory: an agent that could not be asked because
 * the reader went to another page is at the comment when they come back (#9222). */
export function pageSendFailures(colab: object, page: string): SendFailureStore {
  const pages = stores.get(colab) ?? new Map<string, SendFailureStore>();
  stores.set(colab, pages);
  const store = pages.get(page) ?? new SendFailureStore();
  pages.set(page, store);
  return store;
}

/** Failed deliveries outlive the composers that sent them, and with `store` the open page too. */
export function ThreadSendFailureProvider({
  store,
  children,
}: {
  store?: SendFailureStore;
  children: ReactNode;
}) {
  const [own] = useState(() => new SendFailureStore());
  const { subscribe, value } = store ?? own;
  return (
    <ThreadSendFailureContext value={useSyncExternalStore(subscribe, value)}>
      {children}
    </ThreadSendFailureContext>
  );
}

/** The agents that one message did not reach. */
export function useMessageSendFailures() {
  const entries = useContext(ThreadSendFailureContext)?.entries;
  return (message: MessageSendFailure['input']['context']['message']) =>
    (entries ?? []).filter(
      ({ input }) =>
        input.context.message.writer === message.writer && input.context.message.id === message.id,
    );
}

/** The agents that this message did not reach, each with its Retry, under the message itself. */
export function MessageSendFailures({
  message,
  binding,
  blocked,
  unasked,
  asks,
}: {
  /** This message's Asks on the page. */
  asks?: readonly PageAsk[];
  /** Agents that a send before this page was loaded left out, and what asks them now (#9803). */
  unasked?: { agents: readonly UnaskedAgent[]; input: MessageSendFailure['input'] };
  /** Absent until the message is recorded. */
  message?: MessageSendFailure['input']['context']['message'];
  binding?: AskBinding;
  blocked: boolean;
}) {
  const owner = useContext(ThreadSendFailureContext);
  const failuresOf = useMessageSendFailures();
  if (!owner || !message) return null;
  const known = failuresOf(message);
  const left = (unasked?.agents ?? [])
    .filter(({ machine, agent }) =>
      known.every(({ recipient }) => recipient.machine !== machine || recipient.agent !== agent),
    )
    .map(({ machine, agent, agentName }) => ({
      agent: agentName,
      message: message.id,
      recipient: { machine, agent },
      input: unasked!.input,
      uncertain: false,
    }));
  // A press that another tab was ahead of cannot tell that from an uncertain delivery (#9809). Once
  // the agent's Ask is on the page, that says how the delivery stands.
  const shown = known.filter(
    ({ uncertain, record, recipient }) =>
      !uncertain ||
      record ||
      !asks?.some((ask) => ask.machine === recipient.machine && ask.agent === recipient.agent),
  );
  const failures: readonly MessageSendFailure[] = [...shown, ...left];
  if (!failures.length) return null;
  return (
    <div className="message-send-failures">
      <CommentSendFailures
        onMessage
        failures={failures}
        binding={binding}
        blocked={blocked}
        retry={owner.retry}
        settled={(failure, outcome) => {
          if (known.includes(failure)) owner.settle(failure, outcome);
          else if (outcome.adopted === undefined) owner.record({ ...failure, uncertain: true });
        }}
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
  onMessage = false,
}: {
  failures: readonly MessageSendFailure[];
  binding?: AskBinding;
  blocked: boolean;
  retry?(failure: MessageSendFailure): AskAgainRetry;
  settled(failure: MessageSendFailure, result: { adopted?: boolean; state?: string }): void;
  /** Under the message in a conversation, not beside a field. */
  onMessage?: boolean;
}) {
  return (
    <>
      {failures.map((failure) => {
        const again = failure.record && resendable(failure.record) ? failure.record : undefined;
        return (
          <div
            role="status"
            data-testid="recipient-failure"
            data-message-id={failure.message}
            // One row per recipient of a message: a settled row leaves without renaming the rest.
            key={`${failure.message}:${failure.recipient.machine}:${failure.recipient.agent}`}
          >
            <NoticeLine
              more={
                retry?.(failure).error ??
                (failure.uncertain
                  ? again
                    ? text.askUncertainAgain
                    : text.askUncertain
                  : failure.stage === 'prepare'
                    ? text.askPrepareFailed
                    : text.askAdmissionFailed)
              }
            >
              {onMessage && !failure.uncertain && <span aria-hidden="true">{FAILED_MARK} </span>}
              <AgentChip name={failure.agent} /> ·{' '}
              <span className="failure-state">
                {failure.uncertain ? text.askUnconfirmed : text.askNotDelivered}
              </span>
              {onMessage && !failure.uncertain && failure.stage && (
                <span className="failure-stage">
                  {' '}
                  · {failure.stage === 'prepare' ? text.askPrepareStage : text.askAdmissionStage}
                </span>
              )}
            </NoticeLine>
            {/* Beside the words, so a long agent name ends in an ellipsis and Ask again stays. */}
            {again && <ResendAction binding={binding} blocked={blocked} record={again} />}
            {!failure.uncertain && (
              <AskAgainAction
                binding={binding}
                blocked={blocked}
                input={failure.input}
                recipient={failure.recipient}
                retryOf={null}
                label={onMessage ? text.chatRetry : undefined}
                retry={retry?.(failure)}
                settled={(outcome) => settled(failure, outcome)}
              />
            )}
          </div>
        );
      })}
    </>
  );
}
