// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vite-plus/test';
import {
  chatOf,
  closeBoard,
  drawOn,
  onPage,
  registerBox,
  setChat,
  takeWaiting,
  type Drawing,
} from '../src/board/boards.js';

// "Draw on this" with Chat closed: the drawing waits for the Chat that this device writes in (#9479).
const drawing: Drawing = { file: new Blob(['x']), name: 'x.png', size: [1, 1] };
const own = 'thread:here:chat';
const drawn = async () => {
  await Promise.resolve();
  return takeWaiting().drawing;
};
let undo: (() => void)[] = [];
function start(chat: string | undefined) {
  vi.stubGlobal('matchMedia', () => ({ matches: false }));
  const show = vi.fn();
  undo = [onPage('page', show, () => {}), () => setChat(undefined)];
  setChat(chat);
  return show;
}
const box = (key: string, label: string) => void undo.push(registerBox({ key, label }, () => {}));
afterEach(() => {
  closeBoard();
  for (const back of undo) back();
  vi.unstubAllGlobals();
});

it('waits for its own conversation, not for the first message box that comes', async () => {
  const show = start(own);
  expect(drawOn(drawing)).toBe(true);
  expect(show).toHaveBeenCalledOnce();
  box('thread:there:chat', 'Chat');
  box('thread:here:comment', 'Comment');
  expect(await drawn()).toBeUndefined();
  box(own, 'Chat');
  expect(await drawn()).toBe(drawing);
});

it('goes nowhere while this device has no Chat about the topic', async () => {
  const show = start(undefined);
  expect(drawOn(drawing)).toBe(false);
  expect(show).not.toHaveBeenCalled();
  box('thread:here:comment', 'Comment');
  expect(await drawn()).toBeUndefined();
});

it("waits for the page's Chat on a page", async () => {
  start(chatOf('page').key);
  expect(drawOn(drawing)).toBe(true);
  box(chatOf('page').key, 'Chat');
  expect(await drawn()).toBe(drawing);
});
