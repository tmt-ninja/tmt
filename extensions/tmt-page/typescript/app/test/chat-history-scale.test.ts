// @vitest-environment jsdom
// Chat's cost while it mounts older turns (#8489): a turn's elements, and the turns each batch draws.
// Layout and timing stay in the browser's perf baseline; this counts what React builds.
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import type { ThreadBinding } from '../src/thread-store.js';
import type { ThreadView } from '../src/thread-records.js';
import { id } from './ask-fixtures.js';
import { setupLoadedFonts, setupPage } from './page-component.js';

vi.mock('../src/design-system.js', () => ({}));
// Counts every drawn turn, mounted or redrawn, without changing what it draws.
const drawn = vi.hoisted(() => ({ turns: 0 }));
vi.mock('../src/components/conversation-turn.js', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../src/components/conversation-turn.js')>();
  return {
    ...actual,
    ConversationTurn(props: Parameters<typeof actual.ConversationTurn>[0]) {
      drawn.turns++;
      return actual.ConversationTurn(props);
    },
  };
});
const { ChatPanel, CHAT_TURN_BATCH } = await import('../src/chat-panel.js');

// Six batches: enough to show that every batch costs the same. A thousand turns, as in the browser's
// perf baseline, took most of the test's time limit in CI (#8825).
const TURNS = 6 * CHAT_TURN_BATCH;
const unused = async () => {
  throw new Error('The scale fixture must not write or dispatch');
};
const discussion: ThreadBinding = {
  deviceId: id(4),
  create: unused,
  createChat: unused,
  reply: unused,
  edit: unused,
  setStatus: unused,
  setStatuses: unused,
  notificationFailed: unused,
  updateThread: unused,
};

