import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { createHash } from 'node:crypto';
import os from 'node:os';
import path from 'node:path';
import { afterAll, beforeAll, describe, expect, it } from 'vite-plus/test';
import {
  parseIndexKeys,
  parseReleaseRecord,
  verifyIndexSignature,
} from '../../scripts/release-index.mjs';
import {
  recordUnrecordedReleases,
  rehearsalKey,
  sourceHasRecordGate,
  writeRehearsalRecord,
} from '../../scripts/release-rehearsal-build.mjs';
import {
  REHEARSAL_LABEL,
  candidateVersion,
  expectRehearsalCandidate,
} from '../../scripts/rehearsal-label.mjs';

const createHashHex = (bytes: Buffer) => createHash('sha256').update(bytes).digest('hex');
const TARGETS = ['aarch64-apple-darwin', 'aarch64-unknown-linux-musl', 'x86_64-unknown-linux-musl'];
let root = '';
beforeAll(() => {
  root = mkdtempSync(path.join(os.tmpdir(), 'rehearsal-build-test-'));
});
afterAll(() => rmSync(root, { recursive: true, force: true }));

describe('rehearsal records (#8127; throwaway keys, test only)', () => {
  const files = (product: string) => {
    const directory = mkdtempSync(path.join(root, 'bundle-'));
    const archives: Record<string, string> = {};
    for (const target of TARGETS) {
      archives[target] = path.join(
        directory,
        `${product === 'cli' ? 'tmt-cli' : `tmt-${product}`}-${target}.tar.gz`
      );
      writeFileSync(archives[target], `archive for ${target}`);
    }
    const manifest = path.join(directory, 'dist-manifest.json');
    writeFileSync(manifest, '{"announcement_tag":"x"}');
    return { archives, manifest };
  };

  it.each([
    ['cli', 'v5.0.0-alpha.9'],
    ['ops', 'tmt-ops-v0.1.0-alpha.4'],
  ])("signs a %s record that Core's format and key rules accept", (product, tag) => {
    const key = rehearsalKey();
    const out = mkdtempSync(path.join(root, 'out-'));
    writeRehearsalRecord({
      product,
      tag,
      sourceSha: 'a'.repeat(40),
      ...files(product),
      out,
      key,
    });
    const record = readFileSync(path.join(out, 'tmt-release-record.json'));
    const sidecar = readFileSync(path.join(out, 'tmt-release-record.json.sig'));
    expect(parseReleaseRecord(record)).toMatchObject({ product, tag });
    const keys = parseIndexKeys(
      Buffer.from(
        JSON.stringify({
          schemaVersion: 1,
          keys: [{ keyId: key.keyId, publicKey: key.publicKey, state: 'active' }],
        })
      )
    );
    expect(
      verifyIndexSignature({ kind: 'record', bytes: record, signatureBytes: sidecar, keys })
    ).toBe(key.keyId);
    // The signature binds the exact bytes and the kind: nothing else verifies.
    expect(() =>
      verifyIndexSignature({
        kind: 'record',
        bytes: Buffer.concat([record, Buffer.from(' ')]),
        signatureBytes: sidecar,
        keys,
      })
    ).toThrow();
    expect(() =>
      verifyIndexSignature({ kind: 'pointer', bytes: record, signatureBytes: sidecar, keys })
    ).toThrow();
  });

  it('keeps the private half inside the key: it has no member that holds it', () => {
    const key = rehearsalKey();
    expect(Object.keys(key).sort()).toEqual(['keyId', 'publicKey', 'signRecord']);
    expect(key.publicKey).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(rehearsalKey().publicKey).not.toBe(key.publicKey);
  });

  it('refuses a record without an archive for every target', () => {
    const key = rehearsalKey();
    const input = files('cli');
    delete input.archives[TARGETS[0]];
    expect(() =>
      writeRehearsalRecord({
        product: 'cli',
        tag: 'v5.0.0-alpha.9',
        sourceSha: 'a'.repeat(40),
        ...input,
        out: mkdtempSync(path.join(root, 'out-')),
        key,
      })
    ).toThrow(/needs an archive for aarch64-apple-darwin/);
  });
});

