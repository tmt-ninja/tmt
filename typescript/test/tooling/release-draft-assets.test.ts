import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { writeExecutable } from '../support/executable-fixture.mjs';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { Worker } from 'node:worker_threads';
import { afterAll, beforeAll, describe, expect, it, vi } from 'vite-plus/test';
import {
  attachBundle,
  bundleFiles,
  signDraftRecord,
  RECORD_SIGNATURE,
  checkDraft,
  ghApi,
  recordFailure,
  recordHold,
  clearHold,
  readHold,
  type DraftRelease,
  type ReleaseApi,
  type RecordUploadApi,
} from '../../scripts/release-draft-assets.mjs';

import { writeRecordFixture } from '../support/release-record-fixture.js';
import { keyList, throwawayKey, throwawaySigner } from '../support/release-index-keys.js';
import { verifyIndexSignature, type IndexSigner } from '../../scripts/release-index.mjs';
import { publishBlocker } from '../../scripts/release-publish.mjs';
import {
  BUNDLE_ASSET,
  FAILURE_ASSET,
  HOLD_ASSET,
  planReleaseBuilds,
} from '../../scripts/plan-release-builds.mjs';
import { checkImmutability, checkMonotonic } from '../../scripts/publication-gates.mjs';
import { releaseCutHistory } from '../../scripts/release-cut.mjs';
import { selectPrevious } from '../../scripts/release-upgrade.mjs';
import { publishedReleases } from '../../scripts/release-versions.mjs';

const script = fileURLToPath(new URL('../../scripts/release-draft-assets.mjs', import.meta.url));
const targets = ['aarch64-apple-darwin', 'aarch64-unknown-linux-musl', 'x86_64-unknown-linux-musl'];
const digestOf = (text: string) => `sha256:${createHash('sha256').update(text).digest('hex')}`;
const PRICING_SOURCE = 'extensions/tmt-digest/pricing/pricing-v2.json';
const PRICING_ASSET = 'tmt-digest-pricing-v2.json';
// Exercise the release boundary with the canonical product file's exact bytes.
const PRICING_BYTES = readFileSync(new URL(`../../../${PRICING_SOURCE}`, import.meta.url));

let root: string;
beforeAll(() => {
  root = mkdtempSync(path.join(os.tmpdir(), 'release-draft-assets-'));
  mkdirSync(path.join(root, 'source', path.dirname(PRICING_SOURCE)), { recursive: true });
  writeFileSync(path.join(root, 'source', PRICING_SOURCE), PRICING_BYTES);
});
afterAll(() => rmSync(root, { recursive: true, force: true }));

/** A verified bundle as the assemble job leaves it: archives, final manifest, installers, marker. */
function bundle(product: string, tag: string) {
  const directory = mkdtempSync(path.join(root, 'bundle-'));
  const prefix = product === 'cli' ? 'tmt-cli' : `tmt-${product}`;
  const artifacts: Record<string, { kind: string }> = {};
  for (const target of targets) {
    artifacts[`${prefix}-${target}.tar.gz`] = { kind: 'executable-zip' };
    artifacts[`${prefix}-${target}.tar.gz.sha256`] = { kind: 'checksum' };
    writeFileSync(path.join(directory, `${prefix}-${target}.tar.gz`), `archive ${target}`);
  }
  artifacts['sha256.sum'] = { kind: 'unified-checksum' };
  writeFileSync(
    path.join(directory, 'dist-manifest.json'),
    JSON.stringify({ announcement_tag: tag, artifacts })
  );
  writeRecordFixture(directory, product, tag);
  rmSync(path.join(directory, 'tmt-release-record.json'));
  if (product === 'cli') {
    writeFileSync(path.join(directory, 'tmt-installer.sh'), '#!/bin/sh\n');
    writeFileSync(path.join(directory, 'install.sh'), '#!/bin/sh\n');
  }
  const policy = {
    cli: { tagPrefix: 'v', prerelease: false, latest: true, flags: ['--latest=true'] },
    digest: {
      tagPrefix: 'tmt-digest-v',
      prerelease: true,
      latest: false,
      flags: ['--prerelease', '--latest=false'],
    },
    ops: {
      tagPrefix: 'tmt-ops-v',
      prerelease: true,
      latest: false,
      flags: ['--prerelease', '--latest=false'],
    },
  }[product];
  writeFileSync(
    path.join(directory, 'release-publication.json'),
    `${JSON.stringify({ product, ...policy })}\n`
  );
  // Files that stay in the bundle directory but are never attached.
  writeFileSync(path.join(directory, 'sha256.sum'), 'sums');
  return directory;
}

/** An asset as the fake store keeps it: its digest can be withheld. */
interface StoredAsset {
  id: number;
  name: string;
  digest?: string | null;
  size?: number;
}

interface Fake {
  api: RecordUploadApi;
  releases: DraftRelease[];
  calls: string[];
}

/** An in-memory release store; uploads record the digest of the file's bytes unless corrupted. */
function fakeApi(
  releases: DraftRelease[],
  options: { corrupt?: string; withheldDigests?: number } = {}
): Fake {
  const calls: string[] = [];
  let nextId = 100;
  let withheld = options.withheldDigests ?? 0;
  const mutable = releases as (Omit<DraftRelease, 'assets'> & { assets: StoredAsset[] })[];
  const contents = new Map<number, string>();
  const api: RecordUploadApi = {
    readPricing: (sha) => {
      calls.push(`source ${sha}`);
      return readFileSync(path.join(root, 'source', PRICING_SOURCE));
    },
    downloadAsset: (id) => {
      calls.push(`download ${id}`);
      const bytes = contents.get(id);
      if (bytes === undefined) throw new Error('missing stored bytes');
      return bytes;
    },
    listReleases: () => {
      throw new Error('Draft operations must not enumerate release history.');
    },
    readRelease: (tag) => {
      const listed = JSON.parse(JSON.stringify(mutable)) as typeof mutable;
      if (withheld > 0) {
        withheld -= 1;
        for (const release of listed) for (const asset of release.assets) asset.digest = null;
      }
      return listed.find((release) => release.tag_name === tag) ?? null;
    },
    upload: (release, name, file) => {
      calls.push(`upload ${name}`);
      const target = mutable.find(({ id }) => id === release.id);
      const bytes = readFileSync(file, 'utf8');
      const digest = options.corrupt === name ? digestOf(`${bytes} corrupted`) : digestOf(bytes);
      target?.assets.push({ id: (nextId += 1), name, digest, size: Buffer.byteLength(bytes) });
      contents.set(nextId, bytes);
    },
    deleteAsset: (id) => {
      calls.push(`delete ${id}`);
      for (const release of mutable) release.assets = release.assets.filter((a) => a.id !== id);
    },
  };
  return { api, releases: mutable, calls };
}

const draft = (
  tag: string,
  assets: string[] = [],
  overrides: Partial<DraftRelease> = {}
): DraftRelease => ({
  id: 1,
  draft: true,
  tag_name: tag,
  target_commitish: 'a'.repeat(40),
  created_at: '2026-09-30T01:00:00Z',
  assets: assets.map((name, index) => ({ id: 10 + index, name, digest: 'sha256:old' })),
  ...overrides,
});

describe('bundleFiles', () => {
  const manifest = (tag: string, product = 'cli') =>
    JSON.parse(readFileSync(path.join(bundle(product, tag), 'dist-manifest.json'), 'utf8'));

  it('lists the three archives and the manifest, plus both installers for the CLI', () => {
    expect(bundleFiles('cli', manifest('v5.0.0-alpha.9'), 'v5.0.0-alpha.9')).toEqual([
      ...targets.map((target) => `tmt-cli-${target}.tar.gz`),
      'dist-manifest.json',
      'tmt-installer.sh',
      'install.sh',
    ]);
    expect(
      bundleFiles('ops', manifest('tmt-ops-v0.1.0-alpha.2', 'ops'), 'tmt-ops-v0.1.0-alpha.2')
    ).toEqual([...targets.map((target) => `tmt-ops-${target}.tar.gz`), 'dist-manifest.json']);
  });

  it('refuses a manifest for another tag, a missing target and a foreign archive', () => {
    expect(() => bundleFiles('cli', manifest('v5.0.0-alpha.8'), 'v5.0.0-alpha.9')).toThrow(
      'The bundle is for v5.0.0-alpha.8, not for v5.0.0-alpha.9.'
    );
    const incomplete = manifest('v5.0.0-alpha.9');
    delete incomplete.artifacts['tmt-cli-aarch64-apple-darwin.tar.gz'];
    expect(() => bundleFiles('cli', incomplete, 'v5.0.0-alpha.9')).toThrow('found 2');
    expect(() =>
      bundleFiles(
        'digest',
        {
          ...manifest('tmt-ops-v0.1.0-alpha.4', 'ops'),
          announcement_tag: 'tmt-digest-v0.1.0-alpha.4',
        },
        'tmt-digest-v0.1.0-alpha.4'
      )
    ).toThrow('Unexpected archive');
  });

  it('includes the fixed Digest pricing asset in its existing release inventory', () => {
    const tag = 'tmt-digest-v0.1.0-alpha.4';
    expect(bundleFiles('digest', manifest(tag, 'digest'), tag)).toEqual([
      ...targets.map((target) => `tmt-digest-${target}.tar.gz`),
      'dist-manifest.json',
      'tmt-digest-pricing-v2.json',
    ]);
  });
});

