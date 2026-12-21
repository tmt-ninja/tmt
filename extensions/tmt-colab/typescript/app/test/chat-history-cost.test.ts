// @vitest-environment jsdom
import { act, createElement, Profiler, type ReactNode } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, expect, test, vi } from 'vite-plus/test';
import type { PageAsk } from '../src/ask-panel.js';
import type { ThreadView } from '../src/thread-records.js';
import { destination, id } from './ask-fixtures.js';
import { setupLoadedFonts, setupPage } from './page-component.js';

const counters = {
  askPanel: 0,
  conversationTurn: 0,
  markdownText: 0,
  messageText: 0,
  intersectionObserverCreated: 0,
};

vi.mock('../src/annotation-input.js', () => ({
  AnnotationInput: () => createElement('div', { 'data-testid': 'composer-stub' }),
  ArchivedDraft: () => null,
}));

vi.mock('../src/ask-panel.js', async (importOriginal) => {
  const mod = await importOriginal<typeof import('../src/ask-panel.js')>();
  return {
    ...mod,
    AskPanel: (props: Parameters<typeof mod.AskPanel>[0]) => {
      counters.askPanel += 1;
      return createElement(mod.AskPanel, props);
    },
  };
});

vi.mock('../src/components/conversation-turn.js', async (importOriginal) => {
  const mod = await importOriginal<typeof import('../src/components/conversation-turn.js')>();
  return {
    ...mod,
    ConversationTurn: (props: Parameters<typeof mod.ConversationTurn>[0]) => {
      counters.conversationTurn += 1;
      return createElement(mod.ConversationTurn, props);
    },
  };
});

vi.mock('../src/components/markdown-text.js', async (importOriginal) => {
  const mod = await importOriginal<typeof import('../src/components/markdown-text.js')>();
  return {
    ...mod,
    MarkdownText: (props: Parameters<typeof mod.MarkdownText>[0]) => {
      counters.markdownText += 1;
      return createElement(mod.MarkdownText, props);
    },
  };
});

vi.mock('../src/components/message-text.js', async (importOriginal) => {
  const mod = await importOriginal<typeof import('../src/components/message-text.js')>();
  return {
    ...mod,
    MessageText: (props: Parameters<typeof mod.MessageText>[0]) => {
      counters.messageText += 1;
      return createElement(mod.MessageText, props);
    },
  };
});

import { CHAT_TURN_BATCH, ChatPanel } from '../src/chat-panel.js';
import { ThreadSendFailureContext, type MessageSendFailure } from '../src/comment-send.js';
import { CommentExchange } from '../src/thread-panel.js';
import { ConversationPresentation } from '../src/components/conversation-presentation.js';

function resetCounters() {
  counters.askPanel = 0;
  counters.conversationTurn = 0;
  counters.markdownText = 0;
  counters.messageText = 0;
  counters.intersectionObserverCreated = 0;
}

