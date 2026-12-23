// Release records bind GitHub's real release identity to the already verified cargo-dist bytes.
// Protected branch activation and bootstrap execution require the owner's authorization.
import assert from 'node:assert/strict';
import {
  InvalidReleaseResponse,
  parseReleaseJson,
  retryReleaseRead,
  unreadableAnswer,
} from './release-read-retry.mjs';
import { spawnSync } from 'node:child_process';
import { compareVersions } from './release-versions.mjs';
import {
  createHash,
  createPrivateKey,
  createPublicKey,
  sign as cryptoSign,
  verify as cryptoVerify,
} from 'node:crypto';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { readBoundedFile, selectNativeArtifact } from './native-artifact-policy.mjs';
import { archivePrefix, releasePolicy } from './native-release-policy.mjs';
import { versionOfTag } from './release-versions.mjs';

export const RELEASE_RECORD = 'tmt-release-record.json';
export const RECORD_LIMIT = 256 * 1024;
export const POINTER_LIMIT = 16 * 1024;
/** Detached index signatures (#8009): `<document>.sig`, Core's sidecar format and cap. */
export const SIGNATURE_SUFFIX = '.sig';
export const SIGNATURE_LIMIT = 1024;
export const KEYS_LIMIT = 16 * 1024;
/** The one secret that holds the signing key; only the index signing steps receive it. */
export const SIGNING_KEY_ENV = 'TMT_RELEASE_SIGNING_KEY';
const SIGNATURE_DOMAIN = 'tmt-release-index-v1';
const SIGNATURE_KINDS = Object.freeze(['record', 'pointer']);
/** Only the signing preflight uses this kind; Core verifies records and pointers alone. */
const PREFLIGHT_KIND = 'preflight';
const PREFLIGHT_MESSAGE = 'tmt release signing preflight\n';
/** The main-only workflow that proves the signing key before any release signs (#8057). */
export const SIGNING_PREFLIGHT_WORKFLOW = 'release-signing-preflight.yml';
const KEY_STATES = Object.freeze(['active', 'standby', 'revoked']);
const BASE64URL = /^[A-Za-z0-9_-]+$/;
const RELEASE_REPOSITORY = 'tmt-ninja/tmt';
/** Records and pointers published before the org rename (#5137) name this repository; they stay valid. */
const PREVIOUS_REPOSITORY = 'pj-tmt/tmt';
const releaseBase = (repository) => `https://github.com/${repository}/releases/download/`;
const indexBase = (repository) => `https://raw.githubusercontent.com/${repository}/release-index/`;
const RELEASE_BASE = releaseBase(RELEASE_REPOSITORY);
const INDEX_BASE = indexBase(RELEASE_REPOSITORY);
const PREVIOUS_BASES = [
  [releaseBase(PREVIOUS_REPOSITORY), RELEASE_BASE],
  [indexBase(PREVIOUS_REPOSITORY), INDEX_BASE],
];
export const RELEASE_TARGETS = Object.freeze([
  'aarch64-apple-darwin',
  'aarch64-unknown-linux-musl',
  'x86_64-unknown-linux-musl',
]);
const RECORD_SIGNATURE_PATH = /^records\/[a-z0-9.-]+\.json\.sig$/;
const SIGNATURES_PER_TREE = 100;
const LEGACY_INTEL_TARGET = 'x86_64-apple-darwin';
const digest = (bytes) => createHash('sha256').update(bytes).digest('hex');
const object = (value) => value !== null && typeof value === 'object' && !Array.isArray(value);

/** The URL as the current repository names it: one written before the rename maps onto it, nothing else changes. */
function currentUrl(url) {
  if (typeof url !== 'string') return url;
  for (const [previous, current] of PREVIOUS_BASES)
    if (url.startsWith(previous)) return `${current}${url.slice(previous.length)}`;
  return url;
}

function identity(value) {
  assert(object(value), 'Release index requires an object');
  assert.equal(value.schemaVersion, 1, 'Unsupported release-index schema; rerun install.sh');
  const policy = releasePolicy(value.product);
  assert(typeof value.version === 'string', 'Release index requires a version');
  const parts = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-alpha\.(0|[1-9]\d*))?$/.exec(
    value.version
  );
  assert(
    parts &&
      parts
        .slice(1)
        .filter((part) => part !== undefined)
        .every((part) => Number.isSafeInteger(Number(part))),
    'Release index requires a canonical stable or alpha version'
  );
  assert.equal(
    value.tag,
    `${policy.tagPrefix}${value.version}`,
    'Release index tag/version mismatch'
  );
}

