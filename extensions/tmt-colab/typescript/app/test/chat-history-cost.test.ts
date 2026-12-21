// @vitest-environment jsdom
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { beforeEach, describe, expect, onTestFinished, test, vi } from 'vite-plus/test';

const turnRenders: string[] = [];

vi.mock('../src/components/conversation-turn.js', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../src/components/conversation-turn.js')>();
  return {
    ...actual,
    ConversationTurn(props: Parameters<typeof actual.ConversationTurn>[0]) {
      const id = (props as Record<string, unknown>)['data-message-id'];
      if (typeof id === 'string') turnRenders.push(id);
      return actual.ConversationTurn(props);
    },
  };
});

import { CHAT_TURN_BATCH, ChatPanel } from '../src/chat-panel.js';
import { CommentExchange } from '../src/thread-panel.js';
import type { AskBinding, PageAsk } from '../src/ask-panel.js';
import type { ThreadView } from '../src/thread-records.js';
import type { ThreadBinding } from '../src/thread-store.js';
import { destination, id, selection } from './ask-fixtures.js';

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });

class StubIntersectionObserver {
  static latest: StubIntersectionObserver | undefined;
  private callback: IntersectionObserverCallback;
  private targets = new Set<Element>();
  constructor(callback: IntersectionObserverCallback) {
    this.callback = callback;
    StubIntersectionObserver.latest = this;
  }
  observe(target: Element) {
    this.targets.add(target);
  }
  unobserve(target: Element) {
    this.targets.delete(target);
  }
  disconnect() {
    this.targets.clear();
  }
  takeRecords(): IntersectionObserverEntry[] {
    return [];
  }
  triggerIntersecting() {
    const entries = [...this.targets].map(
      (target) => ({ target, isIntersecting: true }) as IntersectionObserverEntry,
    );
    if (entries.length) this.callback(entries, this as unknown as IntersectionObserver);
  }
}

class StubResizeObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
}

function makeHistoryThread(turns: number): ThreadView {
  const at = 1791946800000;
  const threadId = id(4);
  const base = {
    version: 1 as const,
    spaceId: selection().space,
    pageId: id(1),
    epoch: '1',
    senderDevice: id(7),
    deviceName: 'Other browser',
    revision: '1',
    deleted: false,
    createdAt: String(at),
    at: String(at),
    threadId,
    ref: { writer: id(4), id: threadId },
    anchor: null,
    resolved: false,
  };
  return {
    ...base,
    kind: 'thread',
    comments: Array.from({ length: turns }, (_, index) => {
      const messageId = `50000000-0000-4000-8000-${String(index).padStart(12, '0')}`;
      return {
        ...base,
        kind: 'comment' as const,
        messageId,
        ref: { writer: id(7), id: messageId },
        thread: base.ref,
        body: `History turn ${index + 1}. Reading the shared page together.`,
        at: String(at + index * 1000),
      };
    }),
  };
}

