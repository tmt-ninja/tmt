import {
  createHash,
  createPublicKey,
  generateKeyPairSync,
  verify as cryptoVerify,
} from 'node:crypto';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vite-plus/test';
import {
  channelPointer,
  updateReleaseIndex,
  ghIndexApi,
  type IndexApi,
  type IndexSigner,
  createReleaseRecord,
  parseChannelPointer,
  parseReleaseRecord,
  releaseRecordBytes,
  verifyReleaseRecord,
  verifyIndexSignature,
  indexSignatureMessage,
  parseIndexKeys,
  readIndexKeys,
  requireSigningPreflight,
  signingPreflight,
  takeIndexSigner,
  KEYS_LIMIT,
  SIGNATURE_LIMIT,
  SIGNING_KEY_ENV,
  POINTER_LIMIT,
  RECORD_LIMIT,
} from '../../scripts/release-index.mjs';
import { writeRecordFixture, RECORD_TARGETS } from '../support/release-record-fixture.js';
import { keyList, throwawayKey, throwawaySigner } from '../support/release-index-keys.js';
const roots: string[] = [];
afterEach(() => {
  for (const root of roots.splice(0)) rmSync(root, { recursive: true, force: true });
});
const fixture = (product = 'cli', tag = 'v5.0.0-alpha.9', historical = false) => {
  const directory = mkdtempSync(path.join(tmpdir(), 'release-record-'));
  roots.push(directory);
  const { record } = writeRecordFixture(directory, product, tag, historical);
  return {
    directory,
    record,
    input: { directory, product, tag, releaseId: 1, sourceSha: 'a'.repeat(40) },
  };
};
const sha256 = (bytes: Buffer) => createHash('sha256').update(bytes).digest('hex');

