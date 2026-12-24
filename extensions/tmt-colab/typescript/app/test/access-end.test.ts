import { expect, test, vi } from 'vite-plus/test';
import { AccessEnd, accessEnd, pairingEnded, shareAccessEnd } from '../src/access-end.js';
import { ReopenFailedError } from '../src/registration.js';
import type { PageTransport } from '../src/transport.js';

test('only what the machine said about this browser ends its access', () => {
  for (const code of ['REMOTE_DEVICE_REVOKED', 'REMOTE_DEVICE_NOT_FOUND', 'REMOTE_GRANT_EXPIRED'])
    expect(pairingEnded(new Error(code)), code).toBe(true);
  expect(pairingEnded(new ReopenFailedError('revoked'))).toBe(true);
  // A machine out of reach or a closed connection proves nothing.
  expect(pairingEnded(new ReopenFailedError('unreachable'))).toBe(false);
  for (const code of ['Sync disconnected', 'REMOTE_CLOSED', 'Page unavailable', 'DENIED'])
    expect(pairingEnded(new Error(code)), code).toBe(false);
  expect(pairingEnded('REMOTE_DEVICE_REVOKED')).toBe(false);
});

test('everyone who shows something of the space hears of the end once', () => {
  const access = new AccessEnd();
  const [page, left] = [vi.fn(), vi.fn()];
  access.subscribe(page);
  access.subscribe(left)();
  const first = new Error('REMOTE_DEVICE_REVOKED');
  access.end(first);
  access.end(new Error('REMOTE_GRANT_EXPIRED'));
  expect(page).toHaveBeenCalledOnce();
  expect(left).not.toHaveBeenCalled();
  expect(access.error()).toBe(first);
});

test('a transport without its own end keeps one for its window', () => {
  const plain = {} as PageTransport;
  expect(accessEnd(plain)).toBe(accessEnd(plain));
  const access = new AccessEnd();
  expect(accessEnd({ access } as PageTransport)).toBe(access);
});

test('every tab follows the pairing', async () => {
  const lifetime = new AbortController();
  const [first, second, other] = [new AccessEnd(), new AccessEnd(), new AccessEnd()];
  shareAccessEnd(first, 'one', lifetime.signal);
  shareAccessEnd(second, 'one', lifetime.signal);
  shareAccessEnd(other, 'two', lifetime.signal);
  first.end(new ReopenFailedError('expired'));
  await vi.waitFor(() => expect(second.error()?.message).toBe('REMOTE_GRANT_EXPIRED'));
  expect(pairingEnded(second.error())).toBe(true);
  expect(other.error()).toBeUndefined();
  // Something else on the channel ends nothing.
  const channel = new BroadcastChannel('tmt-access-two');
  channel.postMessage('Page unavailable');
  channel.postMessage({ code: 'REMOTE_DEVICE_REVOKED' });
  channel.postMessage('REMOTE_DEVICE_REVOKED');
  await vi.waitFor(() => expect(other.error()?.message).toBe('REMOTE_DEVICE_REVOKED'));
  channel.close();
  lifetime.abort();
});