describe('checkDraft', () => {
  it('asks for a build when the draft has neither a bundle nor a recorded failure', () => {
    const { api } = fakeApi([draft('v5.0.0-alpha.9', ['partial.tar.gz'])]);
    expect(checkDraft({ api, tag: 'v5.0.0-alpha.9' })).toEqual({
      todo: true,
      awaiting: false,
      reason: '',
    });
  });

  it('skips a draft that already carries the bundle, and says it awaits its publication unless it is held', () => {
    const { api, calls } = fakeApi([
      draft('v5.0.0-alpha.9', ['release-publication.json']),
      draft('v5.0.0-alpha.10', ['release-publication.json', 'publication-held.json']),
    ]);
    const complete = checkDraft({ api, tag: 'v5.0.0-alpha.9', retry: true });
    expect([complete.todo, complete.awaiting]).toEqual([false, true]);
    const held = checkDraft({ api, tag: 'v5.0.0-alpha.10' });
    expect([held.todo, held.awaiting]).toEqual([false, false]);
    expect(calls).toEqual([]);
  });

  it('skips a parked draft, and a retry removes only the failure marker and takes it back', () => {
    const { api, calls, releases } = fakeApi([
      draft('v5.0.0-alpha.9', ['verification-failed.json', 'keep.txt']),
    ]);
    const parked = checkDraft({ api, tag: 'v5.0.0-alpha.9' });
    expect([parked.todo, parked.awaiting]).toEqual([false, false]);
    expect(calls).toEqual([]);
    expect(checkDraft({ api, tag: 'v5.0.0-alpha.9', retry: true }).todo).toBe(true);
    expect(calls).toEqual(['delete 10']);
    expect(releases[0].assets?.map(({ name }) => name)).toEqual(['keep.txt']);
  });

  it('refuses a published release and an unknown tag', () => {
    const { api } = fakeApi([draft('v5.0.0-alpha.9', [], { draft: false })]);
    expect(() => checkDraft({ api, tag: 'v5.0.0-alpha.9' })).toThrow('is published');
    expect(() => checkDraft({ api, tag: 'v9.9.9' })).toThrow('There is no release v9.9.9.');
  });
});

describe('signDraftRecord (#8009)', () => {
  const TAG = 'v5.0.0-alpha.9';
  const prepared = () => {
    const fake = fakeApi([draft(TAG)]);
    const directory = bundle('cli', TAG);
    attachBundle({ api: fake.api, product: 'cli', tag: TAG, directory, sleep: () => {} });
    return { fake, directory };
  };
  const sign = (fake: Fake, directory: string, signer: IndexSigner) =>
    signDraftRecord({ api: fake.api, product: 'cli', tag: TAG, directory, signer });
  /** The in-memory draft, which the fake store keeps mutable. */
  const draftOf = (fake: Fake) =>
    fake.releases[0] as unknown as { id: number; assets: StoredAsset[] };
  const stored = (fake: Fake, name: string) =>
    draftOf(fake).assets.filter((asset) => asset.name === name);

  it('rejects a replacement draft during signature readback', () => {
    const { fake, directory } = prepared();
    const read = fake.api.readRelease;
    vi.spyOn(fake.api, 'readRelease')
      .mockImplementationOnce(read)
      .mockReturnValueOnce(draft(TAG, [], { id: 2 }));
    expect(() => sign(fake, directory, throwawaySigner().signer)).toThrow(
      'identity changed during signing'
    );
  });

  it('signs the exact stored record bytes onto the draft before publication, idempotently', () => {
    const { signer } = throwawaySigner();
    const { fake, directory } = prepared();
    expect(publishBlocker({ release: fake.releases[0], product: 'cli', tag: TAG })).toContain(
      'has no signed release record'
    );
    expect(sign(fake, directory, signer)).toEqual({ keyId: signer.keyId, uploaded: true });
    const [signature] = stored(fake, RECORD_SIGNATURE);
    const record = readFileSync(path.join(directory, 'tmt-release-record.json'));
    expect(
      verifyIndexSignature({
        kind: 'record',
        bytes: record,
        signatureBytes: fake.api.downloadAsset(signature.id),
        keys: signer.keys,
        requireActive: true,
      })
    ).toBe(signer.keyId);
    expect(publishBlocker({ release: fake.releases[0], product: 'cli', tag: TAG })).toBe('');
    // A rerun of the publish job signs identically and uploads nothing.
    const uploads = fake.calls.filter((call) => call.startsWith('upload')).length;
    expect(sign(fake, directory, signer)).toEqual({ keyId: signer.keyId, uploaded: false });
    expect(fake.calls.filter((call) => call.startsWith('upload'))).toHaveLength(uploads);
    // A different active key replaces the stale signature instead of keeping two.
    const next = throwawaySigner().signer;
    expect(sign(fake, directory, next).uploaded).toBe(true);
    expect(stored(fake, RECORD_SIGNATURE)).toHaveLength(1);
  });

  it('refuses, and attaches nothing, unless the stored record is the one for this exact draft', () => {
    const { signer } = throwawaySigner();
    const cases: [string, (fake: Fake) => void, string][] = [
      [
        'no bundle marker',
        (fake) => {
          draftOf(fake).assets = draftOf(fake).assets.filter(
            ({ name }) => name !== 'release-publication.json'
          );
        },
        'no complete bundle',
      ],
      [
        'changed record bytes',
        (fake) => {
          const [record] = stored(fake, 'tmt-release-record.json');
          const download = fake.api.downloadAsset;
          fake.api.downloadAsset = (id, limit) =>
            id === record.id
              ? download(id, limit).replace('alpha.9', 'alpha.8')
              : download(id, limit);
        },
        'differ from their digest',
      ],
      [
        'another draft identity',
        (fake) => {
          draftOf(fake).id = 2;
        },
        'names another release',
      ],
      [
        'a replaced archive',
        (fake) => {
          stored(fake, `tmt-cli-${targets[0]}.tar.gz`)[0].digest = digestOf('replaced');
        },
        'differs from the stored record',
      ],
      [
        'a duplicated record',
        (fake) => {
          draftOf(fake).assets.push({ ...stored(fake, 'tmt-release-record.json')[0], id: 999 });
        },
        'exactly one tmt-release-record.json',
      ],
    ];
    for (const [, change, message] of cases) {
      const { fake, directory } = prepared();
      change(fake);
      expect(() => sign(fake, directory, signer)).toThrow(message);
      expect(stored(fake, RECORD_SIGNATURE)).toEqual([]);
    }
    const { fake, directory } = prepared();
    const refusing: IndexSigner = {
      ...signer,
      sign: () => {
        throw new Error('Index record signature does not verify');
      },
    };
    expect(() => sign(fake, directory, refusing)).toThrow('does not verify');
    expect(stored(fake, RECORD_SIGNATURE)).toEqual([]);
  });
});

