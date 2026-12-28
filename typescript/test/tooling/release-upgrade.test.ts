import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { writeExecutable } from '../support/executable-fixture.mjs';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterAll, beforeAll, describe, expect, it, vi } from 'vite-plus/test';
import type { DraftAsset, DraftRelease } from '../../scripts/release-draft-assets.mjs';
import { checkReleaseParity } from '../../scripts/release-parity.mjs';
import {
  PROOF_FILES,
  ACCEPTANCE_TEST,
  acceptanceApplicability,
  archiveTargets,
  assessUpgrade,
  combineFailures,
  failureCause,
  fetchUpgrade,
  ghAssetDownloader,
  ghCliAncestry,
  localCandidate,
  proveStaged,
  proveArchiveAcceptance,
  releaseCommit,
  selectAssets,
  selectPrevious,
  selectSupportFloor,
  stageRecord,
  stageRelease,
} from '../../scripts/release-upgrade.mjs';
import {
  compareVersions,
  publishedReleases,
  versionOfTag,
} from '../../scripts/release-versions.mjs';

const { extensionUpgradeOptions } = (await import(
  new URL('../../scripts/verify-native-extension-upgrade.mjs', import.meta.url).href
)) as {
  extensionUpgradeOptions: (args: string[]) => Record<string, string | boolean>;
};

describe('extension verifier options', () => {
  const base = [
    'product',
    'archive',
    'manifest',
    'previous-archive',
    'previous-manifest',
    'driver-archive',
    'driver-manifest',
    'target',
  ].flatMap((name) => [`--${name}`, name === 'product' ? 'ops' : name]);
  it.each(['ops', 'remote', 'page', 'digest'])('keeps same-product %s options', (product) => {
    const args = [...base];
    args[1] = product;
    expect(extensionUpgradeOptions(args)).toEqual({
      product,
      archive: 'archive',
      manifest: 'manifest',
      'previous-archive': 'previous-archive',
      'previous-manifest': 'previous-manifest',
      'driver-archive': 'driver-archive',
      'driver-manifest': 'driver-manifest',
      target: 'target',
    });
  });
  it('refuses the Pages store proof for another extension', () => {
    expect(() => extensionUpgradeOptions([...base, '--page-store'])).toThrow(
      '--page-store requires Pages'
    );
  });
  it('requires all first Pages proof inputs together', () => {
    const page = [...base];
    page[1] = 'page';
    const args = [
      ...page,
      '--page-store',
      '--predecessor-cli',
      'old',
      '--predecessor-manifest',
      'manifest',
    ];
    expect(() => extensionUpgradeOptions(args)).toThrow('replacement proof');
    expect(() =>
      extensionUpgradeOptions([...page, '--page-store', '--page-proof', 'proof'])
    ).toThrow('replacement proof');
  });
  it.each(['previous-product', 'previous-driver-archive', 'previous-driver-manifest'])(
    'refuses the retired --%s replacement option',
    (option) => {
      expect(() => extensionUpgradeOptions([...base, `--${option}`, 'former'])).toThrow(
        `Unknown option '--${option}'`
      );
    }
  );
});

const script = fileURLToPath(new URL('../../scripts/release-upgrade.mjs', import.meta.url));
const TARGET = 'aarch64-apple-darwin';
const COMMIT = 'a'.repeat(40);

let root: string;
beforeAll(() => {
  root = mkdtempSync(path.join(os.tmpdir(), 'release-upgrade-'));
});
afterAll(() => rmSync(root, { recursive: true, force: true }));

const digestOf = (text: string) => `sha256:${createHash('sha256').update(text).digest('hex')}`;
const prefixOf = (product: string) => (product === 'cli' ? 'tmt-cli' : `tmt-${product}`);

/** The content of every asset by id, so a download can be faked and its digest computed. */
const contents = new Map<number, string>();
let nextId = 1;

const TARGETS = ['aarch64-apple-darwin', 'aarch64-unknown-linux-musl', 'x86_64-unknown-linux-musl'];

function release(
  tag: string,
  {
    draft = false,
    sha = COMMIT,
    digests = true,
    targets = [TARGET],
  }: { draft?: boolean; sha?: string; digests?: boolean; targets?: string[] } = {}
): DraftRelease {
  const product = tag.startsWith('tmt-colab-v')
    ? 'colab'
    : tag.startsWith('tmt-page-v')
      ? 'page'
      : tag.startsWith('tmt-digest-v')
        ? 'digest'
        : tag.startsWith('tmt-ops-v')
          ? 'ops'
          : tag.startsWith('tmt-driver-herdr-v')
            ? 'driver-herdr'
            : 'cli';
  const asset = (name: string): DraftAsset => {
    const id = nextId++;
    const text = `${tag}:${name}`;
    contents.set(id, text);
    return { id, name, ...(digests ? { digest: digestOf(text) } : {}) };
  };
  return {
    id: nextId++,
    draft,
    tag_name: tag,
    target_commitish: sha,
    created_at: '2026-09-30T00:00:00Z',
    assets: [
      ...targets.map((target) => asset(`${prefixOf(product)}-${target}.tar.gz`)),
      asset('dist-manifest.json'),
    ],
  };
}

describe('versions', () => {
  it('orders versions by Semantic Versioning precedence', () => {
    const ordered = [
      '0.1.0-alpha.2',
      '0.1.0-alpha.3',
      '0.1.0-alpha.10',
      '0.1.0-alpha.beta',
      '0.1.0-beta',
      '0.1.0',
      '0.1.1',
      '4.10.9',
      '5.0.0-alpha.1',
      '5.0.0-alpha.1.1',
      '5.0.0-alpha.9',
      '5.0.0-alpha.10',
      '5.0.0',
    ];
    for (let index = 1; index < ordered.length; index += 1) {
      expect(compareVersions(ordered[index - 1], ordered[index]), ordered[index]).toBe(-1);
      expect(compareVersions(ordered[index], ordered[index - 1]), ordered[index]).toBe(1);
    }
    expect(compareVersions('5.0.0-alpha.9', '5.0.0-alpha.9')).toBe(0);
    expect(() => compareVersions('5.0', '5.0.0')).toThrow('5.0 is not a version.');
  });

  it("names a tag's version by its product and refuses another product's tag", () => {
    expect(versionOfTag('v5.0.0-alpha.9', 'cli')).toBe('5.0.0-alpha.9');
    expect(versionOfTag('tmt-digest-v0.1.0-alpha.4', 'digest')).toBe('0.1.0-alpha.4');
    expect(versionOfTag('tmt-ops-v0.1.0-alpha.2', 'ops')).toBe('0.1.0-alpha.2');
    expect(() => versionOfTag('tmt-digest-v0.1.0', 'cli')).toThrow('not a cli tag');
  });

  it('lists the published releases of one product, newest version first', () => {
    const releases = [
      release('v5.0.0-alpha.7'),
      release('v5.0.0-alpha.10', { draft: true }),
      release('v5.0.0-alpha.8'),
      release('tmt-digest-v0.1.0-alpha.3'),
      release('v5.0.0-alpha.9'),
    ];
    expect(publishedReleases(releases, 'cli').map((entry) => entry.tag_name)).toEqual([
      'v5.0.0-alpha.9',
      'v5.0.0-alpha.8',
      'v5.0.0-alpha.7',
    ]);
    expect(publishedReleases(releases, 'ops')).toEqual([]);
  });
});

describe('selectPrevious', () => {
  const releases = [
    release('v5.0.0-alpha.7'),
    release('v5.0.0-alpha.8'),
    release('v5.0.0-alpha.9', { draft: true }),
    release('v5.0.0-alpha.10', { draft: true }),
    release('tmt-digest-v0.1.0-alpha.3'),
    release('tmt-digest-v0.1.0-alpha.4', { draft: true }),
    release('tmt-ops-v0.1.0-alpha.1'),
  ];
  const previous = (product: string, candidateTag: string) =>
    selectPrevious({ releases, product, candidateTag })?.tag_name ?? null;

  it('is the newest published release of the same product below the candidate', () => {
    expect(previous('cli', 'v5.0.0-alpha.9')).toBe('v5.0.0-alpha.8');
    expect(previous('cli', 'v5.0.0-alpha.10')).toBe('v5.0.0-alpha.8');
    expect(previous('digest', 'tmt-digest-v0.1.0-alpha.4')).toBe('tmt-digest-v0.1.0-alpha.3');
  });

  it('never picks a draft, the candidate itself, a higher version or another product', () => {
    expect(previous('cli', 'v5.0.0-alpha.8')).toBe('v5.0.0-alpha.7');
    expect(previous('cli', 'v5.0.0-alpha.7')).toBeNull();
    expect(previous('cli', 'v4.9.0')).toBeNull();
    expect(previous('ops', 'tmt-ops-v0.1.0-alpha.2')).toBe('tmt-ops-v0.1.0-alpha.1');
    expect(previous('ops', 'tmt-ops-v0.1.0-alpha.1')).toBeNull();
  });

  it('refuses a candidate tag of another product', () => {
    expect(() => previous('cli', 'tmt-digest-v0.1.0-alpha.4')).toThrow('not a cli tag');
  });

  it('never treats a dev candidate as newer than a published alpha with the same core', () => {
    expect(previous('cli', 'v5.0.0-dev')).toBeNull();
    expect(previous('digest', 'tmt-digest-v0.1.0-dev')).toBeNull();
    expect(previous('ops', 'tmt-ops-v0.1.0-dev')).toBeNull();
  });
});

describe('selectAssets and stageRelease', () => {
  it('selects the archive of the product and target and the manifest, each with a digest', () => {
    for (const [tag, product] of [
      ['v5.0.0-alpha.8', 'cli'],
      ['tmt-digest-v0.1.0-alpha.3', 'digest'],
      ['tmt-ops-v0.1.0-alpha.1', 'ops'],
    ]) {
      const assets = selectAssets({ release: release(tag), product, target: TARGET });
      expect(assets.archive.name).toBe(`${prefixOf(product)}-${TARGET}.tar.gz`);
      expect(assets.manifest.name).toBe('dist-manifest.json');
    }
  });

  it('refuses a missing asset and an asset without a usable digest', () => {
    const cli = release('v5.0.0-alpha.8');
    expect(() =>
      selectAssets({ release: cli, product: 'cli', target: 'x86_64-apple-darwin' })
    ).toThrow('has no tmt-cli-x86_64-apple-darwin.tar.gz');
    expect(() =>
      selectAssets({
        release: release('v5.0.0-alpha.8', { digests: false }),
        product: 'cli',
        target: TARGET,
      })
    ).toThrow('no usable digest for tmt-cli-aarch64-apple-darwin.tar.gz');
    const malformed = {
      ...cli,
      assets: cli.assets?.map((asset) => ({ ...asset, digest: 'sha1:abc' })),
    };
    expect(() => selectAssets({ release: malformed, product: 'cli', target: TARGET })).toThrow(
      'no usable digest'
    );
  });

  it('downloads both files and checks them against the recorded digests', () => {
    const directory = mkdtempSync(path.join(root, 'stage-'));
    const cli = release('v5.0.0-alpha.8');
    const download = (asset: DraftAsset, file: string) =>
      writeFileSync(file, contents.get(asset.id) ?? '');
    const staged = stageRelease({
      download,
      release: cli,
      product: 'cli',
      target: TARGET,
      directory,
    });
    expect(readFileSync(staged.archive, 'utf8')).toBe(`v5.0.0-alpha.8:tmt-cli-${TARGET}.tar.gz`);
    expect(readFileSync(staged.manifest, 'utf8')).toBe('v5.0.0-alpha.8:dist-manifest.json');
    expect(staged.digests).toEqual({
      [`tmt-cli-${TARGET}.tar.gz`]: digestOf(`v5.0.0-alpha.8:tmt-cli-${TARGET}.tar.gz`),
      'dist-manifest.json': digestOf('v5.0.0-alpha.8:dist-manifest.json'),
    });

    const corrupted = (asset: DraftAsset, file: string) =>
      writeFileSync(file, `${contents.get(asset.id)} tampered`);
    expect(() =>
      stageRelease({
        download: corrupted,
        release: cli,
        product: 'cli',
        target: TARGET,
        directory,
      })
    ).toThrow('does not match its recorded digest');
  });
});