describe('release-index v1', () => {
  it.each([
    ['cli', 'v5.0.0-alpha.9'],
    ['ops', 'tmt-ops-v0.1.0-alpha.2'],
    ['colab', 'tmt-colab-v0.1.0'],
    ['page', 'tmt-page-v0.1.0'],
  ])('binds %s record identity to each actual manifest/archive byte', (product, tag) => {
    const { directory, record, input } = fixture(product, tag);
    const manifest = readFileSync(path.join(directory, 'dist-manifest.json'));
    expect(record).toEqual({
      schemaVersion: 1,
      product,
      version: tag.slice(tag.indexOf('v') + 1),
      tag,
      releaseId: 1,
      sourceSha: 'a'.repeat(40),
      manifest: {
        name: 'dist-manifest.json',
        url: `https://github.com/tmt-ninja/tmt/releases/download/${tag}/dist-manifest.json`,
        size: manifest.length,
        sha256: sha256(manifest),
      },
      archives: Object.fromEntries(
        RECORD_TARGETS.map((target) => {
          const name = `${product === 'cli' ? 'tmt-cli' : `tmt-${product}`}-${target}.tar.gz`;
          const bytes = Buffer.from(`inert archive ${target}`);
          return [
            target,
            {
              name,
              url: `https://github.com/tmt-ninja/tmt/releases/download/${tag}/${name}`,
              size: bytes.length,
              sha256: sha256(bytes),
            },
          ];
        })
      ),
    });
    expect(verifyReleaseRecord({ ...input, recordBytes: releaseRecordBytes(record) })).toEqual(
      record
    );
    expect(releaseRecordBytes(createReleaseRecord(input))).toEqual(releaseRecordBytes(record));
  });

  it('verifies historical Intel archives and rejects them in new records', () => {
    const { record, input } = fixture('cli', 'v5.0.0-alpha.9', true);
    const recordBytes = releaseRecordBytes(record);
    expect(parseReleaseRecord(recordBytes)).toEqual(record);
    expect(verifyReleaseRecord({ ...input, recordBytes })).toEqual(record);
    expect(() => createReleaseRecord(input)).toThrow('Unsupported release-index target');
    const missingSupported = structuredClone(record);
    delete missingSupported.archives['aarch64-apple-darwin'];
    expect(() => parseReleaseRecord(JSON.stringify(missingSupported))).toThrow(
      'all three supported native targets'
    );
  });

  it('accepts additive fields without permitting required fields to disagree', () => {
    const { record, input } = fixture();
    const extended = { ...record, later: true, manifest: { ...record.manifest, later: true } };
    expect(verifyReleaseRecord({ ...input, recordBytes: JSON.stringify(extended) })).toEqual(
      extended
    );
    expect(() =>
      verifyReleaseRecord({ ...input, releaseId: 2, recordBytes: JSON.stringify(record) })
    ).toThrow('releaseId mismatch');
    expect(() =>
      verifyReleaseRecord({
        ...input,
        sourceSha: 'b'.repeat(40),
        recordBytes: JSON.stringify(record),
      })
    ).toThrow('sourceSha mismatch');
  });

  it.each([
    ['unsupported schema', { schemaVersion: 2 }, 'Unsupported release-index schema'],
    ['zero release ID', { releaseId: 0 }, 'positive safe release ID'],
    ['unsafe release ID', { releaseId: Number.MAX_SAFE_INTEGER + 1 }, 'positive safe release ID'],
    ['source SHA', { sourceSha: 'main' }, 'source SHA'],
    ['foreign product', { product: 'other' }, 'Unknown native product'],
    ['tag', { tag: 'v5.0.0-alpha.8' }, 'tag/version mismatch'],
    ['leading zero', { version: '05.0.0-alpha.9' }, 'canonical stable or alpha version'],
    ['beta', { version: '5.0.0-beta.9' }, 'canonical stable or alpha version'],
    ['target count', { archives: {} }, 'all three supported native targets'],
  ])('refuses %s', (_name, change, error) => {
    const { record } = fixture();
    expect(() => parseReleaseRecord(JSON.stringify({ ...record, ...change }))).toThrow(error);
  });

  it.each([
    ['url', 'https://example.com/manifest', 'URL mismatch'],
    ['name', '../manifest', 'name mismatch'],
    ['size', 0, 'size outside bounds'],
    ['size', 4 * 1024 * 1024 + 1, 'size outside bounds'],
    ['sha256', 'short', 'requires SHA-256'],
  ])('refuses manifest %s=%s', (key, value, error) => {
    const { record } = fixture();
    expect(() =>
      parseReleaseRecord(
        JSON.stringify({ ...record, manifest: { ...record.manifest, [key]: value } })
      )
    ).toThrow(error);
  });

  it('refuses target aliases, cross-target assets, changed bytes and manifest checksums', () => {
    const { record, input, directory } = fixture();
    const first = RECORD_TARGETS[0];
    const archives = { ...record.archives };
    delete archives[first];
    archives['aarch64-linux'] = record.archives[first];
    expect(() => parseReleaseRecord(JSON.stringify({ ...record, archives }))).toThrow(
      'all three supported native targets'
    );
    expect(() =>
      parseReleaseRecord(
        JSON.stringify({
          ...record,
          archives: { ...record.archives, [first]: record.archives[RECORD_TARGETS[1]] },
        })
      )
    ).toThrow('name mismatch');
    writeFileSync(path.join(directory, record.archives[first].name), 'changed');
    expect(() => createReleaseRecord(input)).toThrow('archive checksum mismatch');
    const fresh = fixture();
    const wrong = {
      ...fresh.record,
      manifest: { ...fresh.record.manifest, sha256: 'b'.repeat(64) },
    };
    expect(() =>
      verifyReleaseRecord({ ...fresh.input, recordBytes: JSON.stringify(wrong) })
    ).toThrow('asset sha256 mismatch');
  });

  it('validates only the canonical pointer locations and binds version/channel/record limits', () => {
    const { record } = fixture();
    const pointer = {
      schemaVersion: 1,
      product: 'cli',
      channel: 'alpha',
      version: record.version,
      tag: record.tag,
      record: {
        url: `https://github.com/tmt-ninja/tmt/releases/download/${record.tag}/tmt-release-record.json`,
        size: 100,
        sha256: 'a'.repeat(64),
      },
    };
    expect(parseChannelPointer(JSON.stringify(pointer))).toEqual(pointer);
    const backfill = {
      ...pointer,
      record: {
        ...pointer.record,
        url: `https://raw.githubusercontent.com/tmt-ninja/tmt/release-index/records/${record.tag}.json`,
      },
    };
    expect(parseChannelPointer(JSON.stringify(backfill))).toEqual(backfill);
    expect(() => parseChannelPointer(JSON.stringify({ ...pointer, channel: 'stable' }))).toThrow(
      'channel/version mismatch'
    );
    expect(() =>
      parseChannelPointer(
        JSON.stringify({
          ...pointer,
          record: { ...pointer.record, url: 'https://api.github.com/record' },
        })
      )
    ).toThrow('record URL mismatch');
    expect(() =>
      parseChannelPointer(
        JSON.stringify({ ...pointer, record: { ...pointer.record, size: RECORD_LIMIT + 1 } })
      )
    ).toThrow('record size outside bounds');
    expect(() => parseChannelPointer(' '.repeat(POINTER_LIMIT + 1))).toThrow('byte cap');
    expect(() => parseReleaseRecord(' '.repeat(RECORD_LIMIT + 1))).toThrow('byte cap');
    expect(() => parseReleaseRecord('{')).toThrow();
  });

  it('still reads what was published under the previous repository name, and nothing else', () => {
    const { record } = fixture();
    const earlier = (text: string) => text.replaceAll('tmt-ninja/tmt', 'pj-tmt/tmt');
    // A record published before the rename keeps validating, byte for byte.
    const published = Buffer.from(earlier(releaseRecordBytes(record).toString()));
    expect(published.toString()).toContain('github.com/pj-tmt/tmt/releases/download/');
    expect(parseReleaseRecord(published)).toEqual(JSON.parse(published.toString()));
    // So do its pointers, in both the release-asset and the backfill form.
    for (const bootstrap of [false, true]) {
      const pointer = earlier(
        JSON.stringify(channelPointer(releaseRecordBytes(record), { bootstrap, sequence: 1 }))
      );
      expect(parseChannelPointer(pointer)).toEqual(JSON.parse(pointer));
    }
    // A foreign owner, another path, or another tag is still refused.
    const asset = releaseRecordBytes(record).toString();
    for (const url of [
      'https://github.com/other-org/tmt/releases/download/',
      'https://github.com/pj-tmt/other/releases/download/',
      'https://github.com/pj-tmt/tmt/archive/',
    ]) {
      const changed = asset.replaceAll('https://github.com/tmt-ninja/tmt/releases/download/', url);
      expect(() => parseReleaseRecord(Buffer.from(changed))).toThrow('asset URL mismatch');
    }
    const otherTag = earlier(asset).replaceAll(`/${record.tag}/`, '/v5.0.0-alpha.10/');
    expect(() => parseReleaseRecord(Buffer.from(otherTag))).toThrow('asset URL mismatch');
  });

  it('verifies a record published under the previous name against fresh bytes', () => {
    const { record, input } = fixture();
    const published = Buffer.from(
      releaseRecordBytes(record).toString().replaceAll('tmt-ninja/tmt', 'pj-tmt/tmt')
    );
    expect(verifyReleaseRecord({ ...input, recordBytes: published }).tag).toBe(record.tag);
  });
});

function indexFixture() {
  const documents = new Map<string, Buffer>();
  let number = 1;
  let pending: { path: string; bytes: Buffer }[] = [];
  const calls: { tip: string; paths: string[] }[] = [];
  const api: IndexApi = {
    readTip: () => ({ sha: String(number).padStart(40, '0'), tree: 'b'.repeat(40) }),
    readFile: (_tip, file, limit) => {
      const bytes = documents.get(file) ?? null;
      if (bytes && bytes.length > limit) throw new Error('oversize file');
      return bytes;
    },
    createCommit: (tip, entries) => {
      calls.push({ tip: tip.sha, paths: entries.map(({ path }) => path) });
      pending = entries;
      return 'c'.repeat(40);
    },
    advance: () => {
      number += 1;
      for (const { path, bytes } of pending) documents.set(path, bytes);
      return 'updated';
    },
  };
  return { api, documents, calls };
}