describe('attachBundle', () => {
  const attach = (fake: Fake, directory: string, tag = 'v5.0.0-alpha.9', product = 'cli') =>
    attachBundle({ api: fake.api, product, tag, directory, sleep: () => {} });

  it('uploads the CLI files in order, checks their digests, and the marker last', () => {
    const fake = fakeApi([draft('v5.0.0-alpha.9')]);
    const { uploaded } = attach(fake, bundle('cli', 'v5.0.0-alpha.9'));
    const expected = [
      ...targets.map((target) => `tmt-cli-${target}.tar.gz`),
      'dist-manifest.json',
      'tmt-installer.sh',
      'install.sh',
      'tmt-release-record.json',
      'release-publication.json',
    ];
    expect(uploaded).toEqual(expected);
    expect(fake.calls.filter((call) => call.startsWith('upload'))).toEqual(
      expected.map((name) => `upload ${name}`)
    );
    expect(fake.calls.at(-2)).toMatch(/^download /);
    expect(fake.calls.at(-1)).toBe('upload release-publication.json');
    expect(fake.releases[0].assets?.map(({ name }) => name)).toEqual(expected);
  });

  it('attaches an extension bundle without installers, under its own tag', () => {
    const fake = fakeApi([draft('tmt-digest-v0.1.0-alpha.4')]);
    const { uploaded } = attach(
      fake,
      bundle('digest', 'tmt-digest-v0.1.0-alpha.4'),
      'tmt-digest-v0.1.0-alpha.4',
      'digest'
    );
    expect(uploaded).toHaveLength(7);
    expect(uploaded).toContain(PRICING_ASSET);
    expect(fake.calls[0]).toBe(`source ${'a'.repeat(40)}`);
    expect(uploaded.at(-1)).toBe('release-publication.json');
    expect(uploaded).not.toContain('install.sh');
  });

  it('stages captured pricing bytes and rejects missing/oversized source before any mutation', () => {
    const tag = 'tmt-digest-v0.1.0-alpha.4';
    const directory = bundle('digest', tag);
    writeFileSync(path.join(directory, PRICING_ASSET), 'stale main bytes');
    const fake = fakeApi([draft(tag)]);
    attach(fake, directory, tag, 'digest');
    expect(readFileSync(path.join(directory, PRICING_ASSET))).toEqual(PRICING_BYTES);
    expect(fake.calls.at(-1)).toBe('upload release-publication.json');
    for (const mode of ['missing', 'oversized']) {
      const denied = fakeApi([draft(tag)]);
      denied.api.readPricing = () => {
        if (mode === 'missing') throw new Error('missing pricing source');
        return Buffer.alloc(65537);
      };
      expect(() => attach(denied, bundle('digest', tag), tag, 'digest')).toThrow();
      expect(denied.calls).toEqual([]);
    }
  });

  it('does not write the completeness marker when the stored pricing digest differs', () => {
    const tag = 'tmt-digest-v0.1.0-alpha.4';
    const fake = fakeApi([draft(tag)], { corrupt: PRICING_ASSET });
    expect(() => attach(fake, bundle('digest', tag), tag, 'digest')).toThrow(PRICING_ASSET);
    expect(fake.calls).not.toContain('upload release-publication.json');
  });

  it('replaces the stale files of an interrupted upload instead of failing on them', () => {
    const fake = fakeApi([draft('v5.0.0-alpha.9', ['tmt-cli-aarch64-apple-darwin.tar.gz'])]);
    attach(fake, bundle('cli', 'v5.0.0-alpha.9'));
    expect(fake.calls.slice(0, 2)).toEqual([
      'delete 10',
      'upload tmt-cli-aarch64-apple-darwin.tar.gz',
    ]);
    expect(
      fake.releases[0].assets?.filter(({ name }) => name === 'tmt-cli-aarch64-apple-darwin.tar.gz')
    ).toHaveLength(1);
  });

  it('never uploads the marker when a stored file does not match the local bytes', () => {
    const fake = fakeApi([draft('v5.0.0-alpha.9')], { corrupt: 'install.sh' });
    expect(() => attach(fake, bundle('cli', 'v5.0.0-alpha.9'))).toThrow('install.sh was stored as');
    expect(fake.calls).not.toContain('upload release-publication.json');
  });

  it('never uploads the marker when record digest or byte readback fails', () => {
    const corrupt = fakeApi([draft('v5.0.0-alpha.9')], { corrupt: 'tmt-release-record.json' });
    expect(() => attach(corrupt, bundle('cli', 'v5.0.0-alpha.9'))).toThrow(
      'Stored tmt-release-record.json digest mismatch'
    );
    expect(corrupt.calls).not.toContain('upload release-publication.json');
    const badBytes = fakeApi([draft('v5.0.0-alpha.9')]);
    badBytes.api.downloadAsset = () => '{}';
    expect(() => attach(badBytes, bundle('cli', 'v5.0.0-alpha.9'))).toThrow(
      'Stored tmt-release-record.json bytes mismatch'
    );
    expect(badBytes.calls).not.toContain('upload release-publication.json');
    const rejected = fakeApi([draft('v5.0.0-alpha.9')]);
    const error = new Error('readback unavailable');
    rejected.api.downloadAsset = () => {
      throw error;
    };
    expect(() => attach(rejected, bundle('cli', 'v5.0.0-alpha.9'))).toThrow(error);
    expect(rejected.calls).not.toContain('upload release-publication.json');
  });

  it('refuses invalid release provenance before upload and retains upload errors before the marker', () => {
    const invalid = fakeApi([draft('v5.0.0-alpha.9', [], { id: 0 })]);
    expect(() => attach(invalid, bundle('cli', 'v5.0.0-alpha.9'))).toThrow(
      'positive safe release ID'
    );
    expect(invalid.calls).toEqual([]);
    const invalidSource = fakeApi([draft('v5.0.0-alpha.9', [], { target_commitish: 'main' })]);
    expect(() => attach(invalidSource, bundle('cli', 'v5.0.0-alpha.9'))).toThrow('source SHA');
    expect(invalidSource.calls).toEqual([]);
    const failure = fakeApi([draft('v5.0.0-alpha.9')]);
    const upload = failure.api.upload;
    const error = new Error('record upload refused');
    failure.api.upload = (release, name, file) => {
      if (name === 'tmt-release-record.json') throw error;
      return upload(release, name, file);
    };
    expect(() => attach(failure, bundle('cli', 'v5.0.0-alpha.9'))).toThrow(error);
    expect(failure.calls).not.toContain('upload release-publication.json');
  });

  it('waits for digests GitHub has not computed yet, and gives up with the missing names', () => {
    const slow = fakeApi([draft('v5.0.0-alpha.9')], { withheldDigests: 2 });
    expect(attach(slow, bundle('cli', 'v5.0.0-alpha.9')).uploaded.at(-1)).toBe(
      'release-publication.json'
    );
    const never = fakeApi([draft('v5.0.0-alpha.9')], { withheldDigests: 99 });
    expect(() => attach(never, bundle('cli', 'v5.0.0-alpha.9'))).toThrow('reports no digest for');
    expect(never.calls).not.toContain('upload release-publication.json');
  });

  it('refuses a published release, a draft that is already complete, and a product that is not the tag', () => {
    const directory = bundle('cli', 'v5.0.0-alpha.9');
    expect(() =>
      attach(fakeApi([draft('v5.0.0-alpha.9', [], { draft: false })]), directory)
    ).toThrow('is published');
    expect(() =>
      attach(fakeApi([draft('v5.0.0-alpha.9', ['release-publication.json'])]), directory)
    ).toThrow('already carries a bundle');
    expect(() =>
      attach(fakeApi([draft('v5.0.0-alpha.9')]), directory, 'v5.0.0-alpha.9', 'digest')
    ).toThrow('is not a digest tag');
  });

  it('refuses a bundle for another tag, a marker that is not the policy, and a missing file', () => {
    const fake = fakeApi([draft('v5.0.0-alpha.9')]);
    expect(() => attach(fake, bundle('cli', 'v5.0.0-alpha.8'))).toThrow(
      'The bundle is for v5.0.0-alpha.8'
    );
    const wrongMarker = bundle('cli', 'v5.0.0-alpha.9');
    writeFileSync(
      path.join(wrongMarker, 'release-publication.json'),
      '{"product":"cli","latest":false}\n'
    );
    expect(() => attach(fake, wrongMarker)).toThrow('does not match the cli publication policy');
    const missing = bundle('cli', 'v5.0.0-alpha.9');
    rmSync(path.join(missing, 'install.sh'));
    expect(() => attach(fake, missing)).toThrow('The bundle has no install.sh.');
    expect(fake.calls).toEqual([]);
  });
});