function makeTurns(
  count: number,
  writer: string,
  options: { ownWriter?: string; withAsks?: boolean } = {},
): { threads: ThreadView[]; asks: PageAsk[] } {
  const baseTime = Date.UTC(2026, 11, 20, 12, 0, 0);
  const message = (index: number) =>
    index < 40 ? id(100 + index) : `50000000-0000-4000-8000-${String(index).padStart(12, '0')}`;
  const asks: PageAsk[] = [];
  const comments = Array.from({ length: count }, (_, index) => {
    const messageId = message(index);
    const commentWriter = options.ownWriter && index % 2 === 0 ? options.ownWriter : writer;
    if (options.withAsks && index % 5 === 0) {
      asks.push({
        thread: writer,
        messageIds: [messageId],
        operationId: `80000000-0000-4000-8000-${String(index).padStart(12, '0')}`,
        writer: commentWriter,
        message: `History turn ${index + 1}. Reading the shared page together.`,
        agent: id(6),
        agentName: 'Atlas',
        deviceName: 'Other browser',
        issuedAt: baseTime + index * 1000,
        machine: id(5),
        state: 'accepted',
        canTrack: true,
        reply: `Reply to turn ${index + 1}.`,
      });
    }
    return {
      version: 1 as const,
      kind: 'comment' as const,
      spaceId: 'a'.repeat(32),
      pageId: id(1),
      epoch: '1',
      senderDevice: commentWriter,
      revision: '1',
      deleted: false,
      deviceName: commentWriter === options.ownWriter ? 'You' : 'Other browser',
      at: String(baseTime + index * 1000),
      messageId,
      thread: { writer, id: writer },
      ref: { writer: commentWriter, id: messageId },
      body: `History turn ${index + 1}. Reading the shared page together.`,
    };
  });
  return {
    threads: [
      {
        version: 1,
        kind: 'thread',
        spaceId: 'a'.repeat(32),
        pageId: id(1),
        epoch: '1',
        senderDevice: writer,
        revision: '1',
        deleted: false,
        deviceName: 'Other browser',
        at: String(baseTime),
        createdAt: String(baseTime),
        threadId: writer,
        ref: { writer, id: writer },
        anchor: null,
        resolved: false,
        comments,
      },
    ],
    asks,
  };
}

function captureObservers() {
  const observers: Array<{ callback: IntersectionObserverCallback }> = [];
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      callback: IntersectionObserverCallback;
      constructor(callback: IntersectionObserverCallback) {
        this.callback = callback;
        observers.push(this);
        counters.intersectionObserverCreated += 1;
      }
      observe() {}
      unobserve() {}
      disconnect() {}
    },
  );
  return observers;
}

afterEach(() => {
  vi.restoreAllMocks();
});

test('1,000-turn Chat history keeps per-turn elements at 10 and per-batch work at 50', async () => {
  setupPage();
  setupLoadedFonts();
  vi.stubGlobal('location', new URL('https://example.test/colab/'));
  const observers = captureObservers();

  const host = document.getElementById('root')!;
  const root = createRoot(host);
  const { threads, asks } = makeTurns(1000, id(7));

  let profilerCommits = 0;
  const onRender = () => {
    profilerCommits += 1;
  };

  resetCounters();
  await act(async () => {
    root.render(
      createElement(
        Profiler,
        { id: 'chat-history', onRender },
        createElement(ChatPanel, {
          threads,
          asks,
          title: 'Scale test page',
          blocked: false,
          close: () => {},
        }) as ReactNode,
      ),
    );
  });

  const initialNodes = host.querySelectorAll('*').length;
  const initialTurns = host.querySelectorAll('[data-testid="comment-entry"]');
  expect(initialTurns).toHaveLength(CHAT_TURN_BATCH);
  // Single render + commit on mount (no double-render from relative-time or empty-state effects).
  expect(counters.askPanel).toBe(CHAT_TURN_BATCH);
  expect(counters.conversationTurn).toBe(CHAT_TURN_BATCH);
  expect(counters.markdownText).toBe(CHAT_TURN_BATCH);
  expect(counters.messageText).toBe(CHAT_TURN_BATCH);
  expect(profilerCommits).toBe(1);
  // One shared `.ask-panel` wrapper and zero empty `.conversation-delivery` nodes.
  expect(host.querySelectorAll('[data-testid="ask-panel"]')).toHaveLength(1);
  expect(host.querySelectorAll('.conversation-delivery')).toHaveLength(0);

  const mountedSet = new Set<Element>(initialTurns);
  const batchWork: Array<{
    batch: number;
    askPanel: number;
    conversationTurn: number;
    markdownText: number;
    messageText: number;
    keptIdentity: boolean;
  }> = [];

  for (let batch = 1; batch <= 19; batch++) {
    resetCounters();
    profilerCommits = 0;
    const latestObserver = observers.at(-1);
    expect(latestObserver, `observer before batch ${batch}`).toBeDefined();
    await act(async () => {
      latestObserver!.callback(
        [{ isIntersecting: true } as IntersectionObserverEntry],
        latestObserver as unknown as IntersectionObserver,
      );
    });
    const currentTurns = host.querySelectorAll('[data-testid="comment-entry"]');
    const keptIdentity = [...mountedSet].every((node) => node.isConnected);
    for (const node of currentTurns) mountedSet.add(node);
    batchWork.push({
      batch,
      askPanel: counters.askPanel,
      conversationTurn: counters.conversationTurn,
      markdownText: counters.markdownText,
      messageText: counters.messageText,
      keptIdentity,
    });
  }

  const totalTurns = host.querySelectorAll('[data-testid="comment-entry"]').length;
  const totalNodes = host.querySelectorAll('*').length;
  const elementsPerTurn = (totalNodes - initialNodes) / (totalTurns - initialTurns.length);

  // #7414 keep-mounted invariant: every turn stays mounted with the same DOM node and in order.
  expect(totalTurns).toBe(1000);
  expect(batchWork.every((s) => s.keptIdentity)).toBe(true);
  const bodies = [...host.querySelectorAll('[data-testid="comment-entry"]')].map(
    (node) => node.querySelector('.markdown-body')?.textContent ?? '',
  );
  expect(bodies[0]).toContain('History turn 1.');
  expect(bodies[999]).toContain('History turn 1000.');

  // Loading one older batch of 50 turns renders only the 50 new turns, never already-mounted ones.
  for (const row of batchWork) {
    expect(row.askPanel, `batch ${row.batch} askPanel`).toBe(CHAT_TURN_BATCH);
    expect(row.conversationTurn, `batch ${row.batch} conversationTurn`).toBe(CHAT_TURN_BATCH);
    expect(row.markdownText, `batch ${row.batch} markdownText`).toBe(CHAT_TURN_BATCH);
    expect(row.messageText, `batch ${row.batch} messageText`).toBe(CHAT_TURN_BATCH);
  }
  // Cut from 12 elements per plain turn to 10 by removing per-turn .ask-panel and empty .conversation-delivery.
  expect(elementsPerTurn).toBeLessThanOrEqual(10);
  expect(host.querySelectorAll('[data-testid="ask-panel"]')).toHaveLength(1);
  expect(host.querySelectorAll('.conversation-delivery')).toHaveLength(0);

  act(() => root.unmount());
});