describe('archiveTargets', () => {
  it('lists the targets a release carries an archive for, and ignores every other asset', () => {
    const cli = release('v5.0.0-alpha.9', { draft: true, targets: [...TARGETS].reverse() });
    expect(archiveTargets({ release: cli, product: 'cli' })).toEqual(TARGETS);
    expect(archiveTargets({ release: cli, product: 'digest' })).toEqual([]);
    const withChecksum = {
      ...cli,
      assets: [...(cli.assets ?? []), { id: 999, name: `tmt-cli-${TARGET}.tar.gz.sha256` }],
    };
    expect(archiveTargets({ release: withChecksum, product: 'cli' })).toEqual(TARGETS);
  });
});

describe('stageRecord: the signed record of a published release (#8127)', () => {
  const withRecord = (
    tag: string,
    { sidecar = true }: { sidecar?: boolean } = {}
  ): DraftRelease => {
    const base = release(tag, { targets: TARGETS });
    const asset = (name: string): DraftAsset => {
      const id = nextId++;
      const text = `${tag}:${name}`;
      contents.set(id, text);
      return { id, name, digest: digestOf(text) };
    };
    return {
      ...base,
      assets: [
        ...(base.assets ?? []),
        asset('tmt-release-record.json'),
        ...(sidecar ? [asset('tmt-release-record.json.sig')] : []),
      ],
    };
  };
  const write = (asset: DraftAsset, file: string) =>
    writeFileSync(file, contents.get(asset.id) ?? '');

  it('downloads each shared asset once and stages independent verified files for every host', () => {
    const directory = mkdtempSync(path.join(root, 'shared-assets-'));
    const candidate = release('v5.0.0-alpha.9', { draft: true, targets: TARGETS });
    const previous = withRecord('v5.0.0-alpha.8');
    const requested: number[] = [];
    const download = ghAssetDownloader({
      repository: 'tmt-ninja/tmt',
      spawn: (_, args) => {
        const id = Number(args.at(-1)!.split('/').at(-1));
        requested.push(id);
        return { status: 0, stdout: Buffer.from(contents.get(id)!), stderr: Buffer.alloc(0) };
      },
    });
    const plan = fetchUpgrade({
      releases: [candidate, previous],
      product: 'cli',
      tag: candidate.tag_name,
      directory,
      download,
    });
    const expected = [candidate, previous].flatMap((r) => r.assets!.map((a) => a.id));
    expect(requested.sort()).toEqual(expected.sort());
    for (const target of TARGETS) {
      for (const [kind, source] of [
        ['candidate', candidate],
        ['previous', previous],
      ] as const) {
        for (const asset of source.assets!) {
          if (asset.name.endsWith('.tar.gz') && !asset.name.includes(target)) continue;
          const file = path.posix.join(target, kind, asset.name);
          expect(plan.files[file]).toBe(asset.digest);
          expect(readFileSync(path.join(directory, file), 'utf8')).toBe(contents.get(asset.id));
        }
      }
    }
    const manifest = (target: string) =>
      path.join(directory, target, 'previous', 'dist-manifest.json');
    writeFileSync(manifest(TARGETS[0]), 'corrupt');
    expect(readFileSync(manifest(TARGETS[1]), 'utf8')).toBe(
      previous.tag_name + ':dist-manifest.json'
    );
    expect(() =>
      stageRelease({
        download,
        release: previous,
        product: 'cli',
        target: TARGETS[1],
        directory: mkdtempSync(path.join(root, 'corrupt-copy-')),
      })
    ).toThrow('dist-manifest.json of v5.0.0-alpha.8 does not match its recorded digest');
    expect(requested).toHaveLength(expected.length);
  });

  it('stages the record and its release-asset sidecar beside the archive', () => {
    const directory = mkdtempSync(path.join(root, 'record-'));
    const digests = stageRecord({
      download: write,
      readSidecar: () => {
        throw new Error('The index must not be read when the release has its own sidecar.');
      },
      release: withRecord('v5.0.0-alpha.8'),
      directory,
    });
    expect(Object.keys(digests).sort()).toEqual([
      'tmt-release-record.json',
      'tmt-release-record.json.sig',
    ]);
    expect(readFileSync(path.join(directory, 'tmt-release-record.json.sig'), 'utf8')).toBe(
      'v5.0.0-alpha.8:tmt-release-record.json.sig'
    );
  });

  it('takes the index sidecar of a release published before signing', () => {
    const directory = mkdtempSync(path.join(root, 'record-'));
    const asked: string[] = [];
    const digests = stageRecord({
      download: write,
      readSidecar: (tag: string) => {
        asked.push(tag);
        return Buffer.from('index sidecar');
      },
      release: withRecord('v5.0.0-alpha.8', { sidecar: false }),
      directory,
    });
    expect(asked).toEqual(['v5.0.0-alpha.8']);
    expect(readFileSync(path.join(directory, 'tmt-release-record.json.sig'), 'utf8')).toBe(
      'index sidecar'
    );
    expect(digests['tmt-release-record.json.sig']).toBe(digestOf('index sidecar'));
  });

  it('stages no sidecar when neither the release nor the index has one, so an installer refuses', () => {
    const directory = mkdtempSync(path.join(root, 'record-'));
    const digests = stageRecord({
      download: write,
      readSidecar: () => null,
      release: withRecord('v5.0.0-alpha.8', { sidecar: false }),
      directory,
    });
    expect(Object.keys(digests)).toEqual(['tmt-release-record.json']);
    expect(existsSync(path.join(directory, 'tmt-release-record.json.sig'))).toBe(false);
  });

  it('stages nothing for a release without a record', () => {
    const directory = mkdtempSync(path.join(root, 'record-'));
    expect(
      stageRecord({
        download: write,
        readSidecar: () => Buffer.from('never'),
        release: release('v5.0.0-alpha.7', { targets: TARGETS }),
        directory,
      })
    ).toEqual({});
    expect(existsSync(directory)).toBe(true);
  });

  it('refuses a record that does not match the digest GitHub recorded', () => {
    const directory = mkdtempSync(path.join(root, 'record-'));
    expect(() =>
      stageRecord({
        download: (_asset: DraftAsset, file: string) => writeFileSync(file, 'tampered'),
        release: withRecord('v5.0.0-alpha.8'),
        directory,
      })
    ).toThrow('does not match its recorded digest');
  });
});

