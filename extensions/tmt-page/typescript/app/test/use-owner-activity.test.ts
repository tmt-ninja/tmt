// @vitest-environment jsdom
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vite-plus/test';
import { setSuspended } from '../src/page-visibility.js';
import type { PageTransport } from '../src/transport.js';
import { useOwnerActivity } from '../src/use-owner-activity.js';
import type { WorkItem } from '../src/work-home-model.js';

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
beforeEach(() => void vi.useFakeTimers());
afterEach(() => void vi.useRealTimers());

const items = [{ owner: { id: 'cedar', name: 'Cedar' }, status: 'unchecked' }] as WorkItem[];
const working = { cedar: { state: 'working', lastActivityMs: null, observedAtMs: 1 } };

/** Shows a list whose activity reads end as `answers` say, the last one for good. */
async function shown(...answers: (object | 'fails')[]) {
  const workActivity = vi.fn(async () => {
    const answer = answers.length > 1 ? answers.shift()! : answers[0]!;
    if (answer === 'fails') throw new Error('unavailable');
    return answer;
  });
  const transport = { workActivity } as unknown as PageTransport;
  const reread = vi.fn(() => draw());
  const root = createRoot(document.createElement('div'));
  function List({ listed }: { listed: object }) {
    useOwnerActivity(transport, items, listed, reread);
    return null;
  }
  // Each read of the list is another list.
  const draw = () => root.render(createElement(List, { listed: {} }));
  await act(async () => draw());
  return {
    reads: () => workActivity.mock.calls.length,
    lists: () => reread.mock.calls.length,
    pass: (ms: number) => act(async () => void (await vi.advanceTimersByTimeAsync(ms))),
    leave: () => act(async () => root.unmount()),
  };
}

for (const [what, answer] of [
  ['failed', 'fails'],
  ['says nothing of an agent', {}],
] as const)
  it(`an activity read that ${what} is made again soon, and the list hears of it (#9811)`, async () => {
    const list = await shown(answer, working);
    expect(list.reads()).toBe(1);
    const before = list.lists();
    await list.pass(2_000);
    expect(list.reads()).toBe(2);
    expect(list.lists()).toBe(before + 1);
    // It has all it asked for: nothing polls.
    await list.pass(600_000);
    expect(list.reads()).toBe(2);
    await list.leave();
  });

it('an agent that nobody knows is asked for a few times only, and not once the list is left', async () => {
  const list = await shown({});
  await list.pass(600_000);
  expect(list.reads()).toBe(4);
  await list.leave();
  const left = await shown('fails');
  await left.leave();
  await left.pass(600_000);
  expect(left.reads()).toBe(1);
});

it('a list that has every agent reads once', async () => {
  const list = await shown(working);
  await list.pass(600_000);
  expect(list.reads()).toBe(1);
  await list.leave();
});

it('a list out of sight asks when it is shown again', async () => {
  const list = await shown('fails', working);
  setSuspended(true);
  await list.pass(600_000);
  expect(list.reads()).toBe(1);
  await act(async () => setSuspended(false));
  expect(list.reads()).toBe(2);
  await list.leave();
});