test('1,000-turn Chat history with mixed authors and Ask replies only renders the new batch', async () => {
  setupPage();
  setupLoadedFonts();
  vi.stubGlobal('location', new URL('https://example.test/colab/'));
  const observers = captureObservers();

  const host = document.getElementById('root')!;
  const root = createRoot(host);
  const writer = id(7);
  const ownWriter = id(4);
  const { threads, asks } = makeTurns(1000, writer, { ownWriter, withAsks: true });

  await act(async () => {
    root.render(
      createElement(ChatPanel, {
        threads,
        asks,
        discussion: { deviceId: ownWriter } as Parameters<typeof ChatPanel>[0]['discussion'],
        title: 'Mixed scale page',
        blocked: false,
        close: () => {},
      }),
    );
  });

  // Load several batches deep into history (200 -> 250 -> 300 -> 350 -> 400 turns).
  for (let batch = 1; batch <= 7; batch++) {
    resetCounters();
    const latestObserver = observers.at(-1)!;
    await act(async () => {
      latestObserver.callback(
        [{ isIntersecting: true } as IntersectionObserverEntry],
        latestObserver as unknown as IntersectionObserver,
      );
    });
    // Every batch has 50 user turns and 10 Ask replies (index % 5 === 0) = 60 ConversationTurn renders.
    expect(counters.askPanel, `mixed batch ${batch} askPanel`).toBe(CHAT_TURN_BATCH);
    expect(counters.conversationTurn, `mixed batch ${batch} conversationTurn`).toBe(60);
    expect(counters.markdownText, `mixed batch ${batch} markdownText`).toBe(60);
  }

  expect(host.querySelectorAll('[data-testid="ask-panel"]')).toHaveLength(1);
  expect(host.querySelectorAll('.conversation-delivery')).toHaveLength(0);
  expect(host.querySelectorAll('[data-testid="ask-reply"]')).toHaveLength(80);
  act(() => root.unmount());
});

