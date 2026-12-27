import { expect, it } from 'vite-plus/test';
import { closedKey, physicalKey } from '../src/board/keys.js';

const key = (key: string, code: string, shiftKey = false) => ({ key, code, shiftKey });

it('reads the place on the keyboard only when an input method gives another letter', () => {
  expect(physicalKey(key('ㄅ', 'Digit1'))).toBe('1');
  expect(physicalKey(key('Process', 'KeyP'))).toBe('p');
  expect(physicalKey(key('ㄆ', 'KeyQ', true))).toBe('Q');
  expect(physicalKey(key('1', 'Digit1'))).toBeUndefined();
  // Another Latin layout keeps its own letters, and a named key its meaning.
  expect(physicalKey(key('&', 'Digit1'))).toBeUndefined();
  expect(physicalKey(key('a', 'KeyQ'))).toBeUndefined();
  expect(physicalKey(key('Escape', 'Escape'))).toBeUndefined();
});

it('keeps the keys silent that lead out of the board', () => {
  const press = (code: string, more = {}) =>
    closedKey({ code, altKey: false, shiftKey: false, ctrlKey: false, metaKey: false, ...more });
  expect(press('KeyS', { metaKey: true })).toBe(true);
  expect(press('KeyP', { ctrlKey: true, shiftKey: true })).toBe(true);
  expect(press('KeyZ', { metaKey: true })).toBe(false);
  expect(press('KeyD', { metaKey: true })).toBe(false);
  expect(press('KeyP')).toBe(false);
  // A kept item has no name for a lock, a mirrored picture or a fill.
  expect(press('KeyL', { metaKey: true, shiftKey: true })).toBe(true);
  expect(press('KeyH', { shiftKey: true })).toBe(true);
  expect(press('KeyH')).toBe(false);
  expect(press('KeyF', { shiftKey: true })).toBe(true);
  expect(press('KeyF')).toBe(false);
  expect(press('KeyF', { metaKey: true })).toBe(true);
  expect(press('KeyG')).toBe(true);
  expect(press('KeyG', { metaKey: true })).toBe(false);
});
