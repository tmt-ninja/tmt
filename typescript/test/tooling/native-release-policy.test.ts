import { readFileSync } from 'node:fs';
import { spawnSync } from 'node:child_process';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { describe, expect, it } from 'vite-plus/test';

const repositoryRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
const {
  checkLatestTag,
  productOfTag,
  productOfComponent,
  publishFlags,
  releaseFlags,
  releasePolicy,
  isProductReleased,
  isProductRetired,
  archivePrefix,
  upgradeSupportFloor,
  DIGEST_PRICING,
} = (await import(
  pathToFileURL(path.join(repositoryRoot, 'scripts', 'native-release-policy.mjs')).href
)) as {
  checkLatestTag: (tag: string) => boolean;
  productOfComponent: (name: string) => string;
  productOfTag: (tag: string) => string | undefined;
  publishFlags: (product: string) => string[];
  releaseFlags: (product: string) => string[];
  releasePolicy: (product: string) => {
    latest: boolean;
    prerelease: boolean;
  };
  isProductReleased: (
    map: { components: { name: string; release?: boolean }[] },
    product: string
  ) => boolean;
  isProductRetired: (product: string) => boolean;
  archivePrefix: (product: string) => string;
  upgradeSupportFloor: (product: string) => string | null;
  DIGEST_PRICING: { source: string; asset: string; limit: number };
};