describe('protected release-index updates', () => {
  let signer: IndexSigner;
  beforeEach(() => {
    ({ signer } = throwawaySigner());
  });
  it('binds exact record bytes and updates only the selected channel, idempotently', () => {
    const { record } = fixture();
    const recordBytes = releaseRecordBytes(record);
    const { api, documents, calls } = indexFixture();
    documents.set('channels/ops/alpha.json', Buffer.from('untouched'));
    const expected = {
      schemaVersion: 1,
      product: 'cli',
      channel: 'alpha',
      version: '5.0.0-alpha.9',
      tag: 'v5.0.0-alpha.9',
      sequence: 1,
      record: {
        url: 'https://github.com/tmt-ninja/tmt/releases/download/v5.0.0-alpha.9/tmt-release-record.json',
        size: recordBytes.length,
        sha256: sha256(recordBytes),
      },
    };
    expect(channelPointer(recordBytes, { sequence: 1 })).toEqual(expected);
    expect(updateReleaseIndex({ api, signer, recordBytes })).toMatchObject({
      changed: true,
      attempts: 1,
    });
    expect(JSON.parse(documents.get('channels/cli/alpha.json')!.toString())).toEqual(expected);
    expect(documents.get('channels/ops/alpha.json')!.toString()).toBe('untouched');
    expect(calls).toEqual([
      {
        tip: '0'.repeat(39) + '1',
        paths: ['channels/cli/alpha.json', 'channels/cli/alpha.json.sig'],
      },
    ]);
    const signed = documents.get('channels/cli/alpha.json')!;
    expect(
      verifyIndexSignature({
        kind: 'pointer',
        bytes: signed,
        signatureBytes: documents.get('channels/cli/alpha.json.sig')!,
        keys: signer.keys,
        requireActive: true,
      })
    ).toBe(signer.keyId);
    expect(updateReleaseIndex({ api, signer, recordBytes }).changed).toBe(false);
    const older = { ...record, version: '5.0.0-alpha.8', tag: 'v5.0.0-alpha.8' };
    const olderPointer = {
      ...expected,
      version: older.version,
      tag: older.tag,
      record: { ...expected.record, url: expected.record.url.replace('alpha.9', 'alpha.8') },
    };
    // Lower versions are no-ops even if their valid record bytes differ.
    const bytes = recordBytes.toString().replaceAll('alpha.9', 'alpha.8');
    expect(updateReleaseIndex({ api, signer, recordBytes: bytes }).changed).toBe(false);
    expect(parseChannelPointer(JSON.stringify(olderPointer)).version).toBe(older.version);
    expect(calls).toHaveLength(1);
    expect(
      updateReleaseIndex({
        api,
        signer,
        recordBytes: recordBytes.toString().replaceAll('alpha.9', 'alpha.10'),
      }).changed
    ).toBe(true);
    expect(parseChannelPointer(documents.get('channels/cli/alpha.json')!)).toMatchObject({
      version: '5.0.0-alpha.10',
      sequence: 2,
    });
    expect(calls).toHaveLength(2);
  });

  it('rejects malformed pointers, wrong identity, equal-version conflicts and oversized reads before effects', () => {
    const recordBytes = releaseRecordBytes(fixture().record);
    for (const pointer of [
      Buffer.from('bad'),
      Buffer.from(
        JSON.stringify({ ...channelPointer(recordBytes, { sequence: 1 }), product: 'ops' })
      ),
      Buffer.from(
        JSON.stringify({
          ...channelPointer(recordBytes, { sequence: 1 }),
          record: {
            ...channelPointer(recordBytes, { sequence: 1 }).record,
            sha256: 'f'.repeat(64),
          },
        })
      ),
      Buffer.alloc(POINTER_LIMIT + 1),
    ]) {
      const { api, documents, calls } = indexFixture();
      documents.set('channels/cli/alpha.json', pointer);
      expect(() => updateReleaseIndex({ api, signer, recordBytes })).toThrow();
      expect(calls).toEqual([]);
    }
  });

  it('re-applies races against a new tip preserving concurrent products, and fails after exactly five', () => {
    const recordBytes = releaseRecordBytes(fixture().record);
    const { api, documents, calls } = indexFixture();
    const advance = api.advance;
    let attempts = 0;
    api.advance = (commit) => {
      attempts += 1;
      if (attempts < 5) {
        documents.set('channels/ops/alpha.json', Buffer.from(String(attempts)));
        return 'race';
      }
      return advance(commit);
    };
    const readTip = api.readTip;
    api.readTip = () => ({ ...readTip(), sha: String(attempts + 1).padStart(40, '0') });
    expect(updateReleaseIndex({ api, signer, recordBytes })).toMatchObject({
      changed: true,
      attempts: 5,
    });
    expect(calls.map(({ tip }) => tip)).toEqual(
      [1, 2, 3, 4, 5].map((n) => String(n).padStart(40, '0'))
    );
    expect(documents.get('channels/ops/alpha.json')!.toString()).toBe('4');
    api.advance = () => 'race';
    documents.delete('channels/cli/alpha.json');
    const before = calls.length;
    expect(() => updateReleaseIndex({ api, signer, recordBytes })).toThrow('5 attempts');
    expect(calls.length - before).toBe(5);
  });

  it('accepts a concurrent higher version without overwriting and refuses unexpected failures/readback', () => {
    const recordBytes = releaseRecordBytes(fixture().record);
    const { api, documents, calls } = indexFixture();
    api.advance = () => {
      documents.set(
        'channels/cli/alpha.json',
        Buffer.from(
          JSON.stringify(
            channelPointer(recordBytes.toString().replaceAll('alpha.9', 'alpha.10'), {
              sequence: 1,
            })
          )
        )
      );
      return 'race';
    };
    expect(updateReleaseIndex({ api, signer, recordBytes })).toMatchObject({
      changed: false,
      attempts: 2,
    });
    expect(calls).toHaveLength(1);
    documents.clear();
    api.advance = () => {
      throw new Error('permission denied');
    };
    expect(() => updateReleaseIndex({ api, signer, recordBytes })).toThrow('permission denied');
    expect(calls).toHaveLength(2);
    api.advance = () => 'updated';
    expect(() => updateReleaseIndex({ api, signer, recordBytes, sleep: () => {} })).toThrow(
      'readback failed'
    );
  });

  it('reads the branch back after an unanswered update that applied, without another update', () => {
    const recordBytes = releaseRecordBytes(fixture().record);
    const { api, documents, calls } = indexFixture();
    const advance = api.advance;
    api.advance = (commit) => {
      advance(commit);
      return 'unknown';
    };
    expect(updateReleaseIndex({ api, signer, recordBytes })).toMatchObject({
      changed: true,
      attempts: 1,
    });
    expect(calls).toHaveLength(1);
    expect(documents.has('channels/cli/alpha.json')).toBe(true);
  });

  it('takes the next of five attempts after an unanswered update that did not apply', () => {
    const recordBytes = releaseRecordBytes(fixture().record);
    const { api, calls } = indexFixture();
    const advance = api.advance;
    api.advance = () => 'unknown';
    expect(() => updateReleaseIndex({ api, signer, recordBytes })).toThrow('5 attempts');
    expect(calls).toHaveLength(5);
    let attempts = 0;
    api.advance = (commit) => (++attempts === 1 ? 'unknown' : advance(commit));
    expect(updateReleaseIndex({ api, signer, recordBytes })).toMatchObject({
      changed: true,
      attempts: 2,
    });
  });

  it('fails when the readback after an unanswered update fails, without another update', () => {
    const recordBytes = releaseRecordBytes(fixture().record);
    const { api, calls } = indexFixture();
    api.advance = () => {
      api.readTip = () => {
        throw new Error('readback unavailable');
      };
      return 'unknown';
    };
    expect(() => updateReleaseIndex({ api, signer, recordBytes })).toThrow('readback unavailable');
    expect(calls).toHaveLength(1);
  });

  it('requires exact post-write pointer bytes unless a validated newer pointer won the race', () => {
    const recordBytes = releaseRecordBytes(fixture().record);
    const { api, documents } = indexFixture();
    const advance = api.advance;
    api.advance = (commit) => {
      const result = advance(commit);
      documents.set(
        'channels/cli/alpha.json',
        Buffer.from(JSON.stringify(channelPointer(recordBytes, { sequence: 1 })))
      );
      return result;
    };
    expect(() => updateReleaseIndex({ api, signer, recordBytes })).toThrow('readback bytes failed');
  });

  it.each([
    ['older then fresh', 'older', 2, undefined],
    ['null then fresh', 'absent', 2, undefined],
    ['persistent older', 'older', 3, 'Index pointer readback bytes failed'],
    ['persistent null', 'absent', 3, 'Index pointer readback failed'],
    ['equal bytes conflict', 'bytes', 1, 'Index pointer readback bytes failed'],
    ['equal identity conflict', 'identity', 1, 'Equal-version index identity conflict'],
    ['higher concurrent pointer', 'higher', 1, undefined],
    ['API failure', 'api', 1, 'read refused'],
    ['invalid JSON', 'invalid', 1, 'invalid'],
  ] as const)('bounds post-update reads: %s', (name, shape, reads, message) => {
    const recordBytes = releaseRecordBytes(fixture().record);
    const wanted = `${JSON.stringify(channelPointer(recordBytes, { sequence: 1 }), null, 2)}\n`;
    const { api, calls, documents } = indexFixture();
    const readTip = api.readTip;
    const advance = api.advance;
    let updated = false;
    let readbacks = 0;
    let advances = 0;
    const tips: string[] = [];
    const waits: number[] = [];
    const failure = new Error('read refused');
    api.advance = (commit) => {
      advances += 1;
      updated = true;
      return advance(commit);
    };
    api.readTip = () => {
      if (!updated) return readTip();
      const sha = String(++readbacks).padStart(40, '0');
      tips.push(sha);
      return { ...readTip(), sha };
    };
    api.readFile = (tip, file) => {
      if (!updated) return null;
      expect(tip).toBe(tips.at(-1));
      if (file.endsWith('.sig')) return documents.get(file) ?? null;
      if (name.endsWith('then fresh') && readbacks > 1) return Buffer.from(wanted);
      if (shape === 'api') throw failure;
      if (shape === 'absent') return null;
      if (shape === 'older') return Buffer.from(wanted.replaceAll('alpha.9', 'alpha.8'));
      if (shape === 'higher') return Buffer.from(wanted.replaceAll('alpha.9', 'alpha.10'));
      if (shape === 'bytes') return Buffer.from(wanted.trim());
      if (shape === 'invalid') return Buffer.from('{');
      const pointer = JSON.parse(wanted);
      pointer.record.sha256 = 'f'.repeat(64);
      return Buffer.from(JSON.stringify(pointer));
    };
    const stderr = vi.spyOn(process.stderr, 'write').mockImplementation(() => true);
    try {
      const run = () =>
        updateReleaseIndex({ api, signer, recordBytes, sleep: (ms) => waits.push(ms) });
      if (message) {
        if (shape === 'api') {
          let caught: unknown;
          try {
            run();
          } catch (error) {
            caught = error;
          }
          expect(caught).toBe(failure);
        } else if (shape === 'invalid') {
          expect(run).toThrow(SyntaxError);
        } else {
          expect(run).toThrow(message);
        }
      } else {
        expect(run()).toMatchObject({ changed: true, tip: tips.at(-1), attempts: 1 });
      }
      expect(readbacks).toBe(reads);
      expect(waits).toEqual(reads === 3 ? [1000, 2000] : reads === 2 ? [1000] : []);
      expect(calls).toHaveLength(1);
      expect(advances).toBe(1);
      const staleReads = message ? reads : reads - 1;
      const diagnostics = stderr.mock.calls.map(([line]) => String(line));
      if (shape === 'older' || shape === 'absent') {
        expect(
          diagnostics.filter((line) => line.startsWith('Index pointer readback tip='))
        ).toEqual(
          tips
            .slice(0, staleReads)
            .map(
              (tip) => `Index pointer readback tip=${tip} order=${shape === 'older' ? -1 : null}\n`
            )
        );
      } else {
        expect(diagnostics).toEqual([]);
      }
    } finally {
      stderr.mockRestore();
    }
  });

  it('treats an index entry written under the previous name as the same identity, and advances past it', () => {
    const { record } = fixture();
    const recordBytes = releaseRecordBytes(record);
    const { api, documents } = indexFixture();
    const pointer = channelPointer(recordBytes, { sequence: 1 });
    const earlier = Buffer.from(
      `${JSON.stringify(pointer, null, 2).replaceAll('tmt-ninja/tmt', 'pj-tmt/tmt')}\n`
    );
    documents.set('channels/cli/alpha.json', earlier);
    // Re-indexing the same tag after the rename is a no-op, not an identity conflict.
    expect(updateReleaseIndex({ api, signer, recordBytes }).changed).toBe(false);
    expect(documents.get('channels/cli/alpha.json')).toEqual(earlier);
    // A newer release advances over it and is written under the new name.
    const newer = { ...record, version: '5.0.0-alpha.10', tag: 'v5.0.0-alpha.10' };
    const newerBytes = Buffer.from(
      releaseRecordBytes(record).toString().replaceAll('alpha.9', 'alpha.10')
    );
    expect(updateReleaseIndex({ api, signer, recordBytes: newerBytes }).changed).toBe(true);
    const written = documents.get('channels/cli/alpha.json')!.toString();
    expect(JSON.parse(written).tag).toBe(newer.tag);
    expect(written).toContain('github.com/tmt-ninja/tmt/releases/download/');
    expect(written).not.toContain('pj-tmt');
  });

  it('writes the historical record and pointer atomically, retaining immutable record bytes', () => {
    const recordBytes = releaseRecordBytes(fixture().record);
    const { api, documents, calls } = indexFixture();
    expect(updateReleaseIndex({ api, signer, recordBytes, bootstrap: true }).changed).toBe(true);
    expect(calls[0].paths).toEqual([
      'channels/cli/alpha.json',
      'channels/cli/alpha.json.sig',
      'records/v5.0.0-alpha.9.json',
      'records/v5.0.0-alpha.9.json.sig',
    ]);
    expect(
      verifyIndexSignature({
        kind: 'record',
        bytes: recordBytes,
        signatureBytes: documents.get('records/v5.0.0-alpha.9.json.sig')!,
        keys: signer.keys,
      })
    ).toBe(signer.keyId);
    expect(documents.get('records/v5.0.0-alpha.9.json')).toEqual(recordBytes);
    expect(channelPointer(recordBytes, { bootstrap: true, sequence: 1 }).record.url).toBe(
      'https://raw.githubusercontent.com/tmt-ninja/tmt/release-index/records/v5.0.0-alpha.9.json'
    );
    expect(updateReleaseIndex({ api, signer, recordBytes, bootstrap: true }).changed).toBe(false);
    documents.delete('records/v5.0.0-alpha.9.json');
    expect(() => updateReleaseIndex({ api, signer, recordBytes, bootstrap: true })).toThrow(
      'no record'
    );
    documents.set('records/v5.0.0-alpha.9.json', Buffer.from('conflict'));
    expect(() => updateReleaseIndex({ api, signer, recordBytes, bootstrap: true })).toThrow(
      'immutable'
    );
  });
});