function asset(value, name, tag, limit) {
  assert(object(value), 'Release index requires an asset');
  assert.equal(value.name, name, 'Release index asset name mismatch');
  assert.equal(
    currentUrl(value.url),
    `${RELEASE_BASE}${tag}/${name}`,
    'Release index asset URL mismatch'
  );
  assert(
    Number.isSafeInteger(value.size) && value.size > 0 && value.size <= limit,
    'Release index asset size outside bounds'
  );
  assert(
    typeof value.sha256 === 'string' && /^[a-f0-9]{64}$/.test(value.sha256),
    'Release index requires SHA-256'
  );
}

/** Required v1 fields are validated; additive fields are intentionally ignored. */
export function validateReleaseRecord(record) {
  identity(record);
  assert(
    Number.isSafeInteger(record.releaseId) && record.releaseId > 0,
    'Release index requires a positive safe release ID'
  );
  assert(
    typeof record.sourceSha === 'string' && /^[a-f0-9]{40}$/.test(record.sourceSha),
    'Release index requires a source SHA'
  );
  asset(record.manifest, 'dist-manifest.json', record.tag, 4 * 1024 * 1024);
  assert(
    object(record.archives) &&
      RELEASE_TARGETS.every((target) => Object.hasOwn(record.archives, target)),
    'Release index requires all three supported native targets'
  );
  for (const [target, archive] of Object.entries(record.archives)) {
    assert(
      RELEASE_TARGETS.includes(target) || target === LEGACY_INTEL_TARGET,
      'Unsupported release-index target'
    );
    asset(
      archive,
      `${archivePrefix(record.product)}-${target}.tar.gz`,
      record.tag,
      64 * 1024 * 1024
    );
  }
  return record;
}

function parse(bytes, limit) {
  assert(Buffer.byteLength(bytes) <= limit, 'Release index document exceeds its byte cap');
  return JSON.parse(bytes.toString());
}

export function parseReleaseRecord(bytes) {
  return validateReleaseRecord(parse(bytes, RECORD_LIMIT));
}

/** Pointer validation is inert; PR A has no index writer or client transport. */
export function parseChannelPointer(bytes) {
  const pointer = parse(bytes, POINTER_LIMIT);
  identity(pointer);
  assert.equal(
    pointer.channel,
    pointer.version.includes('-alpha.') ? 'alpha' : 'stable',
    'Release index channel/version mismatch'
  );
  assert(object(pointer.record), 'Release index pointer requires a record');
  assert(
    [
      `${RELEASE_BASE}${pointer.tag}/${RELEASE_RECORD}`,
      `${INDEX_BASE}records/${pointer.tag}.json`,
    ].includes(currentUrl(pointer.record.url)),
    'Release index record URL mismatch'
  );
  assert(
    Number.isSafeInteger(pointer.record.size) &&
      pointer.record.size > 0 &&
      pointer.record.size <= RECORD_LIMIT,
    'Release index record size outside bounds'
  );
  assert(
    typeof pointer.record.sha256 === 'string' && /^[a-f0-9]{64}$/.test(pointer.record.sha256),
    'Release index requires record SHA-256'
  );
  // Pointers written before signing have no sequence; every signed pointer carries one.
  assert(
    !Object.hasOwn(pointer, 'sequence') ||
      (Number.isSafeInteger(pointer.sequence) && pointer.sequence > 0),
    'Release index pointer sequence must be a positive safe integer'
  );
  return pointer;
}