/** Another person's Chat, with the turns of the perf baseline's `scrollHistory`. */
function history(): ThreadView {
  const at = String(1791946800000);
  const writer = id(7);
  const thread = {
    version: 1,
    kind: 'thread',
    pageId: id(1),
    epoch: '1',
    senderDevice: writer,
    deviceName: 'Other browser',
    revision: '1',
    deleted: false,
    createdAt: at,
    at,
    threadId: writer,
    ref: { writer, id: writer },
    anchor: null,
    resolved: false,
    comments: [],
  } as unknown as ThreadView;
  const message = (n: number) => `50000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
  thread.comments = Array.from({ length: TURNS }, (_, n) => ({
    ...thread,
    kind: 'comment',
    messageId: message(n),
    ref: { writer, id: message(n) },
    thread: thread.ref,
    body: `History turn ${n + 1}. Reading the shared page together.`,
  })) as unknown as ThreadView['comments'];
  return thread;
}

test('loading older Chat turns builds only the new turns, ten elements each, and keeps the rest', async () => {
  setupPage();
  setupLoadedFonts();
  // The window's top edge: the newest observer is the live one, as the browser's would be.
  const edges: IntersectionObserverCallback[] = [];
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(private readonly callback: IntersectionObserverCallback) {}
      observe() {
        edges.push(this.callback);
      }
      unobserve() {}
      disconnect() {
        edges.splice(edges.indexOf(this.callback), 1);
      }
    },
  );
  const root = createRoot(document.getElementById('root')!);
  onTestFinished(() => act(() => root.unmount()));
  const thread = history();
  const props = { threads: [thread], asks: [], title: 'Scale', blocked: false, discussion };
  await act(async () => root.render(createElement(ChatPanel, { ...props, close() {} })));
  const panel = document.querySelector('[data-testid="chat-panel"]')!;
  // The history's own elements: the top edge leaves with the last batch, and is not a turn's.
  const elements = () => panel.querySelectorAll('[data-testid="chat-history"] *').length;
  const turns = () => [...panel.querySelectorAll<HTMLElement>('[data-testid="comment-entry"]')];
  expect(turns()).toHaveLength(CHAT_TURN_BATCH);
  expect(drawn.turns).toBe(CHAT_TURN_BATCH);

  // A render that mounts nothing draws no turn: the reply slots every turn reads stay the same.
  drawn.turns = 0;
  await act(async () => root.render(createElement(ChatPanel, { ...props, close() {} })));
  expect(drawn.turns).toBe(0);
  expect(edges).toHaveLength(1);

  const newestTurn = turns().at(-1)!;
  const batches: { elements: number; drawn: number }[] = [];
  while (turns().length < TURNS) {
    const before = { elements: elements(), turns: turns().length };
    drawn.turns = 0;
    await act(async () =>
      edges.at(-1)!(
        [{ isIntersecting: true } as IntersectionObserverEntry],
        {} as IntersectionObserver,
      ),
    );
    const added = turns().length - before.turns;
    batches.push({ elements: (elements() - before.elements) / added, drawn: drawn.turns / added });
  }
  // The batches reach turn 1. Each draws its own turns once, at ten elements apiece: the
  // exchange that keeps the turn's place when an Ask record arrives, the article, the shared
  // bubble's message, bubble, byline, separator, time and body, the markdown body and its paragraph.
  expect(batches).toEqual(
    Array.from({ length: TURNS / CHAT_TURN_BATCH - 1 }, () => ({ elements: 10, drawn: 1 })),
  );
  // Every turn stays mounted, in history order; the first drawn turn is still the same element (#7414).
  const all = turns();
  expect(all.map((turn) => turn.dataset.messageId)).toEqual(
    thread.comments.map((comment) => comment.messageId),
  );
  expect(all.at(-1)).toBe(newestTurn);
  expect(all[0]!.querySelector('.comment-body')!.textContent).toBe(
    'History turn 1. Reading the shared page together.',
  );
  expect(all[0]!.querySelector('.tmt-chat-bubble-meta')!.textContent).toMatch(
    /^Other browser · \d+d ago$/,
  );
  // No turn carries an empty delivery row or a region of its own, and the top edge is gone.
  expect(panel.querySelectorAll('.conversation-delivery')).toHaveLength(0);
  expect(panel.querySelectorAll('section[aria-label]')).toHaveLength(0);
  expect(edges).toHaveLength(0);
});

test('a reply notification for the oldest turn mounts batch after batch until it reaches it', async () => {
  setupPage();
  setupLoadedFonts();
  // A drawn, visible Chat: jsdom has no layout, and the reveal looks only in a history that shows.
  const proto = HTMLElement.prototype;
  const clientHeight = Object.getOwnPropertyDescriptor(Element.prototype, 'clientHeight')!;
  const getClientRects = proto.getClientRects;
  Object.defineProperty(proto, 'clientHeight', { configurable: true, get: () => 600 });
  proto.getClientRects = () => [new DOMRect()] as unknown as DOMRectList;
  onTestFinished(() => {
    Reflect.deleteProperty(proto, 'clientHeight');
    Object.defineProperty(Element.prototype, 'clientHeight', clientHeight);
    proto.getClientRects = getClientRects;
  });
  const { ReplyNotificationContext } = await import('../src/reply-notification-context.js');
  const { conversationRecordKey } = await import('../src/conversation-record-key.js');
  const thread = history();
  const oldest = thread.comments[0]!;
  const revealed = vi.fn();
  const root = createRoot(document.getElementById('root')!);
  onTestFinished(() => act(() => root.unmount()));
  await act(async () =>
    root.render(
      createElement(
        ReplyNotificationContext,
        {
          value: {
            headerBottom: () => 0,
            modal() {},
            reading() {},
            current: () => true,
            revealed,
            reveal: {
              id: 'oldest',
              destination: 'Chat',
              recordKey: conversationRecordKey('comment', oldest.ref.writer, oldest.messageId),
            },
          },
        },
        createElement(ChatPanel, {
          threads: [thread],
          asks: [],
          title: 'Scale',
          blocked: false,
          discussion,
          close() {},
        }),
      ),
    ),
  );
  // Each look that misses mounts the next batch; the batch's commit looks again in a frame.
  for (let frame = 0; frame < TURNS / CHAT_TURN_BATCH + 2 && !revealed.mock.calls.length; frame++)
    await act(() => new Promise<void>((resolve) => requestAnimationFrame(() => resolve())));
  expect(revealed).toHaveBeenCalledExactlyOnceWith('oldest');
  expect(document.querySelectorAll('[data-testid="comment-entry"]')).toHaveLength(TURNS);
});
