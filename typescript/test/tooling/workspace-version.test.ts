import { createHash } from 'node:crypto';
import { readdirSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { beforeEach, expect, it, vi } from 'vite-plus/test';
import type { CargoWorkspace } from '../../scripts/cargo-workspace.mjs';

const { readCargoWorkspace } = vi.hoisted(() => ({
  readCargoWorkspace: vi.fn((): CargoWorkspace => ({ packages: [], closure: () => [] })),
}));

vi.mock('../../scripts/cargo-workspace.mjs', () => ({ readCargoWorkspace }));

function workspace(remoteVersion = '0.2.0-alpha.7'): CargoWorkspace {
  return {
    packages: [
      {
        name: 'other',
        version: '1.0.0',
        manifest: 'rust/crates/other/Cargo.toml',
        dir: 'rust/crates/other',
        manifestPath: '/fixture/rust/crates/other/Cargo.toml',
        binTargets: [],
        distMetadata: {},
        dependencies: { normal: [], build: [], dev: [] },
      },
      {
        name: 'tmt-cli',
        version: '5.0.0-alpha.9',
        manifest: 'rust/crates/tmt-cli/Cargo.toml',
        dir: 'rust/crates/tmt-cli',
        manifestPath: '/fixture/Cargo.toml',
        binTargets: ['fixture'],
        distMetadata: {},
        dependencies: { normal: [], build: [], dev: [] },
      },
      {
        name: 'tmt-remote',
        version: remoteVersion,
        manifest: 'extensions/tmt-remote/rust/tmt-remote/Cargo.toml',
        dir: 'extensions/tmt-remote/rust/tmt-remote',
        manifestPath: '/fixture/Cargo.toml',
        binTargets: ['fixture'],
        distMetadata: {},
        dependencies: { normal: [], build: [], dev: [] },
      },
    ],
    closure: () => [],
  };
}

beforeEach(() => {
  vi.resetModules();
  readCargoWorkspace.mockReset().mockReturnValue(workspace());
});

it('selects independently versioned CLI and Remote crates with one metadata read', async () => {
  const { workspaceVersion } = await import('../support/workspace-version.js');
  expect(readCargoWorkspace).not.toHaveBeenCalled();
  expect(workspaceVersion('tmt-cli')).toBe('5.0.0-alpha.9');
  expect(workspaceVersion('tmt-remote')).toBe('0.2.0-alpha.7');
  expect(workspaceVersion('tmt-remote')).toBe('0.2.0-alpha.7');
  expect(workspaceVersion('tmt-cli')).toBe('5.0.0-alpha.9');
  expect(workspaceVersion('other')).toBe('1.0.0');
  expect(readCargoWorkspace).toHaveBeenCalledTimes(1);
});

it('picks up an Remote version bump without changing the CLI expectation', async () => {
  readCargoWorkspace.mockReturnValue(workspace('0.2.0-alpha.8'));
  const { workspaceVersion } = await import('../support/workspace-version.js');
  expect(workspaceVersion('tmt-remote')).toBe('0.2.0-alpha.8');
  expect(workspaceVersion('tmt-cli')).toBe('5.0.0-alpha.9');
  expect(readCargoWorkspace).toHaveBeenCalledTimes(1);
});

it('names a missing crate and retains the resolved metadata for valid callers', async () => {
  const { workspaceVersion } = await import('../support/workspace-version.js');
  expect(() => workspaceVersion('missing')).toThrow('Cargo workspace has no missing crate.');
  expect(workspaceVersion('tmt-cli')).toBe('5.0.0-alpha.9');
  expect(readCargoWorkspace).toHaveBeenCalledTimes(1);
});

it('keeps go/VERSION, the Go CLI version source, equal to the Cargo workspace version', async () => {
  const { cliVersion } = await import('../support/workspace-version.js');
  const cargo = readFileSync(new URL('../../../rust/Cargo.toml', import.meta.url), 'utf8');
  const workspace = /^\[workspace\.package\]\nversion = "([^"]+)"$/m.exec(cargo)?.[1];
  expect(workspace).toBeDefined();
  expect(cliVersion()).toBe(workspace);
});

// go.yml's native parity arm (#6938): deleted together with that arm and its skill fixtures.
const fixtures = new URL('../fixtures/native-release/', import.meta.url);
const gitBlob = (bytes: Buffer) =>
  createHash('sha1')
    .update(Buffer.concat([Buffer.from(`blob ${bytes.length}\0`), bytes]))
    .digest('hex');

it('selects the native release arm only from the leg setting 0 or 1', async () => {
  const { nativeReleaseArm, cliVersion } = await import('../support/workspace-version.js');
  vi.stubEnv('TMT_TEST_NATIVE_RELEASE', undefined);
  expect(nativeReleaseArm()).toBe(false);
  vi.stubEnv('TMT_TEST_NATIVE_RELEASE', '0');
  expect(nativeReleaseArm()).toBe(false);
  vi.stubEnv('TMT_TEST_NATIVE_RELEASE', '1');
  expect(nativeReleaseArm()).toBe(true);
  const pins = readFileSync(
    new URL('../../../go/test/parity/native-release.pins', import.meta.url),
    'utf8'
  );
  expect(`v${cliVersion()}`).toBe(/^tmt (v\S+) /m.exec(pins)?.[1]);
  for (const value of ['', 'true', '2', ' 1']) {
    vi.stubEnv('TMT_TEST_NATIVE_RELEASE', value);
    expect(() => nativeReleaseArm(), JSON.stringify(value)).toThrow('must be 0 or 1');
  }
  vi.unstubAllEnvs();
});

it('keeps the pinned release skill fixture exactly the recorded blobs of the pinned release', async () => {
  const source = JSON.parse(readFileSync(new URL('source.json', fixtures), 'utf8')) as {
    release: string;
    commit: string;
    blobs: Record<string, string>;
  };
  const pins = readFileSync(
    new URL('../../../go/test/parity/native-release.pins', import.meta.url),
    'utf8'
  );
  const releases = new Set([...pins.matchAll(/^tmt (\S+) /gm)].map((match) => match[1]));
  expect([...releases]).toEqual([source.release]);
  expect(source.commit).toMatch(/^[0-9a-f]{40}$/);
  const files = readdirSync(new URL('skills/', fixtures), { recursive: true, withFileTypes: true })
    .filter((entry) => entry.isFile())
    .map((entry) => path.relative(fileURLToPath(fixtures), path.join(entry.parentPath, entry.name)))
    .sort();
  expect(files).toEqual(Object.keys(source.blobs).sort());
  for (const [file, blob] of Object.entries(source.blobs))
    expect(gitBlob(readFileSync(new URL(file, fixtures))), file).toBe(blob);

  const { shippedSkill } = await import('../support/workspace-version.js');
  for (const name of ['tmt', 'tmt-inbox']) {
    vi.stubEnv('TMT_TEST_NATIVE_RELEASE', '1');
    expect(shippedSkill(name)).toEqual(readFileSync(new URL(`skills/${name}/SKILL.md`, fixtures)));
    vi.stubEnv('TMT_TEST_NATIVE_RELEASE', '0');
    expect(shippedSkill(name)).toEqual(
      readFileSync(new URL(`../../../skills/${name}/SKILL.md`, import.meta.url))
    );
  }
  vi.unstubAllEnvs();
});