test('a comment keeps its DOM element when its first Ask record arrives (#5911)', async () => {
  setupPage();
  setupLoadedFonts();
  vi.stubGlobal('location', new URL('https://example.test/colab/'));
  vi.stubGlobal('CSS', { escape: (value: string) => value.replace(/["\\]/g, '\\$&') });
  vi.stubGlobal('matchMedia', () => Object.assign(new EventTarget(), { matches: true }));

  const host = document.getElementById('root')!;
  const root = createRoot(host);
  const writer = id(4);
  const { threads } = makeTurns(1, writer);
  const thread = threads[0];
  const comment = thread.comments[0];
  const ask: PageAsk = {
    thread: writer,
    messageIds: [comment.messageId],
    operationId: id(21),
    writer,
    message: comment.body,
    agent: id(6),
    agentName: 'Atlas',
    deviceName: 'You',
    issuedAt: Number(comment.at),
    machine: id(5),
    state: 'accepted',
    canTrack: true,
    reply: 'First reply.',
  };

  await act(async () => {
    root.render(
      createElement(ChatPanel, {
        threads,
        asks: [],
        title: 'First ask page',
        blocked: false,
        close: () => {},
      }),
    );
  });
  const beforeArticle = host.querySelector('[data-testid="comment-entry"]')!;
  const beforeBody = beforeArticle.querySelector('.comment-body')!;

  await act(async () => {
    root.render(
      createElement(ChatPanel, {
        threads,
        asks: [ask],
        title: 'First ask page',
        blocked: false,
        close: () => {},
      }),
    );
  });
  const afterArticle = host.querySelector('[data-testid="comment-entry"]')!;
  const afterBody = afterArticle.querySelector('.comment-body')!;
  expect(afterArticle).toBe(beforeArticle);
  expect(afterBody).toBe(beforeBody);
  expect(host.querySelector('[data-testid="ask-reply"]')?.textContent).toBe('First reply.');
  expect(host.querySelectorAll('[data-testid="ask-panel"]')).toHaveLength(1);
  act(() => root.unmount());
});

test('a Chat send failure still renders its .conversation-delivery row', async () => {
  setupPage();
  setupLoadedFonts();
  vi.stubGlobal('location', new URL('https://example.test/colab/'));

  const host = document.getElementById('root')!;
  const root = createRoot(host);
  const writer = id(4);
  const { threads } = makeTurns(1, writer);
  const thread = threads[0];
  const comment = thread.comments[0];
  const failure: MessageSendFailure = {
    message: comment.messageId,
    agent: 'Atlas',
    recipient: destination(),
    stage: 'prepare',
    uncertain: false,
    input: {
      quote: '',
      comment: comment.body,
      title: 'Failure page',
      url: 'https://example.test/colab/',
      context: {
        thread: thread.ref,
        message: comment.ref,
        threadRevision: thread.revision,
        messageRevision: comment.revision,
        conversation: { comments: [], replies: [] },
      },
    },
  };

  await act(async () => {
    root.render(
      createElement(
        ConversationPresentation.Provider,
        { value: 'chat' },
        createElement(
          ThreadSendFailureContext.Provider,
          {
            value: {
              entries: [failure],
              record() {},
              retry: () => ({ pending: false, begin: () => false, end() {} }),
              settle() {},
            },
          },
          createElement(CommentExchange, {
            comment,
            thread,
            asks: [],
            blocked: false,
            title: 'Failure page',
          }),
        ),
      ),
    );
  });

  expect(host.querySelectorAll('.conversation-delivery')).toHaveLength(1);
  expect(host.querySelectorAll('.chat-send-failures')).toHaveLength(1);
  expect(host.querySelector('[data-testid="recipient-failure"]')?.textContent).toContain('Atlas');
  act(() => root.unmount());
});
