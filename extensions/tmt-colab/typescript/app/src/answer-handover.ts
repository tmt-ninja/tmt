import type { PageAsk } from './ask-panel.js';

/**
 * Whether the agents that a stored answer names were asked about it (#9353). The comment is stored
 * first and each agent is asked after it, so a page that closes between the two leaves an answer
 * nobody was told of. The answer names its agents and every Ask leaves a signed record, so a page
 * opened later can tell.
 */
export type Handover = 'missing' | 'unconfirmed';
export interface OpenHandover {
  agent: string;
  state: Handover;
  record?: PageAsk;
}

/** The agents an answer comment was sent to, as `answerComment` writes them on its last line. */
export function answerRecipients(body: string): string[] {
  const page = body.lastIndexOf('\nPage: ');
  const end = page < 0 ? -1 : body.indexOf('\n', page + 1);
  const line = end < 0 ? '' : body.slice(end + 1).trim();
  return line.startsWith('@') ? line.slice(1).split(/\s+@/u) : [];
}

/** What stands open for each agent of one answer; an agent with an Ask that went out is absent. */
export function openHandovers(
  answer: { messageId: string; body: string },
  asks: readonly PageAsk[],
): OpenHandover[] {
  return answerRecipients(answer.body).flatMap((agent): OpenHandover[] => {
    const records = asks.filter(
      (record) => record.agentName === agent && record.messageIds?.includes(answer.messageId),
    );
    if (!records.length) return [{ agent, state: 'missing' }];
    // Signed, and the page closed before it knew what came of it: it may have gone out.
    return records.every(
      (record) =>
        !record.requestId &&
        (record.intentOnly || record.state === 'dispatching' || record.state === 'uncertain'),
    )
      ? [{ agent, state: 'unconfirmed', record: records.at(-1)! }]
      : [];
  });
}

const sendLock = (device: string, question: string) => `colab-answer-send:${device}:${question}`;

/** Held from Send until its agents were asked, so no tab of this browser calls the answer lost
 * while another still works on it. A tab that closes lets go. */
export function holdAnswerSend(device: string, questions: readonly string[]): () => void {
  let release = () => {};
  const ended = new Promise<void>((resolve) => (release = resolve));
  for (const question of questions)
    void navigator.locks
      .request(sendLock(device, question), { mode: 'shared' }, () => ended)
      .catch(() => {});
  return release;
}

/** The Ask's record follows the Send into a tab's view a moment later. */
const RECORD_ARRIVES_MS = 1500;

/** Resolves once no tab sends these answers any more and a record would have arrived. */
export async function answerSendsEnded(
  device: string,
  questions: readonly string[],
  signal: AbortSignal,
) {
  for (const question of questions)
    await navigator.locks.request(sendLock(device, question), { signal }, () => {});
  await new Promise<void>((resolve) => setTimeout(resolve, RECORD_ARRIVES_MS));
}
