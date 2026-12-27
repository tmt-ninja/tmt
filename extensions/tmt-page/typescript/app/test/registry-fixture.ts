import type { RegisteredQuestion } from '../src/question-registry.js';
import type { ThreadView } from '../src/thread-records.js';
import vector from '../../../contracts/vectors/discussion-v1.json';

/** The same hand-authored admitted registry/answer corpus consumed by native projection tests. */
export function registryFixture(input: {
  registry: RegisteredQuestion[];
  threads: { writer: string; id: string; deleted: boolean; comments: Record<string, unknown>[] }[];
  deviceWriters: string[];
}) {
  return {
    source: '<h1>Metadata page</h1>',
    questions: input.registry,
    threads: input.threads.map((thread) => ({
      ...vector.thread,
      anchor: null,
      deleted: thread.deleted,
      senderDevice: thread.writer,
      threadId: thread.id,
      ref: { writer: thread.writer, id: thread.id },
      comments: thread.comments.map((record) => ({
        ...vector.comment,
        ...record,
        senderDevice: record.writer,
        messageId: record.id,
        ref: { writer: record.writer, id: record.id },
        thread: { writer: thread.writer, id: thread.id },
        deviceAuthor: input.deviceWriters.includes(record.writer as string),
      })),
    })) as ThreadView[],
  };
}
