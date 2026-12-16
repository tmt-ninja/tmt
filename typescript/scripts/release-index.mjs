// Release records bind GitHub's real release identity to the already verified cargo-dist bytes.
// Protected branch activation and bootstrap execution require the owner's authorization.
import assert from 'node:assert/strict';
import {
  InvalidReleaseResponse,
  parseReleaseJson,
  retryReleaseRead,
} from './release-read-retry.mjs';
import { spawnSync } from 'node:child_process';
import { compareVersions } from './release-versions.mjs';
import { createHash } from 'node:crypto';
import path from 'node:path';
import { readBoundedFile, selectNativeArtifact } from './native-artifact-policy.mjs';
import { archivePrefix, releasePolicy } from './native-release-policy.mjs';
import { versionOfTag } from './release-versions.mjs';

export const RELEASE_RECORD = 'tmt-release-record.json';
export const RECORD_LIMIT = 256 * 1024;
export const POINTER_LIMIT = 16 * 1024;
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

/** A pointer binds the exact record bytes that publication verification checked. */
export function channelPointer(recordBytes, { bootstrap = false } = {}) {
  const record = parseReleaseRecord(recordBytes);
  return parseChannelPointer(
    JSON.stringify({
      schemaVersion: 1,
      product: record.product,
      channel: record.version.includes('-alpha.') ? 'alpha' : 'stable',
      version: record.version,
      tag: record.tag,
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

/** Only captured-parent, non-force commits may update this already initialized branch. */
export function updateReleaseIndex({ api, recordBytes, bootstrap = false, sleep }) {
  const pointer = channelPointer(recordBytes, { bootstrap });
  const pointerPath = `channels/${pointer.product}/${pointer.channel}.json`;
  const recordPath = `records/${pointer.tag}.json`;
  const pointerBytes = Buffer.from(`${JSON.stringify(pointer, null, 2)}\n`);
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
    const order = pointerOrder(current, pointer);
    if (bootstrap && order === 0)
      assert(existingRecord !== null, 'Bootstrap pointer has no record');
    if (order >= 0) return { changed: false, tip: tip.sha, path: pointerPath, attempts: attempt };
    const entries = [{ path: pointerPath, bytes: pointerBytes }];
    if (bootstrap && existingRecord === null)
      entries.push({ path: recordPath, bytes: Buffer.from(recordBytes) });
    const commit = api.createCommit(tip, entries);
    const outcome = api.advance(commit);
    if (outcome === 'race') continue;
    assert.equal(outcome, 'updated', 'Unknown index update outcome');
    // Bounded re-read of an observed stale/absent pointer; writes are never retried here.
    let staleFailure;
    const observed = retryReleaseRead(
      () => {
        const tip = api.readTip();
        const readback = api.readFile(tip.sha, pointerPath, POINTER_LIMIT);
        const observedOrder = readback === null ? null : pointerOrder(readback, pointer);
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
        return tip;
      },
      { label: 'Index pointer readback', sleep, retryIf: (failure) => failure === staleFailure }
    );
    if (bootstrap) {
      const bytes = api.readFile(observed.sha, recordPath, RECORD_LIMIT);
      assert(
        bytes !== null && Buffer.from(bytes).equals(Buffer.from(recordBytes)),
        'Index record readback failed'
      );
    }
    return { changed: true, tip: observed.sha, path: pointerPath, attempts: attempt };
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
  return {
    readTip() {
      const ref = checked('git/ref/heads/release-index');
      assert.equal(ref.object?.type, 'commit', 'Index branch must reference a commit');
      const commit = checked(`git/commits/${sha(ref.object.sha)}`);
      return { sha: sha(ref.object.sha), tree: sha(commit.tree?.sha) };
    },
    readFile(tip, file, limit) {
      assert(
        /^channels\/[a-z-]+\/(alpha|stable)\.json$|^records\/[a-z0-9.-]+\.json$/.test(file),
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
      return sha(
        checked('git/commits', 'POST', {
          message: `Advance verified release index: ${entries[0].path}`,
          tree: sha(nextTree.sha),
          parents: [sha(tip.sha)],
        }).sha
      );
    },
    advance(commit) {
      const response = request('git/refs/heads/release-index', 'PATCH', {
        sha: sha(commit),
        force: false,
      });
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