describe('fetchUpgrade and proveStaged', () => {
  const releases = [
    release('v5.0.0-alpha.7', { targets: TARGETS }),
    release('v5.0.0-alpha.8', { targets: TARGETS }),
    release('v5.0.0-alpha.9', { draft: true, targets: TARGETS }),
    release('tmt-digest-v0.1.0-alpha.3', { targets: TARGETS }),
    release('tmt-digest-v0.1.0-alpha.4', { draft: true, targets: TARGETS }),
    release('tmt-ops-v0.1.0-alpha.1', { draft: true, targets: TARGETS }),
    release('tmt-driver-herdr-v0.1.0-alpha.1', { targets: TARGETS }),
    release('tmt-driver-herdr-v0.1.0-alpha.2', { draft: true, targets: TARGETS }),
  ];
  const download = (asset: DraftAsset, file: string) =>
    writeFileSync(file, contents.get(asset.id) ?? '');
  const fetchInto = (product: string, tag: string, input: { releases?: DraftRelease[] } = {}) => {
    const directory = mkdtempSync(path.join(root, 'fetch-'));
    const downloads: string[] = [];
    const plan = fetchUpgrade({
      releases: input.releases ?? releases,
      download: (asset, file) => {
        downloads.push(asset.name);
        download(asset, file);
      },
      product,
      tag,
      directory,
    });
    return { plan, directory, downloads };
  };
  const prove = (
    directory: string,
    input: {
      product: string;
      tag: string;
      target?: string;
      skill?: string;
      sourceRoot?: string;
      rehearsal?: { pageProof: string };
    }
  ) => {
    const calls: { script: string; args: string[] }[] = [];
    const result = proveStaged({
      directory,
      target: TARGET,
      run: (name, args) => calls.push({ script: name, args }),
      ...input,
    });
    return { result, calls };
  };
  const value = (args: string[], flag: string) => {
    expect(args, flag).toContain(flag);
    return args[args.indexOf(flag) + 1];
  };

  it('stages the candidate and the previous CLI release for every target, with a plan', () => {
    const { plan, directory, downloads } = fetchInto('cli', 'v5.0.0-alpha.9');
    expect(plan.previous).toBe('v5.0.0-alpha.8');
    expect(plan.driver).toBeNull();
    expect(downloads).toHaveLength(2 * 2 * TARGETS.length);
    expect(Object.keys(plan.files).sort()).toEqual(
      TARGETS.flatMap((target) =>
        ['candidate', 'previous'].flatMap((kind) => [
          `${target}/${kind}/dist-manifest.json`,
          `${target}/${kind}/tmt-cli-${target}.tar.gz`,
        ])
      ).sort()
    );
    expect(plan.files[`${TARGET}/candidate/tmt-cli-${TARGET}.tar.gz`]).toBe(
      digestOf(`v5.0.0-alpha.9:tmt-cli-${TARGET}.tar.gz`)
    );
    expect(
      readFileSync(path.join(directory, TARGET, 'previous', `tmt-cli-${TARGET}.tar.gz`), 'utf8')
    ).toBe(`v5.0.0-alpha.8:tmt-cli-${TARGET}.tar.gz`);
    expect(JSON.parse(readFileSync(path.join(directory, 'plan.json'), 'utf8'))).toEqual(plan);
  });

  it('stages the signed record of the previous release, never the candidate, and records its digests', () => {
    const previous = release('v5.0.0-alpha.8', { targets: TARGETS });
    const asset = (name: string): DraftAsset => {
      const id = nextId++;
      contents.set(id, `v5.0.0-alpha.8:${name}`);
      return { id, name, digest: digestOf(`v5.0.0-alpha.8:${name}`) };
    };
    const withRecords = {
      ...previous,
      assets: [
        ...(previous.assets ?? []),
        asset('tmt-release-record.json'),
        asset('tmt-release-record.json.sig'),
      ],
    };
    const directory = mkdtempSync(path.join(root, 'fetch-'));
    const plan = fetchUpgrade({
      releases: [release('v5.0.0-alpha.9', { draft: true, targets: TARGETS }), withRecords],
      download,
      product: 'cli',
      tag: 'v5.0.0-alpha.9',
      directory,
    });
    for (const target of TARGETS) {
      for (const name of ['tmt-release-record.json', 'tmt-release-record.json.sig']) {
        expect(plan.files[`${target}/previous/${name}`]).toBe(digestOf(`v5.0.0-alpha.8:${name}`));
        expect(existsSync(path.join(directory, target, 'previous', name))).toBe(true);
        expect(existsSync(path.join(directory, target, 'candidate', name))).toBe(false);
      }
    }
  });

  it('proves a rehearsal candidate with the rehearsal archive, manifest and installer in its place', () => {
    const { directory } = fetchInto('cli', 'v5.0.0-alpha.9');
    const { calls } = prove(directory, { product: 'cli', tag: 'v5.0.0-alpha.9', skill: 's.md' });
    expect(calls[0].args).not.toContain('--rehearsal');
    const rehearsal = {
      candidate: { archive: '/rehearsal/a.tar.gz', manifest: '/rehearsal/m.json', bootstrap: null },
    };
    const rehearsed = (() => {
      const recorded: { script: string; args: string[] }[] = [];
      proveStaged({
        directory,
        target: TARGET,
        product: 'cli',
        tag: 'v5.0.0-alpha.9',
        skill: 's.md',
        rehearsal,
        run: (name: string, args: string[]) => recorded.push({ script: name, args }),
      });
      return recorded;
    })();
    expect(value(rehearsed[0].args, '--archive')).toBe('/rehearsal/a.tar.gz');
    expect(value(rehearsed[0].args, '--manifest')).toBe('/rehearsal/m.json');
    expect(rehearsed[0].args).toContain('--rehearsal');
    expect(value(rehearsed[0].args, '--previous-archive')).toContain(path.join(TARGET, 'previous'));
  });

  describe('a rehearsal candidate staged from the verified local bundle', () => {
    const SYNTHETIC = 'v5.0.0-alpha.999999';
    /** A bundle directory as the prepare run's assemble job uploads it. */
    function bundle(
      product: string,
      tag: string,
      { announce = tag, install = false }: { announce?: string; install?: boolean } = {}
    ) {
      const directory = mkdtempSync(path.join(root, 'bundle-'));
      writeFileSync(
        path.join(directory, 'dist-manifest.json'),
        JSON.stringify({ announcement_tag: announce })
      );
      for (const target of TARGETS) {
        const name = `${prefixOf(product)}-${target}.tar.gz`;
        const text = `${tag}:${name}`;
        writeFileSync(path.join(directory, name), text);
        writeFileSync(
          path.join(directory, `${name}.sha256`),
          `${digestOf(text).slice('sha256:'.length)} *${name}\n`
        );
      }
      if (install) writeFileSync(path.join(directory, 'install.sh'), 'bootstrap');
      return directory;
    }
    const stageLocal = (
      product: string,
      tag: string,
      input: { directory?: string; releases?: DraftRelease[] } = {}
    ) => {
      const directory = mkdtempSync(path.join(root, 'local-'));
      const downloads: string[] = [];
      const plan = fetchUpgrade({
        releases: input.releases ?? releases,
        download: (asset, file) => {
          downloads.push(asset.name);
          download(asset, file);
        },
        product,
        tag,
        directory,
        local: localCandidate({
          directory: input.directory ?? bundle(product, tag),
          product,
          tag,
        }),
      });
      return { plan, directory, downloads };
    };

    it('stages the local candidate beside the published previous release in the draft plan shape', () => {
      const published = [
        release('v5.0.0-alpha.150', { targets: TARGETS }),
        release('v5.0.0-alpha.159', { targets: TARGETS }),
      ];
      const { plan, directory, downloads } = stageLocal('cli', SYNTHETIC, {
        releases: published,
        directory: bundle('cli', SYNTHETIC, { install: true }),
      });
      expect(plan.previous).toBe('v5.0.0-alpha.159');
      // Only published releases are downloaded; the candidate is copied from the bundle.
      expect(downloads).toHaveLength(4 * TARGETS.length);
      expect(new Set(downloads)).toEqual(
        new Set(['dist-manifest.json', ...TARGETS.map((target) => `tmt-cli-${target}.tar.gz`)])
      );
      // The same file set a draft candidate stages: candidate, previous, declared floor and bootstrap.
      expect(Object.keys(plan.files).sort()).toEqual(
        TARGETS.flatMap((target) => [
          ...['candidate', 'previous', 'floor'].flatMap((kind) => [
            `${target}/${kind}/dist-manifest.json`,
            `${target}/${kind}/tmt-cli-${target}.tar.gz`,
          ]),
          `${target}/candidate/install.sh`,
        ]).sort()
      );
      expect(plan.files[`${TARGET}/candidate/tmt-cli-${TARGET}.tar.gz`]).toBe(
        digestOf(`${SYNTHETIC}:tmt-cli-${TARGET}.tar.gz`)
      );
      expect(
        readFileSync(path.join(directory, TARGET, 'candidate', `tmt-cli-${TARGET}.tar.gz`), 'utf8')
      ).toBe(`${SYNTHETIC}:tmt-cli-${TARGET}.tar.gz`);
      // The proof consumes it exactly like a fetched draft.
      const { result, calls } = prove(directory, {
        product: 'cli',
        tag: SYNTHETIC,
        skill: 'SKILL.md',
      });
      expect(result.previous).toBe('v5.0.0-alpha.159');
      expect(value(calls[0].args, '--archive')).toBe(
        path.join(directory, TARGET, 'candidate', `tmt-cli-${TARGET}.tar.gz`)
      );
    });

    it('stages an extension candidate with the newest published CLI as its driver', () => {
      const { plan } = stageLocal('digest', 'tmt-digest-v0.1.0-alpha.999999');
      expect(plan.previous).toBe('tmt-digest-v0.1.0-alpha.3');
      expect(plan.driver).toBe('v5.0.0-alpha.8');
    });

    it('stages the candidate bootstrap that the declared support floor needs', () => {
      const entries = [
        release('v5.0.0-alpha.150', { targets: TARGETS }),
        release('v5.0.0-alpha.159', { targets: TARGETS }),
      ];
      const { plan } = stageLocal('cli', SYNTHETIC, {
        releases: entries,
        directory: bundle('cli', SYNTHETIC, { install: true }),
      });
      expect(plan.floor).toBe('v5.0.0-alpha.150');
      expect(plan.files[`${TARGET}/candidate/install.sh`]).toBe(digestOf('bootstrap'));
    });

    it('reports a first product release as nothing to upgrade from', () => {
      const { plan, downloads } = stageLocal('ops', 'tmt-ops-v0.1.0-alpha.999999', {
        releases: [],
      });
      expect(plan.previous).toBeNull();
      expect(downloads).toEqual([]);
    });

    it('refuses a synthetic candidate that is not newer than the newest published release', () => {
      const newer = [...releases, release('v5.0.1', { targets: TARGETS })];
      expect(() => stageLocal('cli', SYNTHETIC, { releases: newer })).toThrow(
        `The synthetic candidate ${SYNTHETIC} is not newer than the published v5.0.1.`
      );
      const same = [...releases, release(SYNTHETIC, { targets: TARGETS })];
      expect(() => stageLocal('cli', SYNTHETIC, { releases: same })).toThrow('not newer');
    });

    it('rejects a bundle with a missing manifest, another tag, no archive or a bad digest', () => {
      const missing = bundle('cli', SYNTHETIC);
      rmSync(path.join(missing, 'dist-manifest.json'));
      expect(() => localCandidate({ directory: missing, product: 'cli', tag: SYNTHETIC })).toThrow(
        'has no dist-manifest.json'
      );
      expect(() =>
        localCandidate({
          directory: bundle('cli', SYNTHETIC, { announce: 'v5.0.0-alpha.1' }),
          product: 'cli',
          tag: SYNTHETIC,
        })
      ).toThrow('announces v5.0.0-alpha.1');
      expect(() =>
        localCandidate({ directory: bundle('cli', SYNTHETIC), product: 'ops', tag: SYNTHETIC })
      ).toThrow('has no ops archive');
      const corrupted = bundle('cli', SYNTHETIC);
      writeFileSync(path.join(corrupted, `tmt-cli-${TARGET}.tar.gz`), 'tampered');
      expect(() =>
        localCandidate({ directory: corrupted, product: 'cli', tag: SYNTHETIC })
      ).toThrow(
        `tmt-cli-${TARGET}.tar.gz does not match its recorded tmt-cli-${TARGET}.tar.gz.sha256`
      );
      const unrecorded = bundle('cli', SYNTHETIC);
      rmSync(path.join(unrecorded, `tmt-cli-${TARGET}.tar.gz.sha256`));
      expect(() =>
        localCandidate({ directory: unrecorded, product: 'cli', tag: SYNTHETIC })
      ).toThrow('does not match its recorded');
    });
  });

  it('stages both the declared CLI floor and last published source with the candidate bootstrap', () => {
    const entries = [
      release('v5.0.0-alpha.150', { targets: TARGETS }),
      release('v5.0.0-alpha.159', { targets: TARGETS }),
      release('v5.0.0-alpha.160', { draft: true, targets: TARGETS }),
    ];
    let candidate = entries[2];
    const asset = { id: nextId++, name: 'install.sh', digest: digestOf('bootstrap') };
    contents.set(asset.id, 'bootstrap');
    candidate = { ...candidate, assets: [...(candidate.assets ?? []), asset] };
    entries[2] = candidate;
    const { directory, plan, downloads } = fetchInto('cli', candidate.tag_name, {
      releases: entries,
    });
    expect(plan.floor).toBe('v5.0.0-alpha.150');
    expect(plan.previous).toBe('v5.0.0-alpha.159');
    expect(downloads).toHaveLength(7 * TARGETS.length);
    const { calls } = prove(directory, {
      product: 'cli',
      tag: candidate.tag_name,
      skill: 'candidate-skill',
    });
    expect(calls).toHaveLength(2);
    expect(value(calls[0].args, '--previous-archive')).toContain('/previous/');
    expect(value(calls[1].args, '--previous-archive')).toContain('/floor/');
    for (const call of calls)
      expect(value(call.args, '--bootstrap')).toBe(
        path.join(directory, TARGET, 'candidate', 'install.sh')
      );
    const messages: string[] = [];
    const acceptanceSources: string[] = [];
    let compiles = 0;
    proveArchiveAcceptance({
      sourceRoot: legacyAdapter(),
      directory,
      product: 'cli',
      tag: candidate.tag_name,
      target: TARGET,
      report: (line) => messages.push(line),
      execute: (command, args, options) => {
        if (command === 'cargo') {
          compiles++;
          return JSON.stringify({
            reason: 'compiler-artifact',
            target: { name: 'tmt_adapters' },
            profile: { test: true },
            executable: '/fixture/tests',
          });
        }
        if (args.includes('--list')) return `${ACCEPTANCE_TEST}: test\n`;
        acceptanceSources.push(options.env.TMT_UPGRADE_OLD_ARCHIVE!);
        return 'test result: ok. 1 passed; 0 failed; 0 ignored; 0 measured; 1 filtered out;\n';
      },
    });
    expect(compiles).toBe(1);
    expect(acceptanceSources).toEqual(calls.map((call) => value(call.args, '--previous-archive')));
    expect(
      messages.filter((message) => message.includes('Real-archive adapter acceptance: passed'))
    ).toHaveLength(2);
    writeFileSync(path.join(directory, TARGET, 'floor', `tmt-cli-${TARGET}.tar.gz`), 'corrupt');
    expect(() =>
      prove(directory, { product: 'cli', tag: candidate.tag_name, skill: 'candidate-skill' })
    ).toThrow('does not match its recorded digest');
  });

  it('reuses the previous source when it is the floor and refuses missing bootstrap evidence', () => {
    const entries = [
      release('v5.0.0-alpha.150', { targets: TARGETS }),
      release('v5.0.0-alpha.151', { draft: true, targets: TARGETS }),
    ];
    expect(() => fetchInto('cli', entries[1].tag_name, { releases: entries })).toThrow(
      'digest-checked install.sh'
    );
    const asset = { id: nextId++, name: 'install.sh', digest: digestOf('bootstrap') };
    contents.set(asset.id, 'bootstrap');
    entries[1] = { ...entries[1], assets: [...(entries[1].assets ?? []), asset] };
    for (const assets of [
      [...(entries[1].assets ?? []), asset],
      (entries[1].assets ?? []).map((item) =>
        item.name === 'install.sh' ? { ...item, digest: 'sha256:invalid' } : item
      ),
    ]) {
      expect(() =>
        fetchInto('cli', entries[1].tag_name, {
          releases: [entries[0], { ...entries[1], assets }],
        })
      ).toThrow('exactly one digest-checked install.sh');
    }
    const { directory, plan } = fetchInto('cli', entries[1].tag_name, { releases: entries });
    expect(Object.keys(plan.files).some((name) => name.includes('/floor/'))).toBe(false);
    expect(
      prove(directory, { product: 'cli', tag: entries[1].tag_name, skill: 'candidate-skill' }).calls
    ).toHaveLength(1);
    delete plan.files[`${TARGET}/candidate/install.sh`];
    writeFileSync(path.join(directory, 'plan.json'), JSON.stringify(plan));
    expect(() =>
      prove(directory, { product: 'cli', tag: entries[1].tag_name, skill: 'candidate-skill' })
    ).toThrow('install.sh has no recorded digest');
    plan.floor = null;
    writeFileSync(path.join(directory, 'plan.json'), JSON.stringify(plan));
    expect(() =>
      prove(directory, { product: 'cli', tag: entries[1].tag_name, skill: 'candidate-skill' })
    ).toThrow('missing the declared support floor');
  });

  it('selects only the exact published floor, failing closed instead of substituting another source', () => {
    const input = { product: 'cli', candidateTag: 'v5.0.0-alpha.160' };
    for (const entries of [
      [],
      [release('v5.0.0-alpha.150', { draft: true })],
      [release('v5.0.0-alpha.149')],
      [release('v5.0.0-alpha.150'), release('v5.0.0-alpha.150')],
    ])
      expect(() => selectSupportFloor({ ...input, releases: entries })).toThrow(
        'exactly one published support floor'
      );
    expect(
      selectSupportFloor({ ...input, candidateTag: 'v5.0.0-alpha.150', releases: [] })
    ).toBeNull();
    expect(
      selectSupportFloor({ product: 'ops', candidateTag: 'tmt-ops-v1.0.0', releases: [] })
    ).toBeNull();
  });

  it('adds the newest published CLI as the driver of an extension', () => {
    const { plan, directory } = fetchInto('digest', 'tmt-digest-v0.1.0-alpha.4');
    expect(plan.previous).toBe('tmt-digest-v0.1.0-alpha.3');
    expect(plan.driver).toBe('v5.0.0-alpha.8');
    expect(plan.files[`${TARGET}/driver/tmt-cli-${TARGET}.tar.gz`]).toBe(
      digestOf(`v5.0.0-alpha.8:tmt-cli-${TARGET}.tar.gz`)
    );
    expect(
      readFileSync(path.join(directory, TARGET, 'candidate', `tmt-digest-${TARGET}.tar.gz`), 'utf8')
    ).toBe(`tmt-digest-v0.1.0-alpha.4:tmt-digest-${TARGET}.tar.gz`);
  });

  it('stages only driver versions and the published CLI, then calls the driver proof', () => {
    const { plan, directory, downloads } = fetchInto(
      'driver-herdr',
      'tmt-driver-herdr-v0.1.0-alpha.2'
    );
    expect(plan.previous).toBe('tmt-driver-herdr-v0.1.0-alpha.1');
    expect(plan.driver).toBe('v5.0.0-alpha.8');
    expect(downloads.filter((name) => name.endsWith('.tar.gz'))).toHaveLength(3 * TARGETS.length);
    expect(
      downloads
        .filter((name) => name.endsWith('.tar.gz'))
        .every((name) => name.startsWith('tmt-driver-herdr-') || name.startsWith('tmt-cli-'))
    ).toBe(true);
    const { calls } = prove(directory, {
      product: 'driver-herdr',
      tag: 'tmt-driver-herdr-v0.1.0-alpha.2',
    });
    expect(calls).toHaveLength(1);
    expect(calls[0].script).toBe('verify-native-driver-upgrade.mjs');
    expect(value(calls[0].args, '--product')).toBe('driver-herdr');
    expect(value(calls[0].args, '--driver-archive')).toContain('tmt-cli-');
  });

  it('has nothing to fetch for the first release of a product', () => {
    const { plan, directory, downloads } = fetchInto('ops', 'tmt-ops-v0.1.0-alpha.1');
    expect(plan.previous).toBeNull();
    expect(plan.files).toEqual({});
    expect(downloads).toEqual([]);
    expect(prove(directory, { product: 'ops', tag: 'tmt-ops-v0.1.0-alpha.1' })).toEqual({
      result: { previous: null },
      calls: [],
    });
  });

  it('stages a published release too, against the one before it', () => {
    expect(fetchInto('cli', 'v5.0.0-alpha.8').plan.previous).toBe('v5.0.0-alpha.7');
  });

  it('refuses an unknown tag, an extension without a published CLI and a previous release that lacks a target', () => {
    expect(() => fetchInto('cli', 'v9.9.9')).toThrow('There is no release v9.9.9.');
    expect(() =>
      fetchInto('digest', 'tmt-digest-v0.1.0-alpha.4', {
        releases: releases.filter((entry) => !entry.tag_name.startsWith('v')),
      })
    ).toThrow('needs a published CLI release');
    expect(() =>
      fetchInto('cli', 'v5.0.0-alpha.9', {
        releases: [
          release('v5.0.0-alpha.8', { targets: [TARGET] }),
          release('v5.0.0-alpha.9', { draft: true, targets: TARGETS }),
        ],
      })
    ).toThrow('has no tmt-cli-aarch64-unknown-linux-musl.tar.gz');
    expect(() =>
      fetchInto('cli', 'v5.0.0-alpha.9', {
        releases: [
          release('v5.0.0-alpha.8', { targets: TARGETS }),
          release('v5.0.0-alpha.9', { draft: true, targets: [] }),
        ],
      })
    ).toThrow('has no archive to upgrade to');
  });

  it('refuses a download that is not what GitHub recorded', () => {
    expect(() =>
      fetchUpgrade({
        releases,
        download: (_asset, file) => writeFileSync(file, 'something else'),
        product: 'cli',
        tag: 'v5.0.0-alpha.9',
        directory: mkdtempSync(path.join(root, 'fetch-')),
      })
    ).toThrow('does not match its recorded digest');
  });

  it('runs the managed-install lifecycle for a CLI over the staged files of one target', () => {
    const { directory } = fetchInto('cli', 'v5.0.0-alpha.9');
    const { result, calls } = prove(directory, {
      product: 'cli',
      tag: 'v5.0.0-alpha.9',
      target: 'x86_64-unknown-linux-musl',
      skill: 'release-source/skills/tmt/SKILL.md',
      sourceRoot: '/candidate-source',
    });
    expect(result.previous).toBe('v5.0.0-alpha.8');
    expect(calls).toHaveLength(1);
    const [{ script: name, args }] = calls;
    const target = 'x86_64-unknown-linux-musl';
    expect(name).toBe('verify-native-installation.mjs');
    expect(value(args, '--archive')).toBe(
      path.join(directory, target, 'candidate', `tmt-cli-${target}.tar.gz`)
    );
    expect(value(args, '--previous-archive')).toBe(
      path.join(directory, target, 'previous', `tmt-cli-${target}.tar.gz`)
    );
    expect(value(args, '--previous-manifest')).toBe(
      path.join(directory, target, 'previous', 'dist-manifest.json')
    );
    expect(value(args, '--target')).toBe(target);
    expect(value(args, '--skill')).toBe('release-source/skills/tmt/SKILL.md');
    expect(value(args, '--source-root')).toBe('/candidate-source');
  });

  function legacyAdapter() {
    const sourceRoot = mkdtempSync(path.join(root, 'rust-adapter-'));
    const file = path.join(
      sourceRoot,
      'rust/crates/tmt-adapters/src/native_install/upgrade_artifact_tests.rs'
    );
    mkdirSync(path.dirname(file), { recursive: true });
    writeFileSync(
      file,
      'fn cargo_dist_upgrade_refreshes_real_artifacts_and_preserves_conflicts() { /* skill-content transition: skipped (old and candidate text are identical) */ }'
    );
    return sourceRoot;
  }

  describe('real-archive adapter acceptance', () => {
    const binary = '/task-owned/tmt-adapters-tests';
    const compiled = JSON.stringify({
      reason: 'compiler-artifact',
      target: { name: 'tmt_adapters' },
      profile: { test: true },
      executable: binary,
    });
    const listed = `${ACCEPTANCE_TEST}: test\n\n1 test, 0 benchmarks\n`;
    const passed =
      'test result: ok. 1 passed; 0 failed; 0 ignored; 0 measured; 42 filtered out; finished in 0.01s\n';
    const input = () => ({
      directory: fetchInto('cli', 'v5.0.0-alpha.9').directory,
      product: 'cli',
      tag: 'v5.0.0-alpha.9',
      target: TARGET,
      sourceRoot: legacyAdapter(),
      environment: { CARGO_TARGET_DIR: '/shared/task-target' },
    });

    it('discovers one Go archive row and requires its own passing result', () => {
      const name = 'TestRealArchiveUpgrade';
      const fixture = { ...input(), sourceRoot: undefined };
      const run = (list: string, result: string) => {
        let calls = 0;
        return proveArchiveAcceptance({
          ...fixture,
          execute: (exe, args, options) => {
            expect(path.basename(options.cwd)).toBe('go');
            if (++calls === 1) {
              expect(exe).toBe('go');
              expect(args).toContain('-trimpath');
              expect(args).toContain('nativecompat,releaseproof');
              expect(options.env.GOPROXY).toBe('off');
              expect(options.env.GOTOOLCHAIN).toBe('local');
              expect(args).toContain('-c');
              return '';
            }
            expect(exe).toBe(path.resolve(fixture.directory, TARGET, 'archive-acceptance.test'));
            expect(args).toEqual(
              calls === 2
                ? ['-test.list', '^' + name + '$']
                : ['-test.run', '^' + name + '$', '-test.v']
            );
            return calls === 2 ? list : result;
          },
        });
      };
      const ok = '--- PASS: ' + name + ' (1.00s)\nPASS\n';
      expect(run(name, ok)).toEqual({ outcome: 'proved' });
      for (const list of ['', name + '\n' + name])
        expect(() => run(list, ok)).toThrow('discovered');
      for (const out of ['PASS', ok + ok, ok.replace('PASS:', 'SKIP:'), ok.replace(name, 'Other')])
        expect(() => run(name, out)).toThrow('passing executed');
    });

    it('compiles the Go acceptance test as a rehearsal build only when given a throwaway key', () => {
      const name = 'TestRealArchiveUpgrade';
      const ok = '--- PASS: ' + name + ' (1.00s)\nPASS\n';
      const compile = (rehearsalKey?: { publicKey: string }) => {
        let compileArgs: string[] = [];
        let calls = 0;
        proveArchiveAcceptance({
          ...input(),
          sourceRoot: undefined,
          rehearsalKey,
          execute: (_exe, args) => {
            if (++calls === 1) compileArgs = args;
            return calls === 2 ? name : ok;
          },
        });
        return compileArgs;
      };
      expect(compile()).not.toContain('-ldflags');
      const rehearsal = compile({ publicKey: 'K'.repeat(43) });
      expect(rehearsal).toContain('-trimpath');
      expect(rehearsal).toContain('nativecompat,releaseproof,releaserehearsal');
      expect(rehearsal.join(' ')).toContain(
        '-X github.com/tmt-ninja/tmt/go/internal/adapters/release.rehearsalIndexKey=' +
          'K'.repeat(43)
      );
    });

    it('compiles the adapter only, binds verified archives, and executes exactly the ignored test', () => {
      const calls: { executable: string; args: string[]; env: NodeJS.ProcessEnv; cwd: string }[] =
        [];
      const fixture = input();
      const result = proveArchiveAcceptance({
        ...fixture,
        execute: (executable, args, options) => {
          calls.push({ executable, args, env: options.env, cwd: options.cwd });
          return [compiled, listed, passed][calls.length - 1];
        },
      });
      expect(result).toEqual({ outcome: 'proved' });
      expect(calls).toHaveLength(3);
      expect(calls[0].executable).toBe('cargo');
      expect(calls[0].args).toContain('--no-run');
      expect(calls[0].args).toContain('tmt-adapters');
      expect(calls[0].args).toContain('Cargo.toml');
      expect(path.basename(calls[0].cwd)).toBe('rust');
      expect(calls[1].cwd).toBe(calls[0].cwd);
      expect(calls[2].cwd).toBe(calls[0].cwd);
      expect(calls[0].args).not.toContain('--release');
      expect(calls[0].env.CARGO_BUILD_JOBS).toBeUndefined();
      expect(calls[0].env.CARGO_TARGET_DIR).toBe('/shared/task-target');
      expect(calls[0].env.TMT_UPGRADE_OLD_ARCHIVE).toBe(
        path.join(fixture.directory, TARGET, 'previous', `tmt-cli-${TARGET}.tar.gz`)
      );
      expect(calls[0].env.TMT_UPGRADE_NEW_MANIFEST).toBe(
        path.join(fixture.directory, TARGET, 'candidate', 'dist-manifest.json')
      );
      expect(calls[1].executable).toBe(binary);
      expect(calls[1].args).toEqual([ACCEPTANCE_TEST, '--exact', '--ignored', '--list']);
      expect(calls[2].args).toEqual([ACCEPTANCE_TEST, '--exact', '--ignored', '--nocapture']);
    });

    it('preserves an exported local Cargo worker limit', () => {
      const jobs: (string | undefined)[] = [];
      expect(
        proveArchiveAcceptance({
          ...input(),
          environment: { CARGO_BUILD_JOBS: '2' },
          execute: (_executable, _args, options) => {
            jobs.push(options.env.CARGO_BUILD_JOBS);
            return [compiled, listed, passed][jobs.length - 1];
          },
        })
      ).toEqual({ outcome: 'proved' });
      expect(jobs).toEqual(['2', '2', '2']);
    });

    it('logs exact ordered phase durations only on stderr without changing proof reports', () => {
      const stderr: string[] = [];
      const writer = vi.spyOn(process.stderr, 'write').mockImplementation((line) => {
        stderr.push(String(line));
        return true;
      });
      const fixture = input();
      const reports: string[] = [];
      let clock = 10_000;
      let call = 0;
      try {
        const result = proveArchiveAcceptance({
          ...fixture,
          clock: () => clock,
          report: (line) => reports.push(line),
          execute: (_executable, _args, options) => {
            expect(stderr.at(-1)).toBe(
              `Adapter phase timing: target=${TARGET} phase=${['compile', 'discovery', 'run-previous'][call]} status=started\n`
            );
            expect(options.timeoutMs).toBe(call === 0 ? 600_000 : 120_000);
            clock += [187_125, 25, 12_500][call];
            return [compiled, listed, passed][call++];
          },
        });
        expect(result).toEqual({ outcome: 'proved' });
        expect(call).toBe(3);
        expect(stderr).toEqual([
          `Adapter phase timing: target=${TARGET} phase=compile status=started\n`,
          `Adapter phase timing: target=${TARGET} phase=compile status=returned seconds=187.125\n`,
          `Adapter phase timing: target=${TARGET} phase=discovery status=started\n`,
          `Adapter phase timing: target=${TARGET} phase=discovery status=returned seconds=0.025\n`,
          `Adapter phase timing: target=${TARGET} phase=run-previous status=started\n`,
          `Adapter phase timing: target=${TARGET} phase=run-previous status=returned seconds=12.500\n`,
        ]);
        expect(reports).toHaveLength(3);
        expect(reports[0]).toMatch(/^Real-archive adapter acceptance compile: \d+ seconds\.$/);
        expect(reports[1]).toBe(passed.trim());
        expect(reports[2]).toMatch(/^Real-archive adapter acceptance: passed /);
        expect(reports.join('\n')).not.toContain('Adapter phase timing');
      } finally {
        writer.mockRestore();
      }
    });

    it.each(['compile', 'discovery', 'run-previous'])(
      'logs elapsed %s failure and preserves the original error without later commands',
      (phase) => {
        const stderr: string[] = [];
        const writer = vi.spyOn(process.stderr, 'write').mockImplementation((line) => {
          stderr.push(String(line));
          return true;
        });
        const error = new Error('owned process failed');
        const failingCall = ['compile', 'discovery', 'run-previous'].indexOf(phase);
        let clock = 1_000;
        let call = 0;
        try {
          let caught: unknown;
          try {
            proveArchiveAcceptance({
              ...input(),
              clock: () => clock,
              execute: () => {
                clock += 2_750;
                if (call++ === failingCall) throw error;
                return [compiled, listed][call - 1];
              },
            });
          } catch (failure) {
            caught = failure;
          }
          expect(caught).toBe(error);
          expect(call).toBe(failingCall + 1);
          expect(stderr.slice(-2)).toEqual([
            `Adapter phase timing: target=${TARGET} phase=${phase} status=started\n`,
            `Adapter phase timing: target=${TARGET} phase=${phase} status=failed seconds=2.750\n`,
          ]);
          expect(stderr).toHaveLength(2 * call);
        } finally {
          writer.mockRestore();
        }
      }
    );

    it.each([false, true])('times the separate floor run, including failure=%s', (fail) => {
      const entries = [
        release('v5.0.0-alpha.150', { targets: TARGETS }),
        release('v5.0.0-alpha.159', { targets: TARGETS }),
        release('v5.0.0-alpha.160', { draft: true, targets: TARGETS }),
      ];
      const asset = { id: nextId++, name: 'install.sh', digest: digestOf('bootstrap') };
      contents.set(asset.id, 'bootstrap');
      entries[2] = { ...entries[2], assets: [...(entries[2].assets ?? []), asset] };
      const { directory } = fetchInto('cli', entries[2].tag_name, { releases: entries });
      const stderr: string[] = [];
      const writer = vi.spyOn(process.stderr, 'write').mockImplementation((line) => {
        stderr.push(String(line));
        return true;
      });
      const error = new Error('original floor failure');
      let clock = 0;
      let call = 0;
      let caught: unknown;
      try {
        try {
          const result = proveArchiveAcceptance({
            ...input(),
            directory,
            tag: entries[2].tag_name,
            clock: () => clock,
            execute: (_executable, _args, options) => {
              clock += [187_000, 50, 12_000, 11_000][call];
              if (call === 3) {
                expect(options.env.TMT_UPGRADE_OLD_ARCHIVE).toContain('/floor/');
                expect(options.timeoutMs).toBe(120_000);
                if (fail) {
                  call++;
                  throw error;
                }
              }
              return [compiled, listed, passed, passed][call++];
            },
          });
          expect(result).toEqual({ outcome: 'proved' });
        } catch (failure) {
          caught = failure;
        }
        expect(caught).toBe(fail ? error : undefined);
        expect(call).toBe(4);
        expect(stderr).toEqual([
          `Adapter phase timing: target=${TARGET} phase=compile status=started\n`,
          `Adapter phase timing: target=${TARGET} phase=compile status=returned seconds=187.000\n`,
          `Adapter phase timing: target=${TARGET} phase=discovery status=started\n`,
          `Adapter phase timing: target=${TARGET} phase=discovery status=returned seconds=0.050\n`,
          `Adapter phase timing: target=${TARGET} phase=run-previous status=started\n`,
          `Adapter phase timing: target=${TARGET} phase=run-previous status=returned seconds=12.000\n`,
          `Adapter phase timing: target=${TARGET} phase=run-floor status=started\n`,
          `Adapter phase timing: target=${TARGET} phase=run-floor status=${fail ? 'failed' : 'returned'} seconds=11.000\n`,
        ]);
      } finally {
        writer.mockRestore();
      }
    });

    it('does not let diagnostic output failure change success or the original process error', () => {
      const writer = vi.spyOn(process.stderr, 'write').mockImplementation(() => {
        throw new Error('diagnostic stream unavailable');
      });
      try {
        let call = 0;
        expect(
          proveArchiveAcceptance({
            ...input(),
            clock: () => 0,
            execute: () => [compiled, listed, passed][call++],
          })
        ).toEqual({ outcome: 'proved' });
        expect(call).toBe(3);
        const error = new Error('original compiler error');
        let caught: unknown;
        try {
          proveArchiveAcceptance({
            ...input(),
            clock: () => 0,
            execute: () => {
              throw error;
            },
          });
        } catch (failure) {
          caught = failure;
        }
        expect(caught).toBe(error);
      } finally {
        writer.mockRestore();
      }
    });

    it('compiles and executes the release adapter from sourceRoot on a rerun', () => {
      const sourceRoot = mkdtempSync(path.join(root, 'applicable-release-'));
      const source = path.join(
        sourceRoot,
        'rust/crates/tmt-adapters/src/native_install/upgrade_artifact_tests.rs'
      );
      mkdirSync(path.dirname(source), { recursive: true });
      writeFileSync(
        source,
        'fn cargo_dist_upgrade_refreshes_real_artifacts_and_preserves_conflicts() {}\n' +
          '// skill-content transition: skipped (old and candidate text are identical)'
      );
      const directories: string[] = [];
      expect(
        proveArchiveAcceptance({
          ...input(),
          sourceRoot,
          execute: (_executable, _args, options) => {
            directories.push(options.cwd);
            return [compiled, listed, passed][directories.length - 1];
          },
        })
      ).toEqual({ outcome: 'proved' });
      expect(directories).toEqual(Array(3).fill(path.join(sourceRoot, 'rust')));
    });

    it.each(['', `${compiled}\n${compiled}`])(
      'rejects missing or ambiguous compiled test binaries',
      (output) => {
        expect(() => proveArchiveAcceptance({ ...input(), execute: () => output })).toThrow(
          'Expected exactly one tmt-adapters lib-test executable'
        );
      }
    );

    it.each(['0 tests, 0 benchmarks\n', `${listed}\nother: test\n`])(
      'rejects empty or extra test discovery',
      (listing) => {
        let call = 0;
        expect(() =>
          proveArchiveAcceptance({ ...input(), execute: () => [compiled, listing][call++] })
        ).toThrow('Expected exactly one discovered real-archive upgrade acceptance test');
        expect(call).toBe(2);
      }
    );

    it.each([
      'test result: ok. 0 passed; 0 failed; 0 ignored; 0 measured; 42 filtered out;',
      'test result: ok. 0 passed; 0 failed; 1 ignored; 0 measured; 42 filtered out;',
    ])('refuses a successful process that executed no acceptance test', (output) => {
      let call = 0;
      expect(() =>
        proveArchiveAcceptance({ ...input(), execute: () => [compiled, listed, output][call++] })
      ).toThrow('Expected exactly one passing executed real-archive upgrade acceptance test');
    });

    it('preserves compiler and test execution failures', () => {
      for (const failingCall of [0, 2]) {
        let call = 0;
        expect(() =>
          proveArchiveAcceptance({
            ...input(),
            execute: () => {
              if (call === failingCall) throw new Error('owned process failed');
              return [compiled, listed, passed][call++];
            },
          })
        ).toThrow('owned process failed');
      }
    });

    it('rechecks staged digests before any compile or historical exemption', () => {
      const fixture = input();
      writeFileSync(
        path.join(fixture.directory, TARGET, 'candidate', 'dist-manifest.json'),
        'corrupted'
      );
      let calls = 0;
      expect(() =>
        proveArchiveAcceptance({
          ...fixture,
          sourceRoot: '/missing-source',
          execute: () => {
            calls++;
            return '';
          },
        })
      ).toThrow('does not match its recorded digest');
      expect(calls).toBe(0);
    });

    it('reports predates as not applicable only for the release-source checkout on a rerun', () => {
      const sourceRoot = mkdtempSync(path.join(root, 'historical-source-'));
      const messages: string[] = [];
      let calls = 0;
      expect(
        proveArchiveAcceptance({
          ...input(),
          sourceRoot,
          execute: () => {
            calls++;
            return '';
          },
          report: (message) => messages.push(message),
        })
      ).toEqual({ outcome: 'predates' });
      expect(calls).toBe(0);
      expect(messages.join('\n')).toMatch(/predates; not applicable/);
      expect(messages.join('\n')).not.toContain('acceptance: passed');
      expect(acceptanceApplicability(sourceRoot)).toBe('predates');
      const source = path.join(
        sourceRoot,
        'rust/crates/tmt-adapters/src/native_install/upgrade_artifact_tests.rs'
      );
      mkdirSync(path.dirname(source), { recursive: true });
      writeFileSync(source, 'fn unrelated_test() {}');
      expect(acceptanceApplicability(sourceRoot)).toBe('predates');
      writeFileSync(
        source,
        'fn cargo_dist_upgrade_refreshes_real_artifacts_and_preserves_conflicts() { assert_ne!(new_skill, old_skill); }'
      );
      expect(acceptanceApplicability(sourceRoot)).toBe('predates');
      const legacyMessages: string[] = [];
      expect(
        proveArchiveAcceptance({
          ...input(),
          sourceRoot,
          execute: () => {
            throw new Error('A pre-#575 test must never compile.');
          },
          report: (message) => legacyMessages.push(message),
        })
      ).toEqual({ outcome: 'predates' });
      expect(legacyMessages.join('\n')).toMatch(/predates; not applicable/);
      expect(legacyMessages.join('\n')).not.toContain('acceptance: passed');
      writeFileSync(
        source,
        'fn cargo_dist_upgrade_refreshes_real_artifacts_and_preserves_conflicts() {}\n' +
          '// skill-content transition: skipped (old and candidate text are identical)'
      );
      expect(acceptanceApplicability(sourceRoot)).toBe('applicable');
      expect(() => acceptanceApplicability(path.join(sourceRoot, 'missing-checkout'))).toThrow(
        'release-source checkout is missing'
      );
    });
  });

  it('pins the signed predecessor and the two CLI generations for the first page release', () => {
    const product = 'page';
    const tag = 'tmt-page-v0.1.0-alpha.810';
    const previous = release('tmt-colab-v0.1.0-alpha.809', { targets: TARGETS });
    const candidate = release(tag, { draft: true, targets: TARGETS });
    const drivers = [
      release('v5.0.0-alpha.878', { targets: TARGETS }),
      release('v5.0.0-alpha.879', { targets: TARGETS }),
    ];
    const directory = mkdtempSync(path.join(root, 'replacement-'));
    const input = {
      product,
      tag,
      directory,
      download,
      releases: [previous, candidate, ...drivers],
      observeCli: (cli: DraftRelease) =>
        cli === drivers[0]
          ? { sha: 'b'.repeat(40), status: 'behind' as const }
          : { sha: 'c'.repeat(40), status: 'ahead' as const },
    };
    expect(() => fetchUpgrade({ ...input, releases: [candidate, ...drivers] })).toThrow(
      'lower published predecessor'
    );
    expect(() =>
      fetchUpgrade({ ...input, observeCli: () => ({ sha: 'b'.repeat(40), status: 'behind' }) })
    ).toThrow('does not contain registration');
    expect(() => fetchUpgrade(input)).toThrow('Missing signed predecessor evidence');
    const records = ['tmt-release-record.json', 'tmt-release-record.json.sig'].map((name) => {
      const id = nextId++;
      contents.set(id, name);
      return { id, name, digest: digestOf(name) };
    });
    const signed = { ...previous, assets: [...previous.assets!, ...records] };
    const plan = fetchUpgrade({ ...input, releases: [signed, candidate, ...drivers] });
    expect(plan).toMatchObject({
      previous: previous.tag_name,
      driver: drivers[1].tag_name,
      previousDriver: drivers[0].tag_name,
    });
    expect(() => prove(directory, { product, tag })).toThrow(
      'First Pages release needs its signed archive proof'
    );
    for (const target of TARGETS) {
      const pageProof = path.join(directory, target, 'rehearsal-build', 'page-upgrade');
      const { calls } = prove(directory, { product, tag, target, rehearsal: { pageProof } });
      expect(calls).toHaveLength(1);
      expect(extensionUpgradeOptions(calls[0].args)).toMatchObject({
        product,
        'page-store': true,
        'page-proof': pageProof,
        'previous-archive': path.join(directory, target, 'previous', `tmt-colab-${target}.tar.gz`),
        'predecessor-cli': path.join(
          directory,
          target,
          'previous-driver',
          `tmt-cli-${target}.tar.gz`
        ),
        archive: path.join(directory, target, 'candidate', `tmt-page-${target}.tar.gz`),
      });
    }
    expect(assessUpgrade({ plan, hasFileAt: () => true }).outcome).toBe('proved');
    expect(() =>
      assessUpgrade({ plan, hasFileAt: (file) => file !== 'go/scripts/page-upgrade.go' })
    ).toThrow('First Pages release requires the replacement proof');
    const empty = { ...plan, previous: null };
    expect(() => assessUpgrade({ plan: empty, hasFileAt: () => true })).toThrow(
      'missing release history'
    );
    writeFileSync(path.join(directory, 'plan.json'), JSON.stringify(empty));
    expect(() => prove(directory, { product, tag })).toThrow('missing release history');
    writeFileSync(
      path.join(directory, 'plan.json'),
      JSON.stringify({ ...plan, requiresCliSha: 'd'.repeat(40) })
    );
    expect(() => prove(directory, { product, tag })).toThrow('invalid CLI registration provenance');
    writeFileSync(path.join(directory, 'plan.json'), JSON.stringify(plan));
    writeFileSync(
      path.join(directory, TARGET, 'previous', 'tmt-release-record.json.sig'),
      'changed'
    );
    expect(() => prove(directory, { product, tag })).toThrow('does not match its recorded digest');
  });

  it('always proves the installed store handoff for staged Pages releases', () => {
    const tag = 'tmt-page-v0.1.0-alpha.4';
    const { directory } = fetchInto('page', tag, {
      releases: [
        ...releases,
        release('tmt-page-v0.1.0-alpha.3', { targets: TARGETS }),
        release(tag, { draft: true, targets: TARGETS }),
      ],
    });
    const { calls } = prove(directory, { product: 'page', tag });
    expect(calls).toHaveLength(1);
    expect(calls[0].script).toBe('verify-native-extension-upgrade.mjs');
    expect(extensionUpgradeOptions(calls[0].args)).toMatchObject({
      product: 'page',
      'page-store': true,
    });
  });

  it('drives an extension with the staged CLI', () => {
    const { directory } = fetchInto('digest', 'tmt-digest-v0.1.0-alpha.4');
    const { result, calls } = prove(directory, {
      product: 'digest',
      tag: 'tmt-digest-v0.1.0-alpha.4',
    });
    expect(result.previous).toBe('tmt-digest-v0.1.0-alpha.3');
    const [{ script: name, args }] = calls;
    expect(name).toBe('verify-native-extension-upgrade.mjs');
    expect(value(args, '--product')).toBe('digest');
    expect(value(args, '--driver-archive')).toBe(
      path.join(directory, TARGET, 'driver', `tmt-cli-${TARGET}.tar.gz`)
    );
    expect(value(args, '--archive')).toBe(
      path.join(directory, TARGET, 'candidate', `tmt-digest-${TARGET}.tar.gz`)
    );
    expect(args).not.toContain('--skill');
  });

  it('checks the staged files again, since they crossed a job boundary', () => {
    const { directory } = fetchInto('cli', 'v5.0.0-alpha.9');
    const file = path.join(directory, TARGET, 'candidate', `tmt-cli-${TARGET}.tar.gz`);
    writeFileSync(file, 'tampered on the way');
    expect(() => prove(directory, { product: 'cli', tag: 'v5.0.0-alpha.9', skill: 's' })).toThrow(
      'does not match its recorded digest'
    );
    rmSync(file);
    expect(() => prove(directory, { product: 'cli', tag: 'v5.0.0-alpha.9', skill: 's' })).toThrow(
      'missing or does not match'
    );
  });

  it('refuses assets staged for another release or target, and a CLI proof without a skill', () => {
    const { directory } = fetchInto('cli', 'v5.0.0-alpha.9');
    expect(() => prove(directory, { product: 'cli', tag: 'v5.0.0-alpha.8', skill: 's' })).toThrow(
      'staged assets are for v5.0.0-alpha.9'
    );
    expect(() => prove(directory, { product: 'digest', tag: 'v5.0.0-alpha.9' })).toThrow(
      'staged assets are for'
    );
    expect(() =>
      prove(directory, { product: 'cli', tag: 'v5.0.0-alpha.9', target: 'riscv64', skill: 's' })
    ).toThrow('no files for riscv64');
    expect(() => prove(directory, { product: 'cli', tag: 'v5.0.0-alpha.9' })).toThrow(
      'needs --skill'
    );
  });

  it('fails when the verifier fails', () => {
    const { directory } = fetchInto('cli', 'v5.0.0-alpha.9');
    expect(() =>
      proveStaged({
        directory,
        product: 'cli',
        tag: 'v5.0.0-alpha.9',
        target: TARGET,
        skill: 's',
        run: () => {
          throw new Error('verify-native-installation.mjs failed with 1.');
        },
      })
    ).toThrow('failed with 1');
  });
});

