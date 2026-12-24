// @vitest-environment jsdom
import { act } from 'react';
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import { setupPage } from './page-component.js';
import { mount, ID } from './page-reentry-browser.js';

vi.mock('../src/design-system.js', () => ({}));

async function failOpen(message: string) {
  setupPage();
  await act(async () => {
    const dispose = await mount();
    onTestFinished(() => {
      act(dispose);
      delete window.failPages;
    });
  });
  await act(() => vi.dynamicImportSettled());
  const app = document.querySelector('#reentry-fixture')!;
  const alpha = Array.from(app.querySelectorAll('a')).find((a) => a.textContent === 'Alpha plan')!;
  window.failPages = message;
  await act(async () => alpha.click());
  expect(window.pageOpens).toEqual([ID.alpha]);
  const back = Array.from(app.querySelectorAll('a[href]')).find(
    (a) => a.textContent === 'Return to space',
  );
  expect(back).toBeDefined();
  return {
    card: app.querySelector('[data-testid=page-open-failure]'),
    alert: app.querySelector('[role=alert]'),
    title: app.querySelector('h1')?.textContent,
    retry: Array.from(app.querySelectorAll('button')).find((b) => b.textContent === 'Retry'),
  };
}
for (const message of [
  'Sync disconnected',
  'INVALID',
  'Remote session ended',
  'Something nobody classified',
]) {
  test(`${message} shows a retry and puts the technical detail in the reference`, async () => {
    const { card, alert, title, retry } = await failOpen(message);
    expect(card?.textContent).toContain('This page could not open.');
    expect(card?.textContent).toContain('The page did not finish opening. Try again.');
    expect(retry?.getAttribute('data-variant')).toBe('primary');
    expect(card?.querySelector('[data-failure-reference]')?.textContent).toBe(message);
    expect(card?.textContent).not.toContain('failed');
    expect(alert).toBeNull();
    expect(title).toBe('This page could not open.');
  });
}
for (const [message, sentence, label] of [
  ['Access ended', 'Your access to this page ended.', 'Access denied'],
  ['REMOTE_DEVICE_REVOKED', "This browser's pairing was removed.", 'Pairing removed'],
  ['Page unavailable', 'This page is unavailable.', 'Page unavailable'],
] as const) {
  test(`${message} names the refusal and offers no retry`, async () => {
    const { alert, retry } = await failOpen(message);
    expect(alert?.textContent).toContain('Page unavailable');
    expect(alert?.textContent).toContain('failed');
    expect(alert?.textContent).toContain(sentence);
    const reference = alert?.querySelector('[data-failure-reference]');
    expect(reference?.textContent).toBe(label);
    expect(reference?.getAttribute('title')).toBe(message);
    expect(retry).toBeUndefined();
  });
}
test('a page over the read limit offers export instead of retry', async () => {
  const { card, title, retry } = await failOpen('CAPACITY');
  expect(card?.textContent).toContain('This page is too large to open here.');
  expect(card?.textContent).toContain(
    'Export it with tmt colab export and open the copy as a new page.',
  );
  expect(retry).toBeUndefined();
  expect(card?.querySelector('[data-failure-reference]')?.textContent).toBe('Page too large');
  expect(title).toBe('This page is too large to open here.');
});
