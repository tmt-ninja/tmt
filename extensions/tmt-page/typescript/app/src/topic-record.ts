/** The comments that an archived topic had (#9479): a file that the owner's serve wrote when the topic
 * was archived, in the form of an export's `conversations.json`. It is only read: nothing in it is a
 * signed comment, names whom to write to, or gives a right. */

export interface RecordTurn {
  key: string;
  /** The comment's own ID. */
  message?: string;
  author: string;
  agent: boolean;
  at: number;
  /** Absent when it was deleted: its words are not in the record. */
  body?: string;
  files: readonly string[];
}
export interface RecordThread {
  key: string;
  resolved: boolean;
  /** The words that it was about. */
  quote?: string;
  /** The block that it was about. */
  block?: string;
  turns: readonly RecordTurn[];
}

type Row = Record<string, unknown>;
const rows = (value: unknown): Row[] =>
  Array.isArray(value) ? value.filter((row) => !!row && typeof row === 'object') : [];
const words = (value: unknown) => (typeof value === 'string' ? value : '');
/** Times are whole milliseconds, as text or as a number. */
const time = (value: unknown) => {
  const at = Number(value);
  return Number.isSafeInteger(at) && at >= 0 && at <= 8.64e15 ? at : 0;
};

/** The threads of the record, the oldest first, each with its comments and the agents' answers. */
export function topicRecord(bytes: Uint8Array): RecordThread[] {
  const value = JSON.parse(new TextDecoder('utf-8', { fatal: true }).decode(bytes)) as Row;
  if (value?.version !== 1 || !Array.isArray(value.threads))
    throw new Error('This record cannot be read here.');
  const asks = rows(value.asks);
  return rows(value.threads)
    .filter((thread) => thread.deleted !== true)
    .sort((a, b) => time(a.at) - time(b.at))
    .map((thread) => {
      const id = words(thread.id);
      const anchor = (thread.anchor ?? {}) as Row;
      const quote = (typeof anchor.block === 'string' ? anchor.quote : anchor) as Row | null;
      const turns: RecordTurn[] = rows(thread.comments).map((comment) => ({
        key: `${words(comment.writer)}:${words(comment.id)}`,
        message: words(comment.id),
        author: words(comment.deviceName),
        agent: false,
        at: time(comment.at),
        ...(comment.deleted === true ? {} : { body: words(comment.body) }),
        files: rows(comment.attachments).map((file) => words(file.name)),
      }));
      for (const ask of asks) {
        const reply = ask.reply as Row | null | undefined;
        if (ask.thread !== id || !reply || typeof reply.body !== 'string') continue;
        // An answer has no time of its own: it stands after the last comment that it answers.
        const asked: unknown[] = Array.isArray(ask.messageIds) ? ask.messageIds : [];
        const after = turns.findLastIndex(({ message }) => asked.includes(message));
        const turn = {
          key: `ask:${words(ask.operationId)}`,
          author: words(ask.agentName),
          agent: true,
          at: turns[after]?.at ?? time(ask.issuedAt),
          body: reply.body,
          files: [],
        };
        if (after < 0) turns.push(turn);
        else {
          // Two agents can answer the same comment: their answers keep their order.
          let at = after + 1;
          while (turns[at]?.agent) at += 1;
          turns.splice(at, 0, turn);
        }
      }
      return {
        key: `${words(thread.writer)}:${id}`,
        resolved: thread.resolved === true,
        ...(words(quote?.exact) && { quote: words(quote?.exact) }),
        ...(words(anchor.block) && { block: words(anchor.block) }),
        turns,
      };
    })
    .filter(({ turns }) => turns.length > 0);
}
