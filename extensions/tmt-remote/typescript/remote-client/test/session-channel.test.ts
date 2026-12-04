import assert from 'node:assert/strict';
import { afterEach, test, vi } from 'vite-plus/test';
import type { DeviceKey, Paired, Session } from '../src/device.js';
import { channelFor, registerChannel, verifyEd25519 } from '../src/session-channel.js';

afterEach(() => vi.restoreAllMocks());

async function machine() {
  const pair = (await crypto.subtle.generateKey('Ed25519', true, [
    'sign',
    'verify',
  ])) as CryptoKeyPair;
  const publicKey = new Uint8Array(await crypto.subtle.exportKey('raw', pair.publicKey));
  const message = new TextEncoder().encode('signed response');
  const signature = new Uint8Array(await crypto.subtle.sign('Ed25519', pair.privateKey, message));
  return { publicKey, message, signature };
}
function channel(machinePublicKey: Uint8Array): Paired {
  const paired = {
    clientId: crypto.randomUUID(),
    machineId: crypto.randomUUID(),
    machinePublicKey,
    kind: 'browser',
    origin: 'http://127.0.0.1:32100',
    address: 'http://127.0.0.1:32100/r/abcdefghijklmnop',
    grantRevision: 1,
  } satisfies Paired;
  const session: Session = {
    sessionId: crypto.randomUUID(),
    serverTimeMs: 0,
    grantRevision: 1,
    expiresAtMs: null,
  };
  registerChannel(session, paired, {} as DeviceKey, crypto.randomUUID(), fetch);
  return channelFor(session)!.paired;
}

test('a channel imports its machine verify key once', async () => {
  const signed = await machine();
  const imports = vi.spyOn(crypto.subtle, 'importKey');
  const pinned = channel(signed.publicKey);
  for (let i = 0; i < 100; i++)
    assert.equal(
      await verifyEd25519(pinned.machinePublicKey, signed.message, signed.signature),
      true,
    );
  assert.equal(imports.mock.calls.length, 1);
  // A tampered signature still fails with the cached key.
  const tampered = signed.signature.slice();
  tampered[0] = tampered[0]! ^ 1;
  assert.equal(await verifyEd25519(pinned.machinePublicKey, signed.message, tampered), false);
  // A new pairing is a new channel copy and imports its own key.
  const replaced = channel(signed.publicKey);
  assert.equal(
    await verifyEd25519(replaced.machinePublicKey, signed.message, signed.signature),
    true,
  );
  assert.equal(imports.mock.calls.length, 2);
});

test('bytes that are not a channel copy are imported for each verification', async () => {
  const signed = await machine();
  const imports = vi.spyOn(crypto.subtle, 'importKey');
  for (let i = 0; i < 3; i++)
    assert.equal(await verifyEd25519(signed.publicKey, signed.message, signed.signature), true);
  assert.equal(imports.mock.calls.length, 3);
});
