import { spawnSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, rmSync, writeFileSync, readFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { describe, expect, it } from 'vite-plus/test';
import { componentMap, releasedComponentNamesOfPath } from '../../scripts/ci-scope.mjs';
import { readCargoWorkspace } from '../../scripts/cargo-workspace.mjs';
import {
  activeProducts,
  runReleaseRehearsal,
  selectReleaseRehearsal,
} from '../../scripts/release-rehearsal.mjs';

const map = componentMap();
const all = ['cli', 'colab', 'digest', 'driver-herdr', 'ops', 'remote'];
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
    const workspace = readCargoWorkspace(path.resolve(import.meta.dirname, '../../..'));
    expect(workspace.packages.some(({ name }) => name === 'tmt-driver-herdr')).toBe(false);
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
    'rust/Cargo.lock',
    'rust/Cargo.toml',
    'rust/rust-toolchain.toml',
    'rust/about.toml',
    'rust/licenses/Apache-2.0.txt',
    'dist-workspace.toml',
    'typescript/pnpm-lock.yaml',
    '.github/components.json',
    '.github/release-parity.json',
    '.github/workflows/native-release-prepare.yml',
    '.github/workflows/native-release-bundle.yml',
    '.github/workflows/native-release-upgrade.yml',
    '.github/workflows/native-release-upgrade-prove.yml',
    '.github/workflows/release-rehearsal.yml',
    '.github/actions/inject-release-version/action.yml',
    '.github/actions/setup-tooling/action.yml',
    'scripts/build-native-artifact.sh',
    'scripts/run-native-verification.sh',
    'typescript/scripts/verify-native-notices.mjs',
    'typescript/scripts/release-version-injection.mjs',
    'typescript/scripts/native-application-schema.mjs',
    'typescript/scripts/release-upgrade.mjs',
    'typescript/scripts/publication-gates.mjs',
    'typescript/scripts/verify-native-installation.mjs',
    'typescript/scripts/verify-native-extension-upgrade.mjs',
    'typescript/scripts/native-artifact-policy.mjs',
    'typescript/scripts/native-runtime-proof.mjs',
    'rust/crates/tmt-core/Cargo.toml',
  ])('rehearses every active product for the shared release input %s', (changed) => {
    expect(select(changed)).toEqual(all);
  });

  it('attributes the shared direct Remote SDK to both released consumers', () => {
    const changed = 'extensions/tmt-remote/typescript/remote-client/src/browser.ts';
    expect([...releasedComponentNamesOfPath(changed, map)].sort()).toEqual([
      'tmt-colab',
      'tmt-remote',
    ]);
    expect(select(changed)).toEqual([]);
  });

  it.each([
    ['extensions/tmt-colab/rust/tmt-colab/Cargo.toml', ['colab']],
    ['extensions/tmt-remote/rust/Cargo.toml', ['remote']],
    ['go/internal/digestcmd/VERSION', ['digest']],
    ['extensions/tmt-ops/Cargo.toml', ['ops']],
    ['go/cmd/tmt-driver-herdr/VERSION', ['cli', 'driver-herdr']],
  ])('attributes the product manifest %s to its product only', (changed, products) => {
    expect(select(changed)).toEqual(products);
  });

  it.each([
    'rust/crates/tmt-adapters/src/native_install/mod.rs',
    'go/internal/adapters/release/upgrade_archive_test.go',
    'go/internal/adapters/release/upgrade_source_test.go',
    'rust/crates/tmt-adapters/src/native_install/upgrade_artifact_tests.rs',
    'rust/crates/tmt-adapters/src/native_install/post_upgrade/skills.rs',
    'rust/crates/tmt-adapters/src/skill_installation/refresh.rs',
    'rust/crates/tmt-adapters/src/skill_installation/refresh_tests.rs',
    'rust/crates/tmt-cli/src/native_upgrade_command.rs',
    'rust/crates/tmt-cli/src/native_upgrade_command_tests.rs',
    'rust/crates/tmt-cli/src/native_upgrade_command/extensions/tests.rs',
  ])('rehearses only CLI for the upgrade-proof owner %s', (changed) => {
    expect(select(changed)).toEqual(['cli']);
  });

  it('unions upgrade proof with an extension manifest and keeps shared inputs conservative', () => {
    const upgrade = 'rust/crates/tmt-adapters/src/native_install/upgrade_artifact_tests.rs';
    expect(select(upgrade, 'extensions/tmt-colab/rust/tmt-colab/Cargo.toml')).toEqual([
      'cli',
      'colab',
    ]);
    expect(select(upgrade, 'rust/Cargo.lock')).toEqual(all);
  });

  it('does not activate a blocked CLI through an upgrade path', () => {
    const blocked = {
      ...map,
      components: map.components.map((component) =>
        component.name === 'cli' ? { ...component, release: false } : component
      ),
    };
    expect(
      selectReleaseRehearsal(['rust/crates/tmt-cli/src/native_upgrade_command.rs'], blocked)
    ).toEqual([]);
  });

  it.each([
    // Bundled frontend sources are checked by their own jobs; alone they never select a rehearsal.
    'extensions/tmt-colab/typescript/app/src/main.ts',
    'extensions/tmt-colab/typescript/colab-client/src/index.ts',
    'extensions/tmt-office/typescript/apps/office/src/App.tsx',
    'rust/crates/tmt-cli/src/main.rs',
    'rust/crates/tmt-cli/src/native_upgrade_command.rs.backup',
    'rust/crates/tmt-cli/src/native_upgrade_command_other/tests.rs',
    'rust/crates/tmt-adapters/src/native_install_other/mod.rs',
    'rust/crates/tmt-adapters/src/skill_installation_other/refresh.rs',
    'rust/crates/tmt-adapters/src/process.rs',
    'extensions/tmt-colab/rust/tmt-colab/src/main.rs',
    'docs/guide.md',
    'site/src/index.md',
    'typescript/test/tooling/ci-scope.test.ts',
    '.github/workflows/release.yml',
  ])('selects nothing for %s', (changed) => {
    expect(select(changed)).toEqual([]);
  });

  it('keeps a frontend edit from hiding a release input in the same change', () => {
    expect(
      select(
        'extensions/tmt-colab/typescript/app/src/main.ts',
        'extensions/tmt-colab/rust/tmt-colab/Cargo.toml'
      )
    ).toEqual(['colab']);
    expect(select('extensions/tmt-colab/typescript/app/src/main.ts', 'rust/Cargo.lock')).toEqual(
      all
    );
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
    expect(diffRepository(['rust/Cargo.lock'])).toBe(
      `release_rehearsal=true\nrelease_rehearsal_products=${JSON.stringify(all)}\n`
    );
    expect(diffRepository(['extensions/tmt-colab/typescript/app/src/main.ts'])).toBe(
      'release_rehearsal=false\nrelease_rehearsal_products=[]\n'
    );
    expect(
      diffRepository(['rust/crates/tmt-adapters/src/native_install/upgrade_artifact_tests.rs'])
    ).toBe('release_rehearsal=true\nrelease_rehearsal_products=["cli"]\n');
    expect(diffRepository(['extensions/tmt-remote/rust/Cargo.toml'])).toBe(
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
  it('uses the release expectations to refuse missing Remote commands and Colab references', async () => {
    const { assertRemoteCommands, assertColabReferences, readColabReferences } = (await import(
      new URL('../../scripts/native-runtime-proof.mjs', import.meta.url).href
    )) as {
      assertRemoteCommands: (help: string, subject?: string) => void;
      assertColabReferences: (
        skill: string,
        references: Record<string, string>,
        subject?: string
      ) => string[];
      readColabReferences: (root: string) => Record<string, string>;
    };
    expect(() => assertRemoteCommands('  serve  Serve\n  pair  Pair')).not.toThrow();
    expect(() => assertRemoteCommands('  pair  Pair')).toThrow('missing serve');
    expect(() => assertRemoteCommands('  serve  Serve')).toThrow('missing pair');
    const source = path.resolve(import.meta.dirname, '../../../extensions/tmt-colab');
    const references = readColabReferences(source);
    const skill = readFileSync(path.join(source, 'skills/tmt-colab/SKILL.md'), 'utf8');
    expect(() => assertColabReferences(skill, references)).not.toThrow();
    const missing = { ...references };
    delete missing['tmt-design-system'];
    expect(() => assertColabReferences(skill, missing)).toThrow('tmt-design-system');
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
      expect(verify).toContain('--skills "extensions/tmt-$PRODUCT/skills"');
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