describe('the hold marker', () => {
  const hold = {
    gate: 'migration',
    reason: 'a new migration',
    sha: 'a'.repeat(40),
    runUrl: 'https://example.test/run',
  };
  const now = new Date('2026-09-30T02:00:00Z');

  it('parks a complete draft with the gate, the reason and the run', () => {
    const fake = fakeApi([draft('v5.0.0-alpha.9', ['release-publication.json'])]);
    let uploaded = '';
    const api = {
      ...fake.api,
      upload: (release: DraftRelease, name: string, file: string) => {
        uploaded = readFileSync(file, 'utf8');
        fake.api.upload(release, name, file);
      },
    };
    recordHold({ api, tag: 'v5.0.0-alpha.9', hold, now });
    expect(fake.calls).toEqual(['upload publication-held.json']);
    expect(JSON.parse(uploaded)).toEqual({
      tag: 'v5.0.0-alpha.9',
      ...hold,
      recordedAt: '2026-09-30T02:00:00.000Z',
    });
  });

  it('replaces a marker that is already there, and refuses a draft without a bundle or a published release', () => {
    const fake = fakeApi([
      draft('v5.0.0-alpha.9', ['release-publication.json', 'publication-held.json']),
    ]);
    recordHold({ api: fake.api, tag: 'v5.0.0-alpha.9', hold, now });
    expect(fake.calls).toEqual(['delete 11', 'upload publication-held.json']);
    expect(() =>
      recordHold({ api: fakeApi([draft('v5.0.0-alpha.9')]).api, tag: 'v5.0.0-alpha.9', hold, now })
    ).toThrow('has no bundle to hold');
    expect(() =>
      recordHold({
        api: fakeApi([draft('v5.0.0-alpha.9', ['release-publication.json'], { draft: false })]).api,
        tag: 'v5.0.0-alpha.9',
        hold,
        now,
      })
    ).toThrow('published');
  });

  it('removes the marker and says whether there was one', () => {
    const held = fakeApi([
      draft('v5.0.0-alpha.9', ['release-publication.json', 'publication-held.json']),
    ]);
    expect(clearHold({ api: held.api, tag: 'v5.0.0-alpha.9' })).toBe(true);
    expect(held.calls).toEqual(['delete 11']);
    const clean = fakeApi([draft('v5.0.0-alpha.9', ['release-publication.json'])]);
    expect(clearHold({ api: clean.api, tag: 'v5.0.0-alpha.9' })).toBe(false);
    expect(clean.calls).toEqual([]);
  });

  it('reads the marker of a draft, or nothing', () => {
    const held = fakeApi([
      draft('v5.0.0-alpha.9', ['release-publication.json', 'publication-held.json']),
    ]);
    const download = (asset: { name: string }) =>
      JSON.stringify({ gate: 'upgrade', reason: asset.name });
    expect(readHold({ api: held.api, tag: 'v5.0.0-alpha.9', download })).toEqual({
      gate: 'upgrade',
      reason: 'publication-held.json',
    });
    const clean = fakeApi([draft('v5.0.0-alpha.9', ['release-publication.json'])]);
    expect(readHold({ api: clean.api, tag: 'v5.0.0-alpha.9', download })).toBeNull();
  });
});

describe('recordFailure', () => {
  const failure = (fake: Fake) =>
    recordFailure({
      api: fake.api,
      tag: 'v5.0.0-alpha.9',
      runUrl: 'https://github.com/wkh237/tmt/actions/runs/1',
      sha: 'a'.repeat(40),
      jobs: ['Verify final cli bundle (aarch64-apple-darwin)'],
      now: new Date('2026-09-30T02:00:00Z'),
    });

  it('uploads what failed and where, replacing an older record', () => {
    const fake = fakeApi([draft('v5.0.0-alpha.9', ['verification-failed.json'])]);
    expect(failure(fake)).toEqual({ recorded: true });
    expect(fake.calls).toEqual(['delete 10', 'upload verification-failed.json']);
  });

  it('records nothing on a draft that already carries the bundle', () => {
    const fake = fakeApi([draft('v5.0.0-alpha.9', ['release-publication.json'])]);
    expect(failure(fake)).toEqual({ recorded: false });
    expect(fake.calls).toEqual([]);
  });

  it('refuses a published release', () => {
    expect(() => failure(fakeApi([draft('v5.0.0-alpha.9', [], { draft: false })]))).toThrow(
      'is published'
    );
  });

  it('writes the run URL, commit, failed jobs and time into the uploaded file', () => {
    let written = '';
    const fake = fakeApi([draft('v5.0.0-alpha.9')]);
    const api: ReleaseApi = {
      ...fake.api,
      upload: (release, name, file) => {
        written = readFileSync(file, 'utf8');
        return fake.api.upload(release, name, file);
      },
    };
    recordFailure({
      api,
      tag: 'v5.0.0-alpha.9',
      runUrl: 'https://github.com/wkh237/tmt/actions/runs/1',
      sha: 'a'.repeat(40),
      jobs: ['a', 'b'],
      now: new Date('2026-09-30T02:00:00Z'),
    });
    expect(JSON.parse(written)).toEqual({
      tag: 'v5.0.0-alpha.9',
      sha: 'a'.repeat(40),
      runUrl: 'https://github.com/wkh237/tmt/actions/runs/1',
      failedJobs: ['a', 'b'],
      recordedAt: '2026-09-30T02:00:00.000Z',
    });
  });
});

describe('history-independent draft Check', () => {
  it.each([3000, 6000])(
    'checks the same exact draft with %i unrelated releases in two requests',
    (count) => {
      const selected = draft('tmt-ops-v0.1.0-alpha.122', ['release-publication.json'], {
        id: count + 1,
      });
      const releases = [
        ...Array.from({ length: count }, (_, index) =>
          draft(`unrelated-${index}`, [], { id: index + 1 })
        ),
        selected,
      ];
      const byId = new Map(releases.map((release) => [release.id, release]));
      const spawn = vi.fn((_command: string, args: readonly string[]) => {
        let response;
        if (args[1] === 'graphql')
          response = {
            data: {
              repository: { release: { databaseId: selected.id, tagName: selected.tag_name } },
            },
          };
        else if (args[1] === `repos/pj-tmt/tmt/releases/${selected.id}`)
          response = byId.get(selected.id);
        else throw new Error(`Unexpected catalogue access: ${args.join(' ')}`);
        return { status: 0, stdout: JSON.stringify(response), stderr: '' };
      });
      const api = ghApi({ repository: 'pj-tmt/tmt', spawn });
      expect(checkDraft({ api, tag: selected.tag_name })).toEqual({
        todo: false,
        awaiting: true,
        reason: 'it already carries a bundle',
      });
      expect(spawn).toHaveBeenCalledTimes(2);
    }
  );
});