/** Reuses the bounded native manifest/selection owner; does not extract or execute archives. */
export function createReleaseRecord(
  { product, tag, releaseId, sourceSha, directory },
  { historical = false } = {}
) {
  const manifestFile = path.join(directory, 'dist-manifest.json');
  const bytes = readBoundedFile(manifestFile, 4 * 1024 * 1024);
  const manifest = JSON.parse(bytes);
  assert.equal(manifest.announcement_tag, tag, 'Release record manifest tag mismatch');
  const describe = (name, content) => ({
    name,
    url: `${RELEASE_BASE}${tag}/${name}`,
    size: content.length,
    sha256: digest(content),
  });
  const archives = {};
  for (const [name, entry] of Object.entries(manifest.artifacts ?? {})) {
    if (entry.kind !== 'executable-zip') continue;
    assert.equal(entry.target_triples?.length, 1, 'Release record requires one target per archive');
    const target = entry.target_triples[0];
    assert(
      RELEASE_TARGETS.includes(target) || (historical && target === LEGACY_INTEL_TARGET),
      'Unsupported release-index target'
    );
    assert.equal(
      name,
      `${archivePrefix(product)}-${target}.tar.gz`,
      'Release record archive name mismatch'
    );
    assert(!Object.hasOwn(archives, target), 'Release record has duplicate target');
    const file = path.join(directory, name);
    const metadata = selectNativeArtifact(manifestFile, file, target, product);
    assert.equal(
      metadata.version,
      versionOfTag(tag, product),
      'Release record manifest version mismatch'
    );
    const archive = describe(name, readBoundedFile(file, 64 * 1024 * 1024));
    assert.equal(archive.sha256, metadata.sha256, 'Release record archive checksum mismatch');
    archives[target] = archive;
  }
  assert(
    readBoundedFile(manifestFile, 4 * 1024 * 1024).equals(bytes),
    'Release record manifest changed while reading'
  );
  return validateReleaseRecord({
    schemaVersion: 1,
    product,
    version: versionOfTag(tag, product),
    tag,
    releaseId,
    sourceSha,
    manifest: describe('dist-manifest.json', bytes),
    archives: Object.fromEntries(Object.entries(archives).sort(([a], [b]) => a.localeCompare(b))),
  });
}

export function releaseRecordBytes(record) {
  validateReleaseRecord(record);
  const bytes = Buffer.from(`${JSON.stringify(record)}\n`);
  assert(bytes.length <= RECORD_LIMIT, 'Release index document exceeds its byte cap');
  return bytes;
}

// ---- Index signatures (#8009) -------------------------------------------------------------
// Core verifies `"tmt-release-index-v1\0" + kind + "\0" + exact bytes` against the keys pinned in
// `go/internal/adapters/release/index_keys.go`. This side signs, and checks its own signature
// against that same list before anything is written. There is no unsigned path.

const GO_DIRECTORY = fileURLToPath(new URL('../../go/', import.meta.url));
const base64url = (bytes) => Buffer.from(bytes).toString('base64url');
const keyIdOf = (raw) => digest(raw).slice(0, 16);
const publicKeyOf = (raw) =>
  createPublicKey({ key: { kty: 'OKP', crv: 'Ed25519', x: base64url(raw) }, format: 'jwk' });

function decodeBase64url(text, length, label) {
  assert(typeof text === 'string' && BASE64URL.test(text), `${label} is not base64url`);
  const bytes = Buffer.from(text, 'base64url');
  assert(
    bytes.length === length && base64url(bytes) === text,
    `${label} is not canonical unpadded base64url of ${length} bytes`
  );
  return bytes;
}

export const signaturePath = (file) => `${file}${SIGNATURE_SUFFIX}`;

/** The exact message Core verifies; the kind separates pointer and record signatures. */
export function indexSignatureMessage(kind, bytes) {
  assert(SIGNATURE_KINDS.includes(kind) || kind === PREFLIGHT_KIND, 'Unknown index signature kind');
  return Buffer.concat([Buffer.from(`${SIGNATURE_DOMAIN}\0${kind}\0`), Buffer.from(bytes)]);
}

/** Core's pinned set: `{schemaVersion:1, keys:[{keyId, state, publicKey (base64url; not on revoked)}]}`. */
export function parseIndexKeys(bytes) {
  assert(Buffer.byteLength(bytes) <= KEYS_LIMIT, 'Pinned index key list exceeds its byte cap');
  const value = JSON.parse(Buffer.from(bytes).toString());
  assert(
    object(value) && value.schemaVersion === 1 && Array.isArray(value.keys),
    'Pinned index key list has an unsupported shape'
  );
  const seen = new Set();
  const keys = value.keys.map((entry) => {
    assert(object(entry) && KEY_STATES.includes(entry.state), 'Pinned index key state unknown');
    assert(
      typeof entry.keyId === 'string' && /^[a-f0-9]{16}$/.test(entry.keyId),
      'Pinned index key ID is malformed'
    );
    assert(!seen.has(entry.keyId), 'Pinned index key list repeats a key');
    seen.add(entry.keyId);
    // A revoked entry names only its key ID: it exists to refuse, never to verify.
    if (entry.state === 'revoked') return Object.freeze({ keyId: entry.keyId, state: 'revoked' });
    const raw = decodeBase64url(entry.publicKey, 32, 'Pinned index public key');
    assert.equal(entry.keyId, keyIdOf(raw), 'Pinned index key ID does not match its public key');
    return Object.freeze({ keyId: entry.keyId, state: entry.state, publicKey: publicKeyOf(raw) });
  });
  assert(
    keys.filter(({ state }) => state === 'active').length <= 1,
    'Pinned index key list names more than one active key'
  );
  return Object.freeze(keys);
}

