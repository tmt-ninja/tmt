import { createContext } from 'react';
import type { AskAgainInput, AskAgainRetry } from './ask-again.js';
import type { AskBinding, PageAsk } from './ask-panel.js';
import type { PreviewAttempt } from './ask-preview.js';
import type { AgentDestination } from './live-ask.js';
import type { AnswerBatchContext, CommentContext } from './thread-store.js';

export type MessageSendFailure = {
  agent: string;
  message: string;
  uncertain: boolean;
  stage?: 'prepare' | 'admission';
  recipient: { machine: string; agent: string };
  input: AskAgainInput;
  /** The unconfirmed Ask itself, which can go out again as the same operation. */
  record?: PageAsk;
};

export const ThreadSendFailureContext = createContext<{
  entries: readonly MessageSendFailure[];
  /** The last send of each discussion, until its agents were asked: a reply waits for the comment
   * before it, whichever composer sent that. */
  readonly asking: ReadonlyMap<string, Promise<void>>;
  /** Holds a send there until it ends. */
  ask(discussion: string, send: Promise<void>): void;
  record(failure: MessageSendFailure): void;
  retry(failure: MessageSendFailure): AskAgainRetry;
  settle(failure: MessageSendFailure, outcome: { adopted?: boolean }): void;
} | null>(null);

export const discussionKey = ({ writer, id }: { writer: string; id: string }) => `${writer}:${id}`;

/** Prepares and sends one Ask through the binding in force. A reconnect can replace it at any step:
 * an Ask that the replaced one did not adopt left nothing behind, so it is asked once more through
 * the new one, which admits a recipient only against its own directory read. */
async function ask(
  binding: AskBinding,
  input: Parameters<AskBinding['prepare']>[0],
  prepared: (attempt: PreviewAttempt) => void,
): Promise<Awaited<ReturnType<PreviewAttempt['send']>>> {
  const inForce = () => (binding.current ? binding.current() : binding);
  for (let again = false; ; again = true) {
    const now = inForce();
    if (!now) throw new Error('The page has no agent connection');
    const replaced = () => !again && inForce() !== undefined && inForce() !== now;
    let attempt: PreviewAttempt;
    try {
      if (now !== binding) await now.destinations();
      attempt = await now.prepare(input);
    } catch (error) {
      if (replaced()) continue;
      throw error;
    }
    prepared(attempt);
    const result = await attempt.send();
    if (result.adopted !== false || !replaced()) return result;
  }
}

/** An explicit trusted Send has already recorded this comment (or, with `batch`, these answer
 * comments, `origin` being the first) and frozen visible recipients. Each recipient gets one Ask.
 * Preparation failure is unadopted; an uncertain send is never replayed here. `failed` hears of a
 * recipient at once: the ones after it can take long to answer (#9680). */
export async function sendCommentAsks(
  binding: AskBinding | undefined,
  origin: CommentContext,
  destinations: readonly AgentDestination[],
  input: Omit<AskAgainInput, 'context' | 'batch'> & {
    conversation?: CommentContext['conversation'];
  },
  batch?: AnswerBatchContext,
  settled?: (
    operationId: string,
    outcome: Awaited<ReturnType<PreviewAttempt['send']>>,
    destination: AgentDestination,
  ) => void,
  failed?: (failure: MessageSendFailure) => void,
): Promise<MessageSendFailure[]> {
  const failures: MessageSendFailure[] = [];
  const add = (failure: MessageSendFailure) => {
    failures.push(failure);
    failed?.(failure);
  };
  const { conversation: before, ...detail } = input;
  // A retry finds its own message in the discussion when the first try did arrive (#9798).
  const conversation = before && {
    ...before,
    comments: before.comments.filter(
      ({ ref }) => ref.writer !== origin.message.writer || ref.id !== origin.message.id,
    ),
  };
  for (const destination of destinations) {
    if (!binding) break;
    const askInput: AskAgainInput = {
      ...detail,
      context: { ...origin, conversation },
      ...(batch ? { batch } : {}),
    };
    const failure = {
      agent: destination.agentName,
      message: origin.message.id,
      recipient: { machine: destination.machine, agent: destination.agent },
      input: askInput,
    };
    let attempt: PreviewAttempt | undefined;
    try {
      const result = await ask(binding, { ...askInput, destination }, (value) => {
        attempt = value;
      });
      settled?.(attempt!.preview.view.operationId, result, destination);
      if (
        result.adopted === false ||
        (result.adopted === undefined && result.state === 'uncertain')
      )
        add({
          ...failure,
          uncertain: result.adopted !== false,
          stage: result.adopted === false ? 'admission' : undefined,
        });
    } catch {
      add(
        attempt
          ? { ...failure, uncertain: true }
          : { ...failure, uncertain: false, stage: 'prepare' },
      );
    }
  }
  return failures;
}