describe('ghApi', () => {
  const runner = (stdout: string, status = 0, stderr = '') => {
    const seen: string[][] = [];
    const spawn = (_command: string, args: readonly string[]) => {
      seen.push([...args]);
      return { status, stdout, stderr };
    };
    return { seen, spawn };
  };

  it('retries contents command/parse failures only and reads the exact captured source', () => {
    const waits: number[] = [];
    const file = {
      type: 'file',
      path: PRICING_SOURCE,
      encoding: 'base64',
      size: PRICING_BYTES.length,
      content: PRICING_BYTES.toString('base64'),
    };
    const spawn = vi
      .fn()
      .mockReturnValueOnce({ status: 1, stdout: '', stderr: 'HTTP 503' })
      .mockReturnValueOnce({ status: 0, stdout: '{', stderr: '' })
      .mockReturnValue({ status: 0, stdout: JSON.stringify(file), stderr: '' });
    const writer = vi.spyOn(process.stderr, 'write').mockReturnValue(true);
    try {
      const api = ghApi({ repository: 'pj-tmt/tmt', spawn, sleep: (ms) => waits.push(ms) });
      expect(api.readPricing!('a'.repeat(40))).toEqual(PRICING_BYTES);
      expect(spawn).toHaveBeenCalledTimes(3);
      expect(waits).toEqual([1000, 2000]);
      for (const call of spawn.mock.calls)
        expect(call).toEqual([
          'gh',
          ['api', `repos/pj-tmt/tmt/contents/${PRICING_SOURCE}?ref=${'a'.repeat(40)}`],
          { env: process.env, encoding: 'utf8', timeout: 60_000, maxBuffer: 131072 },
        ]);
    } finally {
      writer.mockRestore();
    }
  });

  it('accepts the source size limit and refuses invalid source records without retry', () => {
    const bytes = Buffer.alloc(65536, 'x');
    const file = {
      type: 'file',
      path: PRICING_SOURCE,
      encoding: 'base64',
      size: bytes.length,
      content: bytes.toString('base64'),
    };
    expect(
      ghApi({ repository: 'pj-tmt/tmt', ...runner(JSON.stringify(file)) }).readPricing!(
        'a'.repeat(40)
      )
    ).toEqual(bytes);
    for (const invalid of [
      { ...file, size: 65537 },
      { ...file, type: 'symlink' },
      { ...file, path: 'wrong.json' },
      { ...file, content: 'not base64' },
      { ...file, size: 2 },
    ]) {
      const { spawn, seen } = runner(JSON.stringify(invalid));
      const sleep = vi.fn();
      expect(() =>
        ghApi({ repository: 'pj-tmt/tmt', spawn, sleep }).readPricing!('a'.repeat(40))
      ).toThrow();
      expect(seen).toHaveLength(1);
      expect(sleep).not.toHaveBeenCalled();
    }
  });

  const listing = (page: number, size = 100) => [
    'api',
    `repos/wkh237/tmt/releases?per_page=${size}&page=${page}`,
    '--include',
    '--jq',
    'if type == "array" then map(del(.author, .assets[]?.uploader)) else {} end',
  ];
  const printed = (rows: unknown, link = '') =>
    `HTTP/2.0 200 OK\r\n${link}\r\n${JSON.stringify(rows)}\n`;
  const middle = (rows: unknown, next = 2) =>
    printed(
      rows,
      `Link: <https://fixture.test/releases?per_page=100&page=${next}>; rel="next"\r\n`
    );
  const records = (count: number) =>
    Array.from({ length: count }, (_, index) => draft(`v${index + 1}`, [], { id: index + 1 }));
  const probe = (count: number, first = 1) =>
    printed(
      [{ id: first }],
      `Link: <https://fixture.test/releases?per_page=1&page=${count}>; rel="last"\r\n`
    );
  const answer = (stdout: string) => ({ status: 0, stdout, stderr: '' });

  it('lists all pages in order and logs only the duration', () => {
    const rows = records(200);
    const spawn = vi
      .fn()
      .mockReturnValueOnce(answer(probe(200)))
      .mockReturnValueOnce(answer(middle(rows.slice(0, 100))))
      .mockReturnValueOnce(answer(printed(rows.slice(100))))
      .mockReturnValueOnce(answer(probe(200)));
    const writer = vi.spyOn(process.stderr, 'write').mockReturnValue(true);
    try {
      const api = ghApi({ repository: 'wkh237/tmt', spawn });
      expect(api.listReleases()).toEqual(rows);
      expect(spawn.mock.calls.map(([, args]) => args)).toEqual([
        listing(1, 1),
        listing(1),
        listing(2),
        listing(1, 1),
      ]);
      expect(writer.mock.calls.map(([line]) => line)).toEqual([
        expect.stringMatching(/^Release listing took \d+\.\d s\.\n$/),
      ]);
    } finally {
      writer.mockRestore();
    }
  });

  it.each(['nonzero exit', 'truncated JSON', 'timeout'])(
    'retries only page two on %s',
    (failure) => {
      const rows = records(201);
      const waits: number[] = [];
      const writer = vi.spyOn(process.stderr, 'write').mockReturnValue(true);
      const spawn = vi
        .fn()
        .mockReturnValueOnce(answer(probe(201)))
        .mockReturnValueOnce(answer(middle(rows.slice(0, 100))))
        .mockReturnValueOnce(
          failure === 'nonzero exit'
            ? { status: 1, stdout: '', stderr: 'unexpected end of JSON input' }
            : failure === 'timeout'
              ? { error: new Error('spawnSync gh ETIMEDOUT') }
              : answer('HTTP/2.0 200 OK\r\n\r\n[{\n')
        )
        .mockReturnValueOnce(answer(middle(rows.slice(100, 200), 3)))
        .mockReturnValueOnce(answer(printed(rows.slice(200))))
        .mockReturnValueOnce(answer(probe(201)));
      try {
        const api = ghApi({ repository: 'wkh237/tmt', spawn, sleep: (ms) => waits.push(ms) });
        expect(api.listReleases()).toEqual(rows);
        expect(spawn.mock.calls).toEqual(
          [listing(1, 1), listing(1), listing(2), listing(2), listing(3), listing(1, 1)].map(
            (args) => [
              'gh',
              args,
              { env: process.env, encoding: 'utf8', timeout: 10_000, maxBuffer: 64 * 1024 * 1024 },
            ]
          )
        );
        expect(waits).toEqual([1000]);
        const lines = writer.mock.calls.map(([line]) => String(line));
        expect(lines).toHaveLength(2);
        expect(lines[1]).toMatch(/^Release listing took /);
        expect(lines[0]).toContain('Release listing page 2 attempt 1/3 failed: ');
        expect(lines[0]).toContain('Retrying in 1000 ms.');
        if (failure === 'nonzero exit') expect(lines[0]).toContain('unexpected end of JSON input');
      } finally {
        writer.mockRestore();
      }
    }
  );

  it('names the unresponsive page and keeps its final spawn error without restarting', () => {
    const error = new Error('spawnSync gh ETIMEDOUT');
    const spawn = vi
      .fn()
      .mockReturnValueOnce(answer(probe(201)))
      .mockReturnValueOnce(answer(middle(records(100))))
      .mockReturnValue({ error, status: null, stdout: '', stderr: '' });
    const waits: number[] = [];
    const writer = vi.spyOn(process.stderr, 'write').mockReturnValue(true);
    try {
      let caught: unknown;
      try {
        ghApi({ repository: 'wkh237/tmt', spawn, sleep: (ms) => waits.push(ms) }).listReleases();
      } catch (failure) {
        caught = failure;
      }
      expect(caught).toMatchObject({ message: 'Release listing page 2: spawnSync gh ETIMEDOUT' });
      expect((caught as Error).cause).toBe(error);
      expect(spawn.mock.calls.map(([, args]) => args)).toEqual([
        listing(1, 1),
        listing(1),
        listing(2),
        listing(2),
        listing(2),
      ]);
      expect(waits).toEqual([1000, 2000]);
      expect(writer.mock.calls.map(([line]) => line)).toEqual([
        'Release listing page 2 attempt 1/3 failed: spawnSync gh ETIMEDOUT\nRetrying in 1000 ms.\n',
        'Release listing page 2 attempt 2/3 failed: spawnSync gh ETIMEDOUT\nRetrying in 2000 ms.\n',
      ]);
    } finally {
      writer.mockRestore();
    }
  });

  it('reports the last command failure after three attempts', () => {
    let calls = 0;
    const spawn = vi.fn(() => ({ status: ++calls, stdout: '', stderr: `failure ${calls}` }));
    expect(() =>
      ghApi({ repository: 'wkh237/tmt', spawn, sleep: () => {} }).listReleases()
    ).toThrow(
      'Release listing page 1 (count): gh api repos/wkh237/tmt/releases?per_page=1&page=1 --include failed with 3: failure 3'
    );
    expect(calls).toBe(3);
  });

  const responses = (...outputs: string[]) => {
    const spawn = vi.fn();
    for (const output of outputs) spawn.mockReturnValueOnce(answer(output));
    return spawn;
  };

  it.each([
    ['insertion', probe(151, 151)],
    ['removal without a duplicate', probe(149)],
    ['replacement at the head', probe(150, 151)],
  ])('discards complete-looking pages after %s and returns only the fresh list', (_change, end) => {
    const rows = records(150);
    const fresh = records(151).slice(1).reverse();
    const spawn = responses(
      probe(150),
      middle(rows.slice(0, 100)),
      printed(rows.slice(100)),
      end,
      probe(150, 151),
      middle(fresh.slice(0, 100)),
      printed(fresh.slice(100)),
      probe(150, 151)
    );
    const sleep = vi.fn();
    expect(ghApi({ repository: 'wkh237/tmt', spawn, sleep }).listReleases()).toEqual(fresh);
    const traversal = [listing(1, 1), listing(1), listing(2), listing(1, 1)];
    expect(spawn.mock.calls.map(([, args]) => args)).toEqual([...traversal, ...traversal]);
    expect(sleep).not.toHaveBeenCalled();
  });

  it.each([
    ['a shifted duplicate', [{ id: 100 }], 'Duplicate release on page 2'],
    ['a missing release', [], 'page 2 has changed or is incomplete'],
    ['an extra release', [{ id: 101 }, { id: 102 }], 'page 2 has changed or is incomplete'],
  ] as const)('restarts on %s only if the boundary changed', (_case, last, reason) => {
    const pages = [probe(101), middle(records(100)), printed(last)];
    const sleep = vi.fn();
    const spawn = responses(...pages, probe(101));
    expect(() => ghApi({ repository: 'wkh237/tmt', spawn, sleep }).listReleases()).toThrow(reason);
    expect(spawn).toHaveBeenCalledTimes(4);

    const fresh = records(100);
    const shifted = responses(...pages, probe(100), probe(100), printed(fresh));
    expect(ghApi({ repository: 'wkh237/tmt', spawn: shifted, sleep }).listReleases()).toEqual(
      fresh
    );
    expect(shifted).toHaveBeenCalledTimes(6);
    expect(sleep).not.toHaveBeenCalled();
  });

  it('accepts a quiet third read but refuses three consecutive changes', () => {
    const moved = [probe(2), printed(records(2).reverse())];
    const fresh = records(2);
    const stable = responses(...moved, ...moved, probe(2), printed(fresh));
    expect(ghApi({ repository: 'wkh237/tmt', spawn: stable }).listReleases()).toEqual(fresh);
    expect(stable).toHaveBeenCalledTimes(6);

    const spawn = responses(...moved, ...moved, ...moved, probe(2), printed(fresh));
    expect(() => ghApi({ repository: 'wkh237/tmt', spawn }).listReleases()).toThrow(
      'Release listing kept changing during all three reads.'
    );
    expect(spawn).toHaveBeenCalledTimes(6);
  });

  it('limits a fresh read to the time left and refuses a late result', () => {
    const now = vi.spyOn(performance, 'now').mockReturnValue(0);
    const spawn = vi
      .fn()
      .mockReturnValueOnce(answer(probe(2)))
      .mockImplementationOnce(() => {
        now.mockReturnValue(149_000);
        return answer(printed(records(2).reverse()));
      })
      .mockReturnValueOnce(answer(probe(2)))
      .mockImplementationOnce(() => {
        now.mockReturnValue(150_000);
        return answer(printed(records(2)));
      });
    try {
      expect(() => ghApi({ repository: 'wkh237/tmt', spawn }).listReleases()).toThrow(
        'Release listing deadline exceeded.'
      );
      expect(spawn.mock.calls.map(([, , options]) => options.timeout)).toEqual([
        10_000, 10_000, 1000, 1000,
      ]);
    } finally {
      now.mockRestore();
    }
  });

  it.each([
    [printed([{}]), 'Invalid release listing records'],
    [printed([{ id: 1 }, { id: 1 }]), 'Duplicate release on page 1'],
    [middle(records(100), 3), 'Invalid release listing pagination on page 1'],
    [middle(records(99)), 'Invalid release listing pagination on page 1'],
  ])('refuses malformed data without probing or restarting (%#)', (first, reason) => {
    const spawn = responses(probe(101), first);
    const sleep = vi.fn();
    expect(() => ghApi({ repository: 'wkh237/tmt', spawn, sleep }).listReleases()).toThrow(reason);
    expect(sleep).not.toHaveBeenCalled();
    expect(spawn).toHaveBeenCalledTimes(2);
  });

  it.each([
    [probe(101), printed(records(100))],
    [probe(100), middle(records(100))],
  ])('rejects a next link inconsistent with an unchanged count', (start, first) => {
    const spawn = responses(start, first, start);
    expect(() =>
      ghApi({ repository: 'wkh237/tmt', spawn, sleep: () => {} }).listReleases()
    ).toThrow('page 1 has changed or is incomplete');
    expect(spawn).toHaveBeenCalledTimes(3);
  });

  it.each([
    [probe(10_001), 'exceeds 100 pages'],
    [
      printed([{ id: 1 }], 'Link: <https://fixture.test?page=2>; rel="next"\r\n'),
      'Invalid release listing pagination',
    ],
    [probe(1.5), 'Invalid release listing pagination'],
    [probe(1), 'Invalid release listing count'],
  ])('rejects an unclear or excessive page count', (start, reason) => {
    const { spawn, seen } = runner(start);
    expect(() => ghApi({ repository: 'wkh237/tmt', spawn }).listReleases()).toThrow(reason);
    expect(seen).toHaveLength(1);
  });

  it.each(['upload', 'deleteAsset'] as const)(
    'does not retry a failed %s mutation',
    (operation) => {
      const spawn = vi.fn(() => ({ status: 1, stdout: '', stderr: 'HTTP 503' }));
      const sleep = vi.fn();
      const api = ghApi({ repository: 'wkh237/tmt', spawn, sleep });
      expect(() =>
        operation === 'upload' ? api.upload(draft('v1'), 'x', '/tmp/x') : api.deleteAsset(1)
      ).toThrow('failed with 1: HTTP 503');
      expect(spawn).toHaveBeenCalledTimes(1);
      expect(sleep).not.toHaveBeenCalled();
    }
  );

  it('does not retry invalid release data after a successful JSON read', () => {
    const { seen, spawn } = runner(printed({}));
    const sleep = vi.fn();
    expect(() => ghApi({ repository: 'wkh237/tmt', spawn, sleep }).listReleases()).toThrow(
      'A page of the release listing is no list.'
    );
    expect(seen).toHaveLength(1);
    expect(sleep).not.toHaveBeenCalled();
  });

  it.each([
    ['no output', '', 'The release listing is cut off.'],
    ['a page without its line end', 'HTTP/2.0 200 OK\r\n\r\n[]', 'The release listing is cut off.'],
    ['a cut page', 'HTTP/2.0 200 OK\r\n\r\n[{"id":1', 'The release listing is cut off.'],
    ['an empty line', 'HTTP/2.0 200 OK\r\n\r\n\n', 'Unexpected end of JSON input'],
  ])('refuses %s after three attempts', (_name, stdout, reason) => {
    const { seen, spawn } = runner(stdout);
    const writer = vi.spyOn(process.stderr, 'write').mockReturnValue(true);
    try {
      expect(() =>
        ghApi({ repository: 'wkh237/tmt', spawn, sleep: () => {} }).listReleases()
      ).toThrow(reason);
      expect(seen).toHaveLength(3);
    } finally {
      writer.mockRestore();
    }
  });

  it('uploads through the uploads host with the file as the body, and deletes by asset id', () => {
    const { seen, spawn } = runner('{}');
    const api = ghApi({ repository: 'wkh237/tmt', spawn });
    api.upload({ ...draft('v1'), id: 7 }, 'a b.tar.gz', '/tmp/file');
    api.deleteAsset(9);
    expect(seen[0]).toEqual([
      'api',
      '--method',
      'POST',
      '-H',
      'Content-Type: application/octet-stream',
      'https://uploads.github.com/repos/wkh237/tmt/releases/7/assets?name=a%20b.tar.gz',
      '--input',
      '/tmp/file',
    ]);
    expect(seen[1]).toEqual(['api', '--method', 'DELETE', 'repos/wkh237/tmt/releases/assets/9']);
  });

  it('reads record bytes by exact asset ID with a bounded octet-stream request', () => {
    const seen: { args: readonly string[]; options: object }[] = [];
    const api = ghApi({
      repository: 'pj-tmt/tmt',
      spawn: (_command, args, options) => {
        seen.push({ args, options });
        if (!args.includes('--allow-escape-sequences'))
          throw new Error('the response contains terminal escape sequences');
        return { status: 0, stdout: '{"record":true}\n', stderr: '' };
      },
    });
    expect(api.downloadAsset(42)).toBe('{"record":true}\n');
    expect(seen).toEqual([
      {
        args: [
          'api',
          '--allow-escape-sequences',
          '-H',
          'Accept: application/octet-stream',
          'repos/pj-tmt/tmt/releases/assets/42',
        ],
        options: expect.objectContaining({ timeout: 60_000, maxBuffer: 256 * 1024 }),
      },
    ]);
    expect(() => api.downloadAsset(0)).toThrow('asset ID');
    expect(seen).toHaveLength(1);
  });

  it('reads only the latest completed owner-dispatched preflight run on main', () => {
    const run = { id: 7, conclusion: 'success' };
    const { seen, spawn } = runner(JSON.stringify({ total_count: 1, workflow_runs: [run] }));
    expect(ghApi({ repository: 'tmt-ninja/tmt', spawn }).latestPreflightRun()).toEqual(run);
    expect(seen).toEqual([
      [
        'api',
        'repos/tmt-ninja/tmt/actions/workflows/release-signing-preflight.yml/runs?branch=main&event=workflow_dispatch&status=completed&per_page=1',
      ],
    ]);
    expect(
      ghApi({
        repository: 'tmt-ninja/tmt',
        spawn: runner('{"workflow_runs":[]}').spawn,
      }).latestPreflightRun()
    ).toBeUndefined();
  });

  it('reports the status and stderr of a failed call', () => {
    const { spawn } = runner('', 1, 'HTTP 404');
    expect(() => ghApi({ repository: 'wkh237/tmt', spawn }).deleteAsset(1)).toThrow(
      'failed with 1: HTTP 404'
    );
  });
});

