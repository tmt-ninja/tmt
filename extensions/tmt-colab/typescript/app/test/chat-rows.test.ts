import { expect, it } from 'vite-plus/test';
import { chatRows } from '../src/chat-panel.js';
import { compactRelativeTime } from '../src/display-time.js';
import { chatTime, type ThreadView } from '../src/thread-records.js';

const thread = (writer: string, ...at: number[]) =>
  ({
    ref: { writer, id: writer },
    comments: at.map((value, n) => ({ messageId: `${writer}${n}`, at: String(value) })),
  }) as unknown as ThreadView;
const order = (...chats: ThreadView[]) => chatRows(chats).map(({ comment }) => comment.messageId);

it('puts the turns of every device into one order by time, whichever device comes first (#9369)', () => {
  const [a, b] = [thread('a', 10, 30, 50), thread('b', 20, 40)];
  expect(order(a, b)).toEqual(['a0', 'b0', 'a1', 'b1', 'a2']);
  expect(order(b, a)).toEqual(['a0', 'b0', 'a1', 'b1', 'a2']);
});

it("keeps a device's own turns in order when its clock went back", () => {
  expect(order(thread('a', 30, 10, 40), thread('b', 20, 35))).toEqual([
    'b0',
    'a0',
    'a1',
    'b1',
    'a2',
  ]);
});

it('a message is never earlier than the newest one its sender has, whatever its clock says', () => {
  const chats = [thread('a', 10, 500), thread('b', 20)].map((view) => ({
    ...view,
    threadId: view.ref.writer,
    anchor: null,
  }));
  expect(chatTime(chats, 300)).toBe(501);
  expect(chatTime(chats, 900)).toBe(900);
  expect(chatTime([], 300)).toBe(300);
  // The latest time a record may carry leaves room for the next message all the same.
  const last = 8_640_000_000_000_000;
  chats[1]!.comments[0] = { ...chats[1]!.comments[0]!, at: String(last) };
  expect(chatTime(chats, 300)).toBe(last);
});

it('a later revision of a message leaves it in its place', () => {
  const [a, b] = [thread('a', 90), thread('b', 20)];
  a.comments[0] = { ...a.comments[0]!, sentAt: '10' };
  expect(order(b, a)).toEqual(['a0', 'b0']);
});

it('no time is shown as one that is still to come', () => {
  expect(compactRelativeTime(10 * 60_000, 1)).toBe('just now');
  expect(compactRelativeTime(1, 10 * 60_000)).toBe('10m ago');
});
