import path from 'node:path';
import { mkdtempSync, mkdirSync, rmSync, writeFileSync, readFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { afterAll, beforeAll, beforeEach, describe, expect, it, vi } from 'vite-plus/test';
import {
  writeVerifiedReleaseIndex,
  backfillInventory,
  backfillReleaseIndex,
  checkPublishedRelease,
  convergeCliLatest,
  ghPublishApi,
  publishBlocker,
  publishDraft,
  renderFailureIssue,
  renderVerifySummary,
  reportFailure,
  readSmokeFailures,
  verifyPublication,
  type CheckResult,
  type Outcome,
  type PublishApi,
  type PublishedApi,
  type PublishedRelease,
} from '../../scripts/release-publish.mjs';
import type { IndexApi, IndexSigner } from '../../scripts/release-index.mjs';
import { releaseRecordBytes } from '../../scripts/release-index.mjs';
import { declarationMarker } from '../../scripts/release-declaration.mjs';
import { parseComponentMap } from '../../scripts/ci-scope.mjs';
import type { DraftRelease } from '../../scripts/release-draft-assets.mjs';

import { writeRecordFixture, RECORD_TARGETS } from '../support/release-record-fixture.js';
import { throwawaySigner } from '../support/release-index-keys.js';
const PUBLISHED_ASSETS = [
  'release-publication.json',
  'dist-manifest.json',
  ...RECORD_TARGETS.map((target) => `tmt-cli-${target}.tar.gz`),
  'tmt-release-record.json',
  'tmt-release-record.json.sig',
];
let verifyDirectory: string;
beforeAll(() => {
  verifyDirectory = mkdtempSync(path.join(tmpdir(), 'publication-record-'));
});
afterAll(() => rmSync(verifyDirectory, { recursive: true, force: true }));

const SHA = 'a'.repeat(40);
const TAG = 'v5.0.0-alpha.9';
const EXTENSION_TAG = 'tmt-ops-v0.1.0-alpha.2';
const DIGEST_TAG = 'tmt-digest-v0.1.0-alpha.4';
const PRICING_SOURCE = 'extensions/tmt-digest/pricing/pricing-v2.json';
const PRICING_ASSET = 'tmt-digest-pricing-v2.json';
// Exercise the release boundary with the canonical product file's exact bytes.
const PRICING_BYTES = readFileSync(new URL(`../../../${PRICING_SOURCE}`, import.meta.url));
/** A complete draft: the bundle marker and the record signature attached before publication. */
const SIGNED_BUNDLE = ['release-publication.json', 'tmt-release-record.json.sig'];
const assets = (...names: string[]) => names.map((name, index) => ({ id: index + 1, name }));

function draft(tag: string, names: string[], overrides: Partial<DraftRelease> = {}): DraftRelease {
  return {
    id: 1,
    draft: true,
    tag_name: tag,
    target_commitish: SHA,
    created_at: '2026-09-30T01:00:00Z',
    assets: assets(...names),
    ...overrides,
  };
}

describe('publishBlocker', () => {
  const complete = draft(TAG, [...SIGNED_BUNDLE, 'dist-manifest.json']);

  it('lets a complete draft without a hold or a failure marker be published', () => {
    expect(publishBlocker({ release: complete, product: 'cli', tag: TAG })).toBe('');
  });

  it.each([
    ['a tag of another product', complete, 'office', TAG, 'is not a office release tag'],
    ['no such release', undefined, 'cli', TAG, 'there is no release'],
    ['a published release', { ...complete, draft: false }, 'cli', TAG, 'already published'],
    [
      'a draft without its bundle',
      draft(TAG, ['partial.tar.gz']),
      'cli',
      TAG,
      'no verified bundle',
    ],
    [
      'a draft whose record is not signed',
      draft(TAG, ['release-publication.json', 'tmt-release-record.json']),
      'cli',
      TAG,
      'has no signed release record (tmt-release-record.json.sig)',
    ],
    [
      'a held draft',
      draft(TAG, [...SIGNED_BUNDLE, 'publication-held.json']),
      'cli',
      TAG,
      'is held',
    ],
    [
      'a draft with a recorded failure',
      draft(TAG, [...SIGNED_BUNDLE, 'verification-failed.json']),
      'cli',
      TAG,
      'recorded failure',
    ],
    [
      'a stable release',
      draft('v5.0.0', [...SIGNED_BUNDLE]),
      'cli',
      'v5.0.0',
      'not an alpha release',
    ],
    [
      'a beta release',
      draft('tmt-ops-v0.1.0-beta.1', [...SIGNED_BUNDLE]),
      'ops',
      'tmt-ops-v0.1.0-beta.1',
      'not an alpha release',
    ],
    [
      'a release candidate',
      draft('v5.0.0-rc.1', [...SIGNED_BUNDLE]),
      'cli',
      'v5.0.0-rc.1',
      'not an alpha release',
    ],
    [
      'a draft whose target is a branch',
      draft(TAG, [...SIGNED_BUNDLE], { target_commitish: 'main' }),
      'cli',
      TAG,
      'is not a commit',
    ],
  ])('refuses %s', (_name, release, product, tag, message) => {
    expect(publishBlocker({ release, product, tag })).toContain(message);
  });

  it('refuses a complete alpha draft of a component that is not released', () => {
    expect(publishBlocker({ release: complete, product: 'cli', tag: TAG, released: false })).toBe(
      'cli is not released (release: false in .github/components.json)'
    );
  });

  it('judges the tag before the draft, so a stable release is never reported as merely unbundled', () => {
    expect(
      publishBlocker({ release: draft('v5.0.0', []), product: 'cli', tag: 'v5.0.0' })
    ).toContain('not an alpha release');
  });
});

describe('convergent CLI latest selection', () => {
  it('heals a stale publisher after the newer publisher has already promoted its version', () => {
    const low = draft('v5.0.0-alpha.49', [], { draft: false });
    const high = draft('v5.0.0-alpha.50', [], { draft: false });
    const releases = [low];
    let latest = low.tag_name;
    const corrections: string[] = [];
    const api: PublishApi = {
      readRelease: (tag) => releases.find((release) => release.tag_name === tag) ?? null,
      listReleases: () => releases,
      latestRelease: () => ({ tag_name: latest }),
      publish: () => {},
      upload: () => {},
      deleteAsset: () => {},
      setLatest: (tag) => {
        latest = tag;
        corrections.push(tag);
      },
    };
    // The low publisher reads an obsolete latest, while high publishes and promotes itself.
    let race = true;
    api.latestRelease = () => {
      if (race) {
        race = false;
        releases.push(high);
        latest = high.tag_name;
        return null;
      }
      return { tag_name: latest };
    };
    expect(convergeCliLatest({ api, tag: low.tag_name })).toBe(high.tag_name);
    expect(corrections).toEqual([low.tag_name, high.tag_name]);
    expect(latest).toBe(high.tag_name);
  });
  it('does not replay an uncertain correction over a newer publisher', () => {
    const releases = [draft(TAG, [], { draft: false })];
    const high = draft('v5.0.0-alpha.10', [], { draft: false });
    let latest = 'v5.0.0-alpha.8';
    const corrections: string[] = [];
    const api: PublishApi = {
      readRelease: () => releases[0],
      listReleases: () => releases,
      latestRelease: () => ({ tag_name: latest }),
      setLatest: (tag) => {
        corrections.push(tag);
        if (corrections.length === 1) {
          releases.push(high);
          latest = high.tag_name;
          throw new Error('gh: Server Error (HTTP 503)');
        }
        latest = tag;
      },
      publish: vi.fn(),
      upload: vi.fn(),
      deleteAsset: vi.fn(),
    };
    expect(convergeCliLatest({ api, tag: TAG })).toBe(high.tag_name);
    expect(corrections).toEqual([TAG]);
    expect(latest).toBe(high.tag_name);
    expect(api.publish).not.toHaveBeenCalled();
  });
  it('fails visibly after bounded disagreement and makes no publication rollback', () => {
    const api: PublishApi = {
      readRelease: () => draft(TAG, [], { draft: false }),
      listReleases: () => [draft(TAG, [], { draft: false })],
      latestRelease: () => null,
      setLatest: () => {},
      publish: () => {},
      upload: () => {},
      deleteAsset: () => {},
    };
    expect(() => convergeCliLatest({ api, tag: TAG, attempts: 3 })).toThrow('did not converge');
  });
});

describe('release index GitHub JSON reads (#7912)', () => {
  function client(bodies: string[], status = 0) {
    const calls: string[] = [],
      sleeps: number[] = [];
    const api = ghPublishApi({
      repository: 'tmt-ninja/tmt',
      sleep: (ms) => sleeps.push(ms),
      spawn: (_, args) => {
        calls.push(args[1]!);
        return { status, stdout: bodies.shift() ?? '', stderr: status ? 'HTTP 404' : '' };
      },
    });
    return { api, calls, sleeps };
  }

  it('reacquires the same release and commit after empty and truncated reads', () => {
    const f = client(['', '{"id":', '{"id":7}', '<html>', '{"sha":"abc"}']);
    expect(f.api.getRelease(TAG)?.id).toBe(7);
    expect(f.api.tagCommit(TAG)).toBe('abc');
    expect(f.sleeps).toEqual([1000, 2000, 1000]);
    expect(f.calls).toEqual([
      ...Array(3).fill(`repos/tmt-ninja/tmt/releases/tags/${TAG}`),
      ...Array(2).fill(`repos/tmt-ninja/tmt/commits/${TAG}`),
    ]);
  });

  it('names the failed read after three attempts and preserves missing tags', () => {
    const f = client([]);
    expect(() => f.api.tagCommit(TAG)).toThrow(
      `gh api GET repos/tmt-ninja/tmt/commits/${TAG}: GitHub returned empty or invalid JSON`
    );
    expect(f.calls).toHaveLength(3);
    expect(f.sleeps).toEqual([1000, 2000]);
    const absent = client([], 1);
    expect(absent.api.getRelease(TAG)).toBeNull();
    expect(absent.api.tagCommit(TAG)).toBeNull();
    expect(absent.calls).toHaveLength(2);
    expect(absent.sleeps).toEqual([]);
  });

  it('retries issue discovery but never replays a write on a broken response', () => {
    const f = client([' ', '[]', '']);
    expect(f.api.openIssue('example')).toBeNull();
    expect(() => f.api.createIssue('example', 'private body')).toThrow(
      'gh api POST repos/tmt-ninja/tmt/issues: GitHub returned empty or invalid JSON'
    );
    expect(f.calls).toHaveLength(3);
    expect(f.sleeps).toEqual([1000]);
  });
});

describe('bounded GitHub latest convergence transport', () => {
  function fixture(failing: string, failures: number, status = 502, applied = false) {
    const calls: string[] = [],
      sleeps: number[] = [];
    let latest = 'v5.0.0-alpha.8',
      remaining = failures;
    const api = ghPublishApi({
      repository: 'tmt-ninja/tmt',
      sleep: (ms) => sleeps.push(ms),
      spawn: (_command, args) => {
        const endpoint = args.find((arg) => arg.startsWith('repos/')) ?? '';
        const operation = endpoint.includes('/releases?')
          ? 'list'
          : args.includes('PATCH')
            ? 'correction'
            : endpoint.endsWith('/latest')
              ? 'latest'
              : 'exact tag';
        calls.push(operation);
        if (operation === failing && remaining-- > 0) {
          if (applied && operation === 'correction') latest = TAG;
          return { status: 1, stdout: '', stderr: `gh: Server Error (HTTP ${status})` };
        }
        const release = { id: 17, tag_name: TAG, draft: false };
        if (operation === 'correction') latest = TAG;
        const body =
          operation === 'list'
            ? [release]
            : operation === 'latest'
              ? { tag_name: latest }
              : release;
        const headers = operation === 'list' ? 'HTTP/2.0 200 OK\r\n\r\n' : '';
        return { status: 0, stdout: headers + JSON.stringify(body) + '\n', stderr: '' };
      },
    });
    return { api, calls, sleeps };
  }
  it.each(['list', 'latest', 'exact tag', 'correction'])(
    'recovers a transient 5xx at %s',
    (operation) => {
      const f = fixture(operation, 1),
        waits: number[] = [];
      expect(convergeCliLatest({ api: f.api, tag: TAG, wait: () => waits.push(1) })).toBe(TAG);
      expect(f.api.latestRelease()?.tag_name).toBe(TAG);
      expect(f.calls.filter((call) => call === operation).length).toBeGreaterThanOrEqual(2);
      expect(f.sleeps).toEqual(['list', 'latest'].includes(operation) ? [1000] : []);
      expect(waits).toHaveLength(['exact tag', 'correction'].includes(operation) ? 1 : 0);
    }
  );
  it.each(['list', 'latest', 'exact tag', 'correction'])(
    'fails after three persistent 5xx at %s',
    (operation) => {
      const f = fixture(operation, 99),
        waits: number[] = [];
      expect(() => convergeCliLatest({ api: f.api, tag: TAG, wait: () => waits.push(1) })).toThrow(
        'HTTP 502'
      );
      expect(f.calls.filter((call) => call === operation)).toHaveLength(3);
      expect(f.sleeps).toEqual(['list', 'latest'].includes(operation) ? [1000, 2000] : []);
      expect(waits).toHaveLength(['exact tag', 'correction'].includes(operation) ? 2 : 0);
      if (['list', 'latest'].includes(operation)) expect(f.calls).not.toContain('correction');
    }
  );
  it('reconciles an applied correction whose acknowledgement failed without replaying it', () => {
    const f = fixture('correction', 1, 503, true);
    expect(convergeCliLatest({ api: f.api, tag: TAG })).toBe(TAG);
    expect(f.calls.filter((call) => call === 'correction')).toHaveLength(1);
    expect(f.api.latestRelease()?.tag_name).toBe(TAG);
  });
  it('does not retry a non-transient correction failure', () => {
    const f = fixture('correction', 99, 403),
      wait = vi.fn();
    expect(() => convergeCliLatest({ api: f.api, tag: TAG, wait })).toThrow('HTTP 403');
    expect(f.calls.filter((call) => call === 'correction')).toHaveLength(1);
    expect(wait).not.toHaveBeenCalled();
    expect(f.sleeps).toEqual([]);
  });
});

describe('publishDraft', () => {
  function fakeApi(releases: DraftRelease[]) {
    const published: { tag: string; flags: readonly string[] }[] = [];
    let latest: { tag_name: string } | null = null;
    const api: PublishApi = {
      readRelease: (tag) => releases.find((release) => release.tag_name === tag) ?? null,
      listReleases: () => releases,
      latestRelease: () => latest,
      setLatest: (tag) => {
        latest = { tag_name: tag };
      },
      upload: () => {
        throw new Error('nothing is uploaded');
      },
      deleteAsset: () => {
        throw new Error('nothing is deleted');
      },
      publish: (tag, flags) => {
        published.push({ tag, flags });
        const release = releases.find((release) => release.tag_name === tag)!;
        releases[releases.indexOf(release)] = { ...release, draft: false };
      },
    };
    return { api, published };
  }

  it.each([false, true])(
    'keeps publication applied when correction 5xx is persistent=%s',
    (persistent) => {
      const f = fakeApi([draft(TAG, [...SIGNED_BUNDLE])]),
        setLatest = f.api.setLatest;
      let corrections = 0;
      f.api.setLatest = (tag) => {
        if (++corrections === 1 || persistent) throw new Error('gh: Server Error (HTTP 502)');
        setLatest(tag);
      };
      const publish = () => publishDraft({ api: f.api, product: 'cli', tag: TAG });
      if (persistent) expect(publish).toThrow('HTTP 502');
      else expect(publish().flags).toContain('--draft=false');
      expect(f.published).toHaveLength(1);
      expect(f.api.readRelease(TAG)?.draft).toBe(false);
      expect(corrections).toBe(persistent ? 3 : 2);
    }
  );

  it.each([
    'exact',
    'missing asset',
    'duplicate asset',
    'different',
    'whitespace',
    'missing source',
    'oversized source',
    'oversized asset',
    'unavailable asset',
  ])('guards Digest pricing before publication: %s', (mode) => {
    const record = {
      schema: 1,
      cut: SHA,
      product: 'digest',
      cli: { tag: 'v5.0.0-alpha.8', version: '5.0.0-alpha.8', sha: SHA },
    };
    const names = [
      'release-publication.json',
      ...(mode === 'missing asset' ? [] : [PRICING_ASSET]),
      ...(mode === 'duplicate asset' ? [PRICING_ASSET] : []),
      'tmt-release-record.json.sig',
    ];
    const { api, published } = fakeApi([
      draft('v5.0.0-alpha.8', [], { draft: false }),
      draft(DIGEST_TAG, names, { body: declarationMarker(record) }),
    ]);
    const source = path.join(verifyDirectory, 'source', PRICING_SOURCE);
    mkdirSync(path.dirname(source), { recursive: true });
    writeFileSync(source, PRICING_BYTES);
    api.readPricing = (sha) => {
      expect(sha).toBe(SHA);
      if (mode === 'missing source') throw new Error('missing pricing source');
      return mode === 'oversized source' ? Buffer.alloc(65537) : readFileSync(source);
    };
    api.downloadAsset = (id, limit) => {
      expect(id).toBe(2);
      expect(limit).toBe(65536);
      if (mode === 'unavailable asset') throw new Error('pricing asset unavailable');
      return mode === 'oversized asset'
        ? 'x'.repeat(65537)
        : mode === 'different'
          ? PRICING_BYTES.toString().replace('pricing-v2', 'pricing-v3')
          : mode === 'whitespace'
            ? PRICING_BYTES.toString() + '\n'
            : PRICING_BYTES.toString();
    };
    const declarationEvidence = {
      map: parseComponentMap(
        JSON.stringify({
          components: {
            digest: {
              owns: ['extensions/tmt-digest'],
              package: 'tmt-digest',
              requiresCliSha: SHA,
              uses: [],
            },
          },
        })
      ),
      observeCli: () => ({ sha: SHA, status: 'ahead' }),
    };
    const publish = () =>
      publishDraft({ api, product: 'digest', tag: DIGEST_TAG, declarationEvidence });
    if (mode === 'exact') {
      expect(publish().flags).toEqual(['--draft=false', '--prerelease=true', '--latest=false']);
      expect(published).toHaveLength(1);
    } else {
      expect(publish).toThrow(/pricing/i);
      expect(published).toEqual([]);
    }
  });

  it.each([
    ['cli', TAG, ['--draft=false', '--prerelease=false', '--latest=false']],
    ['ops', EXTENSION_TAG, ['--draft=false', '--prerelease=true', '--latest=false']],
  ])('publishes a %s draft with the flags of its policy, once', (product, tag, flags) => {
    const record = {
      schema: 1,
      cut: SHA,
      product,
      cli: {
        tag: 'v5.0.0-alpha.8',
        version: '5.0.0-alpha.8',
        sha: SHA,
      },
    };
    const { api, published } = fakeApi([
      draft('v5.0.0-alpha.8', [...SIGNED_BUNDLE], { draft: false }),
      draft(tag, [...SIGNED_BUNDLE], { body: declarationMarker(record) }),
    ]);
    const declarationEvidence = {
      map: parseComponentMap(
        JSON.stringify({
          components: {
            ops: { owns: ['extensions/ops'], package: 'tmt-ops', requiresCliSha: SHA, uses: [] },
          },
        })
      ),
      observeCli: () => ({ sha: SHA, status: 'ahead' }),
    };
    expect(publishDraft({ api, product, tag, declarationEvidence })).toEqual({ flags });
    expect(published).toEqual([{ tag, flags }]);
  });

  it('publishes nothing for a draft that is held, failed, incomplete or of another product', () => {
    for (const names of [
      ['release-publication.json', 'publication-held.json'],
      ['release-publication.json', 'verification-failed.json'],
      ['dist-manifest.json'],
    ]) {
      const { api, published } = fakeApi([draft(TAG, names)]);
      expect(() => publishDraft({ api, product: 'cli', tag: TAG })).toThrow('Not publishing');
      expect(published).toEqual([]);
    }
    const { api, published } = fakeApi([draft(TAG, [...SIGNED_BUNDLE])]);
    expect(() => publishDraft({ api, product: 'ops', tag: TAG })).toThrow('Not publishing');
    const delays: number[] = [];
    expect(() =>
      publishDraft({ api, product: 'cli', tag: 'v5.0.0-alpha.99', sleep: (ms) => delays.push(ms) })
    ).toThrow('there is no release v5.0.0-alpha.99');
    expect(delays).toEqual([1000, 2000]);
    expect(published).toEqual([]);
  });

  it('publishes nothing that is not an alpha release, however complete the draft', () => {
    for (const tag of ['v5.0.0', 'v5.0.0-beta.1', 'v5.0.0-rc.1']) {
      const { api, published } = fakeApi([draft(tag, [...SIGNED_BUNDLE])]);
      expect(() => publishDraft({ api, product: 'cli', tag })).toThrow('not an alpha release');
      expect(published, tag).toEqual([]);
    }
  });

  it('publishes nothing of a component that is not released, even a complete alpha draft', () => {
    const { api, published } = fakeApi([draft(TAG, [...SIGNED_BUNDLE])]);
    expect(() => publishDraft({ api, product: 'cli', tag: TAG, released: false })).toThrow(
      'cli is not released'
    );
    expect(published).toEqual([]);
  });
});

const published = (overrides: Partial<PublishedRelease> = {}): PublishedRelease => ({
  id: 1,
  draft: false,
  immutable: true,
  prerelease: false,
  tag_name: TAG,
  target_commitish: SHA,
  assets: assets(...PUBLISHED_ASSETS),
  ...overrides,
});

const failures = (results: readonly CheckResult[]) =>
  Object.fromEntries(results.filter(({ ok }) => !ok).map(({ check, reason }) => [check, reason]));

describe('checkPublishedRelease', () => {
  const cli = (overrides: Partial<PublishedRelease> = {}) =>
    checkPublishedRelease({
      release: published(overrides),
      latest: published(),
      tagCommit: SHA,
      product: 'cli',
      tag: TAG,
    });

  it('passes a public, immutable CLI release that is latest, on its commit, with the bundle marker', () => {
    const results = cli();
    expect(results.map(({ check }) => check)).toEqual([
      'published',
      'immutable',
      'flags',
      'tag',
      'bundle',
    ]);
    expect(failures(results)).toEqual({});
  });

  it('fails a release that is still a draft or is not immutable', () => {
    expect(failures(cli({ draft: true }))).toHaveProperty('published');
    expect(failures(cli({ immutable: false })).immutable).toContain('immutability may be off');
    expect(failures(cli({ immutable: undefined }))).toHaveProperty('immutable');
  });

  it('fails a CLI release that stayed a prerelease or is not the latest release', () => {
    expect(failures(cli({ prerelease: true })).flags).toContain('prerelease is true');
    const results = checkPublishedRelease({
      release: published(),
      latest: published({ tag_name: 'v5.0.0-alpha.8' }),
      tagCommit: SHA,
      product: 'cli',
      tag: TAG,
    });
    expect(failures(results).flags).toContain(
      'the latest release is v5.0.0-alpha.8, not v5.0.0-alpha.9'
    );
    const none = checkPublishedRelease({
      release: published(),
      latest: null,
      tagCommit: SHA,
      product: 'cli',
      tag: TAG,
    });
    expect(failures(none).flags).toContain('missing');
  });

  describe('for an extension', () => {
    const extension = (
      latest: PublishedRelease | null,
      overrides: Partial<PublishedRelease> = {}
    ) =>
      checkPublishedRelease({
        release: published({ tag_name: EXTENSION_TAG, prerelease: true, ...overrides }),
        latest,
        tagCommit: SHA,
        product: 'ops',
        tag: EXTENSION_TAG,
      });

    it('passes a prerelease while the latest release is still a CLI release', () => {
      expect(failures(extension(published()))).toEqual({});
    });

    it('fails an extension that is not a prerelease or became the latest release', () => {
      expect(failures(extension(published(), { prerelease: false })).flags).toContain(
        'prerelease is false'
      );
      expect(failures(extension(published({ tag_name: EXTENSION_TAG }))).flags).toContain(
        'became the latest release'
      );
    });

    it('fails when the latest release is not a CLI release or does not exist', () => {
      expect(
        failures(extension(published({ tag_name: 'tmt-office-v0.1.0-alpha.4' }))).flags
      ).toContain('install.sh would not resolve');
      expect(failures(extension(null)).flags).toContain('no latest release');
    });
  });

  it('fails a tag that is not on the release commit, or that cannot be read', () => {
    for (const tagCommit of ['b'.repeat(40), null]) {
      const results = checkPublishedRelease({
        release: published(),
        latest: published(),
        tagCommit,
        product: 'cli',
        tag: TAG,
      });
      expect(failures(results).tag, String(tagCommit)).toContain(`not at ${SHA}`);
    }
  });

  it('fails a release whose bundle marker is missing', () => {
    expect(failures(cli({ assets: assets('dist-manifest.json') })).bundle).toContain(
      'release-publication.json is missing'
    );
  });
});

describe('verifyPublication', () => {
  const ok: Outcome = { ok: true, output: '' };

  function fakeApi(overrides: Partial<PublishedApi> = {}) {
    const calls: string[] = [];
    const api: PublishedApi = {
      repository: 'tmt-ninja/tmt',
      listReleases: () => [published()],
      getRelease: (tag) => {
        calls.push(`get ${tag}`);
        return published();
      },
      latestRelease: () => published(),
      tagCommit: () => SHA,
      download: (tag, directory) => {
        calls.push(`download ${tag} ${directory}`);
        writeRecordFixture(directory);
        writeFileSync(path.join(directory, 'release-publication.json'), '{}');
        return ok;
      },
      verifyRelease: (tag) => {
        calls.push(`verify ${tag}`);
        return ok;
      },
      verifyAsset: (tag, file) => {
        calls.push(`verify-asset ${tag} ${file}`);
        return ok;
      },
      ...overrides,
    };
    return { api, calls };
  }
  const verify = (api: PublishedApi, sleeps: number[] = [], attempts = 3) =>
    verifyPublication({
      api,
      product: 'cli',
      tag: TAG,
      directory: verifyDirectory,
      attempts,
      sleep: (milliseconds) => sleeps.push(milliseconds),
    });

  it.each(['exact', 'different', 'missing', 'attestation failure'])(
    'checks tagged Digest pricing bytes and its public asset attestation: %s',
    (mode) => {
      const names = [
        'release-publication.json',
        'dist-manifest.json',
        ...RECORD_TARGETS.map((target) => `tmt-digest-${target}.tar.gz`),
        'tmt-release-record.json',
        ...(mode === 'missing' ? [] : [PRICING_ASSET]),
      ];
      const sourceSha = 'b'.repeat(40);
      const { api, calls } = fakeApi({
        getRelease: () => ({
          ...published(),
          tag_name: DIGEST_TAG,
          target_commitish: sourceSha,
          prerelease: true,
          assets: names.map((name) => ({ name })),
        }),
        tagCommit: () => sourceSha,
        readPricing: (sha) => {
          expect(sha).toBe(sourceSha);
          return PRICING_BYTES;
        },
        download: (_tag, directory) => {
          const { record } = writeRecordFixture(directory, 'digest', DIGEST_TAG);
          writeFileSync(
            path.join(directory, 'tmt-release-record.json'),
            releaseRecordBytes({ ...record, sourceSha })
          );
          writeFileSync(path.join(directory, 'release-publication.json'), '{}');
          writeFileSync(
            path.join(directory, PRICING_ASSET),
            mode === 'different' ? 'different source bytes' : PRICING_BYTES
          );
          return ok;
        },
        verifyAsset: (tag, file) => {
          calls.push(`verify-asset ${tag} ${file}`);
          return mode === 'attestation failure' && path.basename(file) === PRICING_ASSET
            ? { ok: false, output: 'pricing attestation failed' }
            : ok;
        },
      });
      const results = verifyPublication({
        api,
        product: 'digest',
        tag: DIGEST_TAG,
        directory: verifyDirectory,
        attempts: 1,
      });
      if (mode === 'exact') expect(failures(results)).toEqual({});
      else if (mode === 'attestation failure')
        expect(failures(results).assets).toContain('pricing attestation failed');
      else expect(failures(results).pricing).toMatch(/pricing/);
      if (mode !== 'missing')
        expect(calls).toContain(
          `verify-asset ${DIGEST_TAG} ${path.join(verifyDirectory, PRICING_ASSET)}`
        );
    }
  );

  it('checks the release, its attestation and every asset, without waiting when all is ready', () => {
    const { api, calls } = fakeApi();
    const sleeps: number[] = [];
    const results = verify(api, sleeps);
    expect(results.map(({ check }) => check)).toEqual([
      'published',
      'immutable',
      'flags',
      'tag',
      'bundle',
      'attestation',
      'assets',
      'record',
    ]);
    expect(failures(results)).toEqual({});
    expect(sleeps).toEqual([]);
    expect(calls).toEqual([
      `get ${TAG}`,
      `verify ${TAG}`,
      `download ${TAG} ${verifyDirectory}`,
      ...PUBLISHED_ASSETS.map((name) => `verify-asset ${TAG} ${path.join(verifyDirectory, name)}`),
    ]);
  });

  it('refuses a missing record distinctly from mismatched release identity or bytes', () => {
    const missing = fakeApi({
      getRelease: () =>
        published({ assets: assets('release-publication.json', 'dist-manifest.json') }),
    });
    expect(failures(verify(missing.api)).record).toBe(
      'release has no tmt-release-record.json; pre-record tags are expected to fail here'
    );
    const wrongId = fakeApi({ getRelease: () => published({ id: 2 }) });
    expect(failures(verify(wrongId.api)).record).toContain('releaseId mismatch');
    const mismatched = fakeApi({
      download: (_tag, directory) => {
        const { record } = writeRecordFixture(directory);
        writeFileSync(
          path.join(directory, 'tmt-release-record.json'),
          JSON.stringify({ ...record, manifest: { ...record.manifest, sha256: 'b'.repeat(64) } })
        );
        return ok;
      },
    });
    expect(failures(verify(mismatched.api)).record).toContain('asset sha256 mismatch');
  });

  it('waits and tries again while GitHub has not finished immutability or the attestation', () => {
    let reads = 0;
    let verifications = 0;
    const { api } = fakeApi({
      getRelease: () => published({ immutable: ++reads >= 3 }),
      verifyRelease: () => {
        verifications += 1;
        return verifications >= 2
          ? ok
          : { ok: false, output: `no attestations found for tag ${TAG}` };
      },
    });
    const sleeps: number[] = [];
    expect(failures(verify(api, sleeps))).toEqual({});
    expect(sleeps).toEqual([15_000, 15_000, 15_000]);
  });

  it('waits for latest to move to the release it was published as', () => {
    let reads = 0;
    const { api } = fakeApi({
      latestRelease: () => published({ tag_name: ++reads >= 2 ? TAG : 'v5.0.0-alpha.8' }),
    });
    const sleeps: number[] = [];
    expect(failures(verify(api, sleeps))).toEqual({});
    expect(sleeps).toEqual([15_000]);
  });

  it('reports a latest release that never moves, after the bounded attempts', () => {
    const { api } = fakeApi({ latestRelease: () => published({ tag_name: 'v5.0.0-alpha.8' }) });
    const sleeps: number[] = [];
    expect(failures(verify(api, sleeps)).flags).toContain('the latest release is v5.0.0-alpha.8');
    expect(sleeps).toHaveLength(2);
  });

  describe('while a higher CLI version is published over this one (#8928)', () => {
    const NEWER = 'v5.0.0-alpha.10';
    const own = published();
    const newer = published({ tag_name: NEWER });
    /** The newer release appears on the second list read; `latest` answers in order. */
    const overlap = (latest: string[]) => {
      let lists = 0;
      let reads = 0;
      return fakeApi({
        listReleases: () => (++lists >= 2 ? [newer, own] : [own]),
        latestRelease: () => published({ tag_name: latest[Math.min(reads++, latest.length - 1)] }),
      }).api;
    };

    it('waits for latest to leave the older one, then passes', () => {
      const sleeps: number[] = [];
      expect(failures(verify(overlap([TAG, NEWER]), sleeps))).toEqual({});
      expect(sleeps).toEqual([15_000]);
    });

    it('fails when the older one stays latest', () => {
      const sleeps: number[] = [];
      expect(failures(verify(overlap([TAG]), sleeps))).toEqual({
        flags: `${TAG} is still the latest release, though ${NEWER} is the highest published`,
      });
      expect(sleeps).toHaveLength(2);
    });
  });

  it('gives up after the bounded attempts and reports what gh said', () => {
    let verifications = 0;
    const { api } = fakeApi({
      verifyRelease: () => {
        verifications += 1;
        return { ok: false, output: `no attestations found for tag ${TAG}` };
      },
    });
    const sleeps: number[] = [];
    const results = verify(api, sleeps);
    expect(verifications).toBe(3);
    expect(sleeps).toHaveLength(2);
    expect(failures(results).attestation).toBe(
      `gh release verify failed: no attestations found for tag ${TAG}`
    );
  });

  it('waits for the exact release and repository reported by gh for both checks', () => {
    const repository = 'example/repo.name';
    const seen = new Set<string>();
    const gh = ghPublishApi({
      repository,
      spawn: (_, args) => {
        expect(args.slice(-2)).toEqual(['--repo', repository]);
        const check = args[1]!;
        if (seen.has(check)) return { status: 0, stdout: '', stderr: '' };
        seen.add(check);
        return {
          status: 1,
          stdout: '',
          stderr: `no attestations found for release ${TAG} in ${repository}\n`,
        };
      },
    });
    const { api } = fakeApi({
      repository: gh.repository,
      verifyRelease: gh.verifyRelease,
      verifyAsset: gh.verifyAsset,
    });
    const sleeps: number[] = [];
    expect(failures(verify(api, sleeps))).toEqual({});
    expect([...seen]).toEqual(['verify', 'verify-asset']);
    expect(sleeps).toEqual([15_000, 15_000]);
  });

  it('retries the exact missing asset lookup and logs both admitted delays without changing results', () => {
    let reads = 0;
    let time = 0;
    const lines: string[] = [];
    const missing = `no attestations found for tag ${TAG} (sha1:${SHA})`;
    const { api, calls } = fakeApi({
      verifyAsset: (_tag, file) => {
        calls.push(`verify-asset ${TAG} ${file}`);
        return path.basename(file) === 'tmt-cli-aarch64-apple-darwin.tar.gz' && ++reads < 3
          ? { ok: false, output: missing }
          : ok;
      },
    });
    const waits: number[] = [];
    const writer = vi.spyOn(process.stderr, 'write').mockImplementation((line) => {
      lines.push(String(line));
      return true;
    });
    try {
      const results = verifyPublication({
        api,
        product: 'cli',
        tag: TAG,
        directory: verifyDirectory,
        attempts: 3,
        sleep: (ms) => {
          waits.push(ms);
          time += ms;
        },
        clock: () => time,
      });
      expect(failures(results)).toEqual({});
      expect(results.find(({ check }) => check === 'assets')).toEqual({
        check: 'assets',
        ok: true,
        reason: 'gh release verify-asset passed for 7 assets',
      });
      expect(reads).toBe(3);
      expect(waits).toEqual([15_000, 15_000]);
      expect(lines).toEqual(
        [1, 2].map(
          (attempt) =>
            `Asset tmt-cli-aarch64-apple-darwin.tar.gz attestation attempt ${attempt}/3 failed: ${missing}\nRetrying in 15000 ms.\n`
        )
      );
      expect(calls.filter((call) => call.startsWith('verify-asset'))).toEqual([
        `verify-asset ${TAG} ${verifyDirectory}/release-publication.json`,
        `verify-asset ${TAG} ${verifyDirectory}/dist-manifest.json`,
        ...Array.from(
          { length: 3 },
          () => `verify-asset ${TAG} ${verifyDirectory}/tmt-cli-aarch64-apple-darwin.tar.gz`
        ),
        ...PUBLISHED_ASSETS.slice(3).map(
          (name) => `verify-asset ${TAG} ${path.join(verifyDirectory, name)}`
        ),
      ]);
    } finally {
      writer.mockRestore();
    }
  });

  it('shares seven waits across release and asset lookups and retains the last missing output', () => {
    let releaseReads = 0;
    let assetReads = 0;
    let time = 0;
    const last: Outcome = {
      ok: false,
      output: `no attestations found for tag ${TAG} (sha1:${'b'.repeat(40)})`,
    };
    const original = { ...last };
    const { api, calls } = fakeApi({
      verifyRelease: () =>
        ++releaseReads < 5 ? { ok: false, output: `no attestations found for tag ${TAG}` } : ok,
      verifyAsset: (_tag, file) => {
        calls.push(`verify-asset ${TAG} ${file}`);
        if (path.basename(file) !== 'release-publication.json') return ok;
        assetReads += 1;
        return last;
      },
    });
    const waits: number[] = [];
    const writer = vi.spyOn(process.stderr, 'write').mockImplementation(() => true);
    try {
      const results = verifyPublication({
        api,
        product: 'cli',
        tag: TAG,
        directory: verifyDirectory,
        sleep: (ms) => {
          waits.push(ms);
          time += ms;
        },
        clock: () => time,
      });
      expect(releaseReads).toBe(5);
      expect(assetReads).toBe(4);
      expect(waits).toEqual(Array(7).fill(15_000));
      expect(time).toBe(105_000);
      expect(failures(results)).toEqual({
        assets: `gh release verify-asset failed for release-publication.json: ${last.output}`,
      });
      expect(last).toEqual(original);
      expect(calls.filter((call) => call.startsWith('verify-asset')).at(-1)).toBe(
        `verify-asset ${TAG} ${verifyDirectory}/tmt-release-record.json.sig`
      );
    } finally {
      writer.mockRestore();
    }
  });

  it('stops retries after a slow lookup when the next whole lookup cannot fit the wall cap', () => {
    let reads = 0;
    let time = 0;
    const waits: number[] = [];
    const lines: string[] = [];
    const first: Outcome = { ok: false, output: `no attestations found for tag ${TAG}` };
    const last: Outcome = {
      ok: false,
      output: `no attestations found for tag ${TAG} (sha1:${SHA})`,
    };
    const { api } = fakeApi({
      verifyRelease: () => {
        reads += 1;
        if (reads === 1) return first;
        time += 100_000;
        return last;
      },
    });
    const writer = vi.spyOn(process.stderr, 'write').mockImplementation((line) => {
      lines.push(String(line));
      return true;
    });
    try {
      const results = verifyPublication({
        api,
        product: 'cli',
        tag: TAG,
        directory: verifyDirectory,
        sleep: (ms) => {
          waits.push(ms);
          time += ms;
        },
        clock: () => time,
      });
      expect(reads).toBe(3);
      expect(time).toBe(230_000);
      expect(waits).toEqual([15_000, 15_000]);
      expect(lines).toEqual([
        `Release ${TAG} attestation attempt 1/8 failed: ${first.output}\nRetrying in 15000 ms.\n`,
        `Release ${TAG} attestation attempt 2/8 failed: ${last.output}\nRetrying in 15000 ms.\n`,
      ]);
      expect(failures(results)).toEqual({
        attestation: `gh release verify failed: ${last.output}`,
      });
      expect(last).toEqual({
        ok: false,
        output: `no attestations found for tag ${TAG} (sha1:${SHA})`,
      });
    } finally {
      writer.mockRestore();
    }
  });

  it('admits all seven retries when each wait and fast lookup advance the clock', () => {
    let time = 0;
    let reads = 0;
    const waits: number[] = [];
    const { api } = fakeApi({
      verifyRelease: () => {
        reads += 1;
        time += 1;
        return { ok: false, output: `no attestations found for tag ${TAG}` };
      },
    });
    const writer = vi.spyOn(process.stderr, 'write').mockImplementation(() => true);
    try {
      const results = verifyPublication({
        api,
        product: 'cli',
        tag: TAG,
        directory: verifyDirectory,
        sleep: (ms) => {
          time += ms;
          waits.push(ms);
        },
        clock: () => time,
      });
      expect(reads).toBe(8);
      expect(waits).toEqual(Array(7).fill(15_000));
      expect(time).toBe(105_008);
      expect(failures(results).attestation).toBe(
        `gh release verify failed: no attestations found for tag ${TAG}`
      );
    } finally {
      writer.mockRestore();
    }
  });

  it.each([
    'digest mismatch',
    'does not contain subject',
    'invalid signature',
    'HTTP 503',
    'no attestation yet',
    `no attestations found for release ${TAG} in other/tmt`,
    `no attestations found for release ${TAG} in tmt-ninja/tmt-extra`,
    `no attestations found for release ${TAG}0 in tmt-ninja/tmt`,
    `prefix no attestations found for release ${TAG} in tmt-ninja/tmt`,
    `no attestations found for release ${TAG} in tmt-ninja/tmt\ndigest mismatch`,
    'no attestations found for tag v5.0.0-alpha.8',
    `no attestations found for tag ${TAG} extra`,
    `prefix no attestations found for tag ${TAG}`,
    `no attestations found for tag ${TAG}\ndigest mismatch`,
    `no attestations found for tag ${TAG} (sha1:bad)`,
  ])('does not retry release or asset verification error %s', (output) => {
    const releaseRead = vi.fn(() => ({ ok: false, output }));
    const assetRead = vi.fn(() => ({ ok: false, output }));
    const { api } = fakeApi({ verifyRelease: releaseRead, verifyAsset: assetRead });
    const sleep = vi.fn();
    const writer = vi.spyOn(process.stderr, 'write').mockImplementation(() => true);
    try {
      const results = verifyPublication({
        api,
        product: 'cli',
        tag: TAG,
        directory: verifyDirectory,
        sleep,
        clock: () => 0,
      });
      expect(releaseRead).toHaveBeenCalledTimes(1);
      expect(assetRead).toHaveBeenCalledTimes(7);
      expect(sleep).not.toHaveBeenCalled();
      expect(writer).not.toHaveBeenCalled();
      expect(failures(results).attestation).toBe(`gh release verify failed: ${output}`);
      expect(failures(results).assets).toBe(
        `gh release verify-asset failed for ${PUBLISHED_ASSETS.map((name) => `${name}: ${output}`).join('; ')}`
      );
    } finally {
      writer.mockRestore();
    }
  });

  it('rethrows an original lookup error without retrying or sleeping', () => {
    const error = new Error('lookup timed out');
    const read = vi.fn(() => {
      throw error;
    });
    const { api } = fakeApi({ verifyRelease: read });
    const sleep = vi.fn();
    let caught: unknown;
    try {
      verifyPublication({ api, product: 'cli', tag: TAG, directory: verifyDirectory, sleep });
    } catch (failure) {
      caught = failure;
    }
    expect(caught).toBe(error);
    expect(read).toHaveBeenCalledTimes(1);
    expect(sleep).not.toHaveBeenCalled();
  });

  it('tries each asset once, names the ones that do not verify and still checks the others', () => {
    const { api, calls } = fakeApi({
      verifyAsset: (_tag, file) =>
        path.basename(file) === 'dist-manifest.json'
          ? { ok: false, output: 'does not contain subject' }
          : ok,
    });
    const results = verify(api, [], 1);
    expect(failures(results).assets).toContain('dist-manifest.json: does not contain subject');
    expect(failures(results).assets).not.toContain('tmt-cli-aarch64-apple-darwin.tar.gz');
    expect(calls.filter((call) => call.startsWith('get'))).toHaveLength(1);
  });

  it('fails the assets when they cannot be downloaded, and verifies none', () => {
    const { api, calls } = fakeApi({ download: () => ({ ok: false, output: 'HTTP 502' }) });
    const results = verify(api, [], 1);
    expect(failures(results).assets).toContain('could not be downloaded: HTTP 502');
    expect(calls.some((call) => call.startsWith('verify-asset'))).toBe(false);
  });

  it('reports a release that is not public as the one failure, after the bounded attempts', () => {
    const sleeps: number[] = [];
    const { api } = fakeApi({ getRelease: () => null });
    const results = verify(api, sleeps);
    expect(results).toEqual([
      { check: 'published', ok: false, reason: `there is no published release ${TAG}` },
    ]);
    expect(sleeps).toHaveLength(2);
  });
});

describe('the failure issue', () => {
  const results: CheckResult[] = [
    { check: 'published', ok: true, reason: '' },
    { check: 'immutable', ok: false, reason: 'v5.0.0-alpha.9 is not immutable' },
    { check: 'assets', ok: false, reason: 'gh release verify-asset failed for x: no subject' },
  ];

  it('names the release, only the failed checks and the run, and says nothing was rolled back', () => {
    const { title, body } = renderFailureIssue({
      tag: TAG,
      results,
      runUrl: 'https://github.com/wkh237/tmt/actions/runs/1',
    });
    expect(title).toBe('Release v5.0.0-alpha.9 failed its post-publication checks');
    expect(body).toContain('- `immutable`: v5.0.0-alpha.9 is not immutable');
    expect(body).toContain('- `assets`: gh release verify-asset failed for x: no subject');
    expect(body).not.toContain('`published`');
    expect(body).toContain('Run: https://github.com/wkh237/tmt/actions/runs/1');
    expect(body).toContain('Nothing was rolled back');
    expect(renderFailureIssue({ tag: TAG, results }).body).not.toContain('Run:');
  });

  it('reports rate limits as failed post-publication checks', () => {
    const limited = {
      check: 'tmt upgrade',
      ok: false,
      reason: 'wait bound exceeded',
      infrastructure: 'github-api-rate-limit' as const,
    };
    const infrastructure = renderFailureIssue({ tag: TAG, results: [limited] });
    expect(infrastructure.title).toBe(`Release ${TAG} failed its post-publication checks`);
    expect(infrastructure.body).toContain('these checks of the published release failed');
    expect(infrastructure.body).not.toContain('unauthenticated');
    expect(renderFailureIssue({ tag: TAG, results: [limited, ...results] }).title).toBe(
      `Release ${TAG} failed its post-publication checks`
    );
  });

  it('requires every host artifact and ignores retired infrastructure metadata', () => {
    const root = mkdtempSync(path.join(tmpdir(), 'smoke-reports-'));
    const save = (target: string, failed: object[]) => {
      const dir = path.join(root, `smoke-failures-${target}`);
      mkdirSync(dir, { recursive: true });
      writeFileSync(path.join(dir, 'smoke-result.json'), JSON.stringify({ failed }));
    };
    try {
      save('one', [
        {
          check: 'tmt upgrade',
          reason: 'wait bound exceeded',
          infrastructure: 'github-api-rate-limit',
        },
      ]);
      const render = () =>
        renderFailureIssue({ tag: TAG, results: readSmokeFailures(root, { expectedResults: 3 }) });
      expect(render().title).toContain('failed its post-publication checks');
      save('two', []);
      expect(render().body).toContain('expected 3 host results, found 2');
      save('three', []);
      const complete = render();
      expect(complete.body).toContain('tmt upgrade (one)');
      expect(complete.body).toContain('wait bound exceeded');
      expect(complete.body).not.toContain('public install evidence');
      expect(render().title).toContain('failed its post-publication checks');
      save('two', [{ check: 'install', reason: 'archive corrupt' }]);
      expect(render().title).toContain('failed its post-publication checks');
      save('two', [{ check: 'install', reason: 'bad', infrastructure: 'unknown' }]);
      expect(render().title).toContain('failed its post-publication checks');
      writeFileSync(path.join(root, 'smoke-failures-two', 'smoke-result.json'), 'invalid');
      expect(render().title).toContain('failed its post-publication checks');
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });

  it('opens one issue per release, and comments when it is already open', () => {
    const calls: string[] = [];
    const api = (open: number | null) => ({
      openIssue: (title: string) => {
        calls.push(`search ${title}`);
        return open;
      },
      createIssue: (title: string) => {
        calls.push(`create ${title}`);
        return 77;
      },
      commentIssue: (number: number) => {
        calls.push(`comment ${number}`);
      },
    });
    expect(reportFailure({ api: api(null), tag: TAG, results })).toEqual({
      issue: 77,
      created: true,
    });
    expect(reportFailure({ api: api(12), tag: TAG, results })).toEqual({
      issue: 12,
      created: false,
    });
    const title = 'Release v5.0.0-alpha.9 failed its post-publication checks';
    expect(calls).toEqual([`search ${title}`, `create ${title}`, `search ${title}`, 'comment 12']);
  });

  it('renders the checks of the run summary', () => {
    const text = renderVerifySummary({ tag: TAG, results });
    expect(text).toContain('### Published release `v5.0.0-alpha.9`');
    expect(text).toContain('- passed `published`');
    expect(text).toContain('- FAILED `immutable`: v5.0.0-alpha.9 is not immutable');
  });
});

describe('verified index and historical backfill', () => {
  let signer: IndexSigner;
  beforeEach(() => {
    ({ signer } = throwawaySigner());
  });
  /** The record fixture plus the `.sig` asset the signing step attached before publication. */
  const writeSignedRecord = (directory: string, sign = signer) =>
    writeRecordFixture(directory, 'cli', TAG, false, sign);
  function readApi(overrides: Partial<PublishedApi> = {}): PublishedApi {
    return {
      repository: 'tmt-ninja/tmt',
      listReleases: () => [published()],
      getRelease: () => published(),
      latestRelease: () => published(),
      tagCommit: () => SHA,
      download: (_tag, directory) => {
        writeSignedRecord(directory);
        return { ok: true, output: '' };
      },
      verifyRelease: () => ({ ok: true, output: '' }),
      verifyAsset: () => ({ ok: true, output: '' }),
      ...overrides,
    };
  }
  function indexApi() {
    const documents = new Map<string, Buffer>();
    let pending: { path: string; bytes: Buffer }[] = [];
    const createCommit = vi.fn((_tip, entries) => {
      pending = entries;
      return 'b'.repeat(40);
    });
    const api: IndexApi = {
      readTip: () => ({ sha: 'c'.repeat(40), tree: 'd'.repeat(40) }),
      readFile: (_sha, file) => documents.get(file) ?? null,
      createCommit,
      advance: () => {
        for (const entry of pending) documents.set(entry.path, entry.bytes);
        return 'updated';
      },
    };
    return { api, createCommit, documents };
  }

  it('rechecks the actual verify directory and is idempotent when only the published job reruns', () => {
    writeSignedRecord(verifyDirectory);
    const index = indexApi();
    const api = readApi();
    const input = {
      api,
      indexApi: index.api,
      product: 'cli',
      tag: TAG,
      directory: verifyDirectory,
      signer,
    };
    expect(writeVerifiedReleaseIndex(input).changed).toBe(true);
    expect(writeVerifiedReleaseIndex(input).changed).toBe(false);
    expect(index.createCommit).toHaveBeenCalledTimes(1);
    expect([...index.documents.keys()]).toEqual([
      'channels/cli/alpha.json',
      'channels/cli/alpha.json.sig',
    ]);
    writeFileSync(path.join(verifyDirectory, 'tmt-cli-aarch64-apple-darwin.tar.gz'), 'changed');
    expect(() => writeVerifiedReleaseIndex(input)).toThrow();
    expect(index.createCommit).toHaveBeenCalledTimes(1);
  });

  it.each([
    { getRelease: () => published({ id: 2 }) },
    { getRelease: () => published({ immutable: false }) },
    { getRelease: () => published({ draft: true }) },
    { tagCommit: () => 'f'.repeat(40) },
  ])('refuses changed release identity before pointer effects', (overrides) => {
    writeSignedRecord(verifyDirectory);
    const index = indexApi();
    expect(() =>
      writeVerifiedReleaseIndex({
        api: readApi(overrides),
        indexApi: index.api,
        product: 'cli',
        tag: TAG,
        directory: verifyDirectory,
        signer,
      })
    ).toThrow();
    expect(index.createCommit).not.toHaveBeenCalled();
  });

  it('refuses a missing, foreign or tampered record signature before pointer effects', () => {
    const write = (directory: string) => writeSignedRecord(directory, throwawaySigner().signer);
    for (const prepare of [
      (directory: string) => {
        writeSignedRecord(directory);
        rmSync(path.join(directory, 'tmt-release-record.json.sig'));
      },
      write,
      (directory: string) => {
        writeSignedRecord(directory);
        const file = path.join(directory, 'tmt-release-record.json.sig');
        const sidecar = JSON.parse(readFileSync(file, 'utf8'));
        // Flip one bit of the decoded signature, so the bytes always change (#8056).
        const signature = Buffer.from(sidecar.signature, 'base64url');
        signature[0] ^= 1;
        const tampered = signature.toString('base64url');
        expect(tampered).not.toBe(sidecar.signature);
        sidecar.signature = tampered;
        writeFileSync(file, JSON.stringify(sidecar));
      },
    ]) {
      prepare(verifyDirectory);
      const index = indexApi();
      expect(() =>
        writeVerifiedReleaseIndex({
          api: readApi(),
          indexApi: index.api,
          product: 'cli',
          tag: TAG,
          directory: verifyDirectory,
          signer,
        })
      ).toThrow();
      expect(index.createCommit).not.toHaveBeenCalled();
    }
    writeSignedRecord(verifyDirectory);
    expect(() =>
      writeVerifiedReleaseIndex({
        api: readApi(),
        indexApi: indexApi().api,
        product: 'cli',
        tag: TAG,
        directory: verifyDirectory,
      } as unknown as Parameters<typeof writeVerifiedReleaseIndex>[0])
    ).toThrow('nothing is written unsigned');
  });

  it('selects newest alpha independently from stable, and requires reviewed ID/source at execution', () => {
    const api = readApi({
      listReleases: () => [
        published({ tag_name: 'v5.0.0-alpha.8' }),
        published({ tag_name: TAG }),
        published({ tag_name: 'v5.0.0' }),
        published({ tag_name: 'v5.0.0-alpha.10', draft: true }),
      ],
      getRelease: (tag) => published({ tag_name: tag }),
    });
    expect(backfillInventory({ api, product: 'cli', channel: 'alpha' })).toEqual({
      product: 'cli',
      channel: 'alpha',
      tag: TAG,
      releaseId: 1,
      sourceSha: SHA,
    });
    expect(backfillInventory({ api, product: 'cli', channel: 'stable' }).tag).toBe('v5.0.0');
    const index = indexApi();
    expect(() =>
      backfillReleaseIndex({
        api,
        signer,
        indexApi: index.api,
        product: 'cli',
        channel: 'alpha',
        tag: TAG,
        releaseId: 2,
        sourceSha: SHA,
        directory: verifyDirectory,
      })
    ).toThrow('inventory changed');
    expect(index.createCommit).not.toHaveBeenCalled();
  });

  it('historical bootstrap uses every old gate without bypassing the normal mandatory-record verifier', () => {
    const legacyArchive = 'tmt-cli-x86_64-apple-darwin.tar.gz';
    const names = [
      ...PUBLISHED_ASSETS.filter((name) => name !== 'tmt-release-record.json'),
      legacyArchive,
    ];
    const verified: string[] = [];
    const api = readApi({
      getRelease: () => published({ assets: assets(...names) }),
      download: (_tag, directory) => {
        writeRecordFixture(directory, 'cli', TAG, true);
        return { ok: true, output: '' };
      },
      verifyAsset: (_tag, file) => {
        verified.push(path.basename(file));
        return { ok: true, output: '' };
      },
    });
    const index = indexApi();
    expect(
      backfillReleaseIndex({
        api,
        signer,
        indexApi: index.api,
        product: 'cli',
        channel: 'alpha',
        tag: TAG,
        releaseId: 1,
        sourceSha: SHA,
        directory: verifyDirectory,
        attempts: 1,
      }).changed
    ).toBe(true);
    expect(verified).toEqual(names);
    expect([...index.documents.keys()]).toEqual([
      'channels/cli/alpha.json',
      'channels/cli/alpha.json.sig',
      `records/${TAG}.json`,
      `records/${TAG}.json.sig`,
    ]);
    expect(
      JSON.parse(index.documents.get(`records/${TAG}.json`)!.toString()).archives
    ).toMatchObject({
      'x86_64-apple-darwin': { name: legacyArchive },
    });
    expect(
      verifyPublication({
        api,
        product: 'cli',
        tag: TAG,
        directory: verifyDirectory,
        attempts: 1,
      }).find((r) => r.check === 'record')
    ).toMatchObject({ ok: false, reason: expect.stringContaining('pre-record tags') });
  });

  it.each([
    { getRelease: () => published({ immutable: false }) },
    { getRelease: () => published({ prerelease: true }) },
    { getRelease: () => published({ target_commitish: 'f'.repeat(40) }) },
    { getRelease: () => published({ assets: assets('dist-manifest.json') }) },
    { verifyRelease: () => ({ ok: false, output: 'bad release attestation' }) },
    { verifyAsset: () => ({ ok: false, output: 'bad asset attestation' }) },
    { download: () => ({ ok: false, output: 'download failed' }) },
    {
      download: (_tag: string, directory: string) => {
        writeRecordFixture(directory);
        writeFileSync(path.join(directory, 'tmt-cli-aarch64-apple-darwin.tar.gz'), 'bad');
        return { ok: true, output: '' };
      },
    },
  ])('historical gate refusal leaves the index untouched', (overrides) => {
    const index = indexApi();
    expect(() =>
      backfillReleaseIndex({
        api: readApi(overrides),
        signer,
        indexApi: index.api,
        product: 'cli',
        channel: 'alpha',
        tag: TAG,
        releaseId: 1,
        sourceSha: SHA,
        directory: verifyDirectory,
        attempts: 1,
      })
    ).toThrow();
    expect(index.createCommit).not.toHaveBeenCalled();
  });

  it('binds the historical gate to the reviewed real release ID, not just its tag', () => {
    let reads = 0;
    const api = readApi({ getRelease: () => published({ id: ++reads === 2 ? 2 : 1 }) });
    const index = indexApi();
    expect(() =>
      backfillReleaseIndex({
        api,
        signer,
        indexApi: index.api,
        product: 'cli',
        channel: 'alpha',
        tag: TAG,
        releaseId: 1,
        sourceSha: SHA,
        directory: verifyDirectory,
        attempts: 1,
      })
    ).toThrow('Verified backfill release identity changed');
    expect(index.createCommit).not.toHaveBeenCalled();
  });

  it('refuses a newest-release inventory change after verification before writing', () => {
    let inventories = 0;
    const api = readApi({
      listReleases: () =>
        ++inventories > 3 ? [published({ tag_name: 'v5.0.0-alpha.10' })] : [published()],
      getRelease: (tag) => published({ tag_name: tag }),
    });
    const index = indexApi();
    expect(() =>
      backfillReleaseIndex({
        api,
        signer,
        indexApi: index.api,
        product: 'cli',
        channel: 'alpha',
        tag: TAG,
        releaseId: 1,
        sourceSha: SHA,
        directory: verifyDirectory,
        attempts: 1,
      })
    ).toThrow('inventory changed');
    expect(index.createCommit).not.toHaveBeenCalled();
  });
});
