import { RecipientKey, sign, signingKey, strictVerify, text } from '@tmt/colab-client';

import { deleteRecord, readAdmittedRecord, record, writeAdmittedRecord } from './storage.js';

export interface DeviceKeys {
  sign: CryptoKey;
  signPublic: Uint8Array<ArrayBuffer>;
  enc: RecipientKey;
}
/** A private key as sealed bytes, beside the key of this browser that opens it. */
interface Wrapped {
  key: CryptoKey;
  iv: Uint8Array<ArrayBuffer>;
  bytes: Uint8Array<ArrayBuffer>;
}
interface Stored {
  sign: CryptoKey;
  signPublic: Uint8Array<ArrayBuffer>;
  /** Wrapped only where the browser does not keep an X25519 key itself (#8744). */
  enc: CryptoKey | Wrapped;
  encPublic: Uint8Array<ArrayBuffer>;
}

/** `lost`: this device registered keys that its browser no longer has. `unkept`: this browser
 * keeps neither form of them, so the device was not registered. A reload helps neither. */
export class DeviceKeyError extends Error {
  constructor(
    readonly reason: 'lost' | 'unkept',
    readonly deviceId: string,
  ) {
    super(`Device keys ${reason}`);
  }
}

/** The stored record must open before a device registers: WebKit up to Safari 27.2 reports a
 * stored X25519 key as saved and then reads its whole record back as null
 * (https://bugs.webkit.org/show_bug.cgi?id=328001). A trial record keeps `keys:` itself clear of
 * a record that cannot be read. */
async function keeps(deviceId: string, stored: Stored): Promise<boolean> {
  const trial = `keys-trial:${deviceId}`;
  await record(trial, stored);
  try {
    const back = await record<Stored | null>(trial);
    if (!back) return false;
    await open(back);
    return true;
  } finally {
    await deleteRecord(trial);
  }
}

async function open(stored: Stored): Promise<DeviceKeys> {
  signingKey(stored.sign);
  const probe = text('tmt-colab-keyring-check-v1');
  if (!(await strictVerify(stored.signPublic, await sign(stored.sign, probe), probe)))
    throw new Error('Device signing key mismatch');
  const enc =
    stored.enc instanceof CryptoKey
      ? stored.enc
      : await crypto.subtle.unwrapKey(
          'pkcs8',
          stored.enc.bytes,
          stored.enc.key,
          { name: 'AES-GCM', iv: stored.enc.iv },
          'X25519',
          false,
          ['deriveBits'],
        );
  return {
    sign: stored.sign,
    signPublic: new Uint8Array(stored.signPublic),
    enc: await RecipientKey.fromHandle(enc, stored.encPublic),
  };
}

async function newKeys(deviceId: string): Promise<Stored> {
  const pair = (await crypto.subtle.generateKey('Ed25519', false, [
    'sign',
    'verify',
  ])) as CryptoKeyPair;
  const signing = {
    sign: pair.privateKey,
    signPublic: new Uint8Array(await crypto.subtle.exportKey('raw', pair.publicKey)),
  };
  const enc = await RecipientKey.generate();
  const plain = { ...signing, enc: enc.handle(), encPublic: enc.publicKey() };
  if (await keeps(deviceId, plain)) return plain;
  const wrapped = { ...signing, ...(await wrappedKey()) };
  if (await keeps(deviceId, wrapped)) return wrapped;
  throw new DeviceKeyError('unkept', deviceId);
}

/** Extractable only here, for the browser to wrap it; every later use is non-extractable. */
async function wrappedKey(): Promise<Pick<Stored, 'enc' | 'encPublic'>> {
  const pair = (await crypto.subtle.generateKey('X25519', true, ['deriveBits'])) as CryptoKeyPair,
    key = await crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, [
      'wrapKey',
      'unwrapKey',
    ]),
    iv = crypto.getRandomValues(new Uint8Array(12));
  return {
    enc: {
      key,
      iv,
      bytes: new Uint8Array(
        await crypto.subtle.wrapKey('pkcs8', pair.privateKey, key, { name: 'AES-GCM', iv }),
      ),
    },
    encPublic: new Uint8Array(await crypto.subtle.exportKey('raw', pair.publicKey)),
  };
}

/** Only Colab-owned records; Remote's keyring and private bytes never enter here. */
export async function deviceKeys(deviceId: string): Promise<DeviceKeys> {
  return navigator.locks.request(`colab-keys:${deviceId}`, async () => {
    const name = `keys:${deviceId}`;
    let stored = await record<Stored | null>(name);
    // An earlier version registered these keys, so new ones would only be refused.
    if (stored === null) throw new DeviceKeyError('lost', deviceId);
    if (!stored) {
      stored = await newKeys(deviceId);
      await record(name, stored);
    }
    return open(stored);
  });
}

/** Browser-local encryption keys; never certified, exported or shared across purposes. */
export type LocalKeyPurpose = 'title' | 'draft';

/** `title` keeps its original record and lock names so existing hints keep decrypting. */
async function localKey(purpose: LocalKeyPurpose, deviceId: string): Promise<CryptoKey> {
  return navigator.locks.request(`colab-${purpose}-key:${deviceId}`, async () => {
    let key = await record<CryptoKey>(`${purpose}-key:${deviceId}`);
    if (key === undefined) {
      key = await crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, [
        'encrypt',
        'decrypt',
      ]);
      await record(`${purpose}-key:${deviceId}`, key);
    }
    return checkedLocalKey(key, purpose);
  });
}

function checkedLocalKey(key: unknown, purpose: LocalKeyPurpose): CryptoKey {
  if (
    !(key instanceof CryptoKey) ||
    key.type !== 'secret' ||
    key.extractable ||
    key.algorithm.name !== 'AES-GCM' ||
    (key.algorithm as AesKeyAlgorithm).length !== 256 ||
    !key.usages.includes('encrypt') ||
    !key.usages.includes('decrypt')
  )
    throw new Error(`Local ${purpose} key unavailable`);
  return key;
}
/** Browser-local title encryption only. */
export const titleKey = (deviceId: string) => localKey('title', deviceId);
/** Browser-local unsent-draft encryption only. */
export const draftKey = (deviceId: string) => localKey('draft', deviceId);

/** Recovery reads use the existing key. A missing key cannot open a kept draft. */
export async function readDraftKey(deviceId: string): Promise<CryptoKey> {
  return checkedLocalKey(await record<CryptoKey>(`draft-key:${deviceId}`), 'draft');
}

export async function legacyBlockDraftKey(device: string, check: () => void) {
  const key = await readAdmittedRecord<CryptoKey>(`draft-key:${device}`, check);
  check();
  return key === undefined ? undefined : checkedLocalKey(key, 'draft');
}

/** Resolve the local block-draft key only for the current verified owner. */
export async function ownerBlockDraftKey(
  space: string,
  root: string,
  check: () => void,
  create: boolean,
): Promise<CryptoKey | undefined> {
  const name = `owner-block-draft-key:${space}:${root}`;
  return navigator.locks.request(name, async () => {
    check();
    const stored = await readAdmittedRecord<{ root: string; key: CryptoKey }>(name, check);
    check();
    if (stored !== undefined) {
      if (stored?.root !== root) throw new Error('Block draft owner mismatch');
      return checkedLocalKey(stored.key, 'draft');
    }
    if (!create) return undefined;
    const key = await crypto.subtle.generateKey({ name: 'AES-GCM', length: 256 }, false, [
      'encrypt',
      'decrypt',
    ]);
    await writeAdmittedRecord(name, { root, key }, check);
    check();
    return key;
  });
}