// The real gh pages, filters and fails here, against a loopback server that serves captured pages.
describe('the release listing through gh', () => {
  type Page = { status?: number; body: string; cut?: boolean };
  const sha = (digit: number) => String(digit).repeat(40);
  const account = { login: 'octocat', id: 1, type: 'User' };
  const asset = (id: number, name: string) => ({ id, name, size: 9, uploader: account });
  const release = (id: number, tag_name: string, fields: object = {}) => ({
    id,
    tag_name,
    draft: false,
    immutable: true,
    target_commitish: sha(1),
    created_at: '2026-10-01T00:00:00Z',
    published_at: `2026-10-02T00:00:${String(id % 60).padStart(2, '0')}Z`,
    // gh escapes some of these characters and must give the same text back.
    body: 'notes\n<b>&"\u2028ü',
    author: account,
    assets: [asset(id * 10, 'dist-manifest.json')],
    ...fields,
  });
  const bundled = asset(1, BUNDLE_ASSET);
  const pages: ReturnType<typeof release>[][] = [
    [
      release(1, 'tmt-ops-v0.1.0-alpha.1', { target_commitish: 'main' }),
      release(2, 'tmt-ops-v0.1.0-alpha.2', { target_commitish: sha(2) }),
      release(Number.MAX_SAFE_INTEGER, 'v5.0.0-alpha.1'),
      // A draft that never got its tag, then one that points at a branch.
      release(4, 'untagged-0123456789abcdef', { draft: true, published_at: null }),
      release(5, 'tmt-ops-v0.1.0-alpha.3', { draft: true, target_commitish: 'main' }),
      ...Array.from({ length: 95 }, (_, i) => release(100 + i, `other-${i}`)),
    ],
    [
      release(6, 'tmt-ops-v0.1.0-alpha.4', {
        draft: true,
        target_commitish: sha(3),
        assets: [bundled, asset(61, HOLD_ASSET)],
      }),
      release(7, 'tmt-ops-v0.1.0-alpha.5', {
        draft: true,
        target_commitish: sha(3),
        assets: [asset(71, FAILURE_ASSET)],
      }),
      release(8, 'tmt-ops-v0.1.0-alpha.6', {
        draft: true,
        target_commitish: sha(3),
        assets: [bundled],
      }),
      release(9, 'tmt-ops-v0.1.0-alpha.7', { draft: true, target_commitish: sha(3), assets: [] }),
      release(10, 'tmt-ops-v0.1.0-alpha.8', {
        draft: true,
        target_commitish: sha(4),
        assets: undefined,
      }),
      ...Array.from({ length: 95 }, (_, i) => release(200 + i, `other-${100 + i}`)),
    ],
    [release(300, 'other-200')],
  ];
  const good = pages.map((page) => ({ body: JSON.stringify(page) }));

  let server: Worker;
  let port: number;
  beforeAll(async () => {
    // spawnSync blocks this thread, so the server answers from another one.
    server = new Worker(
      `const http = require('node:http');
const { parentPort } = require('node:worker_threads');
let pages = [];
let requests = 0;
parentPort.on('message', ({ next, signal }) => {
  if (next) { pages = next; requests = 0; }
  Atomics.store(signal, 1, requests);
  Atomics.store(signal, 0, 1);
  Atomics.notify(signal, 0);
});
const server = http.createServer((request, response) => {
  requests += 1;
  const query = new URL(request.url, 'http://loopback').searchParams;
  const number = Number(query.get('page') ?? 1);
  const headers = { 'content-type': 'application/json; charset=utf-8' };
  if (query.get('per_page') === '1') {
    const count = (pages.length - 1) * 100 + 1;
    if (count > 1)
      headers.link = '<http://127.0.0.1:' + server.address().port + '/releases?per_page=1&page=' + count + '>; rel="last"';
    response.writeHead(200, headers);
    response.end(pages[0].body === '[]' ? '[]' : '[{"id":1}]');
    return;
  }
  const { status = 200, body, cut } = pages[number - 1];
  if (number < pages.length)
    headers.link = '<http://127.0.0.1:' + server.address().port + '/releases?per_page=100&page=' + (number + 1) + '>; rel="next"';
  if (cut) headers['content-length'] = Buffer.byteLength(body) + 1;
  response.writeHead(status, headers);
  if (cut) response.write(body, () => response.destroy());
  else response.end(body);
});
server.listen(0, '127.0.0.1', () => parentPort.postMessage(server.address().port));`,
      { eval: true }
    );
    port = await new Promise((resolve, reject) => {
      server.once('message', resolve);
      server.once('error', reject);
    });
  });
  afterAll(() => server.terminate());

  const ask = (next?: readonly Page[]) => {
    const signal = new Int32Array(new SharedArrayBuffer(8));
    server.postMessage({ next, signal });
    expect(Atomics.wait(signal, 0, 0, 5_000)).not.toBe('timed-out');
    return Atomics.load(signal, 1);
  };
  /** Runs gh as asked, only with the endpoint on loopback and without the caller's login. */
  const run = (_command: string, args: readonly string[], options: object) => {
    const endpoint = args.find((arg) => arg.startsWith('repos/wkh237/tmt/releases'));
    if (!endpoint) throw new Error('Expected only a release listing');
    const local = endpoint.replace('repos/wkh237/tmt', `http://127.0.0.1:${port}`);
    return spawnSync(
      'gh',
      args.map((arg) => (arg === endpoint ? local : arg)),
      {
        ...options,
        encoding: 'utf8',
        env: {
          PATH: process.env.PATH,
          HOME: root,
          GH_CONFIG_DIR: path.join(root, 'gh'),
          GH_TOKEN: 'fixture',
          GH_NO_UPDATE_NOTIFIER: '1',
        },
      }
    );
  };
  /** The reader before accounts were dropped: gh joins the pages, and one parse reads them. */
  const whole = (): DraftRelease[] => {
    const result = run('gh', ['api', '--paginate', '--slurp', 'repos/wkh237/tmt/releases'], {});
    if (result.status !== 0) throw new Error(`gh failed with ${result.status}: ${result.stderr}`);
    return JSON.parse(result.stdout).flat();
  };
  const lean = () => {
    const writer = vi.spyOn(process.stderr, 'write').mockReturnValue(true);
    try {
      return ghApi({ repository: 'wkh237/tmt', spawn: run, sleep: () => {} }).listReleases();
    } finally {
      writer.mockRestore();
    }
  };
  const withoutAccounts = (releases: readonly DraftRelease[]) =>
    JSON.parse(
      JSON.stringify(releases, (key, value) =>
        key === 'author' || key === 'uploader' ? undefined : value
      )
    );

  /** Every selector that reads the listing. */
  const outcomes = (releases: DraftRelease[]) => ({
    plan: planReleaseBuilds({ releases, product: 'ops' }),
    retry: planReleaseBuilds({ releases, product: 'ops', retry: 'tmt-ops-v0.1.0-alpha.5' }),
    held: planReleaseBuilds({ releases, product: 'ops', hold: 'tmt-ops-v0.1.0-alpha.4' }),
    published: publishedReleases(releases, 'ops').map(({ id }) => id),
    immutability: checkImmutability({ releases }),
    taken: checkMonotonic({ releases, product: 'ops', tag: 'tmt-ops-v0.1.0-alpha.2' }),
    free: checkMonotonic({ releases, product: 'ops', tag: 'tmt-ops-v0.1.0-alpha.9' }),
    previous: selectPrevious({ releases, product: 'ops', candidateTag: 'tmt-ops-v0.1.0-alpha.8' })
      ?.id,
    history: releaseCutHistory({
      releases: releases as Parameters<typeof releaseCutHistory>[0]['releases'],
      product: 'ops',
      cut: sha(4),
      git: (args: string[]) => {
        if (args[0] === 'tag')
          return [1, 2].map((n) => `tmt-ops-v0.1.0-alpha.${n}\tcommit\t${sha(n)}`).join('\n');
        if (args[0] === 'rev-list') return [4, 3, 2, 1].map(sha).join('\n');
        throw new Error(args.join(' '));
      },
    }),
  });

  it('keeps every other field and the outcome of every selector', () => {
    ask(good);
    const before = whole();
    expect(ask()).toBe(pages.length);
    ask(good);
    const after = lean();
    expect(ask()).toBe(pages.length + 2);
    expect(before).toEqual(JSON.parse(JSON.stringify(pages.flat())));
    expect(after).toEqual(withoutAccounts(before));
    expect(JSON.stringify(after)).not.toMatch(/"(?:author|uploader)"/);
    expect(outcomes(after)).toEqual(outcomes(before));
    expect(outcomes(after)).toMatchObject({
      plan: {
        builds: [{ tag: 'tmt-ops-v0.1.0-alpha.7' }, { tag: 'tmt-ops-v0.1.0-alpha.8' }],
        awaiting: [{ tag: 'tmt-ops-v0.1.0-alpha.6' }],
        blocked: [{ tag: 'tmt-ops-v0.1.0-alpha.3' }, { tag: 'tmt-ops-v0.1.0-alpha.5' }],
        held: [{ tag: 'tmt-ops-v0.1.0-alpha.4' }],
      },
      published: [2, 1],
      previous: 2,
      taken: { ok: false },
      free: { ok: true },
      history: {
        highestVersion: '0.1.0-alpha.8',
        previous: { tag: 'tmt-ops-v0.1.0-alpha.2' },
        previousAllocated: { tag: 'tmt-ops-v0.1.0-alpha.8' },
      },
    });
  });

  it('has no selector that reads an account', () => {
    const trap = (target: object, key: string) =>
      Object.defineProperty(target, key, {
        enumerable: true,
        get: () => {
          throw new Error(`${key} was read`);
        },
      });
    const plain = JSON.parse(JSON.stringify(pages.flat())) as DraftRelease[];
    const trapped = JSON.parse(JSON.stringify(pages.flat())) as DraftRelease[];
    for (const row of trapped) {
      trap(row, 'author');
      for (const file of row.assets ?? []) trap(file, 'uploader');
    }
    expect(() => JSON.stringify(trapped)).toThrow('was read');
    expect(outcomes(trapped)).toEqual(outcomes(plain));
  });

  it('reads an empty catalogue as no releases', () => {
    ask([{ body: '[]' }]);
    expect(whole()).toEqual([]);
    expect(lean()).toEqual([]);
  });

  const page = good[1].body;
  const refused = '--include failed with 1: ';
  it.each<[string, Page, string]>([
    ['a server error', { status: 502, body: '{"message":"Bad gateway"}' }, 'gh: Bad gateway'],
    [
      'a server error that is no JSON',
      { status: 502, body: '<html>Bad gateway</html>' },
      'invalid character',
    ],
    ['a refused login', { status: 401, body: '{"message":"Bad login"}' }, 'gh: Bad login'],
    ['a body cut by the connection', { body: page.slice(0, 200), cut: true }, 'unexpected EOF'],
    ['a complete answer with a cut body', { body: page.slice(0, -20) }, 'unexpected end of JSON'],
    ['an answer that is no JSON', { body: '<html>ok</html>' }, 'invalid character'],
  ])('refuses %s on the first or a later page, as before', (_name, failing, reason) => {
    for (const captured of [[failing], [good[0], failing], [good[0], failing, good[2]]]) {
      ask(captured);
      expect(whole).toThrow();
      ask(captured);
      expect(lean).toThrow(refused + reason);
      // One count probe, preceding pages once, then only the failed page three times.
      expect(ask()).toBe(1 + captured.indexOf(failing) + 3);
    }
  });

  // Joined output could turn these pages into no release or into one without a tag.
  it.each([
    ['', `${refused}unexpected end of JSON`],
    ...[
      'null',
      '{"message":"ok"}',
      '{}',
      '{"a":{}}',
      '7',
      // jq prints a string without its quotes, so these would read as lists if the filter kept them.
      JSON.stringify('[]'),
      JSON.stringify('[{"id":9}]'),
    ].map((body) => [body, 'A page of the release listing is no list.']),
  ])('refuses the page %j, which is no list', (body, reason) => {
    const failing = { body };
    for (const captured of [
      [failing],
      [failing, good[0]],
      [good[0], failing, good[1]],
      [good[0], failing],
    ]) {
      ask(captured);
      expect(lean).toThrow(reason);
    }
  });
});

