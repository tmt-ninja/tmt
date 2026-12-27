import { decodeText, text } from '@tmt/colab-client';
import type { PageAsk } from './ask-panel.js';
import { draftKey } from './keyring.js';
import { open, seal, type Sealed } from './local-seal.js';
import { deleteRecord, record, recordKeys } from './storage.js';

/**
 * Whether the agents that an answer goes to were asked about it (#9353). The comment is stored
 * first and each agent is asked after it, so a page that closes between the two leaves an answer
 * nobody was told of. Before the Send this device notes the answer and its agents; an agent leaves
 * the note once its Ask is known to have arrived. A page opened later believes only a note that is left: an answer
 * without one, such as any from before the notes, is never called undelivered.
 */
export interface HandoverNote {
  body: string;
  agents: { machine: string; agent: string; agentName: string }[];
}
export type Handover = 'missing' | 'unconfirmed';
export interface OpenHandover {
  agent: HandoverNote['agents'][number];
  state: Handover;
  record?: PageAsk;
}

const NOTES = 'answer-ask:';
/** Where an answer's note is kept on this device: one for each question of a page. */
export const noteKey = (device: string, page: string, question: string) =>
  `${NOTES}${device}:${page}:${question}`;

/** The answer's words are sealed with the key of this device's drafts, as those are. */
const NOTE_BYTES = 1024 * 1024;
const noteScope = (key: string) => ['tmt-colab-answer-ask-v1', key];
const deviceOf = (key: string) => key.slice(NOTES.length).split(':')[0]!;

/** One after another, so that the removal of a note never comes before its write. */
let last: Promise<unknown> = Promise.resolve();
const inTurn = <T>(work: () => Promise<T>) => {
  const done = last.then(work);
  last = done.catch(() => {});
  return done;
};
const store = async (key: string, note: HandoverNote) =>
  record(
    key,
    await seal(await draftKey(deviceOf(key)), noteScope(key), text(JSON.stringify(note))),
  );

/** Colab 0.1.0-alpha.790 kept notes unsealed: each is sealed in its place, once for a page load. */
let sealed: Promise<void> | undefined;
const sealOlder = () =>
  (sealed ??= inTurn(async () => {
    for (const name of await recordKeys(NOTES, undefined, 1024, () => {})) {
      const kept = await record<HandoverNote | Sealed>(String(name));
      if (kept && 'body' in kept) await store(String(name), kept);
    }
  }).catch(() => {}));

export async function readNote(key: string): Promise<HandoverNote | undefined> {
  await sealOlder();
  return inTurn(async () => {
    const kept = await record<Sealed>(key);
    if (!kept) return undefined;
    const bytes = await open(await draftKey(deviceOf(key)), noteScope(key), kept, NOTE_BYTES);
    return JSON.parse(decodeText(bytes)) as HandoverNote;
  }).catch(() => undefined);
}

/** Without agents the note goes. A device that cannot store it asks as before, and forgets. */
export const writeNote = (key: string, note: HandoverNote) =>
  inTurn(() => (note.agents.length ? store(key, note) : deleteRecord(key))).catch(() => {});

/** What stands open for each agent of the note; an agent with an Ask that went out is absent. */
export function openHandovers(
  answer: { messageId: string; body: string },
  note: HandoverNote | undefined,
  asks: readonly PageAsk[],
): OpenHandover[] {
  // The note is of another answer to the question, or this one was edited since.
  if (note?.body !== answer.body) return [];
  return note.agents.flatMap((agent): OpenHandover[] => {
    const records = asks.filter(
      (record) =>
        record.agent === agent.agent &&
        record.machine === agent.machine &&
        record.messageIds?.includes(answer.messageId),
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
