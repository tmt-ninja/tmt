/** Decoded-value byte builders only; these do not admit wire JSON or authorize effects. */
export interface Envelope {
  version: 1;
  profile: 'local-v1';
  kind: 'request' | 'response' | 'control';
  id: string;
  correlationId: string | null;
  machineId: string;
  windowId: string;
  clientId: string;
  sessionId: string;
  sequence: string;
  timestampMs: number;
  origin: string;
  operation: string;
  payload: Uint8Array;
}

/** Device enrollment candidate. The device proposes no agents, scopes, mode or expiry. */
export interface Enrollment {
  profile: 'local-v1';
  machineId: string;
  windowId: string;
  offerId: string;
  serverChallenge: Uint8Array;
  clientNonce: Uint8Array;
  kind: 'addon' | 'browser' | 'cli';
  origin: string;
  name: string;
  publicKey: Uint8Array;
}

const encoder = new TextEncoder();
const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
const ADDON_ORIGIN = /^chrome-extension:\/\/[a-p]{32}$/;
// The door's exact loopback origin, with a canonical nonzero decimal port.
const DOOR_ORIGIN = /^http:\/\/127\.0\.0\.1:([1-9][0-9]{0,4})$/;
const BASE32 = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';

function requireValue(condition: boolean, label: string): asserts condition {
  if (!condition) throw new Error(`Invalid ${label}.`);
}

function text(value: string): Uint8Array {
  requireValue(typeof value === 'string', 'text');
  // TextEncoder replaces lone surrogates; reject them before encoding instead.
  for (let index = 0; index < value.length; index++) {
    const unit = value.charCodeAt(index);
    if (unit >= 0xd800 && unit <= 0xdbff) {
      const next = value.charCodeAt(++index);
      requireValue(next >= 0xdc00 && next <= 0xdfff, 'UTF-8 surrogate');
    } else requireValue(unit < 0xdc00 || unit > 0xdfff, 'UTF-8 surrogate');
  }
  return encoder.encode(value);
}

function count(value: number): Uint8Array {
  requireValue(Number.isInteger(value) && value >= 0 && value <= 0xffffffff, 'u32 length');
  const result = new Uint8Array(4);
  new DataView(result.buffer).setUint32(0, value, false);
  return result;
}

function concat(parts: readonly Uint8Array[]): Uint8Array {
  const length = parts.reduce((sum, part) => sum + part.length, 0);
  requireValue(Number.isSafeInteger(length), 'combined length');
  const result = new Uint8Array(length);
  let offset = 0;
  for (const part of parts) {
    result.set(part, offset);
    offset += part.length;
  }
  return result;
}

function lp(value: Uint8Array): Uint8Array {
  return concat([count(value.length), value]);
}
const lpText = (value: string): Uint8Array => lp(text(value));

function uuid(value: string): void {
  requireValue(value.length === 36 && UUID.test(value), 'UUIDv4');
}

function binary(value: Uint8Array, length: number): Uint8Array {
  requireValue(value instanceof Uint8Array && value.length === length, `binary length ${length}`);
  return lp(value);
}

const addonOrigin = (value: string): boolean => value.length === 51 && ADDON_ORIGIN.test(value);
function doorOrigin(value: string, address?: string): boolean {
  if (value.startsWith('https://')) {
    try {
      const url = new URL(value);
      return address?.split('/r/')[0] === value && url.origin === value && value.length <= 128;
    } catch {
      return false;
    }
  }
  const port = DOOR_ORIGIN.exec(value)?.[1];
  return port !== undefined && Number(port) <= 65535;
}

function origin(value: string, address?: string): void {
  requireValue(
    text(value).length <= 128 &&
      (value === 'cli' || addonOrigin(value) || doorOrigin(value, address)),
    'origin',
  );
}

