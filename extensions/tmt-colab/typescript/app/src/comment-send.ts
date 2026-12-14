import { createContext } from 'react';
import type { AskAgainInput, AskAgainRetry } from './ask-again.js';
import type { AskBinding } from './ask-panel.js';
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
};

export const ThreadSendFailureContext = createContext<{
  entries: readonly MessageSendFailure[];
  record(failure: MessageSendFailure): void;
  retry(failure: MessageSendFailure): AskAgainRetry;
  settle(failure: MessageSendFailure, outcome: { adopted?: boolean }): void;
} | null>(null);

/** An explicit trusted Send has already recorded this comment (or, with `batch`, these answer
 * comments, `origin` being the first) and frozen visible recipients. Each recipient gets one Ask.
 * Preparation failure is unadopted; send failure is uncertain and never replayed here. */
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
): Promise<MessageSendFailure[]> {
  const failures: MessageSendFailure[] = [];
  for (const destination of destinations) {
    if (!binding) break;
    const { conversation, ...detail } = input;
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
    let attempt: Awaited<ReturnType<AskBinding['prepare']>>;
    try {
      attempt = await binding.prepare({ ...askInput, destination });
    } catch {
      failures.push({ ...failure, uncertain: false, stage: 'prepare' });
      continue;
    }
    try {
      const result = await attempt.send();
      settled?.(attempt.preview.view.operationId, result, destination);
      if (
        result.adopted === false ||
        (result.adopted === undefined && result.state === 'uncertain')
      )
        failures.push({
          ...failure,
          uncertain: result.adopted !== false,
          stage: result.adopted === false ? 'admission' : undefined,
        });
    } catch {
      failures.push({ ...failure, uncertain: true });
    }
  }
  return failures;
}
