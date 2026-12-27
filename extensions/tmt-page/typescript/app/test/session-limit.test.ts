// @vitest-environment jsdom
import { act, createElement } from 'react';
import { createRoot } from 'react-dom/client';
import { setupPage } from './page-component.js';
import { expect, test, vi, onTestFinished } from 'vite-plus/test';
import { MountedNotice } from '../src/mounted-app.js';
import { DeviceKeyError } from '../src/keyring.js';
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

test('lost and unkept device keys name what helps and never offer a reload', () => {
  setupPage();
  const host = document.getElementById('root')!;
  const root = createRoot(host);
  onTestFinished(() => act(() => root.unmount()));
  const device = '00000000-0000-4000-8000-000000000123';
  const show = (reason: 'lost' | 'unkept') =>
    act(() =>
      root.render(
        createElement(MountedNotice, {
          state: 'failed',
          keys: new DeviceKeyError(reason, device),
        }),
      ),
    );
  const card = () => host.querySelector('main')!;
  const copy = () => card().textContent!;
  show('lost');
  const remove = copy().indexOf(`tmt remote members remove-machine ${device}`);
  expect(remove).toBeGreaterThan(copy().indexOf(text.deviceKeysLost));
  expect(copy().indexOf('tmt remote pair')).toBeGreaterThan(remove);
  expect(copy()).not.toContain(text.reload);
  show('unkept');
  expect(copy()).toContain(text.deviceKeysUnkept);
  expect(copy()).not.toContain(text.reload);
  expect(copy()).not.toContain(text.registrationFailed);
});

test('a tab that fails while Colab answers says so and offers Reload (#9434)', () => {
  setupPage();
  const host = document.getElementById('root')!;
  const root = createRoot(host);
  onTestFinished(() => act(() => root.unmount()));
  act(() => root.render(createElement(MountedNotice, { state: 'failed', stays: true })));
  const card = host.querySelector('main')!;
  expect(card.textContent).toContain(text.mountRecoveryStays);
  expect(card.textContent).not.toContain(text.mountRecoveryBody);
  expect(card.querySelector('button')?.textContent).toBe(text.reload);
});
