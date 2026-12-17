import {
  cpSync,
  mkdtempSync,
  mkdirSync,
  readFileSync,
  readdirSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { spawnSync } from 'node:child_process';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { describe, expect, it } from 'vite-plus/test';
import { readCargoWorkspace } from '../../scripts/cargo-workspace.mjs';
import {
  parseComponentMap,
  releasedComponentsForPath,
  selectCiAreas,
  ownerOf,
  selectNativeScope,
} from '../../scripts/ci-scope.mjs';
import {
  affectedProducts,
  deriveEvidence,
  type ProjectItem,
  type Closing,
  type ClosingPr,
} from '../../scripts/project-release.mjs';
import { attributeCutCommits } from '../../scripts/release-cut.mjs';

const root = fileURLToPath(new URL('../../../', import.meta.url));
const { productOfComponent } = (await import(
  pathToFileURL(`${root}typescript/scripts/native-release-policy.mjs`).href
)) as { productOfComponent: (name: string) => string };
const source = readFileSync(`${root}.github/components.json`, 'utf8');
const map = parseComponentMap(source);
// The CLI is the Go tmt (#6938): release workspaces carry its Go closure. A synthetic one keeps
// this suite independent of the host Go toolchain; ci-scope.test.ts pins the real read.
const driver = {
  packages: ['go/cmd/tmt-driver-herdr'],
  embedded: ['go/cmd/tmt-driver-herdr/VERSION'],
};
const goTmt = { packages: ['go/cmd/tmt', ...driver.packages], embedded: driver.embedded };
const workspace = {
  packages: [],
  closure() {
    throw new Error('Go release consulted Cargo');
  },
  goSources: {
    'tmt-colab': {
      packages: ['go/cmd/tmt-colab', 'go/internal/colabmodel', 'go/internal/colabcmd'],
      embedded: [],
    },
    'tmt-remote': { packages: ['go/cmd/tmt-remote'], embedded: [] },
    cli: goTmt,
    digest: { packages: ['go/cmd/tmt-digest'], embedded: [] },
    'driver-herdr': driver,
    ops: { packages: ['go/cmd/tmt-ops'], embedded: [] },
  },
};

describe('Project-only never-shipped declarations', () => {
  it('preserves ownership, CI scope and cuts for the current map', () => {
    const original = JSON.parse(source);
    for (const component of Object.values(original.components) as Record<string, unknown>[]) {
      delete component.neverShippedPaths;
      delete component.generatedInputs;
    }
    const base = parseComponentMap(JSON.stringify(original));
    const files = runGitFiles();
    const paths = [...files, 'unmapped/input', 'extensions/tmt-colab/rust/tmt-colab/new-input'];
    for (const path of paths) {
      expect(ownerOf(path, map), path).toBe(ownerOf(path, base));
      expect(selectCiAreas([path], map), path).toEqual(selectCiAreas([path], base));
      expect(selectNativeScope([path], map), path).toBe(selectNativeScope([path], base));
    }
    const commits = [{ sha: 'a'.repeat(40), message: 'fix: changed input', files: paths }];
    for (const component of map.components.filter(
      (component) => component.package && component.release !== false
    )) {
      expect(
        attributeCutCommits(commits, map, productOfComponent(component.name), workspace)
      ).toEqual(attributeCutCommits(commits, base, productOfComponent(component.name), workspace));
    }
  });

  it.each([
    ['empty root', { root: '' }],
    ['absolute root', { root: '/tmp/tests' }],
    ['parent traversal', { root: 'rust/../tests' }],
    ['glob', { root: 'rust/**' }],
    ['backslash', { root: 'rust\\tests' }],
    ['empty reason', { reason: ' ' }],
  ])('refuses %s', (_label, patch) => {
    const invalid = JSON.parse(source);
    Object.assign(invalid.components.cli.neverShippedPaths[0], patch);
    expect(() => parseComponentMap(JSON.stringify(invalid))).toThrow();
  });

  it('keeps actual skills, build, app, dependency and undeclared inputs attributed', () => {
    for (const path of [
      'extensions/tmt-colab/skills/tmt-colab/SKILL.md',
      'extensions/tmt-colab/skills/tmt-colab/references/future.md',
      'go/scripts/build-colab.sh',
      'go/internal/ops/testdata/board/home/tests/oracle.json',
      'go/internal/clistyle/theme.go',
      'go/go.sum',
      'go/internal/colabcmd/VERSION',
      'go/cmd/tmt-colab/main.go',
      'extensions/tmt-colab/typescript/app/src/main.ts',
      'extensions/tmt-colab/typescript/colab-client/src/index.ts',
      'go/internal/colabmodel/object.go',
    ])
      expect(affectedProducts([path], map, workspace).products, path).toContain('colab');
    expect(
      affectedProducts(['rust/crates/tmt-invoke/src/lib.rs'], map, workspace).products
    ).not.toContain('colab');
  });
});

function runGitFiles(): string[] {
  const result = spawnSync('git', ['ls-files', '-z'], { cwd: root, encoding: 'utf8' });
  expect(result.status, result.stderr).toBe(0);
  return result.stdout.split('\0').filter(Boolean);
}
const sha = 'a'.repeat(40);
const colab = 'go/cmd/tmt-colab/main.go';
const cli = 'go/cmd/tmt/main.go';
// Cuts before retirement used closure-only roots to exclude deleted source trees.
const snapshot = JSON.parse(source);
snapshot.components.cli.go.closureOnly.push('rust/crates');
snapshot.components['tmt-colab'].go.closureOnly.push('extensions/tmt-colab/rust');
const transitionMap = parseComponentMap(JSON.stringify(snapshot));
it('keeps the frozen Rust baseline out of the historical Go Colab release closure', () => {
  const map = transitionMap;
  for (const path of [
    'extensions/tmt-colab/rust/tmt-colab/build.rs',
    'extensions/tmt-colab/rust/tmt-colab/Cargo.toml',
    'extensions/tmt-colab/rust/tmt-colab/src/main.rs',
    'extensions/tmt-colab/rust/tmt-colab-model/src/lib.rs',
  ]) {
    expect(releasedComponentsForPath(path, map, workspace), path).toEqual([]);
    expect(
      attributeCutCommits(
        [{ sha, message: 'test: baseline', files: [path] }],
        map,
        'colab',
        workspace
      )
    ).toEqual([]);
  }
});
it('adds Colab to the design bundle consumers without changing CLI ownership', () => {
  const path = 'design/systems/tmt-gui/generated/bundle.json';
  expect(releasedComponentsForPath(path, map, workspace).map((c) => c.name)).toEqual([
    'cli',
    'tmt-colab',
  ]);
  expect(affectedProducts([path], map, workspace).products).toEqual(['cli', 'colab']);
  for (const product of ['cli', 'colab'])
    expect(
      attributeCutCommits(
        [{ sha, message: 'fix: design bundle', files: [path] }],
        map,
        product,
        workspace
      )
    ).toHaveLength(1);
});
it.each([
  'go/internal/colabmodel/object.go',
  ...readdirSync(join(root, 'go/internal/colabcmd/templates')).map(
    (name) => 'go/internal/colabcmd/templates/' + name
  ),
])('attributes the Go Colab input %s to Colab alone', (path) => {
  expect(releasedComponentsForPath(path, map, workspace).map((c) => c.name)).toEqual(['tmt-colab']);
  expect(affectedProducts([path], map, workspace).products).toEqual(['colab']);
  expect(
    attributeCutCommits(
      [{ sha, message: 'fix: Colab input', files: [path] }],
      map,
      'colab',
      workspace
    )
  ).toHaveLength(1);
  expect(
    attributeCutCommits(
      [{ sha, message: 'fix: Colab input', files: [path] }],
      map,
      'cli',
      workspace
    )
  ).toEqual([]);
});
it('does not attribute a historical dev-only crate to CLI', () => {
  const map = transitionMap;
  const path = 'rust/crates/tmt-test-support/src/lib.rs';
  expect(releasedComponentsForPath(path, map, workspace).map((c) => c.name)).not.toContain('cli');
  expect(
    attributeCutCommits(
      [{ sha, message: 'fix: test helper', files: [path] }],
      map,
      'cli',
      workspace
    )
  ).toEqual([]);
});
it('preserves Herdr attribution and CI selection', () => {
  expect(affectedProducts(['go/cmd/tmt-driver-herdr/main.go'], map, workspace).products).toEqual([
    'cli',
    'driver-herdr',
  ]);
  const before = JSON.parse(source);
  delete before.components['browser-addon'].releaseStatus;
  delete before.components['colab-app'].releaseConsumers;
  delete before.components['colab-client'].releaseConsumers;
  // Release ownership must not change CI selection, including the pre-activation map.
  before.components['tmt-colab'].release = false;
  before.components['tmt-remote'].release = false;
  const paths = [cli, colab, 'extensions/tmt-colab/typescript/app/src/main.ts'];
  expect(selectCiAreas(paths, map)).toEqual(
    selectCiAreas(paths, parseComponentMap(JSON.stringify(before)))
  );
});
it('attributes embedded app changes to Colab, rejecting invalid marker combinations', () => {
  expect(
    affectedProducts(['extensions/tmt-colab/typescript/app/src/main.ts'], map, workspace)
  ).toEqual({ products: ['colab'], unpublished: [] });
  for (const patch of [
    { releaseStatus: 'unknown' },
    { release: true, releaseStatus: 'never' },
    { releaseStatus: 'never', releaseConsumers: ['cli'] },
  ]) {
    const value = JSON.parse(source);
    Object.assign(value.components['browser-addon'], patch);
    expect(() => parseComponentMap(JSON.stringify(value))).toThrow();
  }
});

it('attributes shared token changes to CLI and embedded Colab and Remote consumers', () => {
  const path = 'design/tokens/tokens.json';
  expect(affectedProducts([path], map, workspace)).toEqual({
    products: ['cli', 'colab', 'remote'],
    unpublished: [],
  });
  for (const product of ['cli', 'colab', 'remote']) {
    expect(
      attributeCutCommits(
        [{ sha, message: 'fix: shared tokens', files: [path] }],
        map,
        product,
        workspace
      )
    ).toHaveLength(1);
  }
  expect(affectedProducts(['design/tokens-other/tokens.json'], map, workspace).products).toEqual([
    'cli',
  ]);
});

describe('explicit private delivery status', () => {
  const item = { content: { id: 'issue' } } as ProjectItem;
  const closing: Closing = {
    prs: new Map([['pr', { number: 1, mergeCommit: { oid: sha } } as ClosingPr]]),
    issues: new Map([['issue', new Set(['pr'])]]),
  };
  const parked = JSON.parse(source);
  parked.components['browser-addon'].releaseStatus = 'never';
  parked.components['tmt-colab'].release = false;
  parked.components['tmt-colab'].releaseStatus = 'parked';
  const parkedColab = parseComponentMap(JSON.stringify(parked));
  const evidence = (paths: string[], componentMap = parkedColab) =>
    deriveEvidence(
      [item],
      closing,
      () => [],
      { paths: () => paths, containingTags: () => new Set() },
      componentMap,
      workspace
    ).get('issue');
  it('marks an explicitly never-shipped leaf Done with no release evidence', () => {
    expect(evidence(['extensions/tmt-remote/typescript/browser-addon/a.ts'])).toMatchObject({
      status: 'Done',
      text: '',
      waiting: [],
    });
  });
  it('marks Colab-only waits Done with the agreed note', () => {
    expect(evidence([colab])).toMatchObject({
      status: 'Done',
      text: 'ships with the first Colab release',
      waiting: ['Awaiting colab'],
    });
  });
  it('names each parked product actually waited on without adding unrelated parked products', () => {
    const value = structuredClone(parked);
    value.components['tmt-remote'].release = false;
    value.components['tmt-remote'].releaseStatus = 'parked';
    const parkedMap = parseComponentMap(JSON.stringify(value));
    const remote = 'go/cmd/tmt-remote/main.go';
    expect(evidence([remote], parkedMap)).toMatchObject({
      status: 'Done',
      text: 'ships with the first Remote release',
      waiting: ['Awaiting remote'],
    });
    expect(evidence([colab], parkedMap)?.text).toBe('ships with the first Colab release');
    expect(evidence([remote, colab], parkedMap)).toMatchObject({
      status: 'Done',
      text: 'ships with the first Colab release\nships with the first Remote release',
      waiting: ['Awaiting colab', 'Awaiting remote'],
    });
    expect(evidence([remote, cli], parkedMap)).toMatchObject({
      status: 'Merged',
      text: '',
    });
  });
  it('retains published CLI evidence when Colab is the sole remaining wait', () => {
    const row = deriveEvidence(
      [item],
      closing,
      () => [Date.parse('2026-10-03T00:00:00Z')],
      {
        paths: () => [cli, colab],
        containingTags: () => new Set(['v5.0.0-alpha.1']),
      },
      parkedColab,
      workspace
    ).get('issue');
    expect(row).toMatchObject({
      status: 'Done',
      text: 'tmt-cli 5.0.0-alpha.1\nships with the first Colab release',
      waiting: ['Awaiting colab'],
    });
  });
  it('keeps Colab plus CLI awaiting Merged', () => {
    expect(evidence([cli, colab])).toMatchObject({
      status: 'Merged',
      text: '',
      waiting: ['Awaiting cli', 'Awaiting colab'],
    });
  });
  it.each(['go/cmd/tmt-colab/main.go', 'go/cmd/tmt-remote/main.go'])(
    'keeps activated products Merged until their containing release publishes: %s',
    (path) => {
      expect(evidence([path], map)?.status).toBe('Merged');
    }
  );
  it('does not turn missing path evidence into Done', () => {
    expect(evidence([])?.status).toBe('Merged');
  });
});

// Exercise the actual cut entry point: Cargo reads an exported ref, and both successful
// planning and offline acquisition failure remove the exported checkout.
it.each([false, true])(
  'cleans the immutable cut checkout (offline cache unavailable: %s)',
  (missingCache) => {
    const directory = realpathSync(mkdtempSync(join(tmpdir(), 'tmt-cut-entry-')));
    try {
      const checkout = join(directory, 'checkout');
      mkdirSync(join(checkout, 'rust/src'), { recursive: true });
      mkdirSync(join(checkout, '.github'));
      // Use the actual entry point and imports in a small independent checkout.
      cpSync(join(root, 'typescript/scripts'), join(checkout, 'typescript/scripts'), {
        recursive: true,
      });
      symlinkSync(
        join(root, 'typescript/node_modules'),
        join(checkout, 'typescript/node_modules'),
        'dir'
      );
      cpSync(
        join(root, 'typescript/test/fixtures/cargo/rust-toolchain.toml'),
        join(checkout, 'rust/rust-toolchain.toml')
      );
      writeFileSync(
        join(checkout, '.github/components.json'),
        JSON.stringify({
          components: { cli: { package: 'tmt-cli', release: true, owns: ['rust/**'] } },
        })
      );
      const git = (args: string[], cwd = checkout) => {
        const result = spawnSync('git', args, { cwd, encoding: 'utf8', timeout: 10_000 });
        expect(result.status, result.stderr).toBe(0);
        return result.stdout.trim();
      };
      const commit = (cwd: string, files: string[]) => {
        git(['init', '--quiet'], cwd);
        git(['add', ...files], cwd);
        git(
          [
            '-c',
            'user.name=TMT Test',
            '-c',
            'user.email=test@example.invalid',
            '-c',
            'commit.gpgsign=false',
            'commit',
            '--quiet',
            '-m',
            'fixture\n\nCo-authored-by: Codex <codex@openai.com>',
          ],
          cwd
        );
      };
      // Seed a private cache from a file-only Git dependency. No registry or runner cache
      // is needed, and a second empty CARGO_HOME must still fail locked offline resolution.
      const dependency = join(directory, 'dependency');
      mkdirSync(join(dependency, 'src'), { recursive: true });
      writeFileSync(
        join(dependency, 'Cargo.toml'),
        '[package]\nname = "fixture-dep"\nversion = "0.1.0"\nedition = "2024"\n'
      );
      writeFileSync(join(dependency, 'src/lib.rs'), '');
      commit(dependency, ['Cargo.toml', 'src']);
      const cargoHome = join(directory, 'cached-cargo-home');
      writeFileSync(
        join(checkout, 'rust/Cargo.toml'),
        '[package]\nname = "tmt-cli"\nversion = "0.1.0"\nedition = "2024"\n[dependencies]\nfixture-dep = { git = "' +
          pathToFileURL(dependency).href +
          '" }\n'
      );
      writeFileSync(join(checkout, 'rust/src/lib.rs'), 'pub fn fixture() {}\n');
      const locked = spawnSync('cargo', ['generate-lockfile'], {
        cwd: join(checkout, 'rust'),
        env: { ...process.env, CARGO_HOME: cargoHome },
        encoding: 'utf8',
        timeout: 30_000,
      });
      expect(locked.status, locked.stderr).toBe(0);
      commit(checkout, ['rust', '.github/components.json']);
      const cut = git(['rev-parse', 'HEAD']);
      git(['update-ref', 'refs/remotes/origin/main', cut]);
      // Reading the running checkout instead of the captured commit would fail.
      writeFileSync(join(checkout, 'rust/Cargo.toml'), 'invalid current checkout manifest\n');
      const snapshot = join(directory, 'metadata.json');
      writeFileSync(
        snapshot,
        JSON.stringify({
          schema: 1,
          repository: 'pj-tmt/tmt',
          cut,
          draftVisibility: 'trusted',
          releases: [],
          runs: [],
        })
      );
      const temporary = join(directory, 'temporary');
      mkdirSync(temporary);
      // Resolve Apple's Git shim before changing TMPDIR: xcrun cache initialization
      // otherwise emits unrelated diagnostics inside the strict command runner.
      const selectedGit =
        process.platform === 'darwin'
          ? spawnSync('xcrun', ['--find', 'git'], { encoding: 'utf8', timeout: 30_000 })
          : undefined;
      if (selectedGit) expect(selectedGit.status).toBe(0);
      const env = {
        ...process.env,
        TMPDIR: temporary,
        CARGO_HOME: cargoHome,
        PATH: selectedGit
          ? `${dirname(selectedGit.stdout.trim())}:${process.env.PATH}`
          : process.env.PATH,
      };
      if (missingCache)
        Object.assign(env, {
          CARGO_HOME: join(directory, 'empty-cargo-home'),
          CARGO_NET_OFFLINE: 'true',
        });
      const result = spawnSync(
        process.execPath,
        [join(checkout, 'typescript/scripts/release-cut.mjs'), snapshot],
        { cwd: checkout, env, encoding: 'utf8', timeout: 60_000, maxBuffer: 2 * 1024 * 1024 }
      );
      if (missingCache) {
        expect(result.status).toBe(1);
        expect(result.stderr).toContain('offline');
      } else {
        expect(result.status, result.stderr).toBe(0);
        expect(JSON.parse(result.stdout).cut).toBe(cut);
      }
      expect(readdirSync(temporary)).toEqual([]);
    } finally {
      rmSync(directory, { recursive: true, force: true });
    }
  },
  70_000
);

it('cuts Remote from its Go command and excludes the historical Rust objects leaf', () => {
  const map = transitionMap;
  const leaf = 'rust/crates/tmt-extension-objects/src/lib.rs';
  const command = 'go/cmd/tmt-remote/main.go';
  // Project still records the repository owner. Neither Go archive consumes this leaf.
  expect(affectedProducts([leaf], map, workspace).products).toEqual(['cli']);
  expect(releasedComponentsForPath(leaf, map, workspace)).toEqual([]);
  const cuts = (path: string) =>
    attributeCutCommits(
      [{ sha, message: 'fix: objects', files: [path] }],
      map,
      'remote',
      workspace
    );
  expect(cuts(leaf)).toEqual([]);
  expect(cuts(command)).toHaveLength(1);
});

describe('historical Cargo extension objects leaf attribution', () => {
  const historical = JSON.parse(source);
  historical.components.cli.excludes.push('rust/crates/tmt-extension-objects');
  historical.components['tmt-remote'].selectedBy.push('rust/crates/tmt-extension-objects/**');
  delete historical.components['tmt-remote'].go;
  delete historical.components['tmt-colab'].go;
  const map = parseComponentMap(JSON.stringify(historical));
  const leaf = 'rust/crates/tmt-extension-objects';
  const sources = `${leaf}/src/lib.rs`;
  const members = {
    'tmt-cli': 'rust/crates/tmt-cli',
    'tmt-remote': 'extensions/tmt-remote/rust/tmt-remote',
    'tmt-colab': 'extensions/tmt-colab/rust/tmt-colab',
    'tmt-digest': 'stubs/tmt-digest',
    'tmt-office': 'extensions/tmt-office/rust/tmt-office',
    'tmt-ops': 'stubs/tmt-ops',
    'tmt-driver-herdr': 'drivers/herdr/rust/tmt-driver-herdr',
    'tmt-extension-objects': leaf,
  };
  type Edge = [consumer: string, kind: 'normal' | 'build' | 'dev'];
  // Synthetic `cargo metadata`: each edge is a consumer's dependency on the leaf.
  const worldOf = (edges: Edge[]) => ({
    goSources: {
      'tmt-remote': { packages: ['go/cmd/tmt-remote'], embedded: [] },
      cli: goTmt,
      digest: { packages: ['go/cmd/tmt-digest'], embedded: [] },
      'driver-herdr': driver,
      ops: { packages: ['go/cmd/tmt-ops'], embedded: [] },
    },
    ...readCargoWorkspace('/world', {
      runner: () =>
        JSON.stringify({
          workspace_members: Object.keys(members),
          packages: Object.entries(members).map(([name, dir]) => ({
            id: name,
            name,
            version: '0.0.0',
            manifest_path: `/world/${dir}/Cargo.toml`,
            targets: [],
            dependencies: edges
              .filter(([consumer]) => consumer === name)
              .map(([, kind]) => ({
                path: `/world/${leaf}`,
                kind: kind === 'normal' ? null : kind,
              })),
          })),
        }),
    }),
  });
  const productsOf = (path: string, edges: Edge[]) =>
    affectedProducts([path], map, worldOf(edges)).products;
  const cutsOf = (path: string, product: string, edges: Edge[]) =>
    attributeCutCommits(
      [{ sha, message: 'fix: leaf', files: [path] }],
      map,
      product,
      worldOf(edges)
    ).length;

  const rows: [string, Edge[], string[], Record<string, number>][] = [
    ['no consumer', [], ['remote'], { remote: 0, colab: 0, cli: 0 }],
    ['Remote normal', [['tmt-remote', 'normal']], ['remote'], { remote: 1, colab: 0, cli: 0 }],
    ['Remote build', [['tmt-remote', 'build']], ['remote'], { remote: 1, colab: 0, cli: 0 }],
    [
      'Remote and Colab',
      [
        ['tmt-remote', 'normal'],
        ['tmt-colab', 'normal'],
      ],
      ['colab', 'remote'],
      { remote: 1, colab: 1, cli: 0 },
    ],
    [
      'Colab build only',
      [['tmt-colab', 'build']],
      ['colab', 'remote'],
      { remote: 0, colab: 1, cli: 0 },
    ],
    ['dev-only Colab', [['tmt-colab', 'dev']], ['remote'], { remote: 0, colab: 0, cli: 0 }],
  ];
  it.each(rows)('attributes the leaf with %s', (_name, edges, products, cuts) => {
    expect(productsOf(sources, edges)).toEqual(products);
    for (const [product, count] of Object.entries(cuts))
      expect(cutsOf(sources, product, edges), product).toBe(count);
  });

  it('keeps a prefix-sharing path with CLI and releases the historical leaf with both consumers', () => {
    expect(productsOf(`${leaf}-other/src/lib.rs`, [['tmt-colab', 'normal']])).toEqual(['cli']);
    const workspace = worldOf([
      ['tmt-colab', 'normal'],
      ['tmt-remote', 'normal'],
    ]);
    expect(affectedProducts([sources], map, workspace).products).toEqual(['colab', 'remote']);
    // Both normal consumers release when their shared object-channel leaf changes.
    expect(
      releasedComponentsForPath(sources, map, workspace).map((component) => component.name)
    ).toEqual(['tmt-colab', 'tmt-remote']);
  });
});