describe('recordUnrecordedReleases', () => {
  const stage = (kind: string, withRecord: boolean) => {
    const directory = mkdtempSync(path.join(root, 'staged-'));
    const dir = path.join(directory, TARGETS[2], kind);
    mkdirSync(dir, { recursive: true });
    writeFileSync(path.join(dir, `tmt-cli-${TARGETS[2]}.tar.gz`), 'published archive');
    writeFileSync(path.join(dir, 'dist-manifest.json'), '{}');
    if (withRecord) {
      writeFileSync(path.join(dir, 'tmt-release-record.json'), 'published record');
      writeFileSync(path.join(dir, 'tmt-release-record.json.sig'), 'published sidecar');
    }
    return { directory, dir };
  };

  it('signs a record for a published release that has none, over its real bytes', () => {
    const key = rehearsalKey();
    const { directory, dir } = stage('floor', false);
    recordUnrecordedReleases({
      directory,
      target: TARGETS[2],
      key,
      releases: { floor: { product: 'cli', tag: 'v5.0.0-alpha.150' } },
    });
    const record = readFileSync(path.join(dir, 'tmt-release-record.json'));
    expect(parseReleaseRecord(record)).toMatchObject({ product: 'cli', tag: 'v5.0.0-alpha.150' });
    expect(record.toString()).toContain(
      createHashHex(readFileSync(path.join(dir, `tmt-cli-${TARGETS[2]}.tar.gz`)))
    );
  });

  it('leaves a release that has its published record and sidecar alone', () => {
    const { directory, dir } = stage('previous', true);
    recordUnrecordedReleases({
      directory,
      target: TARGETS[2],
      key: rehearsalKey(),
      releases: { previous: { product: 'cli', tag: 'v5.0.0-alpha.870' } },
    });
    expect(readFileSync(path.join(dir, 'tmt-release-record.json'), 'utf8')).toBe(
      'published record'
    );
  });

  it('re-signs its own earlier record with the next key but never a published one', () => {
    const { directory, dir } = stage('floor', false);
    const releases = { floor: { product: 'cli', tag: 'v5.0.0-alpha.150' } };
    recordUnrecordedReleases({ directory, target: TARGETS[2], key: rehearsalKey(), releases });
    const first = readFileSync(path.join(dir, 'tmt-release-record.json.sig'), 'utf8');
    recordUnrecordedReleases({ directory, target: TARGETS[2], key: rehearsalKey(), releases });
    expect(readFileSync(path.join(dir, 'tmt-release-record.json.sig'), 'utf8')).not.toBe(first);
    const published = stage('previous', true);
    recordUnrecordedReleases({
      directory: published.directory,
      target: TARGETS[2],
      key: rehearsalKey(),
      releases: { previous: { product: 'cli', tag: 'v5.0.0-alpha.870' } },
    });
    expect(readFileSync(path.join(published.dir, 'tmt-release-record.json.sig'), 'utf8')).toBe(
      'published sidecar'
    );
  });

  it('skips a kind that was not staged', () => {
    const directory = mkdtempSync(path.join(root, 'staged-'));
    expect(() =>
      recordUnrecordedReleases({
        directory,
        target: TARGETS[2],
        key: rehearsalKey(),
        releases: { driver: { product: 'cli', tag: 'v5.0.0-alpha.1' } },
      })
    ).not.toThrow();
  });
});

describe('the rehearsal label', () => {
  it('is empty unless a verifier says its candidate is a rehearsal build', () => {
    expectRehearsalCandidate(false);
    expect(candidateVersion('5.0.0-alpha.9')).toBe('5.0.0-alpha.9');
    expectRehearsalCandidate(true);
    expect(candidateVersion('5.0.0-alpha.9')).toBe(`5.0.0-alpha.9${REHEARSAL_LABEL}`);
    expectRehearsalCandidate(false);
  });

  it('matches the text Core prints', () => {
    const go = readFileSync(
      new URL('../../../go/internal/adapters/release/index_keys_rehearsal.go', import.meta.url),
      'utf8'
    );
    expect(go).toContain(`const buildLabel = "${REHEARSAL_LABEL}"`);
  });
});

describe('sourceHasRecordGate', () => {
  it('is true only for a source that carries the gate', () => {
    const source = mkdtempSync(path.join(root, 'source-'));
    expect(sourceHasRecordGate(source)).toBe(false);
    mkdirSync(path.join(source, 'go/internal/adapters/release'), { recursive: true });
    writeFileSync(
      path.join(source, 'go/internal/adapters/release/local_release.go'),
      'package release'
    );
    expect(sourceHasRecordGate(source)).toBe(true);
  });
});