describe('native release publication policy', () => {
  it('pins the Core-owned Digest pricing source and release asset without changing marker flags', () => {
    expect(DIGEST_PRICING).toEqual({
      source: 'extensions/tmt-digest/pricing/pricing-v2.json',
      asset: 'tmt-digest-pricing-v2.json',
      limit: 65536,
    });
    expect(releasePolicy('digest')).toEqual({
      product: 'digest',
      tagPrefix: 'tmt-digest-v',
      prerelease: true,
      latest: false,
    });
  });
  it('keeps the old release identity readable and pins the Pages registration on main', () => {
    const map = JSON.parse(
      readFileSync(path.join(repositoryRoot, '../.github/components.json'), 'utf8')
    );
    const current = map.components['tmt-page'];
    expect(current).toMatchObject({
      package: 'tmt-page',
      release: true,
      predecessor: 'colab',
      requiresCliSha: 'e364e54fd1a18197573aaf04a8aa8ac653a0968a',
      skills: true,
    });
    expect(current.requiresCliSha).toMatch(/^[0-9a-f]{40}$/);
    expect(current.requiresCliSha).not.toBe('0'.repeat(40));
    expect(current.requiresCliSha).not.toBe('5e430bc8b5598066619fe556e8dfee2db9226691');
    expect(current).not.toHaveProperty('initialVersion');
    expect(current).not.toHaveProperty('bootstrapSha');
    expect(map.components).not.toHaveProperty('tmt-colab');
    expect(isProductRetired('colab')).toBe(true);
    expect(isProductRetired('page')).toBe(false);
    expect(archivePrefix('colab')).toBe('tmt-colab');
    expect(archivePrefix('page')).toBe('tmt-page');
    expect(productOfTag('tmt-colab-v0.1.0-alpha.809')).toBe('colab');
  });

  it('pins the CLI Ops needs (the board API, #7821) while retaining Squad history', () => {
    const map = JSON.parse(
      readFileSync(path.join(repositoryRoot, '../.github/components.json'), 'utf8')
    );
    expect(map.components.ops).toMatchObject({
      package: 'tmt-ops',
      predecessor: 'squad',
      requiresCliSha: '91cf0ed5795f5a23ef75621e2c59f63f906571ca',
    });
    for (const key of ['release', 'bootstrapSha', 'initialVersion'])
      expect(map.components.ops).not.toHaveProperty(key);
    expect(map.components).not.toHaveProperty('squad');
    expect(isProductRetired('squad')).toBe(true);
    expect(isProductRetired('ops')).toBe(false);
    expect(archivePrefix('squad')).toBe('tmt-squad');
    expect(archivePrefix('ops')).toBe('tmt-ops');
  });

  it('resolves prefixed components without permitting missing or ambiguous activation evidence', () => {
    expect(isProductReleased({ components: [{ name: 'tmt-page', release: false }] }, 'page')).toBe(
      false
    );
    expect(isProductReleased({ components: [{ name: 'page', release: true }] }, 'page')).toBe(true);
    expect(() => isProductReleased({ components: [] }, 'page')).toThrow('Ambiguous or missing');
    expect(() =>
      isProductReleased(
        {
          components: [
            { name: 'page', release: true },
            { name: 'tmt-page', release: false },
          ],
        },
        'page'
      )
    ).toThrow('Ambiguous or missing');
  });
  it.each(['cli', 'ops', 'squad', 'driver-herdr', 'remote', 'page', 'digest'])(
    'gates %s through the component release policy',
    (product) => {
      const result = spawnSync(
        process.execPath,
        [
          path.join(repositoryRoot, 'scripts', 'native-release-policy.mjs'),
          'require-released',
          product,
        ],
        { cwd: os.tmpdir(), encoding: 'utf8', timeout: 10_000, maxBuffer: 64 * 1024 }
      );
      expect(result.error).toBeUndefined();
      expect(result.status).toBe(['office', 'squad'].includes(product) ? 1 : 0);
      expect(result.stdout).toBe('');
      expect(result.stderr).toBe(
        ['office', 'squad'].includes(product)
          ? `${product} is not released (release: false in .github/components.json).\n`
          : ''
      );
    }
  );

  it('declares a single CLI upgrade support floor while extensions retain last-published proof', () => {
    expect(upgradeSupportFloor('cli')).toBe('v5.0.0-alpha.150');
    expect(releasePolicy('cli')).toEqual({
      product: 'cli',
      tagPrefix: 'v',
      prerelease: false,
      latest: true,
    });
    for (const product of ['ops', 'squad', 'driver-herdr', 'remote', 'page', 'digest'])
      expect(upgradeSupportFloor(product)).toBeNull();
    expect(() => upgradeSupportFloor('unknown')).toThrow('Unknown native product');
  });

  it('maps ownership names to workflow products without accepting arbitrary prefixes', () => {
    expect(productOfComponent('tmt-remote')).toBe('remote');
    expect(productOfComponent('tmt-page')).toBe('page');
    expect(productOfComponent('driver-herdr')).toBe('driver-herdr');
    expect(() => productOfComponent('colab-client')).toThrow('No native publication policy');
    expect(productOfTag('tmt-remote-v0.1.0-alpha.1')).toBe('remote');
  });
  it('makes only the CLI the latest release', () => {
    expect(releaseFlags('cli')).toEqual(['--latest=true']);
    for (const extension of ['ops', 'squad', 'driver-herdr', 'remote', 'page', 'digest']) {
      expect(releasePolicy(extension).latest).toBe(false);
      expect(releaseFlags(extension)).toContain('--latest=false');
    }
    expect(() => releasePolicy('unknown')).toThrow();
  });

  it('publishes the prerelease flags the native updater accepts', () => {
    // Pinned on both sides: tmt upgrade accepts these through
    // Product::accepts_prerelease_flag (tmt-core), and
    // rust/crates/tmt-adapters/src/native_install/release_tests.rs pins the
    // same table. Change them together; neither side reads the other.
    expect(
      Object.fromEntries(
        ['cli', 'ops', 'squad', 'driver-herdr', 'remote', 'page', 'digest'].map((product) => [
          product,
          releasePolicy(product).prerelease,
        ])
      )
    ).toEqual({
      cli: false,
      ops: true,
      squad: true,
      'driver-herdr': true,
      remote: true,
      page: true,
      digest: true,
    });
    expect(releaseFlags('cli')).not.toContain('--prerelease');
    for (const extension of ['ops', 'squad', 'driver-herdr', 'remote', 'page', 'digest']) {
      expect(releaseFlags(extension)).toContain('--prerelease');
    }
  });

  it('publishes a draft with every flag explicit, since each draft starts with component publication policy', () => {
    expect(publishFlags('cli')).toEqual(['--draft=false', '--prerelease=false', '--latest=true']);
    for (const extension of ['ops', 'squad', 'driver-herdr', 'remote', 'page', 'digest']) {
      expect(publishFlags(extension)).toEqual([
        '--draft=false',
        '--prerelease=true',
        '--latest=false',
      ]);
    }
    expect(() => publishFlags('unknown')).toThrow();
  });

  it('accepts only a CLI tag as the published latest release', () => {
    expect(checkLatestTag('v5.0.0-alpha.7')).toBe(true);
    for (const tag of [
      'tmt-office-v0.1.0-alpha.4',
      'tmt-ops-v0.1.0-alpha.2',
      'tmt-squad-v0.1.0-alpha.2',
      'tmt-driver-herdr-v99.0.0-alpha.1',
      'tmt-remote-v0.1.0-alpha.1',
      'tmt-page-v0.1.0-alpha.1',
      'tmt-digest-v0.1.0-alpha.1',
      'install',
      'vnext',
    ]) {
      expect(() => checkLatestTag(tag)).toThrow(/not a CLI release/);
    }
  });

  it('names the product a release tag belongs to, and only for tags the policy publishes', () => {
    expect(productOfTag('v5.0.0-alpha.9')).toBe('cli');
    expect(productOfTag('tmt-office-v0.1.0-alpha.4')).toBeUndefined();
    expect(productOfTag('tmt-ops-v0.1.0-alpha.2')).toBe('ops');
    expect(productOfTag('tmt-squad-v0.1.0-alpha.2')).toBe('squad');
    expect(productOfTag('tmt-driver-herdr-v0.1.0-alpha.1')).toBe('driver-herdr');
    expect(productOfTag('tmt-page-v0.1.0-alpha.1')).toBe('page');
    expect(productOfTag('tmt-digest-v0.1.0-alpha.1')).toBe('digest');
    for (const tag of [
      'install',
      'vnext',
      'tmt-office-vnext',
      'tmt-relay-v1.0.0',
      'v',
      '5.0.0',
      '',
    ]) {
      expect(productOfTag(tag), tag).toBeUndefined();
    }
  });
});