/** Hash the exact supplied payload bytes, without parsing or reserializing them. */
export async function envelopeSigningBytes(value: Envelope, address?: string): Promise<Uint8Array> {
  requireValue(value.version === 1 && value.profile === 'local-v1', 'envelope profile/version');
  requireValue(['request', 'response', 'control'].includes(value.kind), 'envelope kind');
  for (const id of [value.id, value.machineId, value.windowId, value.clientId]) uuid(id);
  if (value.kind === 'response') uuid(value.correlationId ?? '');
  else requireValue(value.correlationId === null, 'correlationId');
  requireValue(
    typeof value.sequence === 'string' && /^(0|[1-9][0-9]{0,19})$/.test(value.sequence),
    'sequence spelling',
  );
  requireValue(
    BigInt(value.sequence).toString() === value.sequence &&
      BigInt(value.sequence) <= 18446744073709551615n,
    'sequence bound',
  );
  if (value.kind === 'control')
    requireValue(
      ['session.open', 'subscribe', 'ack'].includes(value.operation),
      'control operation',
    );
  if (value.kind === 'control' && value.operation === 'session.open') {
    requireValue(value.sessionId === 'new' && value.sequence === '0', 'session.open');
  } else if (
    value.kind === 'response' &&
    value.operation === 'session.open' &&
    value.sessionId === 'new'
  ) {
    // Capacity and authenticated retained-grant proof share the rejected-open frame.
    requireValue(value.sequence === '1', 'rejected session.open');
  } else {
    uuid(value.sessionId);
    requireValue(value.sequence !== '0', 'normal sequence');
  }
  requireValue(Number.isSafeInteger(value.timestampMs) && value.timestampMs >= 0, 'timestampMs');
  origin(value.origin, address);
  requireValue(text(value.operation).length > 0, 'operation');
  requireValue(value.payload instanceof Uint8Array, 'payload bytes');
  // Snapshot all caller-owned data before the asynchronous hash boundary (including Buffers).
  const payload = new Uint8Array(value.payload);
  const fields = [
    'tmt-message-v1',
    String(value.version),
    value.profile,
    value.kind,
    value.id,
    value.correlationId ?? '',
    value.machineId,
    value.windowId,
    value.clientId,
    value.sessionId,
    value.sequence,
    String(value.timestampMs),
    value.origin,
    value.operation,
  ].map(lpText);
  const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', payload));
  return concat([...fields, lp(digest)]);
}

/** Encode a decoded enrollment candidate; no key validity, proof or authority is established. */
export function enrollmentSigningBytes(value: Enrollment, address?: string): Uint8Array {
  requireValue(value.profile === 'local-v1', 'enrollment profile');
  for (const id of [value.machineId, value.windowId, value.offerId]) uuid(id);
  origin(value.origin, address);
  requireValue(
    (value.kind === 'addon' && addonOrigin(value.origin)) ||
      (value.kind === 'browser' && doorOrigin(value.origin, address)) ||
      (value.kind === 'cli' &&
        (value.origin === 'cli' ||
          (value.origin.startsWith('https://') && doorOrigin(value.origin, address)))),
    'kind/origin',
  );
  const name = text(value.name);
  requireValue(
    name.length >= 1 &&
      name.length <= 64 &&
      value.name.trim().length > 0 &&
      !Array.from(value.name).some((character) => {
        const point = character.codePointAt(0)!;
        return point <= 31 || (point >= 127 && point <= 159);
      }),
    'name',
  );
  return concat([
    lpText('tmt-device-pair-v1'),
    lpText(value.profile),
    lpText(value.machineId),
    lpText(value.windowId),
    lpText(value.offerId),
    binary(value.serverChallenge, 16),
    binary(value.clientNonce, 16),
    lpText(value.kind),
    lpText(value.origin),
    lp(name),
    binary(value.publicKey, 32),
  ]);
}

/** Frame already canonical enrollment bytes and an already computed full MAC; do not compute it. */
export function enrollmentPossessionSigningBytes(
  enrollment: Uint8Array,
  mac: Uint8Array,
): Uint8Array {
  requireValue(enrollment instanceof Uint8Array, 'enrollment bytes');
  return concat([lpText('tmt-device-pair-possession-v1'), lp(enrollment), binary(mac, 32)]);
}
/** Distinct from enrollment: a live device cancels an automatic offer, never enrolls. */
export function enrollmentCancellationSigningBytes(
  enrollment: Uint8Array,
  mac: Uint8Array,
): Uint8Array {
  requireValue(enrollment instanceof Uint8Array, 'enrollment bytes');
  return concat([lpText('tmt-device-pair-cancel-v1'), lp(enrollment), binary(mac, 32)]);
}

export interface ExtCert {
  /** Mounted extension name, as under `/x/<extension>/`. */
  extension: string;
  purpose: 'sign' | 'enc';
  /** Raw 32-byte extension public key. */
  publicKey: Uint8Array;
  issuedAtMs: number;
}
const EXTENSION = /^[a-z][a-z0-9-]{0,31}$/;

/** `tmt-ext-cert-v1` signing input: a device key certifies an extension key. */
export function extCertSigningBytes(value: ExtCert): Uint8Array {
  requireValue(typeof value.extension === 'string' && EXTENSION.test(value.extension), 'extension');
  requireValue(value.purpose === 'sign' || value.purpose === 'enc', 'purpose');
  requireValue(Number.isSafeInteger(value.issuedAtMs) && value.issuedAtMs >= 0, 'certificate time');
  return concat([
    lpText('tmt-ext-cert-v1'),
    lpText(value.extension),
    lpText(value.purpose),
    binary(value.publicKey, 32),
    lpText(String(value.issuedAtMs)),
  ]);
}

