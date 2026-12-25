// @vitest-environment jsdom
import { afterEach, expect, it, vi } from 'vite-plus/test';
import {
  connectionNotice,
  drawPairingNotice,
  endedPairing,
  pairingNotice,
} from '../src/pairing-notice.js';
import { ReopenSessionError, type ReopenSessionReason } from '../src/session-reopen.js';

const failed = (reason: ReopenSessionReason) => new ReopenSessionError(reason, 'admission-refused');

afterEach(() => vi.unstubAllGlobals());

it('names an ended pairing only by the refusal that proves it', () => {
  expect(endedPairing(failed('revoked'))).toBe("This browser's pairing was removed.");
  expect(endedPairing(failed('expired'))).toBe("This browser's pairing expired.");
  for (const error of [undefined, new Error('unreachable'), failed('unreachable')])
    expect(endedPairing(error)).toBeUndefined();
});

it('says what to run for this entry, and leaves the pairing page to the own machine', () => {
  const removed = "This browser's pairing was removed.";
  expect(pairingNotice('Work', removed, true)).toMatchObject({
    title: 'Access ended',
    lead: 'Pair again with:',
    command: 'tmt remote members invite Phone --role owner --confirm',
  });
  expect(pairingNotice('Work', removed, false)?.command).toBe('tmt remote pair');
  expect(pairingNotice('Work', undefined, true)?.title).toBe('Not paired');
  expect(pairingNotice('Work', undefined, false)).toBeUndefined();
});

it('draws one title and a command whose words stay whole', () => {
  vi.stubGlobal('matchMedia', () => ({ matches: true }));
  const words = pairingNotice('Work', "This browser's pairing was removed.", true)!;
  const notice = drawPairingNotice('Work', words);
  expect([...notice.querySelectorAll('h1, h2')].map((node) => node.textContent)).toEqual([
    'Access ended',
  ]);
  const code = notice.querySelector('.tmt-ui-command-text code')!;
  expect(code.textContent).toBe(words.command);
  expect([...code.querySelectorAll('span')].map((node) => node.textContent)).toEqual([
    '--role',
    '--confirm',
  ]);
  expect(notice.querySelector('button')?.textContent).toBe('Reload');
});

it('offers another try, not a new pairing, for a failure that says nothing about the pairing', () => {
  vi.stubGlobal('matchMedia', () => ({ matches: true }));
  const storage = new ReopenSessionError('transient', 'pairing-unavailable');
  expect(connectionNotice(storage)?.sentence).toContain('Check browser storage');
  const reasons: ReopenSessionReason[] = ['unreachable', 'unconfirmed', 'transient', 'capacity'];
  for (const error of [new Error('timed out'), storage, ...reasons.map(failed)]) {
    const notice = drawPairingNotice('Work', connectionNotice(error)!);
    expect(notice.querySelector('h2')?.textContent).toBe('Could not connect');
    expect(notice.querySelector('.tmt-ui-command')).toBeNull();
    expect(notice.querySelector('button')?.textContent).toBe('Try again');
  }
  for (const reason of ['unpaired', 'mismatch', 'revoked', 'expired'] as const)
    expect(connectionNotice(failed(reason)), reason).toBeUndefined();
  expect(connectionNotice(undefined)).toBeUndefined();
});