describe('assessUpgrade', () => {
  it('has nothing to upgrade from for the first release of a product', () => {
    const asked: string[] = [];
    expect(
      assessUpgrade({
        plan: { previous: null },
        hasFileAt: (file) => {
          asked.push(file);
          return false;
        },
      })
    ).toEqual({ outcome: 'nothing', reason: '' });
    expect(asked).toEqual([]);
  });

  it('can prove when the release commit carries every script the proof runs', () => {
    const asked: string[] = [];
    expect(
      assessUpgrade({
        plan: { previous: 'v5.0.0-alpha.8' },
        hasFileAt: (file) => {
          asked.push(file);
          return true;
        },
      })
    ).toEqual({ outcome: 'proved', reason: '' });
    expect(asked).toEqual(
      PROOF_FILES.filter((file) => file !== 'verify-native-driver-upgrade.mjs').map(
        (file) => `typescript/scripts/${file}`
      )
    );
    expect(
      assessUpgrade({
        plan: { product: 'driver-herdr', previous: 'tmt-driver-herdr-v0.1.0-alpha.1' },
        hasFileAt: (file) => !file.endsWith('verify-native-driver-upgrade.mjs'),
      }).outcome
    ).toBe('predates');
  });

  it('names the first missing script and words the reason for the owner', () => {
    const missing = PROOF_FILES[1];
    const { outcome, reason } = assessUpgrade({
      plan: { previous: 'v5.0.0-alpha.8' },
      hasFileAt: (file) => !file.endsWith(missing),
    });
    expect(outcome).toBe('predates');
    expect(reason).toBe(
      `This release's commit has no ${missing}: it predates the automated upgrade proof, so prove the upgrade by hand, as the native release verification guide describes.`
    );
  });
});

