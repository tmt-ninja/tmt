import { fileURLToPath } from 'node:url';
import { spawnSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync, readFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { describe, expect, it } from 'vite-plus/test';
import { componentMap, releasedComponentNamesOfPath } from '../../scripts/ci-scope.mjs';
import {
  activeProducts,
  runReleaseRehearsal,
  selectReleaseRehearsal,
} from '../../scripts/release-rehearsal.mjs';
import { parseIndexKeys, verifyIndexSignature } from '../../scripts/release-index.mjs';
import { writeRecordFixture } from '../support/release-record-fixture.js';

const map = componentMap();
const all = ['cli', 'digest', 'driver-herdr', 'ops', 'page', 'remote'];
const select = (...paths: string[]) => selectReleaseRehearsal(paths, map);

describe('active products', () => {
  it('selects active Ops, keeps a blocked fixture excluded and never selects retired Squad', () => {
    expect(activeProducts(map)).toContain('ops');
    expect(activeProducts(map)).not.toContain('squad');
    const blocked = {
      ...map,
      components: map.components.map((component) =>
        component.name === 'ops' ? { ...component, release: false } : component
      ),
    };
    expect(activeProducts(blocked)).not.toContain('ops');
    expect(selectReleaseRehearsal(['go/internal/ops/VERSION'], blocked)).toEqual([]);
    expect(selectReleaseRehearsal(['go/internal/remotecmd/VERSION'], map)).toEqual(['remote']);
    expect(selectReleaseRehearsal(['go/internal/digestcmd/VERSION'], map)).toEqual(['digest']);
    expect(selectReleaseRehearsal(['go/internal/ops/VERSION'], map)).toEqual(['ops']);
  });
  it('lists released native products from the component map, not parked or private ones', () => {
    expect(activeProducts(map)).toEqual(all);
  });
  it('uses the same Go driver in standalone and CLI archives', () => {
    expect(map.components.find(({ name }) => name === 'driver-herdr')?.go?.commands).toEqual([
      './cmd/tmt-driver-herdr',
    ]);
    expect(map.components.find(({ name }) => name === 'cli')?.go?.commands).toContain(
      './cmd/tmt-driver-herdr'
    );
  });
});

describe('release rehearsal selection', () => {
  it('rehearses Digest for a changed or removed pricing source, including a move from its fixed path', () => {
    expect(select('extensions/tmt-digest/pricing/pricing-v2.json')).toEqual(['digest']);
    expect(
      select(
        'extensions/tmt-digest/pricing/pricing-v2.json',
        'extensions/tmt-digest/pricing/moved.json'
      )
    ).toEqual(['digest']);
    const blocked = {
      ...map,
      components: map.components.map((component) =>
        component.name === 'digest' ? { ...component, release: false } : component
      ),
    };
    expect(
      selectReleaseRehearsal(['extensions/tmt-digest/pricing/pricing-v2.json'], blocked)
    ).toEqual([]);
  });
  it.each([
    'go/cmd/release-version/main.go',
    'go/scripts/archive/NATIVE-INSTALL.md',
    'typescript/scripts/bundled-license-policy.toml',
    'dist-workspace.toml',
    'typescript/pnpm-lock.yaml',
    '.github/components.json',
    '.github/release-parity.json',
    '.github/workflows/native-release-prepare.yml',
    '.github/workflows/native-release-bundle.yml',
    '.github/workflows/native-release-upgrade.yml',
    '.github/workflows/native-release-upgrade-prove.yml',
    '.github/workflows/release-rehearsal.yml',
    '.github/actions/checkout-release-source/action.yml',
    '.github/actions/inject-release-version/action.yml',
    '.github/actions/setup-tooling/action.yml',
    '.github/actions/setup-go-toolchain/action.yml',
    '.github/actions/setup-node-toolchain/action.yml',
    '.github/actions/fill-tool-cache/action.yml',
    '.github/actions/fetch-pinned-archive/action.yml',
    '.github/actions/fetch-pinned-archive/download.sh',
    'scripts/build-native-artifact.sh',
    'scripts/run-native-verification.sh',
    'typescript/scripts/verify-native-notices.mjs',
    'typescript/scripts/release-version-injection.mjs',
    'typescript/scripts/native-application-schema.mjs',
    'typescript/scripts/release-upgrade.mjs',
    'typescript/scripts/release-draft-assets.mjs',
    'typescript/scripts/release-rehearsal-build.mjs',
    'typescript/scripts/publication-gates.mjs',
    'typescript/scripts/publication-colab.mjs',
    'typescript/scripts/colab-acceptance-report.mjs',
    'typescript/scripts/verify-native-installation.mjs',
    'typescript/scripts/verify-native-extension-upgrade.mjs',
    'typescript/scripts/native-artifact-policy.mjs',
    'typescript/scripts/native-runtime-proof.mjs',
  ])('rehearses every active product for the shared release input %s', (changed) => {
    expect(select(changed)).toEqual(all);
  });

  it('attributes the shared direct Remote SDK to both released consumers', () => {
    const changed = 'extensions/tmt-remote/typescript/remote-client/src/browser.ts';
    expect([...releasedComponentNamesOfPath(changed, map)].sort()).toEqual([
      'tmt-page',
      'tmt-remote',
    ]);
    expect(select(changed)).toEqual([]);
  });

  it.each([
    ['go/internal/remotecmd/VERSION', ['remote']],
    ['go/internal/pagecmd/VERSION', ['page']],
    ['go/scripts/build-colab.sh', ['page']],
    ['go/scripts/page-upgrade.go', ['page']],
    ['go/internal/digestcmd/VERSION', ['digest']],
    ['go/internal/ops/VERSION', ['ops']],
    ['go/cmd/tmt-driver-herdr/VERSION', ['cli', 'driver-herdr']],
  ])('attributes the product input %s to its product only', (changed, products) => {
    expect(select(changed)).toEqual(products);
  });

  it.each([
    'go/internal/adapters/install/native_handoff.go',
    'go/internal/adapters/release/upgrade_archive_test.go',
    'go/internal/adapters/release/upgrade_source_test.go',
    'go/internal/adapters/install/upgrade_test.go',
    'go/internal/adapters/install/guidance_refresh.go',
    'go/internal/adapters/skills/assets.go',
    'go/internal/adapters/skills/assets_test.go',
    'go/internal/cli/upgrade_entry.go',
    'go/internal/cli/upgrade_integrations.go',
    'go/internal/cli/upgrade_preview.go',
  ])('rehearses only CLI for the upgrade-proof owner %s', (changed) => {
    expect(select(changed)).toEqual(['cli']);
  });

  it('unions upgrade proof with an extension version and keeps shared inputs conservative', () => {
    const upgrade = 'go/internal/adapters/install/upgrade_test.go';
    expect(select(upgrade, 'go/internal/pagecmd/VERSION')).toEqual(['cli', 'page']);
    expect(select(upgrade, 'typescript/scripts/bundled-license-policy.toml')).toEqual(all);
  });

  it('does not activate a blocked CLI through an upgrade path', () => {
    const blocked = {
      ...map,
      components: map.components.map((component) =>
        component.name === 'cli' ? { ...component, release: false } : component
      ),
    };
    expect(selectReleaseRehearsal(['go/internal/cli/upgrade_entry.go'], blocked)).toEqual([]);
  });

  it.each([
    // Bundled frontend sources are checked by their own jobs; alone they never select a rehearsal.
    'extensions/tmt-page/typescript/app/src/main.ts',
    'extensions/tmt-page/typescript/colab-client/src/index.ts',
    'extensions/tmt-office/typescript/apps/office/src/App.tsx',
    'go/cmd/tmt/main.go',
    'go/internal/cli/upgrade_entry.go.backup',
    'go/internal/cli/upgrade_other/tests.go',
    'go/internal/adapters/install_other/mod.go',
    'go/internal/adapters/skills_other/refresh.go',
    'go/internal/adapters/process/run.go',
    'extensions/tmt-page/rust/tmt-page/src/main.rs',
    'rust/Cargo.lock',
    'rust/Cargo.toml',
    'rust/rust-toolchain.toml',
    'rust/about.toml',
    'rust/licenses/Apache-2.0.txt',
    'rust/crates/tmt-invoke/Cargo.toml',
    'extensions/tmt-page/rust/tmt-page/Cargo.toml',
    'extensions/tmt-ops/Cargo.toml',
    'typescript/test/fixtures/cargo/rust-toolchain.toml',
    'docs/guide.md',
    'site/src/index.md',
    'typescript/test/tooling/ci-scope.test.ts',
    '.github/workflows/release.yml',
  ])('selects nothing for %s', (changed) => {
    expect(select(changed)).toEqual([]);
  });

  it('keeps a frontend edit from hiding a release input in the same change', () => {
    expect(
      select('extensions/tmt-page/typescript/app/src/main.ts', 'go/internal/pagecmd/VERSION')
    ).toEqual(['page']);
    expect(
      select(
        'extensions/tmt-page/typescript/app/src/main.ts',
        'typescript/scripts/bundled-license-policy.toml'
      )
    ).toEqual(all);
  });

  it('stays conservative for an empty change list', () => {
    expect(select()).toEqual(all);
  });
});

describe('selection from a real git diff', () => {
  function diffRepository(changes: string[]) {
    const directory = mkdtempSync(path.join(tmpdir(), 'tmt-rehearsal-select-'));
    const env = { ...process.env, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_SYSTEM: '/dev/null' };
    const git = (args: string[]) => {
      const result = spawnSync('git', args, { cwd: directory, env, encoding: 'utf8' });
      if (result.status !== 0) throw new Error(result.stderr);
      return result.stdout.trim();
    };
    try {
      git(['init', '-q']);
      const commit = (file: string, text: string) => {
        mkdirSync(path.dirname(path.join(directory, file)), { recursive: true });
        writeFileSync(path.join(directory, file), text);
        git(['add', '.']);
        git(['-c', 'user.name=T', '-c', 'user.email=t@t', 'commit', '-q', '-m', file]);
        return git(['rev-parse', 'HEAD']);
      };
      const base = commit('README.md', 'base');
      let head = base;
      for (const file of changes) head = commit(file, `change ${file}`);
      const out: string[] = [];
      runReleaseRehearsal(['select', base, head], {
        cwd: directory,
        stdout: { write: (text) => out.push(text) },
        stderr: { write: () => true },
      });
      return out.join('');
    } finally {
      rmSync(directory, { recursive: true, force: true });
    }
  }
  it('emits the selection outputs for a shared input, a frontend-only change and a product manifest', () => {
    expect(diffRepository(['typescript/scripts/bundled-license-policy.toml'])).toBe(
      `release_rehearsal=true\nrelease_rehearsal_products=${JSON.stringify(all)}\n`
    );
    expect(diffRepository(['extensions/tmt-page/typescript/app/src/main.ts'])).toBe(
      'release_rehearsal=false\nrelease_rehearsal_products=[]\n'
    );
    expect(diffRepository(['go/internal/adapters/install/upgrade_test.go'])).toBe(
      'release_rehearsal=true\nrelease_rehearsal_products=["cli"]\n'
    );
    expect(diffRepository(['go/internal/remotecmd/VERSION'])).toBe(
      'release_rehearsal=true\nrelease_rehearsal_products=["remote"]\n'
    );
  });
  it('lists every active product for the nightly run and rejects other arguments', () => {
    const out: string[] = [];
    runReleaseRehearsal(['all'], {
      cwd: '.',
      stdout: { write: (text) => out.push(text) },
      stderr: { write: () => true },
    });
    // The same output shape as `select`, so one workflow job serves push and nightly runs.
    expect(out.join('')).toBe(
      `release_rehearsal=true\nrelease_rehearsal_products=${JSON.stringify(all)}\n`
    );
    for (const args of [[], ['select'], ['select', 'a'], ['other']])
      expect(() =>
        runReleaseRehearsal(args, {
          cwd: '.',
          stdout: { write: () => true },
          stderr: { write: () => true },
        })
      ).toThrow('Usage');
  });
});

describe('shared release runtime proof contracts (#6052)', () => {
  it('uses the release expectations to refuse missing Remote commands and Pages references', async () => {
    const { assertRemoteCommands, assertColabReferences, readColabReferences } = (await import(
      new URL('../../scripts/native-runtime-proof.mjs', import.meta.url).href
    )) as {
      assertRemoteCommands: (help: string, subject?: string) => void;
      assertColabReferences: (
        skill: string,
        references: Record<string, string>,
        subject?: string
      ) => string[];
      readColabReferences: (root: string, rootSkill?: string) => Record<string, string>;
    };
    expect(() => assertRemoteCommands('  serve  Serve\n  pair  Pair')).not.toThrow();
    expect(() => assertRemoteCommands('  pair  Pair')).toThrow('missing serve');
    expect(() => assertRemoteCommands('  serve  Serve')).toThrow('missing pair');
    const source = path.resolve(import.meta.dirname, '../../../extensions/tmt-page');
    const references = readColabReferences(source);
    const skill = readFileSync(path.join(source, 'skills/tmt-page/SKILL.md'), 'utf8');
    expect(skill).toMatch(/^---\nname: tmt-page\n/);
    expect(Object.keys(references)).toEqual(['tmt-design-system']);
    expect(() => assertColabReferences(skill, references)).not.toThrow();
    const archive = mkdtempSync(path.join(tmpdir(), 'old-page-skill-'));
    try {
      const old = path.join(archive, 'skills', 'tmt-colab');
      mkdirSync(path.join(old, 'references'), { recursive: true });
      writeFileSync(path.join(old, 'SKILL.md'), 'Read `tmt colab skill editing`.');
      writeFileSync(path.join(old, 'references', 'editing.md'), 'Earlier guide');
      const previous = readColabReferences(archive, 'tmt-colab');
      expect(previous).toEqual({ editing: 'Earlier guide' });
      expect(
        assertColabReferences(readFileSync(path.join(old, 'SKILL.md'), 'utf8'), previous)
      ).toEqual(['editing']);
    } finally {
      rmSync(archive, { recursive: true, force: true });
    }
    const missing = { ...references };
    delete missing['tmt-design-system'];
    expect(() =>
      assertColabReferences('Read `tmt page skill tmt-design-system`.', missing)
    ).toThrow('tmt-design-system');
    expect(() => assertColabReferences(skill, { ...references, unmentioned: 'bytes' })).toThrow(
      'unmentioned'
    );
  });

  it('keeps both callers on the same archive proof owner; routing mutations refuse', () => {
    const read = (name: string) =>
      readFileSync(new URL(`../../../.github/workflows/${name}`, import.meta.url), 'utf8');
    const owner = read('native-release-prepare.yml');
    const guard = (caller: string, shared: string) => {
      expect(caller).toContain('uses: ./.github/workflows/native-release-prepare.yml');
      const verify = shared.split('\n  verify:\n')[1].split(/\n  [a-z][a-z-]*:\n/)[0];
      expect(verify).toContain(
        'Execute final archive and bootstrap with the matching target process'
      );
      expect(verify).toContain(
        'node typescript/scripts/verify-native-artifact.mjs "${verification_args[@]}"'
      );
      expect(verify).toContain('--skills "extensions/$source_dir/skills"');
      expect(verify).toContain('--app-dir "$RUNNER_TEMP/colab-app"');
    };
    for (const name of ['release-rehearsal.yml', 'native-release-bundle.yml']) {
      const caller = read(name);
      guard(caller, owner);
      expect(() =>
        guard(caller.replaceAll('native-release-prepare.yml', 'bypass.yml'), owner)
      ).toThrow();
      expect(() =>
        guard(caller, owner.replaceAll('verify-native-artifact.mjs', 'bypass.mjs'))
      ).toThrow();
    }
    const ci = read('ci.yml');
    expect(ci).toContain(
      "if: needs.changes.outputs.remote_runtime_proof == 'true' || needs.changes.outputs.colab_runtime_proof == 'true'"
    );
    expect(ci).toContain(
      'node typescript/scripts/native-runtime-proof.mjs source-contracts "${products[@]}"'
    );
    const runtime = readFileSync(
      new URL('../../scripts/native-runtime-proof.mjs', import.meta.url),
      'utf8'
    );
    expect(runtime).toContain("assertRemoteCommands(run(['--help']), subject)");
    expect(runtime).toContain('assertColabReferences(colabSkill, colabReferences, subject)');
  });
});

describe('release-index signing rehearsal (#8009)', () => {
  it('signs a bundle with a throwaway key, accepts both sidecars and records every refusal', () => {
    const root = mkdtempSync(path.join(tmpdir(), 'index-signing-'));
    try {
      const bundle = path.join(root, 'bundle');
      writeRecordFixture(bundle, 'page', 'tmt-page-v0.1.0-alpha.3');
      const output = path.join(root, 'signed');
      const summary = path.join(root, 'summary.md');
      const stderr = { text: '', write: (text: string) => (stderr.text += text) };
      runReleaseRehearsal(['sign', 'page', bundle, output, 'a'.repeat(40)], {
        cwd: fileURLToPath(new URL('../../../', import.meta.url)),
        stdout: { write: () => true } as never,
        stderr: stderr as never,
        summaryFile: summary,
      });
      const report = JSON.parse(readFileSync(path.join(output, 'signing-rehearsal.json'), 'utf8'));
      expect(report).toMatchObject({
        product: 'page',
        tag: 'tmt-page-v0.1.0-alpha.3',
        sequence: 1,
      });
      expect(report.accepted.map(({ check }: { check: string }) => check)).toEqual([
        'record',
        'pointer',
        'preflight',
      ]);
      // The rehearsal asserts the real workflows' key placement before it signs anything.
      expect(stderr.text).toContain(
        '- key step: native-release.yml / publish / Sign the release record (top-level, environment: release)'
      );
      expect(report.refused.map(({ check }: { check: string }) => check)).toEqual([
        'tampered pointer bytes',
        'tampered record bytes',
        'pointer signature as record',
        'wrong key',
        'missing signing key',
        'unpinned signing key',
      ]);
      // Only public material leaves the process: the signed documents verify with the published key.
      const keys = parseIndexKeys(readFileSync(path.join(output, 'index-keys.json')));
      expect(keys.map(({ keyId }) => keyId)).toEqual([report.keyId]);
      for (const [kind, file] of [
        ['record', 'tmt-release-record.json'],
        ['pointer', 'channels/page/alpha.json'],
      ] as const)
        expect(
          verifyIndexSignature({
            kind,
            bytes: readFileSync(path.join(output, file)),
            signatureBytes: readFileSync(path.join(output, `${file}.sig`)),
            keys,
          })
        ).toBe(report.keyId);
      const written = spawnSync('grep', ['-rl', 'PRIVATE KEY', output], { encoding: 'utf8' });
      expect(written.stdout).toBe('');
      expect(readFileSync(summary, 'utf8')).toContain('refused: wrong key');
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });
});