function http(status: number, data: unknown) {
  return {
    status: status < 300 ? 0 : 1,
    stdout: `HTTP/2.0 ${status} Status\r\ncontent-type: application/json\r\n\r\n${JSON.stringify(data)}`,
    stderr: '',
  };
}

describe('release-index Git API boundary', () => {
  it('retries empty index GET responses but never replays a ref update (#7912)', () => {
    const sha = 'a'.repeat(40);
    const sleeps: number[] = [],
      calls: string[] = [];
    const api = ghIndexApi({
      repository: 'tmt-ninja/tmt',
      sleep: (ms) => sleeps.push(ms),
      spawn: (_, args) => {
        calls.push(args[1]!);
        if (calls.length === 1) return { status: 0, stdout: '', stderr: '' };
        if (calls.length === 3) return http(200, { object: { type: 'commit', sha } });
        if (calls.length === 4) return http(200, { tree: { sha } });
        return { status: 0, stdout: 'HTTP/2.0 200 OK\r\n\r\n{', stderr: '' };
      },
    });
    expect(api.readTip()).toEqual({ sha, tree: sha });
    expect(calls.slice(0, 3)).toEqual(
      Array(3).fill('repos/tmt-ninja/tmt/git/ref/heads/release-index')
    );
    expect(api.advance(sha)).toBe('unknown');
    expect(calls).toHaveLength(5);
    expect(sleeps).toEqual([1000, 2000]);
  });

  it.each([
    ['no HTTP response', { status: 0, stdout: '', stderr: '' }],
    ['an empty 200 body', { status: 0, stdout: 'HTTP/2.0 200 OK\r\n\r\n', stderr: '' }],
    [
      'a failed exit with an empty body',
      { status: 1, stdout: 'HTTP/2.0 200 OK\r\n\r\n', stderr: '' },
    ],
    ['a gh decode error', { status: 1, stdout: '', stderr: 'unexpected end of JSON input' }],
    ['an HTML error body', { status: 1, stdout: 'HTTP/2.0 502 Bad\r\n\r\n<html>', stderr: '' }],
  ])('reports a ref update answered with %s as unknown, sent once', (_shape, answer) => {
    const spawn = vi.fn(() => answer);
    const api = ghIndexApi({ repository: 'tmt-ninja/tmt', spawn, sleep: () => {} });
    expect(api.advance('a'.repeat(40))).toBe('unknown');
    expect(spawn).toHaveBeenCalledTimes(1);
  });

  it('preserves an absent index file and does not retry failed gh exits', () => {
    const sleep = vi.fn();
    const api = ghIndexApi({
      repository: 'tmt-ninja/tmt',
      sleep,
      spawn: (_, args) =>
        args[1]!.includes('contents/')
          ? http(404, { message: 'Not Found' })
          : { status: 1, stdout: 'HTTP/2.0 403 Forbidden\r\n\r\n', stderr: '' },
    });
    expect(api.readFile('a'.repeat(40), 'channels/cli/alpha.json', POINTER_LIMIT)).toBeNull();
    expect(() => api.readTip()).toThrow(
      'gh api GET repos/tmt-ninja/tmt/git/ref/heads/release-index'
    );
    expect(sleep).not.toHaveBeenCalled();
  });

  it('uses captured parent/base tree, base64 bytes and force:false without credentials in argv', () => {
    const calls: { args: readonly string[]; input: any }[] = [];
    const sha = 'a'.repeat(40);
    const api = ghIndexApi({
      repository: 'tmt-ninja/tmt',
      spawn: (_command, args, options) => {
        const input = JSON.parse((options as { input?: string }).input ?? 'null');
        calls.push({ args, input });
        if (args[1].endsWith('git/ref/heads/release-index'))
          return http(200, { object: { type: 'commit', sha } });
        if (args[1].includes('git/commits/') && !input) return http(200, { tree: { sha } });
        if (args[1].includes('contents/')) return http(404, { message: 'Not Found' });
        return http(input?.force === false ? 200 : 201, { sha });
      },
    });
    const tip = api.readTip();
    expect(tip).toEqual({ sha, tree: sha });
    expect(api.readFile(tip.sha, 'channels/cli/alpha.json', POINTER_LIMIT)).toBeNull();
    const commit = api.createCommit(tip, [
      { path: 'channels/cli/alpha.json', bytes: Buffer.from('actual bytes') },
    ]);
    expect(api.advance(commit)).toBe('updated');
    expect(calls.map((c) => c.input).filter(Boolean)).toEqual([
      { encoding: 'base64', content: Buffer.from('actual bytes').toString('base64') },
      {
        base_tree: sha,
        tree: [{ path: 'channels/cli/alpha.json', mode: '100644', type: 'blob', sha }],
      },
      {
        message: 'Advance verified release index: channels/cli/alpha.json',
        tree: sha,
        parents: [sha],
      },
      { sha, force: false },
    ]);
    expect(calls.every((c) => c.args.includes('--include'))).toBe(true);
  });

  it.each([
    [422, 'Update is not a fast forward', 'race'],
    [409, 'Update is not a fast forward', 'race'],
    [409, 'Conflict', null],
    [403, 'Forbidden', null],
    [422, 'Validation Failed', null],
    [500, 'Server Error', null],
  ])('only exact non-fast-forward is retryable (%s %s)', (status, message, outcome) => {
    const api = ghIndexApi({
      repository: 'tmt-ninja/tmt',
      spawn: () => http(status as number, { message }),
    });
    if (outcome) expect(api.advance('a'.repeat(40))).toBe(outcome);
    else expect(() => api.advance('a'.repeat(40))).toThrow('update failed');
  });

  it('fails on a missing/malformed branch, oversize/invalid file or transport error', () => {
    for (const response of [
      http(404, { message: 'Not Found' }),
      http(200, { object: { type: 'tag', sha: 'a'.repeat(40) } }),
      http(200, { object: { type: 'commit', sha: 'bad' } }),
    ]) {
      expect(() =>
        ghIndexApi({ repository: 'tmt-ninja/tmt', spawn: () => response }).readTip()
      ).toThrow();
    }
    for (const data of [
      { type: 'file', encoding: 'base64', size: POINTER_LIMIT + 1, content: '' },
      { type: 'file', encoding: 'base64', size: 1, content: Buffer.from('xx').toString('base64') },
      { type: 'symlink', encoding: 'base64', size: 1, content: 'eA==' },
    ]) {
      expect(() =>
        ghIndexApi({ repository: 'tmt-ninja/tmt', spawn: () => http(200, data) }).readFile(
          'a'.repeat(40),
          'channels/cli/alpha.json',
          POINTER_LIMIT
        )
      ).toThrow();
    }
    const error = new Error('network');
    expect(() =>
      ghIndexApi({
        repository: 'tmt-ninja/tmt',
        spawn: () => ({ error, status: null, stdout: '', stderr: '' }),
      }).readTip()
    ).toThrow(error);
    expect(() => ghIndexApi({ repository: 'other/repo' })).toThrow('repository mismatch');
  });
});