describe('releaseCommit', () => {
  const commitOfTag = (tag: string) => (tag === 'v5.0.0-alpha.8' ? 'b'.repeat(40) : 'not a commit');

  it('is the commit a release points at, or its tag when it names a branch', () => {
    expect(
      releaseCommit({ release: release('v5.0.0-alpha.9', { draft: true }), commitOfTag })
    ).toBe(COMMIT);
    expect(
      releaseCommit({ release: release('v5.0.0-alpha.8', { sha: 'main' }), commitOfTag })
    ).toBe('b'.repeat(40));
  });

  it('refuses a draft that names a branch and a tag that is not a commit', () => {
    expect(() =>
      releaseCommit({
        release: release('v5.0.0-alpha.9', { draft: true, sha: 'main' }),
        commitOfTag,
      })
    ).toThrow('not a commit');
    expect(() =>
      releaseCommit({ release: release('v5.0.0-alpha.7', { sha: 'main' }), commitOfTag })
    ).toThrow('does not resolve to a commit');
  });
});

describe('ghAssetDownloader', () => {
  it('keeps reads without a recorded digest independent and shares nothing across fetches', () => {
    const directory = mkdtempSync(path.join(root, 'separate-fetches-'));
    const spawn = vi.fn(() => ({
      status: 0,
      stdout: Buffer.from('record'),
      stderr: Buffer.alloc(0),
    }));
    const options = { repository: 'tmt-ninja/tmt', spawn };
    const download = ghAssetDownloader(options);
    const record = { id: 42, name: 'tmt-release-record.json' };
    download(record, path.join(directory, 'first'));
    download(record, path.join(directory, 'second'));
    expect(spawn).toHaveBeenCalledTimes(2);
    const checked = { ...record, digest: digestOf('record') };
    download(checked, path.join(directory, 'third'));
    ghAssetDownloader(options)(checked, path.join(directory, 'fourth'));
    expect(spawn).toHaveBeenCalledTimes(4);
  });

  it('asks the asset endpoint for the bytes by id and writes them', () => {
    const seen: string[][] = [];
    const spawn = (_command: string, args: string[]) => {
      seen.push(args);
      if (!args.includes('--allow-escape-sequences'))
        throw new Error('the response contains terminal escape sequences');
      return { status: 0, stdout: Buffer.from([0, 255, 10, 65]), stderr: Buffer.from('') };
    };
    const file = path.join(mkdtempSync(path.join(root, 'download-')), 'archive');
    ghAssetDownloader({ repository: 'wkh237/tmt', spawn })({ id: 42, name: 'a.tar.gz' }, file);
    expect(seen).toEqual([
      [
        'api',
        '--allow-escape-sequences',
        '-H',
        'Accept: application/octet-stream',
        'repos/wkh237/tmt/releases/assets/42',
      ],
    ]);
    expect([...readFileSync(file)]).toEqual([0, 255, 10, 65]);
  });

  it('retries failed reads by the same id, keeps their errors and writes only successful bytes', () => {
    const file = path.join(mkdtempSync(path.join(root, 'download-')), 'archive');
    const env = { GH_TOKEN: 'inert-fixture' };
    const errors = ['HTTP 503', 'unexpected end of JSON input'];
    const waits: number[] = [];
    const lines: string[] = [];
    const writer = vi.spyOn(process.stderr, 'write').mockImplementation((line) => {
      lines.push(String(line));
      return true;
    });
    let calls = 0;
    const spawn = vi.fn((_command: string, _args: string[], _options: object) => {
      expect(existsSync(file)).toBe(false);
      const error = errors[calls++];
      return error
        ? { status: 1, stdout: Buffer.from('partial discarded'), stderr: Buffer.from(error) }
        : { status: 0, stdout: Buffer.from([0, 255, 10, 65]), stderr: Buffer.from('') };
    });
    try {
      ghAssetDownloader({ repository: 'wkh237/tmt', env, spawn, sleep: (ms) => waits.push(ms) })(
        { id: 42, name: 'a.tar.gz' },
        file
      );
      expect(spawn.mock.calls).toEqual(
        Array.from({ length: 3 }, () => [
          'gh',
          [
            'api',
            '--allow-escape-sequences',
            '-H',
            'Accept: application/octet-stream',
            'repos/wkh237/tmt/releases/assets/42',
          ],
          { env, encoding: 'buffer', timeout: 300_000, maxBuffer: 80 * 1024 * 1024 },
        ])
      );
      expect(waits).toEqual([1000, 2000]);
      expect(lines).toEqual([
        'Asset download attempt 1/3 failed: gh could not download a.tar.gz (1): HTTP 503\nRetrying in 1000 ms.\n',
        'Asset download attempt 2/3 failed: gh could not download a.tar.gz (1): unexpected end of JSON input\nRetrying in 2000 ms.\n',
      ]);
      expect([...readFileSync(file)]).toEqual([0, 255, 10, 65]);
    } finally {
      writer.mockRestore();
    }
  });

  it('exhausts three failed reads and preserves the last status and stderr', () => {
    const file = path.join(root, 'failed-download');
    const waits: number[] = [];
    const lines: string[] = [];
    let calls = 0;
    const spawn = vi.fn(() => {
      calls += 1;
      return {
        status: calls,
        stdout: Buffer.from('partial discarded'),
        stderr: Buffer.from(`failure ${calls}`),
      };
    });
    const writer = vi.spyOn(process.stderr, 'write').mockImplementation((line) => {
      lines.push(String(line));
      return true;
    });
    try {
      let caught: unknown;
      try {
        ghAssetDownloader({ repository: 'wkh237/tmt', spawn, sleep: (ms) => waits.push(ms) })(
          { id: 1, name: 'x' },
          file
        );
      } catch (failure) {
        caught = failure;
      }
      expect(caught).toBeInstanceOf(Error);
      expect(caught).toHaveProperty('message', 'gh could not download x (3): failure 3');
      expect(spawn).toHaveBeenCalledTimes(3);
      expect(waits).toEqual([1000, 2000]);
      expect(lines).toEqual([
        'Asset download attempt 1/3 failed: gh could not download x (1): failure 1\nRetrying in 1000 ms.\n',
        'Asset download attempt 2/3 failed: gh could not download x (2): failure 2\nRetrying in 2000 ms.\n',
      ]);
      expect(existsSync(file)).toBe(false);
    } finally {
      writer.mockRestore();
    }
  });

  it('preserves the original last spawn error object after exhausting acquisition retries', () => {
    const error = new Error('spawn ETIMEDOUT');
    const spawn = vi.fn(() => ({
      error,
      status: null,
      stdout: Buffer.from(''),
      stderr: Buffer.from(''),
    }));
    const sleep = vi.fn();
    const writer = vi.spyOn(process.stderr, 'write').mockImplementation(() => true);
    let caught: unknown;
    try {
      try {
        ghAssetDownloader({ repository: 'wkh237/tmt', spawn, sleep })(
          { id: 1, name: 'x' },
          path.join(root, 'spawn-error')
        );
      } catch (failure) {
        caught = failure;
      }
      expect(caught).toBe(error);
      expect(spawn).toHaveBeenCalledTimes(3);
      expect(sleep.mock.calls).toEqual([[1000], [2000]]);
    } finally {
      writer.mockRestore();
    }
  });

  it('does not retry successful acquisition whose bytes fail the staged digest', () => {
    const cli = release('v5.0.0-alpha.8');
    const spawn = vi.fn(() => ({
      status: 0,
      stdout: Buffer.from('wrong bytes'),
      stderr: Buffer.from(''),
    }));
    const sleep = vi.fn();
    const directory = mkdtempSync(path.join(root, 'wrong-download-'));
    expect(() =>
      stageRelease({
        download: ghAssetDownloader({ repository: 'wkh237/tmt', spawn, sleep }),
        release: cli,
        product: 'cli',
        target: TARGET,
        directory,
      })
    ).toThrow(`tmt-cli-${TARGET}.tar.gz of v5.0.0-alpha.8 does not match its recorded digest.`);
    expect(spawn).toHaveBeenCalledTimes(1);
    expect(sleep).not.toHaveBeenCalled();
    expect(readFileSync(path.join(directory, `tmt-cli-${TARGET}.tar.gz`), 'utf8')).toBe(
      'wrong bytes'
    );
  });

  it('records #2197 download retry policy coverage in the pre-merge tooling suite', () => {
    const read = (file: string) =>
      readFileSync(new URL(`../../../${file}`, import.meta.url), 'utf8');
    const manifest = JSON.parse(read('.github/release-parity.json'));
    expect(manifest.incidents['2197']).toEqual({
      release: {
        workflow: 'native-release-upgrade.yml',
        job: 'fetch',
        step: 'name:Download and check the release assets',
      },
      preMerge: [
        {
          workflow: 'ci.yml',
          job: 'unit-tooling',
          selection: { kind: 'ci-scope', output: 'native_scope', value: 'full' },
          coverage: 'policy',
          tests: ['typescript/test/tooling/release-upgrade.test.ts'],
        },
      ],
    });
    expect(() => checkReleaseParity(manifest, { read })).not.toThrow();
    delete manifest.incidents['2197'];
    expect(() => checkReleaseParity(manifest, { read })).toThrow(
      'release incidents: unmapped 2197'
    );
  });
});