const unused = async () => {
  throw new Error('Test fixture must not write or dispatch');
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

const askBinding: AskBinding = {
  destinations: async () => [{ ...destination(), agentName: 'astra', presence: 'active' }],
  prepare: unused,
  recheck: unused,
  sendNow: unused,
  abandon: unused,
};

async function mountChat(threads: readonly ThreadView[], asks: readonly PageAsk[] = []) {
  const host = document.createElement('div');
  document.body.append(host);
  const root = createRoot(host);
  await act(async () => {
    root.render(
      createElement(ChatPanel, {
        threads,
        asks,
        discussion,
        binding: askBinding,
        title: 'Scale test',
        blocked: false,
        close: () => {},
      }),
    );
  });
  onTestFinished(() => {
    act(() => root.unmount());
    host.remove();
  });
  return { host, root };
}

beforeEach(() => {
  turnRenders.length = 0;
  StubIntersectionObserver.latest = undefined;
  Object.defineProperty(globalThis, 'IntersectionObserver', {
    configurable: true,
    writable: true,
    value: StubIntersectionObserver,
  });
  Object.defineProperty(globalThis, 'ResizeObserver', {
    configurable: true,
    writable: true,
    value: StubResizeObserver,
  });
  Object.defineProperty(document, 'fonts', {
    configurable: true,
    value: { status: 'loaded', ready: Promise.resolve() },
  });
  if (!window.matchMedia) {
    Object.defineProperty(window, 'matchMedia', {
      configurable: true,
      writable: true,
      value: () => ({
        matches: false,
        addEventListener: () => {},
        removeEventListener: () => {},
      }),
    });
  }
});

describe('Chat history cost (#8489)', () => {
  test('1,000 turns stay lean per turn and older batches render only newly mounted turns', async () => {
    const totalTurns = 1000;
    const thread = makeHistoryThread(totalTurns);
    const { host } = await mountChat([thread]);

    const entries = () => host.querySelectorAll('[data-testid="comment-entry"]');
    const threadSection = () => host.querySelector('[data-testid="chat-thread"]')!;

    // Initial mount draws only the newest batch, once per turn (no mount-time double render).
    expect(entries()).toHaveLength(CHAT_TURN_BATCH);
    const initialRenders = turnRenders.length;

    const mountedIds = new Set([...entries()].map((el) => el.getAttribute('data-message-id')!));
    let alreadyMountedRerenders = 0;
    let maxBatchRenders = 0;
    let batches = 0;

    while (entries().length < totalTurns) {
      turnRenders.length = 0;
      const observer = StubIntersectionObserver.latest;
      expect(observer).toBeDefined();
      act(() => {
        observer!.triggerIntersecting();
      });
      batches++;
      if (turnRenders.length > maxBatchRenders) maxBatchRenders = turnRenders.length;
      for (const renderedId of turnRenders) {
        if (mountedIds.has(renderedId)) alreadyMountedRerenders++;
      }
      for (const el of entries()) mountedIds.add(el.getAttribute('data-message-id')!);
    }

    expect(batches).toBe(19);
    // #7414: all 1,000 turns remain mounted in chronological order.
    expect(entries()).toHaveLength(totalTurns);
    expect(entries()[0]!.textContent).toContain('History turn 1.');
    expect(entries()[totalTurns - 1]!.textContent).toContain('History turn 1000.');

    // Per-turn DOM element cost: cut from ~12 elements/turn to at most 7 elements/turn
    // (plus the 1 day-heading `<p><time>` pair for the thread).
    const threadElements = threadSection().querySelectorAll('*').length;
    const elementsPerTurn = (threadElements - 2) / totalTurns;

    expect({
      initialRenders,
      alreadyMountedRerenders,
      maxBatchRenders,
      elementsPerTurn,
    }).toEqual({
      initialRenders: CHAT_TURN_BATCH,
      alreadyMountedRerenders: 0,
      maxBatchRenders: CHAT_TURN_BATCH,
      elementsPerTurn: 7,
    });

    // Content, semantics, and keyboard reachability remain intact.
    const firstTurn = entries()[0]!;
    expect(firstTurn.querySelector('.tmt-chat-bubble-meta')?.textContent).toMatch(
      /Other browser · \S+/,
    );
    expect(firstTurn.querySelector('time')?.getAttribute('datetime')).toBeTruthy();
    expect(firstTurn.querySelector('.comment-body')?.textContent).toBe(
      'History turn 1. Reading the shared page together.',
    );
    const historyRegion = host.querySelector('[role="region"][aria-label="Chat"]');
    expect(historyRegion?.getAttribute('tabindex')).toBe('-1');
    expect(host.querySelector('[role="combobox"][aria-label="Message"]')).not.toBeNull();
    expect(host.querySelectorAll('.conversation-delivery')).toHaveLength(0);
  });

  test('own turns, Ask replies, and #5911 annotation DOM identity stay intact', async () => {
    const thread = makeHistoryThread(CHAT_TURN_BATCH + 10);
    const lastComment = thread.comments.at(-1)!;
    // Make the newest turn an own message with an Ask record and agent reply.
    const ownComment = {
      ...lastComment,
      ref: { writer: id(4), id: lastComment.messageId },
      senderDevice: id(4),
      deviceName: 'Browser',
    };
    const updatedThread: ThreadView = {
      ...thread,
      comments: [...thread.comments.slice(0, -1), ownComment],
    };
    const askRecord: PageAsk = {
      thread: thread.threadId,
      messageIds: [ownComment.messageId],
      operationId: id(8),
      writer: id(4),
      message: ownComment.body,
      agent: id(6),
      agentName: 'astra',
      deviceName: 'Browser',
      issuedAt: Number(ownComment.at),
      machine: id(5),
      state: 'accepted',
      canTrack: false,
      reply: 'Agent reply stays mounted across older batches.',
    };
    const { host } = await mountChat([updatedThread], [askRecord]);

    expect(host.querySelector('[data-testid="ask-panel"]')).not.toBeNull();
    expect(host.querySelectorAll('[data-testid="ask-entry"]')).toHaveLength(1);
    expect(host.querySelector('[data-testid="ask-reply"]')?.textContent).toBe(
      'Agent reply stays mounted across older batches.',
    );
    const ownEntry = host.querySelector(
      `[data-testid="comment-entry"][data-message-id="${ownComment.messageId}"]`,
    )!;
    expect(ownEntry.getAttribute('data-side')).toBe('own');
    expect(ownEntry.classList.contains('tmt-chat-message')).toBe(true);
    expect(ownEntry.querySelector('.conversation-delivery')).toBeNull();

    // Loading the older 10-turn batch must not re-render the already-mounted own/Ask turn.
    turnRenders.length = 0;
    act(() => {
      StubIntersectionObserver.latest!.triggerIntersecting();
    });
    expect(turnRenders).toHaveLength(10);
    expect(turnRenders).not.toContain(ownComment.messageId);

    // #5911: an annotation CommentExchange (allowEdit=true) keeps its .comment-body DOM node
    // when its first Ask record arrives.
    const annotationHost = document.createElement('div');
    document.body.append(annotationHost);
    const annotationRoot = createRoot(annotationHost);
    onTestFinished(() => {
      act(() => annotationRoot.unmount());
      annotationHost.remove();
    });
    const renderExchange = (asks: readonly PageAsk[]) =>
      act(() => {
        annotationRoot.render(
          createElement(CommentExchange, {
            comment: ownComment,
            thread: updatedThread,
            binding: discussion,
            ask: askBinding,
            asks,
            blocked: false,
            allowEdit: true,
            title: 'Annotation test',
          }),
        );
      });
    renderExchange([]);
    const bodyBefore = annotationHost.querySelector('.comment-body');
    expect(bodyBefore).not.toBeNull();
    renderExchange([askRecord]);
    expect(annotationHost.querySelector('.comment-body')).toBe(bodyBefore);
    expect(annotationHost.querySelector('[data-testid="ask-reply"]')?.textContent).toBe(
      'Agent reply stays mounted across older batches.',
    );
  });
});