/** HMAC input for `K_response`, keyed by the pairing code. */
export function responseKeyInput(enrollment: Uint8Array): Uint8Array {
  requireValue(enrollment instanceof Uint8Array, 'enrollment bytes');
  return concat([lpText('tmt-device-pair-response-key-v1'), lp(enrollment)]);
}

/** HMAC input for `serverProof`, keyed by `K_response`, over the exact receipt bytes. */
export function serverProofInput(receipt: Uint8Array): Uint8Array {
  requireValue(receipt instanceof Uint8Array, 'receipt bytes');
  return concat([lpText('tmt-device-pair-response-v1'), lp(receipt)]);
}

/**
 * Decode a pairing code after removing ASCII spaces and hyphens only. Anything
 * else, a wrong length or nonzero unused bits refuses.
 */
export function pairingCode(textValue: string): Uint8Array {
  const symbols = textValue.replace(/[ -]/g, '');
  requireValue(symbols.length === 26, 'pairing code length');
  const code = new Uint8Array(16);
  let buffer = 0;
  let bits = 0;
  let index = 0;
  for (const symbol of symbols) {
    const value = BASE32.indexOf(symbol);
    requireValue(value >= 0, 'pairing code alphabet');
    // At most 7 pending bits plus 5 new ones are ever needed.
    buffer = ((buffer << 5) | value) & 0xfff;
    bits += 5;
    if (bits >= 8) {
      bits -= 8;
      code[index++] = (buffer >> bits) & 0xff;
    }
  }
  requireValue(index === 16 && (buffer & ((1 << bits) - 1)) === 0, 'pairing code unused bits');
  return code;
}

/**
 * Four 11-bit indexes into the pinned BIP-39 English list (bitcoin/bips
 * ce1862ac, SHA-256 2f5eed53…), from the first 44 bits of the key fingerprint.
 * Comparison text only, never a recovery mnemonic.
 */
export async function fingerprintIndexes(
  publicKey: Uint8Array,
): Promise<[number, number, number, number]> {
  // A fresh ArrayBuffer-backed copy, as WebCrypto requires.
  const input = new Uint8Array(
    concat([lpText('tmt-local-key-fingerprint-v1'), binary(publicKey, 32)]),
  );
  const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', input));
  let bits = 0n;
  for (const byte of digest.subarray(0, 6)) bits = (bits << 8n) | BigInt(byte);
  bits >>= 4n;
  const index = (shift: bigint): number => Number((bits >> shift) & 0x7ffn);
  return [index(33n), index(22n), index(11n), index(0n)];
}

const BASE64URL = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_';

/** Unpadded RFC 4648 base64url. */
export function base64url(bytes: Uint8Array): string {
  requireValue(bytes instanceof Uint8Array, 'base64url bytes');
  let text = '';
  for (let index = 0; index < bytes.length; index += 3) {
    const chunk = (bytes[index]! << 16) | ((bytes[index + 1] ?? 0) << 8) | (bytes[index + 2] ?? 0);
    const symbols = Math.min(4, Math.ceil(((bytes.length - index) * 8) / 6));
    for (let symbol = 0; symbol < symbols; symbol++)
      text += BASE64URL[(chunk >> (18 - 6 * symbol)) & 63];
  }
  return text;
}

/**
 * Decode exactly `length` bytes of strict base64url: no padding, no other
 * alphabet or whitespace, and zero unused bits, so each value has one spelling.
 */
export function base64urlBytes(textValue: string, length: number): Uint8Array {
  requireValue(typeof textValue === 'string' && textValue.length % 4 !== 1, 'base64url length');
  const bytes = new Uint8Array(Math.floor((textValue.length * 6) / 8));
  let buffer = 0;
  let bits = 0;
  let index = 0;
  for (const symbol of textValue) {
    const value = BASE64URL.indexOf(symbol);
    requireValue(value >= 0, 'base64url alphabet');
    buffer = ((buffer << 6) | value) & 0x3fff;
    bits += 6;
    if (bits >= 8) {
      bits -= 8;
      bytes[index++] = (buffer >> bits) & 0xff;
    }
  }
  requireValue((buffer & ((1 << bits) - 1)) === 0, 'base64url unused bits');
  requireValue(bytes.length === length, 'base64url decoded length');
  return bytes;
}