/**
 * Reads Core's pinned key list through its private `go run` tool. `file` is the fixture path the
 * tooling tests feed with a throwaway key; no workflow passes it.
 */
export function readIndexKeys({ file, spawn = spawnSync, env = process.env } = {}) {
  if (file) return parseIndexKeys(readBoundedFile(file, KEYS_LIMIT));
  const result = spawn('go', ['run', './cmd/release-index-keys'], {
    cwd: GO_DIRECTORY,
    env,
    encoding: 'utf8',
    timeout: 300_000,
    maxBuffer: KEYS_LIMIT,
  });
  if (result.error) throw new Error(`Pinned index key tool failed: ${result.error.message}`);
  assert.equal(
    result.status,
    0,
    `Pinned index key tool failed: ${String(result.stderr ?? '').slice(0, 500)}`
  );
  return parseIndexKeys(Buffer.from(result.stdout));
}

/** Sidecar bytes: one JSON line, `{schemaVersion:1, keyId, signature}`, at most 1 KiB. */
export function indexSignatureBytes({ keyId, signature }) {
  const bytes = Buffer.from(
    `${JSON.stringify({ schemaVersion: 1, keyId, signature: base64url(signature) })}\n`
  );
  parseIndexSignature(bytes);
  return bytes;
}

export function parseIndexSignature(bytes) {
  assert(Buffer.byteLength(bytes) <= SIGNATURE_LIMIT, 'Index signature exceeds its byte cap');
  const value = JSON.parse(Buffer.from(bytes).toString());
  assert(
    object(value) &&
      value.schemaVersion === 1 &&
      Object.keys(value).sort().join() === 'keyId,schemaVersion,signature',
    'Index signature has an unsupported shape'
  );
  assert(
    typeof value.keyId === 'string' && /^[a-f0-9]{16}$/.test(value.keyId),
    'Index signature key ID is malformed'
  );
  return { keyId: value.keyId, signature: decodeBase64url(value.signature, 64, 'Index signature') };
}

/** The local verifier: unknown or revoked keys, wrong kinds and changed bytes all refuse. */
export function verifyIndexSignature({ kind, bytes, signatureBytes, keys, requireActive = false }) {
  const { keyId, signature } = parseIndexSignature(signatureBytes);
  const key = keys.find((entry) => entry.keyId === keyId);
  assert(key && key.state !== 'revoked', `Index signature key ${keyId} is not trusted`);
  assert(
    !requireActive || key.state === 'active',
    `Index signature key ${keyId} is not the active key`
  );
  assert(
    cryptoVerify(null, indexSignatureMessage(kind, bytes), key.publicKey, signature),
    `Index ${kind} signature does not verify`
  );
  return keyId;
}

/**
 * Takes the signing key out of `env` first, so no child process (`gh`, `go`) inherits it, then
 * holds it only as an in-memory key object. Refuses unless it is the active pinned key, and every
 * signature it returns has already verified against the pinned list. Errors never carry key text.
 */
export function takeIndexSigner({ env = process.env, readKeys }) {
  const pem = env[SIGNING_KEY_ENV];
  delete env[SIGNING_KEY_ENV];
  assert(
    typeof pem === 'string' && pem.trim() !== '',
    `${SIGNING_KEY_ENV} is missing; nothing is signed or written`
  );
  let privateKey = null;
  try {
    // Strictly unencrypted PKCS#8 PEM: no SEC1, OpenSSH, encrypted or concatenated keys.
    if (
      /^-----BEGIN PRIVATE KEY-----\r?\n[A-Za-z0-9+/=\r\n]+-----END PRIVATE KEY-----\r?\n?$/.test(
        pem.trim() + '\n'
      )
    )
      privateKey = createPrivateKey({ key: pem, format: 'pem', type: 'pkcs8' });
  } catch {
    // The parser's message is dropped: it is never allowed near the key text.
  }
  assert(
    privateKey?.asymmetricKeyType === 'ed25519',
    `${SIGNING_KEY_ENV} is not a PKCS#8 PEM Ed25519 private key; nothing is signed or written`
  );
  const keys = readKeys();
  const keyId = keyIdOf(
    Buffer.from(createPublicKey(privateKey).export({ format: 'jwk' }).x, 'base64url')
  );
  assert(
    keys.find((entry) => entry.keyId === keyId)?.state === 'active',
    `Signing key ${keyId} is not the active pinned index key; nothing is signed or written`
  );
  return Object.freeze({
    keyId,
    keys,
    sign(kind, bytes) {
      const signature = cryptoSign(null, indexSignatureMessage(kind, bytes), privateKey);
      const signatureBytes = indexSignatureBytes({ keyId, signature });
      verifyIndexSignature({ kind, bytes, signatureBytes, keys, requireActive: true });
      return signatureBytes;
    },
  });
}

