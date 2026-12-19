// @vitest-environment jsdom
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { setupPage } from './page-component.js';
import { expect, test, vi, onTestFinished } from 'vite-plus/test';
import { MountedNotice } from '../src/mounted-app.js';
import { SessionLimitError } from '../src/session-limit-error.js';
import { text } from '../src/strings.js';

vi.mock('../src/design-system.js', () => ({}));

test('a refused open gives the cause, close remedy and next session limit in order', () => {
  const settings = 'https://127.0.0.1:9000/settings';
  setupPage();
  const host = document.getElementById('root')!;
  const root = createRoot(host);
  onTestFinished(() => act(() => root.unmount()));
  act(() =>
    root.render(
      createElement(MountedNotice, { state: 'failed', limit: new SessionLimitError(2, settings) }),
    ),
  );
  const card = host.querySelector('main')!;
  const copy = card.textContent!;
  const reason = copy.indexOf(text.sessionLimitReached(2));
  const close = copy.indexOf(text.sessionLimitClose);
  const command = copy.indexOf(text.sessionLimitCommand);
  expect(reason).toBeGreaterThan(-1);
  expect(close).toBeGreaterThan(reason);
  expect(command).toBeGreaterThan(close);
  expect(copy.indexOf('tmt remote settings sessions-per-device 3')).toBeGreaterThan(command);
  expect(copy).not.toContain(text.registrationFailed);
  expect(card.querySelector('a')?.getAttribute('href')).toBe(settings);
});
