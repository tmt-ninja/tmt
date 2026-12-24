import { expect, test } from 'vite-plus/test';
import {
  advance,
  FADE_MS,
  HOLD_MS,
  SHOW_MS,
  UPDATED_MS,
  type Changed,
  type Visit,
} from '../src/block-lock-visits.js';

const holder = { id: 'a', name: 'gui-claude' };
const lock = (...blocks: string[]) => [{ id: 'lock', holder, blocks }] as never;
/** One agent's visit, stepped by hand. */
function visit() {
  let visits: ReadonlyMap<string, Visit> = new Map();
  const changed: Changed = new Map();
  return {
    changed,
    step(locks: never, now: number) {
      const step = advance(visits, locks, changed, now);
      visits = step.visits;
      const own = visits.get('a');
      return { ...step, key: own?.key, state: own?.state, shown: [...(own?.shown ?? [])] };
    },
  };
}
const none = [] as never;

test('a lock shows after a second, turns to updated in place, and fades once', () => {
  const { changed, step } = visit();
  const start = step(lock('a', 'b'), 0);
  expect(start).toMatchObject({ state: 'hidden', next: SHOW_MS });
  const shown = step(lock('a', 'b'), SHOW_MS);
  expect(shown).toMatchObject({ state: 'working', shown: ['a', 'b'], next: undefined });
  changed.set('b', 'b').set('new', 'b');
  const done = step(none, 5000);
  // The same mark around the same blocks, and the one the agent added.
  expect(done).toMatchObject({ key: shown.key, state: 'updated', shown: ['a', 'b', 'new'] });
  expect(changed.size).toBe(0);
  expect(step(none, 5000 + HOLD_MS).left).toEqual([{ holder, blocks: ['a', 'b'] }]);
  expect(step(none, 5000 + UPDATED_MS)).toMatchObject({ state: 'leaving', left: [] });
  expect(step(none, 5000 + UPDATED_MS + FADE_MS).visits.size).toBe(0);
});

test('quick changes one after another are one updated mark', () => {
  const { changed, step } = visit();
  const states = [];
  for (const [at, block] of ['a', 'b', 'c'].entries()) {
    states.push(step(lock(block), at * 900).state);
    changed.set(block, block);
    states.push(step(none, at * 900 + 400).state);
  }
  expect(states).toEqual(['hidden', 'updated', 'updated', 'updated', 'updated', 'updated']);
  expect(step(none, 2300).shown).toEqual(['a', 'b', 'c']);
});

test('a lock given up without a change ends quietly', () => {
  const { step } = visit();
  step(lock('a'), 0);
  expect(step(none, 400).state).toBe('hidden');
  expect(step(none, 400 + HOLD_MS)).toMatchObject({ left: [{ holder, blocks: ['a'] }] });
  step(lock('a'), 5000);
  expect(step(lock('a'), 5000 + SHOW_MS).state).toBe('working');
  expect(step(none, 8000).state).toBe('working');
  expect(step(none, 8000 + HOLD_MS).state).toBe('leaving');
});

test('a change waits for its own lock to be let go', () => {
  const { changed, step } = visit();
  step(lock('a'), 0);
  step(lock('a'), SHOW_MS);
  changed.set('a', 'a').set('x', 'other');
  expect(step(lock('a'), 2000).state).toBe('working');
  expect(step(none, 2100).state).toBe('updated');
  expect([...changed.keys()]).toEqual(['x']);
});

test('a slow change among quick ones keeps the updated mark until its own result', () => {
  const { changed, step } = visit();
  step(lock('a'), 0);
  changed.set('a', 'a');
  expect(step(none, 400).state).toBe('updated');
  step(lock('b'), 600);
  // Longer than a lock needs to show, but the last result still has its time.
  expect(step(lock('b'), 600 + SHOW_MS)).toMatchObject({
    state: 'updated',
    next: 400 + UPDATED_MS,
  });
  changed.set('b', 'b');
  expect(step(none, 2500)).toMatchObject({ state: 'updated', shown: ['a', 'b'] });
  // One that goes on after that shows as work, with nothing between.
  step(lock('c'), 3000);
  expect(step(lock('c'), 2500 + UPDATED_MS)).toMatchObject({ state: 'working', shown: ['c'] });
});