/**
 * The signing preflight (#8057): proves that this job received the active pinned key by signing a
 * fixed message under the `preflight` kind, which no record or pointer verification accepts, and
 * verifying it. Returns only the key ID; the signature is discarded.
 */
export function signingPreflight({ env = process.env, readKeys = () => readIndexKeys() } = {}) {
  const signer = takeIndexSigner({ env, readKeys });
  signer.sign(PREFLIGHT_KIND, Buffer.from(PREFLIGHT_MESSAGE));
  return signer.keyId;
}

/**
 * Release signing refuses until the latest completed run of the signing preflight on main
 * succeeded. `latestRun` is that run as the Actions API lists it, or undefined.
 */
export function requireSigningPreflight(latestRun) {
  assert(
    latestRun?.conclusion === 'success' &&
      latestRun.status === 'completed' &&
      latestRun.head_branch === 'main' &&
      latestRun.event === 'workflow_dispatch' &&
      latestRun.path === `.github/workflows/${SIGNING_PREFLIGHT_WORKFLOW}`,
    `The latest completed ${SIGNING_PREFLIGHT_WORKFLOW} run on main did not succeed` +
      (latestRun?.html_url ? ` (${latestRun.html_url})` : ' (none found)') +
      '; nothing is signed or written'
  );
  return latestRun.html_url;
}

/** Compare every required field with fresh verified local bytes; additive fields remain allowed. */
export function verifyReleaseRecord({ recordBytes, ...input }) {
  const actual = parseReleaseRecord(recordBytes);
  const expected = createReleaseRecord(input, {
    historical: Object.hasOwn(actual.archives, LEGACY_INTEL_TARGET),
  });
  for (const key of ['schemaVersion', 'product', 'version', 'tag', 'releaseId', 'sourceSha'])
    assert.deepEqual(actual[key], expected[key], `Release record ${key} mismatch`);
  const compare = (actualAsset, expectedAsset) => {
    for (const key of ['name', 'url', 'size', 'sha256'])
      assert.deepEqual(
        key === 'url' ? currentUrl(actualAsset[key]) : actualAsset[key],
        expectedAsset[key],
        `Release record asset ${key} mismatch`
      );
  };
  compare(actual.manifest, expected.manifest);
  assert.deepEqual(
    Object.keys(actual.archives).sort(),
    Object.keys(expected.archives).sort(),
    'Release record target mismatch'
  );
  for (const target of Object.keys(expected.archives))
    compare(actual.archives[target], expected.archives[target]);
  return actual;
}

/**
 * Re-derives the record of a published release from what GitHub reports about that release alone
 * (its ID, source commit and the stored digest and size of each asset) and requires the published
 * bytes to equal it. Records published before the org rename name the previous repository. It
 * downloads no archive: an immutable release's digests are GitHub's own over the stored bytes.
 */
export function requirePublishedRecord({ product, release, recordBytes }) {
  const tag = release.tag_name;
  const assets = new Map((release.assets ?? []).map((entry) => [entry.name, entry]));
  assert(release.draft === false && release.immutable === true, `${tag} is not immutable`);
  assert.equal(assets.size, release.assets.length, `${tag} has duplicate assets`);
  const stored = assets.get(RELEASE_RECORD);
  assert(
    stored?.size === recordBytes.length && stored.digest === `sha256:${digest(recordBytes)}`,
    `${tag}: ${RELEASE_RECORD} bytes differ from their stored digest`
  );
  const published = parseReleaseRecord(recordBytes);
  const derive = (repository) => {
    const describe = (name) => ({
      name,
      url: `${releaseBase(repository)}${tag}/${name}`,
      size: assets.get(name)?.size,
      sha256: /^sha256:([a-f0-9]{64})$/.exec(assets.get(name)?.digest ?? '')?.[1],
    });
    const archives = [...RELEASE_TARGETS, LEGACY_INTEL_TARGET]
      .map((target) => [target, `${archivePrefix(product)}-${target}.tar.gz`])
      .filter(([, name]) => assets.has(name))
      .sort(([a], [b]) => a.localeCompare(b));
    return releaseRecordBytes({
      schemaVersion: 1,
      product,
      version: versionOfTag(tag, product),
      tag,
      releaseId: release.id,
      sourceSha: release.target_commitish,
      manifest: describe('dist-manifest.json'),
      archives: Object.fromEntries(archives.map(([target, name]) => [target, describe(name)])),
    });
  };
  assert(
    [RELEASE_REPOSITORY, PREVIOUS_REPOSITORY].some((name) => derive(name).equals(recordBytes)),
    `${tag}: ${RELEASE_RECORD} differs from the record re-derived from its release`
  );
  return published;
}

