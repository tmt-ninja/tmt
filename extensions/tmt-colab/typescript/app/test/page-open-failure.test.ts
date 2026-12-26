// @vitest-environment jsdom
import { act } from 'react';
import { expect, onTestFinished, test, vi } from 'vite-plus/test';
import { setupPage } from './page-component.js';
import { mount, ID } from './page-reentry-browser.js';

vi.mock('../src/design-system.js', () => ({
  BUILT_IN_SYSTEM: undefined,
  followedSystem: () => undefined,
  loadDesignFrame: async () => {},
  pinContent: () => '',
  readerDesignSystem: () => undefined,
}));
// Off, the page has no mount to ask, as in a fixture: no failure is waited out.
const probe = vi.hoisted(() => ({ on: false, answers: true }));
vi.mock('../src/mount-probe.js', () => ({ mountAnswers: async () => probe.answers }));
vi.mock('../src/bootstrap.js', async (original) => ({
  ...(await original<object>()),
  mountUrl() {
    if (!probe.on) throw new Error('No mount');
    return new URL('http://localhost/r/abcdefghijklmnop/x/colab/');
  },
}));
// A fault as the page is drawn, after its read.
const drawing = vi.hoisted(() => ({ fails: false }));
vi.mock('../src/panel-push.js', async (original) => {
  const real = await original<typeof import('../src/panel-push.js')>();
  return {
    ...real,
    usePanelPush(...args: Parameters<typeof real.usePanelPush>) {
      if (drawing.fails) throw new TypeError('undefined is not a function');
      return real.usePanelPush(...args);
    },
  };
});

async function openFailing(message: string | Error) {
  setupPage();
  await act(async () => {
    const dispose = await mount();
    onTestFinished(() => {
      act(dispose);
      delete window.failPages;
    });
  });
  const app = document.querySelector('#reentry-fixture')!;
  const alpha = Array.from(app.querySelectorAll('a')).find((a) => a.textContent === 'Alpha plan')!;
  window.failPages = message;
  await act(async () => alpha.click());
  expect(window.pageOpens).toEqual([ID.alpha]);
  return app;
}
async function failOpen(message: string) {
  const app = await openFailing(message);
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
test('a browser that is not paired any more keeps only the notice and how to pair again', async () => {
  const app = await openFailing('REMOTE_DEVICE_REVOKED');
  const alert = app.querySelector('[role=alert]')!;
  expect(alert.textContent).toContain('failed');
  expect(alert.textContent).toContain("This browser's pairing was removed.");
  expect(alert.textContent).toContain('tmt remote pair');
  expect(alert.querySelector('h2')?.textContent).toBe('Access ended');
  // The sentence says it once; no code repeats it.
  expect(alert.querySelector('[data-failure-reference]')).toBeNull();
  expect(app.textContent).not.toContain('Alpha plan');
  // Every other view of the space shows the same notice, so only a new document helps.
  expect([...app.querySelectorAll('button')].map((b) => b.textContent)).toContain('Reload');
  expect([...alert.querySelectorAll('a')]).toEqual([]);
  expect(document.title).toBe('Work');
});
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

const waits = 'This view will come back on its own.';
/** One second at a time, so that each answer is drawn before the next wait. */
async function pass(seconds: number) {
  for (let second = 0; second < seconds; second++)
    await act(async () => void (await vi.advanceTimersByTimeAsync(1_000)));
}
let hours = 0;
function waiting(answers: boolean) {
  vi.useFakeTimers();
  // The app remembers for a minute how long a view waited: each test is an hour after the last.
  vi.setSystemTime(Date.now() + ++hours * 3_600_000);
  Object.assign(probe, { on: true, answers });
  onTestFinished(() => void Object.assign(probe, { on: false, answers: true }));
}

test('a page whose own code fails says so and offers Reload while Colab answers (#9434)', async () => {
  waiting(true);
  const app = await openFailing(new TypeError('undefined is not a function'));
  // Tried again after 1, 2, 4 and 8 seconds: until the last of them it may still be a stop.
  await pass(14);
  expect(app.textContent).toContain(waits);
  await pass(6);
  const opens = window.pageOpens.length;
  expect(opens).toBeGreaterThanOrEqual(5);
  expect(app.textContent).not.toContain(waits);
  expect(app.textContent).toContain('this view failed each time it was tried');
  expect([...app.querySelectorAll('button')].map((b) => b.textContent)).toContain('Reload');
  await pass(120);
  expect(window.pageOpens).toHaveLength(opens);
});

test('a page opens by itself after a long stop, however often it stops (#9434)', async () => {
  waiting(false);
  const app = await openFailing(new TypeError('Failed to fetch'));
  // Each stop is waited out and cuts the open that follows it, more often than a fault may fail.
  for (let stop = 2; stop <= 9; stop++) {
    await pass(120);
    expect(app.textContent).toContain(waits);
    probe.answers = true;
    await pass(30);
    probe.answers = false;
    expect(window.pageOpens.length).toBeGreaterThanOrEqual(stop);
  }
  expect(app.textContent).toContain(waits);
  delete window.failPages;
  probe.answers = true;
  await pass(30);
  expect(app.querySelector('[data-testid=page-open-failure]')).toBeNull();
  expect(app.textContent).not.toContain(waits);
});

test('a page that opened and then stops is waited out, whatever failed before (#9434)', async () => {
  waiting(true);
  const app = await openFailing(new TypeError('Failed to fetch'));
  // The next answered failure would end the wait.
  await pass(14);
  expect(app.textContent).toContain(waits);
  delete window.failPages;
  await pass(10);
  expect(app.textContent).not.toContain(waits);
  // Away and back within the minute, now with Colab down and the same error.
  probe.answers = false;
  window.failPages = new TypeError('Failed to fetch');
  await act(async () => history.back());
  await pass(2);
  await act(async () => history.forward());
  await pass(2);
  expect(app.textContent).toContain(waits);
  delete window.failPages;
  probe.answers = true;
  await pass(60);
  expect(app.querySelector('[data-testid=page-open-failure]')).toBeNull();
  expect(app.textContent).not.toContain(waits);
});

test('a page that fails each time it is drawn stops saying that it comes back (#9434)', async () => {
  waiting(true);
  onTestFinished(() => void (drawing.fails = false));
  drawing.fails = true;
  const app = await openFailing('');
  await pass(30);
  expect(app.textContent).toContain('this view failed each time it was tried');
  expect(app.textContent).not.toContain(waits);
});
