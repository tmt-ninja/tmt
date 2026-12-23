import { beforeEach, expect, it, vi } from 'vite-plus/test';
import { DeviceKeyError, deviceKeys } from '../src/keyring.js';

const DEVICE = '00000000-0000-4000-8000-000000000123';
const stored = new Map<string, unknown>();
/** What the browser's store does with a record: WebKit loses one that holds an X25519 key. */
let store: 'keeps' | 'loses X25519' | 'loses keys' = 'keeps';
const holds = (value: unknown, lost: (key: CryptoKey) => boolean): boolean =>
  value instanceof CryptoKey
    ? lost(value)
    : typeof value === 'object' &&
      value !== null &&
      Object.values(value).some((part) => holds(part, lost));
vi.mock('../src/storage.js', () => ({
  record: async (key: string, ...values: unknown[]) => {
    if (!values.length) return structuredClone(stored.get(key));
    const lost =
      store !== 'keeps' &&
      holds(values[0], (part) => store === 'loses keys' || part.algorithm.name === 'X25519');
    stored.set(key, lost ? null : structuredClone(values[0]));
  },
  deleteRecord: async (key: string) => void stored.delete(key),
}));
beforeEach(() => {
  stored.clear();
  store = 'keeps';
  vi.stubGlobal('navigator', {
    locks: { request: async (_name: string, action: () => unknown) => action() },
  });
});
const publicKeys = async () => {
  const keys = await deviceKeys(DEVICE);
  await expect(crypto.subtle.exportKey('pkcs8', keys.enc.handle())).rejects.toThrow();
  await expect(crypto.subtle.exportKey('pkcs8', keys.sign)).rejects.toThrow();
  return { sign: [...keys.signPublic], enc: [...keys.enc.publicKey()] };
};

it('keeps the plain non-extractable key where the browser keeps it', async () => {
  const first = await publicKeys();
  expect(await publicKeys()).toEqual(first);
  expect([...stored.keys()]).toEqual([`keys:${DEVICE}`]);
  expect((stored.get(`keys:${DEVICE}`) as { enc: unknown }).enc).toBeInstanceOf(CryptoKey);
});

it('opens the same keys again where the browser loses a stored X25519 key (#8744)', async () => {
  store = 'loses X25519';
  const first = await publicKeys();
  expect(await publicKeys()).toEqual(first);
  expect([...stored.keys()]).toEqual([`keys:${DEVICE}`]);
  const { enc } = stored.get(`keys:${DEVICE}`) as { enc: { key: CryptoKey } };
  expect(enc.key.extractable).toBe(false);
  await expect(crypto.subtle.exportKey('raw', enc.key)).rejects.toThrow();
});

it('makes no other keys for a device whose stored keys are lost', async () => {
  stored.set(`keys:${DEVICE}`, null);
  await expect(deviceKeys(DEVICE)).rejects.toEqual(new DeviceKeyError('lost', DEVICE));
  expect([...stored]).toEqual([[`keys:${DEVICE}`, null]]);
});

it('refuses before registration where the browser keeps no form of the key', async () => {
  store = 'loses keys';
  for (let load = 0; load < 2; load++)
    await expect(deviceKeys(DEVICE)).rejects.toEqual(new DeviceKeyError('unkept', DEVICE));
  expect(stored.size).toBe(0);
});