describe('release-index signatures (#8009)', () => {
  const pointerBytes = () =>
    Buffer.from(
      `${JSON.stringify(channelPointer(releaseRecordBytes(fixture().record), { sequence: 3 }), null, 2)}\n`
    );

  it("signs Core's exact domain-separated message into a bounded sidecar", () => {
    const { signer, entry } = throwawaySigner();
    const bytes = pointerBytes();
    const sidecar = signer.sign('pointer', bytes);
    expect(sidecar.length).toBeLessThanOrEqual(SIGNATURE_LIMIT);
    expect(sidecar.toString().endsWith('}\n')).toBe(true);
    const parsed = JSON.parse(sidecar.toString());
    expect(Object.keys(parsed)).toEqual(['schemaVersion', 'keyId', 'signature']);
    expect(parsed).toMatchObject({ schemaVersion: 1, keyId: signer.keyId });
    expect(parsed.signature).toMatch(/^[A-Za-z0-9_-]{86}$/);
    // An independent check with the raw public key, outside the module's own verifier.
    const message = Buffer.concat([Buffer.from('tmt-release-index-v1\0pointer\0'), bytes]);
    expect(indexSignatureMessage('pointer', bytes)).toEqual(message);
    const publicKey = createPublicKey({
      key: { kty: 'OKP', crv: 'Ed25519', x: entry.publicKey },
      format: 'jwk',
    });
    expect(cryptoVerify(null, message, publicKey, Buffer.from(parsed.signature, 'base64url'))).toBe(
      true
    );
    // Ed25519 is deterministic: a rerun signs the same bytes identically.
    expect(signer.sign('pointer', bytes)).toEqual(sidecar);
    expect(() => indexSignatureMessage('go-sums' as never, bytes)).toThrow('kind');
  });

  it('refuses tampered pointer and record bytes, swapped kinds, a wrong key and malformed sidecars', () => {
    const { signer } = throwawaySigner();
    const record = releaseRecordBytes(fixture().record);
    const pointer = pointerBytes();
    const recordSig = signer.sign('record', record);
    const pointerSig = signer.sign('pointer', pointer);
    const verify = (kind: 'record' | 'pointer', bytes: Buffer, signatureBytes: Buffer) =>
      verifyIndexSignature({ kind, bytes, signatureBytes, keys: signer.keys });
    expect(verify('record', record, recordSig)).toBe(signer.keyId);
    expect(verify('pointer', pointer, pointerSig)).toBe(signer.keyId);
    const flip = (bytes: Buffer) => {
      const copy = Buffer.from(bytes);
      copy[copy.length - 3] ^= 1;
      return copy;
    };
    expect(() => verify('record', flip(record), recordSig)).toThrow('does not verify');
    expect(() => verify('pointer', flip(pointer), pointerSig)).toThrow('does not verify');
    expect(() => verify('record', pointer, pointerSig)).toThrow('does not verify');
    expect(() => verify('pointer', record, recordSig)).toThrow('does not verify');
    // Another key claiming the pinned key ID does not verify; an unpinned key ID is untrusted.
    const other = throwawaySigner();
    const forged = Buffer.from(
      other.signer.sign('record', record).toString().replace(other.keyId, signer.keyId)
    );
    expect(() => verify('record', record, forged)).toThrow('does not verify');
    expect(() => verify('record', record, other.signer.sign('record', record))).toThrow(
      'not trusted'
    );
    const sidecar = JSON.parse(recordSig.toString());
    for (const [bad, message] of [
      [{ ...sidecar, signature: `${sidecar.signature}==` }, 'base64url'],
      [{ ...sidecar, signature: sidecar.signature.slice(0, -2) }, 'canonical'],
      [{ ...sidecar, extra: 1 }, 'shape'],
      [{ ...sidecar, schemaVersion: 2 }, 'shape'],
      [{ ...sidecar, keyId: 'ABC' }, 'key ID'],
    ] as const)
      expect(() => verify('record', record, Buffer.from(JSON.stringify(bad)))).toThrow(message);
    expect(() => verify('record', record, Buffer.alloc(SIGNATURE_LIMIT + 1, 32))).toThrow(
      'byte cap'
    );
  });

  it('parses the pinned list strictly; revoked entries only refuse', () => {
    const active = throwawayKey();
    const standby = throwawayKey('standby');
    const revoked = throwawayKey('revoked');
    const keys = parseIndexKeys(
      keyList(active.entry, standby.entry, { keyId: revoked.keyId, state: 'revoked' })
    );
    expect(keys.map(({ keyId, state }) => [keyId, state])).toEqual([
      [active.keyId, 'active'],
      [standby.keyId, 'standby'],
      [revoked.keyId, 'revoked'],
    ]);
    for (const [entries, message] of [
      [[{ ...active.entry, keyId: standby.keyId }], 'does not match'],
      [[active.entry, active.entry], 'repeats'],
      [[active.entry, { ...standby.entry, state: 'active' }], 'more than one active'],
      [[{ ...active.entry, state: 'retired' }], 'state'],
      [[{ ...active.entry, publicKey: `${active.entry.publicKey}=` }], 'base64url'],
    ] as const)
      expect(() => parseIndexKeys(keyList(...entries))).toThrow(message);
    expect(() => parseIndexKeys('{"schemaVersion":2,"keys":[]}')).toThrow('shape');
    expect(() => parseIndexKeys(' '.repeat(KEYS_LIMIT + 1))).toThrow('byte cap');
    // Standby keys verify; revoked ones never do.
    const standbyKeys = parseIndexKeys(keyList(standby.entry));
    const standbySigner = takeIndexSigner({
      env: { [SIGNING_KEY_ENV]: standby.pem },
      readKeys: () => parseIndexKeys(keyList({ ...standby.entry, state: 'active' })),
    });
    const bytes = Buffer.from('record');
    const signature = standbySigner.sign('record', bytes);
    expect(
      verifyIndexSignature({ kind: 'record', bytes, signatureBytes: signature, keys: standbyKeys })
    ).toBe(standby.keyId);
    expect(() =>
      verifyIndexSignature({
        kind: 'record',
        bytes,
        signatureBytes: signature,
        keys: standbyKeys,
        requireActive: true,
      })
    ).toThrow('not the active key');
    expect(() =>
      verifyIndexSignature({
        kind: 'record',
        bytes,
        signatureBytes: signature,
        keys: parseIndexKeys(keyList({ keyId: standby.keyId, state: 'revoked' })),
      })
    ).toThrow('not trusted');
  });

  it('fails closed on a missing, malformed, non-Ed25519, unknown or inactive key, never echoing it', () => {
    const key = throwawayKey();
    const pinned =
      (...entries: object[]) =>
      () =>
        parseIndexKeys(keyList(...entries));
    const take = (pem: string | undefined, readKeys = pinned(key.entry)) => {
      const env: Record<string, string | undefined> = { [SIGNING_KEY_ENV]: pem, OTHER: 'kept' };
      let error: unknown;
      try {
        takeIndexSigner({ env, readKeys });
      } catch (failure) {
        error = failure;
      }
      expect(env).toEqual({ OTHER: 'kept' });
      return String((error as Error)?.message);
    };
    expect(take(undefined)).toContain('is missing');
    expect(take('')).toContain('is missing');
    const garbage = '-----BEGIN PRIVATE KEY-----\nbm90IGEga2V5\n-----END PRIVATE KEY-----\n';
    expect(take(garbage)).toContain('not a PKCS#8 PEM Ed25519');
    expect(take(garbage)).not.toContain('bm90IGEga2V5');
    const ec = generateKeyPairSync('ec', { namedCurve: 'P-256' })
      .privateKey.export({ format: 'pem', type: 'pkcs8' })
      .toString();
    expect(take(ec)).toContain('not a PKCS#8 PEM Ed25519');
    const { privateKey: other } = generateKeyPairSync('ed25519');
    for (const pem of [
      other
        .export({ format: 'pem', type: 'pkcs8', cipher: 'aes-256-cbc', passphrase: 'x' })
        .toString(),
      other.export({ format: 'der', type: 'pkcs8' }).toString('base64'),
      `${key.pem}${key.pem}`,
    ])
      expect(take(pem)).toContain('not a PKCS#8 PEM Ed25519');
    expect(take(key.pem, pinned(throwawayKey().entry))).toContain('is not the active pinned');
    expect(take(key.pem, pinned({ ...key.entry, state: 'standby' }))).toContain(
      'is not the active pinned'
    );
    expect(take(key.pem, pinned({ keyId: key.keyId, state: 'revoked' }))).toContain(
      'is not the active pinned'
    );
    expect(take(key.pem, pinned())).toContain('is not the active pinned');
    for (const message of [take(key.pem, pinned()), take(ec)])
      expect(message).not.toContain('PRIVATE KEY');
    // The key list is read only after the key has left the environment.
    const env: Record<string, string | undefined> = { [SIGNING_KEY_ENV]: key.pem };
    takeIndexSigner({
      env,
      readKeys: () => {
        expect(env).not.toHaveProperty(SIGNING_KEY_ENV);
        return parseIndexKeys(keyList(key.entry));
      },
    });
  });

  it('proves the key in the preflight under a kind no record or pointer verification accepts', () => {
    const key = throwawayKey();
    const keys = parseIndexKeys(keyList(key.entry));
    const env: Record<string, string | undefined> = { [SIGNING_KEY_ENV]: key.pem };
    expect(signingPreflight({ env, readKeys: () => keys })).toBe(key.keyId);
    expect(env).toEqual({});
    expect(() => signingPreflight({ env: {}, readKeys: () => keys })).toThrow('is missing');
    expect(() =>
      signingPreflight({
        env: { [SIGNING_KEY_ENV]: key.pem },
        readKeys: () => parseIndexKeys(keyList(throwawayKey().entry)),
      })
    ).toThrow('is not the active pinned');
    // A preflight signature never stands for a document of either kind.
    const message = Buffer.from('tmt release signing preflight\n');
    const { signer } = throwawaySigner();
    const signature = signer.sign('preflight' as never, message);
    for (const kind of ['record', 'pointer'] as const)
      expect(() =>
        verifyIndexSignature({
          kind,
          bytes: message,
          signatureBytes: signature,
          keys: signer.keys,
        })
      ).toThrow('does not verify');
  });

  it('refuses signing unless the latest completed preflight on main succeeded', () => {
    const run = {
      status: 'completed',
      conclusion: 'success',
      head_branch: 'main',
      event: 'workflow_dispatch',
      path: '.github/workflows/release-signing-preflight.yml',
      html_url: 'https://github.com/tmt-ninja/tmt/actions/runs/1',
    };
    expect(requireSigningPreflight(run)).toBe(run.html_url);
    expect(() => requireSigningPreflight(undefined)).toThrow('(none found); nothing is signed');
    for (const change of [
      { conclusion: 'failure' },
      { conclusion: 'cancelled' },
      { conclusion: null, status: 'in_progress' },
      { head_branch: 'topic' },
      { event: 'push' },
      { path: '.github/workflows/other.yml' },
    ])
      expect(() => requireSigningPreflight({ ...run, ...change }), JSON.stringify(change)).toThrow(
        `did not succeed (${run.html_url})`
      );
  });

  it("reads Core's pinned list through its go run tool, or the fixture file, and refuses a failing tool", () => {
    const key = throwawayKey();
    const calls: { command: string; args: readonly string[]; cwd: string }[] = [];
    const keys = readIndexKeys({
      env: {},
      spawn: (command, args, options) => {
        calls.push({ command, args, cwd: (options as { cwd: string }).cwd });
        return { status: 0, stdout: keyList(key.entry).toString(), stderr: '' };
      },
    });
    expect(keys[0].keyId).toBe(key.keyId);
    expect(calls).toEqual([
      {
        command: 'go',
        args: ['run', './cmd/release-index-keys'],
        cwd: expect.stringMatching(/\/go\/$/),
      },
    ]);
    expect(() =>
      readIndexKeys({ spawn: () => ({ status: 1, stdout: '', stderr: 'no such package' }) })
    ).toThrow('no such package');
    const directory = mkdtempSync(path.join(tmpdir(), 'index-keys-'));
    roots.push(directory);
    writeFileSync(path.join(directory, 'keys.json'), keyList(key.entry));
    expect(readIndexKeys({ file: path.join(directory, 'keys.json') })[0].keyId).toBe(key.keyId);
  });

  it('derives sequence from the captured tip and re-signs after a race; a failing signer writes nothing', () => {
    const { signer } = throwawaySigner();
    const recordBytes = releaseRecordBytes(fixture().record);
    const { api, documents, calls } = indexFixture();
    const older = recordBytes.toString().replaceAll('alpha.9', 'alpha.8');
    // A pointer from before signing has no sequence: the first signed one is 1.
    documents.set(
      'channels/cli/alpha.json',
      Buffer.from(
        JSON.stringify(channelPointer(older, { sequence: 1 })).replace('"sequence":1,', '')
      )
    );
    expect(parseChannelPointer(documents.get('channels/cli/alpha.json')!)).not.toHaveProperty(
      'sequence'
    );
    const advance = api.advance;
    let raced = false;
    api.advance = (commit) => {
      if (raced) return advance(commit);
      raced = true;
      // A concurrent writer advanced the same channel to an older-but-newer-sequence pointer.
      documents.set(
        'channels/cli/alpha.json',
        Buffer.from(JSON.stringify(channelPointer(older, { sequence: 6 })))
      );
      return 'race';
    };
    expect(updateReleaseIndex({ api, signer, recordBytes })).toMatchObject({
      changed: true,
      attempts: 2,
    });
    const written = documents.get('channels/cli/alpha.json')!;
    expect(parseChannelPointer(written).sequence).toBe(7);
    expect(
      verifyIndexSignature({
        kind: 'pointer',
        bytes: written,
        signatureBytes: documents.get('channels/cli/alpha.json.sig')!,
        keys: signer.keys,
      })
    ).toBe(signer.keyId);
    expect(() =>
      parseChannelPointer(JSON.stringify({ ...JSON.parse(written.toString()), sequence: 0 }))
    ).toThrow('sequence');
    expect(() => channelPointer(recordBytes, { sequence: 0 })).toThrow('positive sequence');
    // No signer, or a signer that refuses, leaves the branch untouched.
    const empty = indexFixture();
    expect(() =>
      updateReleaseIndex({ api: empty.api, recordBytes } as unknown as Parameters<
        typeof updateReleaseIndex
      >[0])
    ).toThrow('nothing is written unsigned');
    const refusing: IndexSigner = {
      ...signer,
      sign: () => {
        throw new Error('Index pointer signature does not verify');
      },
    };
    expect(() => updateReleaseIndex({ api: empty.api, recordBytes, signer: refusing })).toThrow(
      'does not verify'
    );
    expect(empty.calls).toEqual([]);
    expect(empty.documents.size).toBe(0);
    expect(calls).toHaveLength(2);
  });

  it('refuses a stored pointer signature that differs from what was signed', () => {
    const { signer } = throwawaySigner();
    const recordBytes = releaseRecordBytes(fixture().record);
    const { api, documents } = indexFixture();
    const advance = api.advance;
    api.advance = (commit) => {
      const outcome = advance(commit);
      documents.set('channels/cli/alpha.json.sig', Buffer.from('{}'));
      return outcome;
    };
    expect(() => updateReleaseIndex({ api, signer, recordBytes })).toThrow(
      'Index pointer signature readback failed'
    );
  });
});