describe('release-draft-assets.mjs', () => {
  it('checks a draft through gh and writes the answer to the step output', () => {
    const directory = mkdtempSync(path.join(root, 'cli-'));
    const bin = path.join(directory, 'bin');
    mkdirSync(bin);
    writeExecutable(
      path.join(bin, 'gh'),
      `#!/usr/bin/env node
const args = process.argv.slice(2);
const release = ${JSON.stringify(draft('v5.0.0-alpha.9', ['verification-failed.json']))};
process.stdout.write(JSON.stringify(args[1] === 'graphql' ? {data:{repository:{release:args.includes('tag='+release.tag_name) ? {databaseId:release.id,tagName:release.tag_name} : null}}} : release));
`,
      0o755
    );
    const output = path.join(directory, 'output');
    writeFileSync(output, '');
    const run = (args: string[]) =>
      spawnSync('node', [script, ...args], {
        encoding: 'utf8',
        env: {
          PATH: `${bin}${path.delimiter}${process.env.PATH}`,
          GITHUB_REPOSITORY: 'wkh237/tmt',
          GITHUB_OUTPUT: output,
        },
        timeout: 10_000,
      });
    const parked = run(['check', '--tag', 'v5.0.0-alpha.9']);
    expect(parked.status).toBe(0);
    expect(readFileSync(output, 'utf8')).toBe('todo=false\nawaiting=false\n');
    expect(parked.stderr).toContain('skipped, its failure is recorded');
    const unknown = run(['check', '--tag', 'v9.9.9']);
    expect(unknown.status).toBe(1);
    expect(unknown.stderr).toContain('There is no release v9.9.9.');
    expect(run(['bogus', '--tag', 'x']).stderr).toContain('Usage: release-draft-assets.mjs');
  });

  it('refuses sign-record before any draft read when the latest preflight did not succeed', () => {
    const directory = mkdtempSync(path.join(root, 'preflight-'));
    const bin = path.join(directory, 'bin');
    mkdirSync(bin);
    const calls = path.join(directory, 'calls');
    writeExecutable(
      path.join(bin, 'gh'),
      `#!/usr/bin/env node
require('node:fs').appendFileSync(${JSON.stringify(calls)}, process.argv.slice(2).join(' ') + '\\n');
process.stdout.write(JSON.stringify({ workflow_runs: [{ status: 'completed', conclusion: 'failure', head_branch: 'main', event: 'workflow_dispatch', path: '.github/workflows/release-signing-preflight.yml', html_url: 'https://example.test/run/9' }] }));
`,
      0o755
    );
    const { pem, entry } = throwawayKey();
    const keys = path.join(directory, 'keys.json');
    writeFileSync(keys, keyList(entry));
    const result = spawnSync(
      'node',
      [
        script,
        'sign-record',
        '--product',
        'cli',
        '--tag',
        'v5.0.0-alpha.9',
        '--directory',
        path.join(directory, 'out'),
        '--index-keys',
        keys,
      ],
      {
        encoding: 'utf8',
        env: {
          PATH: `${bin}${path.delimiter}${process.env.PATH}`,
          GITHUB_REPOSITORY: 'tmt-ninja/tmt',
          TMT_RELEASE_SIGNING_KEY: pem,
        },
        timeout: 10_000,
      }
    );
    expect(result.status).toBe(1);
    expect(result.stderr).toBe(
      'The latest completed release-signing-preflight.yml run on main did not succeed (https://example.test/run/9); nothing is signed or written\n'
    );
    expect(readFileSync(calls, 'utf8').trim().split('\n')).toHaveLength(1);
  });

  it('reports a complete draft without a hold as awaiting its publication', () => {
    const directory = mkdtempSync(path.join(root, 'awaiting-'));
    const bin = path.join(directory, 'bin');
    mkdirSync(bin);
    writeExecutable(
      path.join(bin, 'gh'),
      `#!/usr/bin/env node
const release = ${JSON.stringify(draft('v5.0.0-alpha.9', ['release-publication.json']))};
process.stdout.write(JSON.stringify(process.argv[3] === 'graphql' ? {data:{repository:{release:{databaseId:release.id,tagName:release.tag_name}}}} : release));
`,
      0o755
    );
    const output = path.join(directory, 'output');
    writeFileSync(output, '');
    const result = spawnSync('node', [script, 'check', '--tag', 'v5.0.0-alpha.9'], {
      encoding: 'utf8',
      env: {
        PATH: `${bin}${path.delimiter}${process.env.PATH}`,
        GITHUB_REPOSITORY: 'wkh237/tmt',
        GITHUB_OUTPUT: output,
      },
      timeout: 10_000,
    });
    expect(result.status).toBe(0);
    expect(readFileSync(output, 'utf8')).toBe('todo=false\nawaiting=true\n');
    expect(result.stderr).toContain('complete, waits for its publication');
  });
});