/**
 * A pointer binds the exact record bytes that publication verification checked. `sequence` is the
 * previous pointer's plus one, so Core can refuse a replayed older pointer.
 */
export function channelPointer(recordBytes, { bootstrap = false, sequence } = {}) {
  assert(
    Number.isSafeInteger(sequence) && sequence > 0,
    'Release index pointer requires a positive sequence'
  );
  const record = parseReleaseRecord(recordBytes);
  return parseChannelPointer(
    JSON.stringify({
      schemaVersion: 1,
      product: record.product,
      channel: record.version.includes('-alpha.') ? 'alpha' : 'stable',
      version: record.version,
      tag: record.tag,
      sequence,
      record: {
        url: bootstrap
          ? `${INDEX_BASE}records/${record.tag}.json`
          : `${RELEASE_BASE}${record.tag}/${RELEASE_RECORD}`,
        size: Buffer.byteLength(recordBytes),
        sha256: digest(recordBytes),
      },
    })
  );
}

function pointerOrder(currentBytes, wanted) {
  if (currentBytes === null) return -1;
  const current = parseChannelPointer(currentBytes);
  assert.equal(current.product, wanted.product, 'Index pointer product mismatch');
  assert.equal(current.channel, wanted.channel, 'Index pointer channel mismatch');
  const order = compareVersions(current.version, wanted.version);
  if (order === 0)
    assert.deepEqual(
      {
        tag: current.tag,
        record: {
          url: currentUrl(current.record.url),
          size: current.record.size,
          sha256: current.record.sha256,
        },
      },
      { tag: wanted.tag, record: wanted.record },
      'Equal-version index identity conflict'
    );
  return order;
}

/**
 * Only captured-parent, non-force commits may update this already initialized branch. Every pointer
 * (and a bootstrap record) is written together with its verified `.sig` in the same commit, and
 * the pointer's `sequence` is read from the same captured tip, so a raced cut re-reads and re-signs.
 */