describe('failureCause and combineFailures', () => {
  const trace = (error: string) =>
    `Run the proof\nnode:internal/process/execution:1\n    triggerUncaughtException(\n    ^\n\n${error}\n    at file:///x.mjs:1:1 {\n  code: 'ERR_ASSERTION'\n}\n\nNode.js v26.15.1\nverify-native-extension-upgrade.mjs failed with 1.\n`;

  it('takes the first error line a verifier threw, not the runner’s own closing line', () => {
    expect(failureCause(trace('Error: Native archive checksum mismatch'))).toBe(
      'Native archive checksum mismatch'
    );
    expect(
      failureCause(
        trace(
          'AssertionError [ERR_ASSERTION]: Packed command failed (exited 1, expected 0): tmt extension install ops: unrecognized subcommand ops\ncommand: x'
        )
      )
    ).toBe(
      'Packed command failed (exited 1, expected 0): tmt extension install ops: unrecognized subcommand ops'
    );
  });

  it('says so when the log shows no error, and keeps one bounded line of printable text', () => {
    // Only a line that starts with the error counts, not text that mentions one.
    expect(failureCause('expected output: Error: not thrown\nError: the real one\n')).toBe(
      'the real one'
    );
    expect(failureCause('Run the proof\nverify.mjs failed with 1.\n')).toBe(
      'the proof failed without an error message'
    );
    expect(failureCause('Error: a\u0007b\tc\u001b[31m red')).toBe('a b c [31m red');
    const long = failureCause(`Error: ${'x'.repeat(1000)}`);
    expect(long).toHaveLength(300);
    expect(long.endsWith('...')).toBe(true);
  });

  it('names each distinct cause once, with the hosts it happened on, sorted', () => {
    const ops = trace('Error: no ops command');
    expect(
      combineFailures([
        { target: 'x86_64-unknown-linux-musl', log: ops },
        { target: 'aarch64-apple-darwin', log: ops },
        { target: 'aarch64-unknown-linux-musl', log: trace('Error: a downgrade was accepted') },
      ])
    ).toBe(
      'no ops command (aarch64-apple-darwin, x86_64-unknown-linux-musl); a downgrade was accepted (aarch64-unknown-linux-musl)'
    );
    const many = combineFailures(
      Array.from({ length: 8 }, (_, index) => ({
        target: `host-${index}`,
        log: trace(`Error: cause number ${index} ${'y'.repeat(150)}`),
      }))
    );
    expect(many.length).toBeLessThanOrEqual(600);
  });
});

