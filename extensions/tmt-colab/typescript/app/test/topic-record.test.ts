import { expect, test } from 'vite-plus/test';
import { topicRecordFile } from '../src/topic-record-file.js';
import { topicRecord } from '../src/topic-record.js';

const writer = 'w1';
const comment = (id: string, more: object = {}) => ({
  writer,
  id,
  revision: '1',
  sequence: '1',
  deleted: false,
  body: `Words of ${id}`,
  deviceName: 'Mac',
  at: '1700000000000',
  ...more,
});
const thread = (id: string, more: object = {}) => ({
  writer,
  id,
  anchor: null,
  resolved: false,
  deleted: false,
  deviceName: 'Mac',
  at: '1700000000000',
  comments: [comment(`${id}-1`)],
  ...more,
});
const read = (threads: object[], asks: object[] | null = []) =>
  topicRecord(new TextEncoder().encode(JSON.stringify({ version: 1, threads, asks })));

test('threads stand in the order of their time, with what they are about', () => {
  const [first, second, third] = read([
    thread('b', { at: '1700000000009', resolved: true, anchor: { exact: 'a sentence' } }),
    thread('a', { anchor: { block: 'block-1', quote: { exact: 'two words' } } }),
    thread('c', { at: '1700000000010', anchor: { block: 'block-2', quote: null } }),
  ]);
  expect(first).toMatchObject({
    key: 'w1:a',
    resolved: false,
    quote: 'two words',
    block: 'block-1',
  });
  expect(second).toMatchObject({ key: 'w1:b', resolved: true, quote: 'a sentence' });
  expect(second).not.toHaveProperty('block');
  expect(third).toMatchObject({ block: 'block-2' });
  expect(third).not.toHaveProperty('quote');
});

test('a deleted comment says so without words, and a deleted thread is not there', () => {
  const [kept, ...rest] = read([
    thread('a', { comments: [comment('1', { deleted: true, body: '' }), comment('2')] }),
    thread('b', { deleted: true }),
  ]);
  expect(rest).toEqual([]);
  expect(kept!.turns[0]).not.toHaveProperty('body');
  expect(kept!.turns[1]).toMatchObject({ body: 'Words of 2', author: 'Mac', agent: false });
});

test("an agent's answer stands after the last comment that it answers", () => {
  const ask = {
    operationId: 'o1',
    agentName: 'codex-1',
    thread: 'a',
    messageIds: ['1', '2'],
    issuedAt: 1700000000005,
    reply: { requestId: 'r', agentId: 'x', body: 'Done.' },
  };
  const [only] = read(
    [thread('a', { comments: [comment('1'), comment('2'), comment('3')] })],
    [ask, { ...ask, operationId: 'o2', reply: null }, { ...ask, operationId: 'o3', thread: 'b' }],
  );
  expect(only!.turns.map(({ body }) => body)).toEqual([
    'Words of 1',
    'Words of 2',
    'Done.',
    'Words of 3',
  ]);
  expect(only!.turns[2]).toMatchObject({ author: 'codex-1', agent: true });
});

test('files are named, and a record without asks is read', () => {
  const file = { id: 'f', name: 'plan.pdf', mediaType: 'application/pdf', sizeBytes: 3 };
  const [only] = read([thread('a', { comments: [comment('1', { attachments: [file] })] })], null);
  expect(only!.turns[0]!.files).toEqual(['plan.pdf']);
});

test('a time that is none does not stop the reading', () => {
  expect(read([thread('a', { comments: [comment('1', { at: 'soon' })] })])[0]!.turns[0]!.at).toBe(
    0,
  );
});

test('another version is refused', () => {
  expect(() => topicRecord(new TextEncoder().encode('{"version":2,"threads":[]}'))).toThrow();
  expect(() => topicRecord(new TextEncoder().encode('[]'))).toThrow();
  expect(() => topicRecord(new TextEncoder().encode('{'))).toThrow();
});

test('a file that a block shows is not the record, whatever its name', () => {
  const id = 'c0000000-0000-4000-8000-000000000001';
  const file = { attachmentId: id, filename: 'conversations.json' };
  const attachments = [{ ...file, filename: 'a.png' }, file] as never;
  const block = {
    type: 'image',
    props: { files: [{ href: `colab-attachment:${id}`, name: 'conversations.json' }] },
  };
  expect(topicRecordFile({ attachments })).toBe(file);
  expect(topicRecordFile({ attachments, blocks: { b: block } as never })).toBeUndefined();
  expect(topicRecordFile({ attachments, blocks: { b: { ...block, deleted: 1 } } as never })).toBe(
    file,
  );
  expect(topicRecordFile({})).toBeUndefined();
});

test('two answers to the same comment keep their order, before the next comment', () => {
  const answer = (operationId: string, agentName: string, messageIds = ['a-1']) => ({
    operationId,
    thread: 'a',
    agentName,
    messageIds,
    issuedAt: '1700000000000',
    reply: { body: `From ${agentName}` },
  });
  const [only] = read(
    [thread('a', { comments: [comment('a-1'), comment('a-2')] })],
    [answer('1', 'First'), answer('2', 'Second'), answer('3', 'Last', ['a-2'])],
  );
  expect(only!.turns.map(({ body }) => body)).toEqual([
    'Words of a-1',
    'From First',
    'From Second',
    'Words of a-2',
    'From Last',
  ]);
});