export function updateReleaseIndex({ api, recordBytes, bootstrap = false, sleep, signer }) {
  assert(
    typeof signer?.sign === 'function',
    'Release index writes need the index signer; nothing is written unsigned'
  );
  const wanted = channelPointer(recordBytes, { bootstrap, sequence: 1 });
  const pointerPath = `channels/${wanted.product}/${wanted.channel}.json`;
  const recordPath = `records/${wanted.tag}.json`;
  for (let attempt = 1; attempt <= 5; attempt += 1) {
    const tip = api.readTip();
    const current = api.readFile(tip.sha, pointerPath, POINTER_LIMIT);
    let existingRecord = null;
    if (bootstrap) {
      existingRecord = api.readFile(tip.sha, recordPath, RECORD_LIMIT);
      if (existingRecord !== null)
        assert(
          Buffer.from(existingRecord).equals(Buffer.from(recordBytes)),
          'Historical index record is immutable'
        );
    }
    const order = pointerOrder(current, wanted);
    if (bootstrap && order === 0)
      assert(existingRecord !== null, 'Bootstrap pointer has no record');
    if (order >= 0) return { changed: false, tip: tip.sha, path: pointerPath, attempts: attempt };
    const sequence = (current === null ? 0 : (parseChannelPointer(current).sequence ?? 0)) + 1;
    const pointer = channelPointer(recordBytes, { bootstrap, sequence });
    const pointerBytes = Buffer.from(`${JSON.stringify(pointer, null, 2)}\n`);
    // Signing verifies its own signature against the pinned keys before anything is written.
    const pointerSignature = signer.sign('pointer', pointerBytes);
    const entries = [
      { path: pointerPath, bytes: pointerBytes },
      { path: signaturePath(pointerPath), bytes: pointerSignature },
    ];
    if (bootstrap && existingRecord === null)
      entries.push(
        { path: recordPath, bytes: Buffer.from(recordBytes) },
        { path: signaturePath(recordPath), bytes: signer.sign('record', recordBytes) }
      );
    const commit = api.createCommit(tip, entries);
    const outcome = api.advance(commit);
    if (outcome === 'race') continue;
    if (outcome === 'unknown') {
      // Read the branch before deciding. Without our pointer or a newer one, take the next attempt.
      const now = api.readTip();
      const stored = api.readFile(now.sha, pointerPath, POINTER_LIMIT);
      if (stored === null || pointerOrder(stored, wanted) < 0) continue;
    } else assert.equal(outcome, 'updated', 'Unknown index update outcome');
    // Bounded re-read of an observed stale/absent pointer; writes are never retried here.
    let staleFailure;
    const observed = retryReleaseRead(
      () => {
        const tip = api.readTip();
        const readback = api.readFile(tip.sha, pointerPath, POINTER_LIMIT);
        const observedOrder = readback === null ? null : pointerOrder(readback, wanted);
        if (observedOrder === null || observedOrder < 0) {
          process.stderr.write(`Index pointer readback tip=${tip.sha} order=${observedOrder}\n`);
          try {
            assert(readback !== null, 'Index pointer readback failed');
            assert(false, 'Index pointer readback bytes failed');
          } catch (failure) {
            staleFailure = failure;
            throw failure;
          }
        }
        assert(
          observedOrder > 0 || Buffer.from(readback).equals(pointerBytes),
          'Index pointer readback bytes failed'
        );
        return { tip, ours: observedOrder === 0 };
      },
      { label: 'Index pointer readback', sleep, retryIf: (failure) => failure === staleFailure }
    );
    const readbackEquals = (file, bytes, limit, message) => {
      const stored = api.readFile(observed.tip.sha, file, limit);
      assert(stored !== null && Buffer.from(stored).equals(Buffer.from(bytes)), message);
    };
    if (observed.ours)
      readbackEquals(
        signaturePath(pointerPath),
        pointerSignature,
        SIGNATURE_LIMIT,
        'Index pointer signature readback failed'
      );
    if (bootstrap)
      readbackEquals(recordPath, recordBytes, RECORD_LIMIT, 'Index record readback failed');
    return { changed: true, tip: observed.tip.sha, path: pointerPath, attempts: attempt };
  }
  throw new Error('Release index non-force race budget exhausted (5 attempts)');
}