describe('release-upgrade.mjs', () => {
  function fakeGh(releases: DraftRelease[]) {
    const directory = mkdtempSync(path.join(root, 'cli-'));
    const bin = path.join(directory, 'bin');
    mkdirSync(bin);
    const calls = path.join(directory, 'gh-calls');
    writeFileSync(calls, '');
    writeExecutable(
      path.join(bin, 'gh'),
      `#!/usr/bin/env node
const [, , command, route, ...flags] = process.argv;
require('node:fs').appendFileSync(${JSON.stringify(calls)}, route + '\\n');
if (command !== 'api') process.exit(1);
if (route.startsWith('repos/wkh237/tmt/commits/')) {
  console.log('${'c'.repeat(40)}');
} else {
  const releases = ${JSON.stringify(releases)};
  const url = new URL(route, 'https://fixture.test');
  const size = Number(url.searchParams.get('per_page'));
  if (url.pathname !== '/repos/wkh237/tmt/releases' || url.searchParams.get('page') !== '1' ||
      ![1, 100].includes(size) || !flags.includes('--include')) process.exit(1);
  console.log('HTTP/2.0 200 OK');
  if (releases.length > size)
    console.log('Link: <https://fixture.test/releases?per_page=1&page=' + releases.length + '>; rel="last"');
  console.log();
  console.log(JSON.stringify(releases.slice(0, size)));
}
`,
      0o755
    );
    const output = path.join(directory, 'output');
    writeFileSync(output, '');
    const run = (args: string[], environment: Record<string, string> = {}) =>
      spawnSync('node', [script, ...args], {
        encoding: 'utf8',
        env: {
          PATH: `${bin}${path.delimiter}${process.env.PATH}`,
          GITHUB_REPOSITORY: 'wkh237/tmt',
          GITHUB_OUTPUT: output,
          ...environment,
        },
        timeout: 10_000,
      });
    return Object.assign(run, {
      output: () => readFileSync(output, 'utf8'),
      ghCalls: () => readFileSync(calls, 'utf8').split('\n').filter(Boolean),
    });
  }

  it('resolves the commit of a draft and of a published release', () => {
    const run = fakeGh([
      release('v5.0.0-alpha.9', { draft: true }),
      release('v5.0.0-alpha.8', { sha: 'main' }),
    ]);
    expect(run(['resolve', '--tag', 'v5.0.0-alpha.9']).status).toBe(0);
    expect(run.output()).toBe(`sha=${COMMIT}\n`);
    expect(run(['resolve', '--tag', 'v5.0.0-alpha.8']).status).toBe(0);
    expect(run.output()).toBe(`sha=${COMMIT}\nsha=${'c'.repeat(40)}\n`);
    expect(run(['resolve', '--tag', 'v1.0.0']).stderr).toContain('There is no release v1.0.0.');
  });

  it('fetches nothing for a first release, and proves offline without gh or a repository', () => {
    const run = fakeGh([release('tmt-ops-v0.1.0-alpha.1', { draft: true })]);
    const directory = path.join(root, 'none');
    const fetched = run([
      'fetch',
      '--product',
      'ops',
      '--tag',
      'tmt-ops-v0.1.0-alpha.1',
      '--directory',
      directory,
    ]);
    expect(fetched.status).toBe(0);
    expect(fetched.stderr).toContain('No published ops release precedes tmt-ops-v0.1.0-alpha.1');
    expect(JSON.parse(readFileSync(path.join(directory, 'plan.json'), 'utf8')).previous).toBeNull();
    const fetchCalls = run.ghCalls();
    expect(fetchCalls).toEqual([
      'repos/wkh237/tmt/releases?per_page=1&page=1',
      'repos/wkh237/tmt/releases?per_page=100&page=1',
    ]);

    // `prove` runs the release's own code: it must not need gh, a token or a repository.
    const offline = run(
      [
        'prove',
        '--product',
        'ops',
        '--tag',
        'tmt-ops-v0.1.0-alpha.1',
        '--target',
        TARGET,
        '--directory',
        directory,
      ],
      { GITHUB_REPOSITORY: '', GH_TOKEN: '' }
    );
    expect(offline.status).toBe(0);
    expect(offline.stderr).toContain('there is nothing to upgrade from');
    expect(run.ghCalls()).toEqual(fetchCalls);
  });

  it('names why the hosts failed from their logs, offline, and is empty when none failed', () => {
    const run = fakeGh([]);
    const logs = path.join(root, 'logs');
    for (const target of ['aarch64-apple-darwin', 'aarch64-unknown-linux-musl']) {
      mkdirSync(path.join(logs, `upgrade-proof-log-${target}`), { recursive: true });
      writeFileSync(
        path.join(logs, `upgrade-proof-log-${target}`, 'upgrade-proof.log'),
        'noise\nError: Native archive checksum mismatch\n  at x\n'
      );
    }
    mkdirSync(path.join(logs, 'unrelated'), { recursive: true });
    const failed = run(['reason', '--directory', logs], { GITHUB_REPOSITORY: '', GH_TOKEN: '' });
    expect(failed.status).toBe(0);
    expect(failed.stderr).toContain('The upgrade proof failed: Native archive checksum mismatch');
    expect(run.output()).toBe(
      'reason=Native archive checksum mismatch (aarch64-apple-darwin, aarch64-unknown-linux-musl)\n'
    );
    const none = run(['reason', '--directory', path.join(root, 'no-logs')]);
    expect(none.status).toBe(0);
    expect(run.output().endsWith('\nreason=\n')).toBe(true);
  });

  it('refuses missing options and an unknown command', () => {
    const run = fakeGh([]);
    expect(run(['prove', '--product', 'cli']).stderr).toContain('--tag is required.');
    expect(run(['bogus']).stderr).toContain(
      'Usage: release-upgrade.mjs resolve|fetch|assess|prove|acceptance|reason'
    );
  });
});

