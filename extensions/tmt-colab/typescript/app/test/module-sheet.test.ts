// @vitest-environment jsdom
import { afterEach, beforeEach, expect, test, vi } from 'vite-plus/test';
import { linkSheet, SHEET_RETRY_MS } from '../src/module-sheet.js';

const href = 'https://door.example.test/r/abcd/x/colab/assets/v/colab-module.css';
const links = () => [...document.head.querySelectorAll<HTMLLinkElement>('link')];

beforeEach(() => void vi.useFakeTimers());
afterEach(() => {
  vi.useRealTimers();
  document.head.replaceChildren();
});

test('a stylesheet that failed is asked for again in place, and is ready once it applies', async () => {
  const loaded = vi.fn();
  const sheet = linkSheet(href, loaded);
  const ready = vi.fn();
  void sheet.ready.then(ready);
  const first = sheet.link;
  first.dispatchEvent(new Event('error'));
  await vi.advanceTimersByTimeAsync(SHEET_RETRY_MS[0]!);
  expect(sheet.link).not.toBe(first);
  expect(links()).toEqual([sheet.link]);
  expect(sheet.link.href).toBe(href);
  expect(ready).not.toHaveBeenCalled();
  sheet.link.dispatchEvent(new Event('load'));
  await sheet.ready;
  expect(loaded).toHaveBeenCalledOnce();
});

test('it says so when the last try failed too', async () => {
  const sheet = linkSheet(href, vi.fn());
  const failed = expect(sheet.ready).rejects.toThrow('Page styles unavailable');
  for (const wait of SHEET_RETRY_MS) {
    sheet.link.dispatchEvent(new Event('error'));
    await vi.advanceTimersByTimeAsync(wait);
  }
  sheet.link.dispatchEvent(new Event('error'));
  await failed;
});

test('a removed stylesheet is not asked for again and keeps nobody waiting', async () => {
  const sheet = linkSheet(href, vi.fn());
  sheet.link.dispatchEvent(new Event('error'));
  sheet.remove();
  await sheet.ready;
  await vi.runAllTimersAsync();
  expect(links()).toEqual([]);
});