/** Fixed-repository Git API; no ref initialization, force update or deletion operation exists. */
export function ghIndexApi({ repository, env = process.env, spawn = spawnSync, sleep }) {
  assert.equal(repository, 'tmt-ninja/tmt', 'Release index repository mismatch');
  const base = `repos/${repository}`;
  function request(endpoint, method = 'GET', body) {
    const label = `gh api ${method} ${base}/${endpoint}`;
    const send = () => requestOnce(endpoint, method, body, label);
    if (method !== 'GET') return send();
    return retryReleaseRead(send, {
      label,
      retryIf: (failure) => failure instanceof InvalidReleaseResponse,
      sleep,
    });
  }
  function requestOnce(endpoint, method, body, label) {
    const result = spawn(
      'gh',
      [
        'api',
        `${base}/${endpoint}`,
        '--include',
        '--method',
        method,
        ...(body ? ['--input', '-'] : []),
      ],
      {
        env,
        encoding: 'utf8',
        input: body ? JSON.stringify(body) : undefined,
        timeout: 10_000,
        maxBuffer: 1024 * 1024,
      }
    );
    if (result.error) throw result.error;
    const match = /^HTTP\/\S+ (\d+)/.exec(result.stdout ?? '');
    const separator = /\r?\n\r?\n/.exec(result.stdout ?? '');
    if (!match || !separator) {
      if (result.status === 0)
        throw new InvalidReleaseResponse(`${label}: invalid GitHub HTTP response`);
      throw new Error(`${label} failed: ${result.stderr ?? ''}`);
    }
    const payload = result.stdout.slice(separator.index + separator[0].length);
    const status = Number(match[1]);
    const data = parseReleaseJson(
      payload,
      label,
      result.status === 0 && status >= 200 && status < 300
    );
    return { status, data, exit: result.status };
  }
  function checked(endpoint, method, body) {
    const response = request(endpoint, method, body);
    assert(
      response.exit === 0 && response.status >= 200 && response.status < 300,
      `Index API ${method ?? 'GET'} ${endpoint} failed (${response.status}): ${response.data.message ?? ''}`
    );
    return response.data;
  }
  function sha(value) {
    assert(
      typeof value === 'string' && /^[a-f0-9]{40}$/.test(value),
      'Index API requires a commit/tree/blob SHA'
    );
    return value;
  }
  const commitTree = (tip, tree, message) =>
    sha(checked('git/commits', 'POST', { message, tree: sha(tree), parents: [sha(tip.sha)] }).sha);
  return {
    readTip() {
      const ref = checked('git/ref/heads/release-index');
      assert.equal(ref.object?.type, 'commit', 'Index branch must reference a commit');
      const commit = checked(`git/commits/${sha(ref.object.sha)}`);
      return { sha: sha(ref.object.sha), tree: sha(commit.tree?.sha) };
    },
    readFile(tip, file, limit) {
      assert(
        /^channels\/[a-z-]+\/(alpha|stable)\.json(\.sig)?$|^records\/[a-z0-9.-]+\.json(\.sig)?$/.test(
          file
        ),
        'Index path outside allowed documents'
      );
      const response = request(`contents/${file}?ref=${sha(tip)}`);
      if (response.status === 404) return null;
      assert(
        response.exit === 0 && response.status === 200,
        `Index file read failed (${response.status})`
      );
      const data = response.data;
      assert(
        data.type === 'file' &&
          data.encoding === 'base64' &&
          Number.isSafeInteger(data.size) &&
          data.size > 0 &&
          data.size <= limit,
        'Index file outside bounds'
      );
      const bytes = Buffer.from(data.content, 'base64');
      assert(bytes.length === data.size && bytes.length <= limit, 'Index file size mismatch');
      return bytes;
    },
    createCommit(tip, entries) {
      const tree = entries.map(({ path: file, bytes }) => ({
        path: file,
        mode: '100644',
        type: 'blob',
        sha: sha(
          checked('git/blobs', 'POST', { encoding: 'base64', content: bytes.toString('base64') })
            .sha
        ),
      }));
      const nextTree = checked('git/trees', 'POST', { base_tree: sha(tip.tree), tree });
      return commitTree(tip, nextTree.sha, `Advance verified release index: ${entries[0].path}`);
    },
    /** The Git blob SHA of every record sidecar at `tip`, by path. */
    listRecordSignatures(tip) {
      const listing = checked(`git/trees/${sha(tip.tree)}?recursive=1`);
      assert(
        listing.truncated === false && Array.isArray(listing.tree),
        'Index tree listing is incomplete'
      );
      return new Map(
        listing.tree
          .filter(({ path: file }) => RECORD_SIGNATURE_PATH.test(file))
          .map(({ path: file, sha: blob }) => [file, sha(blob)])
      );
    },
    /**
     * One commit of many record sidecars (#8009). Sidecars are ASCII JSON, so trees carry them
     * inline: a blob request for each would meet GitHub's limits on content creation.
     */
    createSignatureCommit(tip, entries, message) {
      assert(
        entries.length > 0 && entries.every(({ path: file }) => RECORD_SIGNATURE_PATH.test(file)),
        'Signature commits hold record sidecars only'
      );
      let tree = sha(tip.tree);
      for (let start = 0; start < entries.length; start += SIGNATURES_PER_TREE)
        tree = sha(
          checked('git/trees', 'POST', {
            base_tree: tree,
            tree: entries.slice(start, start + SIGNATURES_PER_TREE).map((entry) => ({
              path: entry.path,
              mode: '100644',
              type: 'blob',
              content: entry.bytes.toString('ascii'),
            })),
          }).sha
        );
      return commitTree(tip, tree, message);
    },
    advance(commit) {
      let response;
      try {
        response = request('git/refs/heads/release-index', 'PATCH', {
          sha: sha(commit),
          force: false,
        });
      } catch (failure) {
        if (!unreadableAnswer(failure)) throw failure;
        process.stderr.write(`${failure.message.split('\n', 1)[0]}\nReading the branch back.\n`);
        return 'unknown';
      }
      if (response.exit === 0 && response.status === 200) return 'updated';
      if (
        [409, 422].includes(response.status) &&
        ['Update is not a fast forward', 'Reference cannot be updated'].includes(
          response.data.message
        )
      )
        return 'race';
      throw new Error(
        `Index ref update failed (${response.status}): ${response.data.message ?? ''}`
      );
    },
  };
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    if (process.argv.length !== 3 || process.argv[2] !== 'preflight')
      throw new Error('Usage: release-index.mjs preflight');
    process.stdout.write(`${signingPreflight()} ok\n`);
  } catch (error) {
    process.stderr.write(`${error.message}\n`);
    process.exitCode = 1;
  }
}