describe('REST evidence for a published CLI tag', () => {
  const registration = '3'.repeat(40);
  const driverSha = '8'.repeat(40);
  const published = release('v5.0.0-alpha.198', { sha: '9'.repeat(40) });
  const comparison = (status: string, mergeBase = registration) => ({
    status,
    base_commit: { sha: registration },
    merge_base_commit: { sha: mergeBase },
  });
  it.each([
    ['ahead', driverSha, registration],
    ['identical', registration, registration],
    ['behind', driverSha, driverSha],
    ['diverged', driverSha, '2'.repeat(40)],
  ])('reads exact tag commit then checks %s comparison evidence', (status, sha, mergeBase) => {
    const calls: { command: string; args: string[]; options: object }[] = [];
    const observe = ghCliAncestry({
      repository: 'fixture/repository',
      spawn: (command, args, options) => {
        calls.push({ command, args, options });
        return {
          status: 0,
          stdout: JSON.stringify(calls.length === 1 ? { sha } : comparison(status, mergeBase)),
        };
      },
    });
    expect(observe(published, registration)).toEqual({ sha, status });
    expect(calls.map((c) => [c.command, ...c.args])).toEqual([
      ['gh', 'api', 'repos/fixture/repository/commits/v5.0.0-alpha.198', '--jq', '{sha: .sha}'],
      [
        'gh',
        'api',
        `repos/fixture/repository/compare/${registration}...${sha}`,
        '--jq',
        '{status: .status, base_commit: {sha: .base_commit.sha}, merge_base_commit: {sha: .merge_base_commit.sha}}',
      ],
    ]);
    expect(calls.map((c) => c.options)).toEqual([
      expect.objectContaining({ timeout: 60_000, maxBuffer: 4 * 1024 * 1024 }),
      expect.objectContaining({ timeout: 60_000, maxBuffer: 4 * 1024 * 1024 }),
    ]);
  });
  it('requests compact evidence when unrelated REST patches exceed the output bound', () => {
    const patch = 'x'.repeat(4 * 1024 * 1024 + 1);
    const bodies = [
      { sha: driverSha, files: [{ patch }] },
      { ...comparison('ahead'), files: [{ patch }] },
    ];
    const filters = [
      '{sha: .sha}',
      '{status: .status, base_commit: {sha: .base_commit.sha}, merge_base_commit: {sha: .merge_base_commit.sha}}',
    ];
    let calls = 0;
    const observe = ghCliAncestry({
      repository: 'fixture/repository',
      spawn: (_, args, options) => {
        const index = calls++;
        expect(args.slice(-2)).toEqual(['--jq', filters[index]]);
        const bound = (options as { maxBuffer: number }).maxBuffer;
        expect(Buffer.byteLength(JSON.stringify(bodies[index]))).toBeGreaterThan(bound);
        // Fake gh emits the requested fields, never its large files/patches payload.
        const stdout = JSON.stringify(index === 0 ? { sha: driverSha } : comparison('ahead'));
        expect(Buffer.byteLength(stdout)).toBeLessThan(bound);
        return { status: 0, stdout };
      },
    });
    expect(observe(published, registration)).toEqual({ sha: driverSha, status: 'ahead' });
    expect(calls).toBe(2);
  });
  it.each([
    ['unknown status', comparison('unknown')],
    ['wrong base', { ...comparison('ahead'), base_commit: { sha: driverSha } }],
    ['wrong merge base', comparison('ahead', driverSha)],
    ['ancestor evidence absent', { status: 'behind', base_commit: { sha: registration } }],
    ['identical mismatch', comparison('identical')],
  ])('refuses %s', (_, response) => {
    let calls = 0;
    const observe = ghCliAncestry({
      repository: 'fixture/repository',
      spawn: () => ({
        status: 0,
        stdout: JSON.stringify(++calls === 1 ? { sha: driverSha } : response),
      }),
    });
    expect(() => observe(published, registration)).toThrow('Unknown REST CLI ancestry');
    expect(calls).toBe(2);
  });
  it('retries a transient compare failure without resolving the tag again', () => {
    const endpoints: string[] = [];
    const sleep = vi.fn();
    const observe = ghCliAncestry({
      repository: 'fixture/repository',
      sleep,
      spawn: (_, args) => {
        endpoints.push(args[1]);
        if (endpoints.length === 1)
          return { status: 0, stdout: JSON.stringify({ sha: driverSha }) };
        if (endpoints.length === 2) return { status: 1, stdout: '', stderr: 'HTTP 503' };
        return { status: 0, stdout: JSON.stringify(comparison('ahead')) };
      },
    });
    expect(observe(published, registration)).toEqual({ sha: driverSha, status: 'ahead' });
    const compare = `repos/fixture/repository/compare/${registration}...${driverSha}`;
    expect(endpoints).toEqual([
      'repos/fixture/repository/commits/v5.0.0-alpha.198',
      compare,
      compare,
    ]);
    expect(sleep.mock.calls).toEqual([[1000]]);
  });
  it.each(['tag', 'compare'])(
    'exhausts %s REST retries and reports the endpoint and last stderr',
    (phase) => {
      const endpoint =
        phase === 'tag' ? 'commits/v5.0.0-alpha.198' : `compare/${registration}...${driverSha}`;
      let failures = 0;
      const sleep = vi.fn();
      const spawn = vi.fn((_: string, args: string[]) => {
        if (args[1] === `repos/fixture/repository/${endpoint}`)
          return { status: 1, stdout: '', stderr: `  HTTP 503 on attempt ${++failures}\n` };
        return { status: 0, stdout: JSON.stringify({ sha: driverSha }) };
      });
      const observe = ghCliAncestry({ repository: 'fixture/repository', sleep, spawn });
      expect(() => observe(published, registration)).toThrow(
        new Error(`CLI ancestry REST read failed for ${endpoint} (1): HTTP 503 on attempt 3`)
      );
      expect(spawn).toHaveBeenCalledTimes(phase === 'tag' ? 3 : 4);
      expect(failures).toBe(3);
      expect(sleep.mock.calls).toEqual([[1000], [2000]]);
    }
  );
  it('does not retry a successful gh read with invalid JSON or a caller budget refusal', () => {
    const sleep = vi.fn();
    const badJson = vi.fn(() => ({ status: 0, stdout: '{' }));
    const refusal = vi.fn(() => {
      throw new Error('Declaration ancestry REST budget exceeded.');
    });
    const opts = { repository: 'fixture/repository', sleep };
    expect(() => ghCliAncestry({ ...opts, spawn: badJson })(published, registration)).toThrow(
      SyntaxError
    );
    expect(() => ghCliAncestry({ ...opts, spawn: refusal })(published, registration)).toThrow(
      'Declaration ancestry REST budget exceeded.'
    );
    expect(badJson).toHaveBeenCalledTimes(1);
    expect(refusal).toHaveBeenCalledTimes(1);
    expect(sleep).not.toHaveBeenCalled();
  });
  it.each(['main', [driverSha], null])(
    'refuses invalid tag commit %j and never asks compare',
    (sha) => {
      let calls = 0;
      const observe = ghCliAncestry({
        repository: 'fixture/repository',
        spawn: () => {
          calls += 1;
          return { status: 0, stdout: JSON.stringify({ sha }) };
        },
      });
      expect(() => observe(published, registration)).toThrow('no resolved commit');
      expect(calls).toBe(1);
    }
  );
  it('refuses draft/unknown publication and malformed registration before REST', () => {
    const observe = ghCliAncestry({
      repository: 'fixture/repository',
      spawn: () => {
        throw new Error('must not call REST');
      },
    });
    expect(() => observe({ ...published, draft: true }, registration)).toThrow('published release');
    expect(() =>
      observe({ ...published, draft: undefined } as unknown as DraftRelease, registration)
    ).toThrow('published release');
    expect(() => observe(published, 'main')).toThrow('registration SHA');
  });
  it('retains a subprocess error as unknown ancestry rather than using target_commitish', () => {
    const spawnError = new Error('request unavailable');
    const observe = ghCliAncestry({
      repository: 'fixture/repository',
      sleep: () => {},
      spawn: () => ({ error: spawnError, status: null, stdout: '' }),
    });
    expect(() => observe(published, registration)).toThrow('request unavailable');
  });
  it('maps #7241 to the frozen CLI selection step and the pre-merge retry cases', () => {
    const read = (file: string) =>
      readFileSync(new URL(`../../../${file}`, import.meta.url), 'utf8');
    const manifest = JSON.parse(read('.github/release-parity.json'));
    expect(manifest.incidents['7241']).toEqual({
      release: { workflow: 'native-release-bundle.yml', job: 'check', step: 'id:declaration' },
      preMerge: [
        {
          workflow: 'ci.yml',
          job: 'unit-tooling',
          selection: { kind: 'ci-scope', output: 'native_scope', value: 'full' },
          coverage: 'policy',
          tests: ['typescript/test/tooling/release-upgrade.test.ts'],
        },
      ],
    });
    expect(() => checkReleaseParity(manifest, { read })).not.toThrow();
    delete manifest.incidents['7241'];
    expect(() => checkReleaseParity(manifest, { read })).toThrow(
      'release incidents: unmapped 7241'
    );
  });
});
