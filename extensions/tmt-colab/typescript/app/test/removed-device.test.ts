// @vitest-environment jsdom
import { afterEach, expect, test, vi } from 'vite-plus/test';
import { ReopenFailedError } from '../src/registration.js';
import { isRemoved, leaveSpace } from '../src/removed-device.js';

afterEach(() => document.documentElement.removeAttribute('style'));

test('only what the machine said about this device counts as a removal', () => {
  for (const code of ['REMOTE_DEVICE_REVOKED', 'REMOTE_DEVICE_NOT_FOUND', 'REMOTE_GRANT_EXPIRED'])
    expect(isRemoved(new Error(code)), code).toBe(true);
  expect(isRemoved(new ReopenFailedError('revoked', new Error('refused')))).toBe(true);
  // A machine that is out of reach, or a closed connection, proves nothing.
  expect(isRemoved(new ReopenFailedError('unreachable', new Error('offline')))).toBe(false);
  for (const code of ['Sync disconnected', 'REMOTE_CLOSED', 'Page unavailable', 'DENIED'])
    expect(isRemoved(new Error(code)), code).toBe(false);
  expect(isRemoved('REMOTE_DEVICE_REVOKED')).toBe(false);
});

test('the space is out of sight before the new document comes', () => {
  const reload = vi.fn(() =>
    expect(getComputedStyle(document.documentElement).display).toBe('none'),
  );
  document.title = 'Trip · Work';
  leaveSpace(reload);
  expect(reload).toHaveBeenCalledOnce();
  expect(document.title).toBe('tmt');
});
