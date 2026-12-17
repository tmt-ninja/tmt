// Throwaway Ed25519 keys for release-index signing tests (#8009): generated per call, never stored.
import { createHash, generateKeyPairSync } from 'node:crypto';
import {
  parseIndexKeys,
  SIGNING_KEY_ENV,
  takeIndexSigner,
  type IndexSigner,
} from '../../scripts/release-index.mjs';

export interface ThrowawayKey {
  pem: string;
  keyId: string;
  entry: { keyId: string; publicKey: string; state: 'active' | 'standby' | 'revoked' };
}

export function throwawayKey(state: ThrowawayKey['entry']['state'] = 'active'): ThrowawayKey {
  const { privateKey, publicKey } = generateKeyPairSync('ed25519');
  const raw = Buffer.from(publicKey.export({ format: 'jwk' }).x!, 'base64url');
  const keyId = createHash('sha256').update(raw).digest('hex').slice(0, 16);
  return {
    pem: privateKey.export({ format: 'pem', type: 'pkcs8' }).toString(),
    keyId,
    entry: { keyId, publicKey: raw.toString('base64url'), state },
  };
}

export const keyList = (...entries: object[]) =>
  Buffer.from(JSON.stringify({ schemaVersion: 1, keys: entries }));

/** A signer whose active key is a fresh throwaway key; `others` are pinned beside it. */
export function throwawaySigner(...others: object[]): ThrowawayKey & { signer: IndexSigner } {
  const key = throwawayKey();
  const keys = parseIndexKeys(keyList(key.entry, ...others));
  const signer = takeIndexSigner({ env: { [SIGNING_KEY_ENV]: key.pem }, readKeys: () => keys });
  return { ...key, signer };
}
