import { afterEach, describe, expect, it, vi } from 'vite-plus/test';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import childProcess from 'node:child_process';
import { writeExecutable } from '../support/executable-fixture.mjs';
import { syncBuiltinESMExports } from 'node:module';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import {
  DECLARATION_OUTPUT,
  writeDeclaration,
  verifyDeclarationBytes,
} from '../../scripts/release-declaration.mjs';
import { syntheticAlphaVersion } from '../../scripts/release-versions.mjs';
import { parseComponentMap } from '../../scripts/ci-scope.mjs';
import {
  captureVersionState,
  injectVersion,
  verifyDistArtifact,
  verifyDistVersions,
  verifyVersionState,
  type InjectionMetadata,
} from '../../scripts/release-version-injection.mjs';

const roots: string[] = [];
afterEach(() => {
  vi.restoreAllMocks();
  syncBuiltinESMExports();
  for (const root of roots.splice(0)) rmSync(root, { recursive: true, force: true });
});

function fixture(product = 'cli', releaseHerdr = false, goExtension = false, goDriver = false) {
  const root = mkdtempSync(join(tmpdir(), 'tmt-injection-test-'));
  roots.push(root);
  const files: Record<string, string> = {
    'rust/Cargo.toml':
      '[workspace]\nmembers = []\n[workspace.package]\nversion = "5.0.0-dev" # fixed main version\nedition = "2024"\n',
    'rust/crates/tmt-cli/Cargo.toml': '[package]\nname = "tmt-cli"\nversion.workspace = true\n',
    'rust/crates/tmt-core/Cargo.toml': '[package]\nname = "tmt-core"\nversion.workspace = true\n',
    // #1278's private independent boundary; activation belongs to owner-authorized #1418.
    'drivers/herdr/rust/tmt-driver-herdr/Cargo.toml':
      '[package]\nname = "tmt-driver-herdr"\nversion = "0.1.0-dev"\n',
    'extensions/ops/Cargo.toml': '[package]\nname = "tmt-ops"\nversion = "0.1.0-dev"\n',
    'rust/Cargo.lock':
      'version = 4\n\n[[package]]\nname = "tmt-cli"\nversion = "5.0.0-dev"\ndependencies = ["tmt-core 5.0.0-dev", "tmt-driver-herdr"]\n\n[[package]]\nname = "tmt-core"\nversion = "5.0.0-dev"\n\n[[package]]\nname = "tmt-driver-herdr"\nversion = "0.1.0-dev"\n\n[[package]]\nname = "tmt-ops"\nversion = "0.1.0-dev"\n\n[[package]]\nname = "external"\nversion = "1.0.0"\nsource = "registry+https://example.test"\nchecksum = "safe"\n',
    'rust/crates/tmt-cli/src/main.rs': 'fn main() {}\n',
    'go/VERSION': '5.0.0-dev\n',
  };
  if (goExtension)
    files[
      product === 'ops'
        ? 'go/internal/ops/VERSION'
        : `go/internal/${product === 'page' ? 'colab' : product}cmd/VERSION`
    ] = '0.1.0-dev\n';
  if (product === 'digest') files['go/internal/digestcmd/VERSION'] = '0.1.0-dev\n';
  if (goDriver) files['go/cmd/tmt-driver-herdr/VERSION'] = '0.1.0-dev\n';
  for (const extension of ['remote', 'page']) {
    files[`extensions/tmt-${extension}/rust/tmt-${extension}/Cargo.toml`] =
      `[package]\nname = "tmt-${extension}"\nversion = "0.1.0-dev"\n`;
    files['rust/Cargo.lock'] += `\n[[package]]\nname = "tmt-${extension}"\nversion = "0.1.0-dev"\n`;
  }
  for (const [file, value] of Object.entries(files)) {
    mkdirSync(dirname(join(root, file)), { recursive: true });
    writeFileSync(join(root, file), value);
  }
  const crates = ['tmt-cli', 'tmt-core', 'tmt-driver-herdr', 'tmt-ops', 'tmt-remote', 'tmt-page'];
  const metadata: InjectionMetadata = {
    workspace_members: crates,
    packages: crates.map((name) => ({
      id: name,
      name,
      version: name === 'tmt-cli' || name === 'tmt-core' ? '5.0.0-dev' : '0.1.0-dev',
      manifest_path: join(
        root,
        name === 'tmt-ops'
          ? 'extensions/ops/Cargo.toml'
          : name === 'tmt-driver-herdr'
            ? 'drivers/herdr/rust/tmt-driver-herdr/Cargo.toml'
            : ['tmt-remote', 'tmt-page'].includes(name)
              ? `extensions/${name}/rust/${name}/Cargo.toml`
              : `rust/crates/${name}/Cargo.toml`
      ),
    })),
  };
  const map = parseComponentMap(
    JSON.stringify({
      components: {
        cli: { package: 'tmt-cli', owns: ['.'] },
        digest: {
          package: 'tmt-digest',
          owns: ['extensions/tmt-digest'],
          go: {
            platforms: ['linux/amd64'],
            files: ['go/internal/digestcmd/VERSION'],
            commands: ['./cmd/tmt-digest'],
            closureOnly: ['go'],
          },
        },
        ops: {
          package: 'tmt-ops',
          owns: ['extensions/ops'],
          go:
            goExtension && product === 'ops'
              ? {
                  platforms: ['linux/amd64'],
                  files: ['go/internal/ops/VERSION'],
                  commands: ['./cmd/tmt-ops'],
                  closureOnly: ['go'],
                }
              : undefined,
        },
        'tmt-remote': {
          package: 'tmt-remote',
          owns: ['extensions/tmt-remote'],
          go:
            goExtension && product === 'remote'
              ? {
                  platforms: ['linux/amd64'],
                  files: ['go/internal/remotecmd/VERSION'],
                  commands: ['./cmd/tmt-remote'],
                  closureOnly: ['go'],
                }
              : undefined,
        },
        'tmt-page': {
          package: 'tmt-page',
          owns: ['extensions/tmt-page'],
          go:
            goExtension && product === 'page'
              ? {
                  platforms: ['linux/amd64'],
                  files: ['go/internal/colabcmd/VERSION'],
                  commands: ['./cmd/tmt-colab'],
                  closureOnly: ['go'],
                }
              : undefined,
        },
        'driver-herdr': {
          package: 'tmt-driver-herdr',
          owns: ['drivers/herdr/rust/tmt-driver-herdr'],
          release: releaseHerdr,
          go: goDriver
            ? {
                platforms: ['linux/amd64'],
                files: ['go/cmd/tmt-driver-herdr/VERSION'],
                commands: ['./cmd/tmt-driver-herdr'],
                closureOnly: ['go'],
              }
            : undefined,
          bootstrapSha: 'a'.repeat(40),
        },
      },
    })
  );
  const tag = product === 'cli' ? 'v5.0.0-alpha.999' : `tmt-${product}-v0.1.0-alpha.999`;
  const snapshot = captureVersionState({
    root,
    files: Object.keys(files),
    metadata,
    product,
    tag,
    cut: 'a'.repeat(40),
    map,
  });
  const resolveMetadata = () => ({
    ...metadata,
    packages: metadata.packages.map((p) => ({
      ...p,
      version: snapshot.packages?.includes(p.name) ? snapshot.version : p.version,
    })),
  });
  // A cli injection leaves Cargo untouched; only extensions imply a lock entry.
  const updateLock = () =>
    writeFileSync(
      join(root, 'rust/Cargo.lock'),
      files['rust/Cargo.lock'].replace(
        `name = "tmt-${product}"\nversion = "0.1.0-dev"`,
        `name = "tmt-${product}"\nversion = "${snapshot.version}"`
      )
    );
  return { root, files: Object.keys(files), snapshot, metadata, resolveMetadata, updateLock, map };
}

describe('mechanical version injection', () => {
  it('injects only the standalone Go driver and rejects CLI version drift', () => {
    const f = fixture('driver-herdr', true, false, true);
    expect(f.snapshot.manifest).toBe('go/cmd/tmt-driver-herdr/VERSION');
    expect(f.snapshot.lock).toBeUndefined();
    injectVersion(f.root, f.snapshot);
    expect(verifyVersionState(f.root, f.snapshot, f.metadata).changed).toEqual([
      'go/cmd/tmt-driver-herdr/VERSION',
    ]);
    writeFileSync(join(f.root, 'go/VERSION'), '5.0.0-alpha.999\n');
    expect(() => verifyVersionState(f.root, f.snapshot, f.metadata)).toThrow(
      'Source differs beyond'
    );
  });
  it.each([
    ['ops', 'go/internal/ops/VERSION'],
    ['digest', 'go/internal/digestcmd/VERSION'],
    ['remote', 'go/internal/remotecmd/VERSION'],
    ['page', 'go/internal/colabcmd/VERSION'],
  ])('injects Go %s independently and refuses a changed CLI version', (product, file) => {
    const f = fixture(product, false, true);
    expect(f.snapshot.manifest).toBe(file);
    expect(f.snapshot.lock).toBeUndefined();
    injectVersion(f.root, f.snapshot);
    expect(verifyVersionState(f.root, f.snapshot, f.metadata).changed).toEqual([file]);
    writeFileSync(join(f.root, 'go/VERSION'), '5.0.0-alpha.999\n');
    expect(() => verifyVersionState(f.root, f.snapshot, f.metadata)).toThrow(
      'Source differs beyond'
    );
  });
  it('proves Pages version injection with a fixture declaration and executable', () => {
    const f = fixture('page', false, true);
    const source = readFileSync(
      new URL('../../../.github/components.json', import.meta.url),
      'utf8'
    );
    const map = parseComponentMap(source);
    mkdirSync(join(f.root, '.github'));
    writeFileSync(join(f.root, '.github/components.json'), source);
    const declaration = {
      schema: 1,
      product: 'page',
      cut: f.snapshot.cut,
      cli: { tag: 'v5.0.0-alpha.901', version: '5.0.0-alpha.901', sha: 'b'.repeat(40) },
    };
    const snapshot = captureVersionState({
      root: f.root,
      files: [...f.files, '.github/components.json'],
      metadata: null,
      product: 'page',
      cut: declaration.cut,
      map,
      declaration,
    });
    expect(snapshot.tag).toBe(`tmt-page-v${syntheticAlphaVersion('0.1.0-dev')}`);
    writeDeclaration(f.root, snapshot, map);
    injectVersion(f.root, snapshot);
    expect(verifyVersionState(f.root, snapshot, null).changed).toEqual([
      'go/internal/colabcmd/VERSION',
    ]);
    const version = readFileSync(join(f.root, snapshot.manifest), 'utf8').trim();
    const plan = JSON.parse(
      childProcess.execFileSync(
        'python3',
        [
          '-I',
          join(import.meta.dirname, '../../../go/scripts/go-dist-plan.py'),
          '--page',
          snapshot.tag,
          'x86_64-unknown-linux-musl',
        ],
        { encoding: 'utf8', timeout: 5000 }
      )
    );
    const build = {
      announcement_tag: snapshot.tag,
      releases: [{ app_name: 'tmt-page', app_version: version }],
    };
    const artifact = join(f.root, 'fixture');
    mkdirSync(artifact);
    const executable = join(artifact, 'tmt-page');
    writeExecutable(
      executable,
      `#!/bin/sh\n[ "$1" = --version ] || exit 1\necho 'page ${version}'\n`
    );
    const uses = join(artifact, 'TMT-USES.json');
    writeFileSync(uses, readFileSync(join(f.root, DECLARATION_OUTPUT)));
    expect(JSON.parse(readFileSync(uses, 'utf8'))).toMatchObject({
      version: 1,
      requiresCli: '>=5.0.0-alpha.901',
    });
    verifyDistArtifact(f.root, snapshot, plan, build, executable);
    writeFileSync(uses, readFileSync(uses, 'utf8').replace('alpha.901', 'alpha.900'));
    expect(() => verifyDistArtifact(f.root, snapshot, plan, build, executable)).toThrow(
      'Extension declaration differs'
    );
  });

  it('keeps the source/lock allowlist unchanged while a generated declaration is verified', () => {
    const f = fixture('ops');
    f.snapshot.declaration = {
      schema: 1,
      cut: f.snapshot.cut,
      product: 'ops',
      cli: {
        tag: 'v5.0.0-alpha.255',
        version: '5.0.0-alpha.255',
        sha: 'b'.repeat(40),
      },
    };
    writeDeclaration(f.root, f.snapshot, f.map);
    injectVersion(f.root, f.snapshot);
    f.updateLock();
    expect(verifyVersionState(f.root, f.snapshot, f.resolveMetadata()).changed).toEqual([
      'extensions/ops/Cargo.toml',
      'rust/Cargo.lock',
    ]);
    verifyDeclarationBytes(join(f.root, DECLARATION_OUTPUT), f.snapshot, f.map);
    writeFileSync(join(f.root, DECLARATION_OUTPUT), '{"version":1,"uses":[]}');
    expect(() =>
      verifyDeclarationBytes(join(f.root, DECLARATION_OUTPUT), f.snapshot, f.map)
    ).toThrow('differs from generated bytes');
    // The ignored output never becomes another allowed tracked source edit.
    writeFileSync(join(f.root, 'rust/crates/tmt-cli/src/main.rs'), 'fn changed() {}');
    expect(() => verifyVersionState(f.root, f.snapshot, f.resolveMetadata())).toThrow(
      'Source differs beyond'
    );
  });
  it('gives the TOML helper a bounded 60 seconds for cold process startup', () => {
    const f = fixture('ops');
    const spawn = vi.spyOn(childProcess, 'spawnSync');
    syncBuiltinESMExports();
    injectVersion(f.root, f.snapshot);
    expect(spawn).toHaveBeenCalledWith(
      expect.stringMatching(/\/go\/bin\/release-version$/),
      ['edit', 'package', f.snapshot.oldVersion, f.snapshot.version],
      expect.objectContaining({ stdio: [expect.any(Number), 'pipe', 'pipe'], timeout: 60_000 })
    );
    expect(readFileSync(join(f.root, f.snapshot.manifest), 'utf8')).toBe(
      f.snapshot.source.replace(f.snapshot.oldVersion, f.snapshot.version)
    );
  });
  it('feeds stdin from a file, so an input above the 64 KiB pipe buffer never uses a pipe write', () => {
    const f = fixture('ops');
    // A real Cargo.lock-sized input: more than 64 KiB of packages, parsed by the real helper.
    const filler = Array.from(
      { length: 2500 },
      (_, i) => `\n[[package]]\nname = "filler-${i}"\nversion = "1.0.0"\n`
    ).join('');
    expect(Buffer.byteLength(filler)).toBeGreaterThan(64 * 1024);
    const lockPath = join(f.root, 'rust/Cargo.lock');
    writeFileSync(lockPath, readFileSync(lockPath, 'utf8') + filler);
    const spawn = vi.spyOn(childProcess, 'spawnSync');
    const write = vi.spyOn(process.stderr, 'write').mockReturnValue(true);
    syncBuiltinESMExports();
    const snapshot = captureVersionState({
      root: f.root,
      files: f.files,
      metadata: f.metadata,
      product: 'ops',
      tag: 'tmt-ops-v0.1.0-alpha.999',
      cut: 'a'.repeat(40),
      map: f.map,
    });
    expect(snapshot.lock).toContain('filler-2499');
    injectVersion(f.root, snapshot);
    writeFileSync(
      lockPath,
      readFileSync(lockPath, 'utf8').replace(
        'name = "tmt-ops"\nversion = "0.1.0-dev"',
        `name = "tmt-ops"\nversion = "${snapshot.version}"`
      )
    );
    // The final verification parses the full-size lock through the helper again.
    verifyVersionState(f.root, snapshot, f.resolveMetadata());
    const sizes = write.mock.calls.map(([line]) =>
      Number(/(\d+) input bytes/.exec(String(line))?.[1])
    );
    expect(Math.max(...sizes)).toBeGreaterThan(64 * 1024);
    expect(spawn.mock.calls.length).toBeGreaterThan(0);
    for (const [, , options] of spawn.mock.calls) {
      expect(options).not.toHaveProperty('input');
      expect((options as { stdio: unknown[] }).stdio[0]).toEqual(expect.any(Number));
    }
  });
  it('logs the duration and input size of every helper call, including a timed-out one', () => {
    const f = fixture('ops');
    const write = vi.spyOn(process.stderr, 'write').mockReturnValue(true);
    injectVersion(f.root, f.snapshot);
    const lines = write.mock.calls.map(([line]) => String(line));
    expect(lines).toEqual([
      expect.stringMatching(
        new RegExp(
          `^release-version edit: ${Buffer.byteLength(f.snapshot.source)} input bytes, \\d+ms, ok\\n$`
        )
      ),
    ]);
    write.mockClear();
    const g = fixture('ops');
    vi.spyOn(childProcess, 'spawnSync').mockReturnValueOnce({
      pid: 0,
      output: [],
      stdout: '',
      stderr: '',
      status: null,
      signal: null,
      error: Object.assign(new Error('spawnSync ETIMEDOUT'), { code: 'ETIMEDOUT' }),
    });
    syncBuiltinESMExports();
    expect(() => injectVersion(g.root, g.snapshot)).toThrow('ETIMEDOUT');
    expect(String(write.mock.calls.at(-1)![0])).toMatch(
      /release-version \w+: \d+ input bytes, \d+ms, failed \(ETIMEDOUT\)/
    );
  });
  it.each(['timeout', 'exit', 'signal'])(
    'keeps the source unchanged and fails loudly on TOML helper %s',
    (failure) => {
      const f = fixture('ops');
      const error = Object.assign(new Error('TOML helper timed out'), { code: 'ETIMEDOUT' });
      vi.spyOn(childProcess, 'spawnSync').mockReturnValueOnce({
        pid: 0,
        output: [],
        stdout: '',
        stderr: 'helper rejected the edit',
        status: failure === 'exit' ? 1 : null,
        signal: failure === 'signal' ? 'SIGTERM' : null,
        ...(failure === 'timeout' ? { error } : {}),
      });
      syncBuiltinESMExports();
      expect(() => injectVersion(f.root, f.snapshot)).toThrow(
        failure === 'timeout' ? error : 'Go TOML helper failed: helper rejected the edit'
      );
      expect(readFileSync(join(f.root, f.snapshot.manifest), 'utf8')).toBe(f.snapshot.source);
    }
  );
  it.each(['cli', 'ops', 'remote', 'page'])(
    'injects a synthetic alpha for tagless %s preparation through the unchanged source gate',
    (product) => {
      const f = fixture(product);
      const snapshot = captureVersionState({
        root: f.root,
        files: Object.keys(f.snapshot.hashes),
        metadata: f.metadata,
        product,
        tag: '',
        cut: f.snapshot.cut,
        map: f.map,
      });
      Object.assign(f.snapshot, snapshot);
      expect(snapshot.version).toBe(syntheticAlphaVersion(snapshot.oldVersion));
      injectVersion(f.root, snapshot);
      if (product !== 'cli') {
        expect(() => verifyVersionState(f.root, snapshot, f.metadata)).toThrow('implied lock');
        f.updateLock();
      }
      expect(verifyVersionState(f.root, snapshot, f.resolveMetadata()).changed).toEqual(
        product === 'cli' ? ['go/VERSION'] : ['rust/Cargo.lock', snapshot.manifest].sort()
      );
      writeFileSync(join(f.root, 'rust/crates/tmt-cli/src/main.rs'), 'fn unreviewed() {}\n');
      expect(() => verifyVersionState(f.root, snapshot, f.resolveMetadata())).toThrow(
        'Source differs'
      );
    }
  );
  it('edits only go/VERSION, the Go CLI version source, for a cli cut', () => {
    const cli = fixture();
    expect(cli.snapshot).toMatchObject({ manifest: 'go/VERSION', oldVersion: '5.0.0-dev' });
    expect(cli.snapshot).not.toHaveProperty('lock');
    injectVersion(cli.root, cli.snapshot);
    expect(readFileSync(join(cli.root, 'go/VERSION'), 'utf8')).toBe('5.0.0-alpha.999\n');
    expect(verifyVersionState(cli.root, cli.snapshot, null).changed).toEqual(['go/VERSION']);
    writeFileSync(join(cli.root, 'go/VERSION'), '5.0.0-alpha.998\n');
    expect(() => verifyVersionState(cli.root, cli.snapshot, null)).toThrow(
      'go/VERSION differs from tag'
    );
    const ops = fixture('ops');
    injectVersion(ops.root, ops.snapshot);
    expect(readFileSync(join(ops.root, 'go/VERSION'), 'utf8')).toBe('5.0.0-dev\n');
  });
  it('refuses an untracked or malformed go/VERSION and one changed before injection', () => {
    const f = fixture();
    const capture = (files = f.files) =>
      captureVersionState({
        root: f.root,
        files,
        metadata: null,
        product: 'cli',
        tag: f.snapshot.tag,
        cut: f.snapshot.cut,
        map: f.map,
      });
    expect(() => capture(f.files.filter((file) => file !== 'go/VERSION'))).toThrow(
      'go/VERSION must be tracked.'
    );
    for (const malformed of ['5.0.0-dev', '5.0.0-dev\n\n', 'v5.0.0\n', '5.0\n']) {
      writeFileSync(join(f.root, 'go/VERSION'), malformed);
      expect(capture).toThrow('go/VERSION must hold one version line.');
    }
    writeFileSync(join(f.root, 'go/VERSION'), '5.0.0-dev\n');
    const snapshot = capture();
    writeFileSync(join(f.root, 'go/VERSION'), '5.0.1-dev\n');
    expect(() => injectVersion(f.root, snapshot)).toThrow('changed before injection');
  });
  it.each(['5.0.0-dev', '0.1.0-dev', '5.0.0', '5.0.0-alpha.42'])(
    'uses only the committed core of %s for synthetic preparation',
    (version) => {
      expect(syntheticAlphaVersion(version)).toBe(`${version.split('-')[0]}-alpha.999999`);
    }
  );
  it.each(['unversioned', '5.0', '9'.repeat(400) + '.0.0'])(
    'rejects unusable committed preparation version %s',
    (version) => {
      expect(() => syntheticAlphaVersion(version)).toThrow();
    }
  );
  it('reproves already-versioned historical reruns without rewriting the manifest or lock', () => {
    const f = fixture('ops');
    injectVersion(f.root, f.snapshot);
    f.updateLock();
    const snapshot = captureVersionState({
      root: f.root,
      files: Object.keys(f.snapshot.hashes),
      metadata: f.resolveMetadata(),
      product: 'ops',
      tag: f.snapshot.tag,
      cut: f.snapshot.cut,
      map: f.map,
    });
    const source = readFileSync(join(f.root, snapshot.manifest));
    const lock = readFileSync(join(f.root, 'rust/Cargo.lock'));
    injectVersion(f.root, snapshot);
    expect(verifyVersionState(f.root, snapshot, f.resolveMetadata()).changed).toEqual([]);
    expect(readFileSync(join(f.root, snapshot.manifest))).toEqual(source);
    expect(readFileSync(join(f.root, 'rust/Cargo.lock'))).toEqual(lock);
    writeFileSync(join(f.root, 'rust/crates/tmt-cli/src/main.rs'), 'fn changed() {}\n');
    expect(() => verifyVersionState(f.root, snapshot, f.resolveMetadata())).toThrow(
      'Source differs'
    );
  });
  it.each(['cli', 'ops', 'remote', 'page'])(
    'injects %s while preserving private independently versioned Herdr',
    (product) => {
      const f = fixture(product);
      injectVersion(f.root, f.snapshot);
      if (product !== 'cli') f.updateLock();
      const gate = verifyVersionState(f.root, f.snapshot, f.resolveMetadata());
      expect(gate.packages).toEqual(product === 'cli' ? undefined : [`tmt-${product}`]);
      expect(
        readFileSync(join(f.root, 'drivers/herdr/rust/tmt-driver-herdr/Cargo.toml'), 'utf8')
      ).toContain('version = "0.1.0-dev"');
      expect(gate.changed).toEqual(
        product === 'cli' ? ['go/VERSION'] : ['rust/Cargo.lock', f.snapshot.manifest].sort()
      );
    }
  );
  it('rejects a stale lock and stale resolved package versions', () => {
    const f = fixture('ops');
    injectVersion(f.root, f.snapshot);
    expect(() => verifyVersionState(f.root, f.snapshot, f.metadata)).toThrow('implied lock');
    f.updateLock();
    expect(() => verifyVersionState(f.root, f.snapshot, f.metadata)).toThrow(
      'Resolved product version'
    );
  });
  it('refuses a released extension package that inherits the workspace version', () => {
    const f = fixture('ops');
    writeFileSync(
      join(f.root, 'extensions/ops/Cargo.toml'),
      '[package]\nname = "tmt-ops"\nversion.workspace = true\n'
    );
    expect(() =>
      captureVersionState({
        root: f.root,
        files: f.files,
        metadata: f.metadata,
        product: 'ops',
        tag: f.snapshot.tag,
        cut: f.snapshot.cut,
        map: f.map,
      })
    ).toThrow('Product package must own its version.');
  });
  it.each(['source', 'dependency', 'checksum', 'manifest', 'comment', 'driver'])(
    'rejects unrelated %s changes',
    (change) => {
      const f = fixture('ops');
      injectVersion(f.root, f.snapshot);
      f.updateLock();
      const edit = (file: string, transform: (s: string) => string) =>
        writeFileSync(join(f.root, file), transform(readFileSync(join(f.root, file), 'utf8')));
      if (change === 'source')
        edit('rust/crates/tmt-cli/src/main.rs', (s) => s + '// changed behavior\n');
      if (change === 'dependency')
        edit('rust/Cargo.lock', (s) =>
          s.replace('name = "external"\nversion = "1.0.0"', 'name = "external"\nversion = "1.0.1"')
        );
      if (change === 'checksum')
        edit('rust/Cargo.lock', (s) => s.replace('checksum = "safe"', 'checksum = "evil"'));
      if (change === 'manifest')
        edit('rust/Cargo.toml', (s) => s.replace('edition = "2024"', 'edition = "2021"'));
      if (change === 'comment')
        edit('rust/Cargo.toml', (s) => s.replace('fixed main version', 'unreviewed comment edit'));
      if (change === 'driver')
        edit('drivers/herdr/rust/tmt-driver-herdr/Cargo.toml', (s) =>
          s.replace('0.1.0-dev', '5.0.0-alpha.999')
        );
      expect(() => verifyVersionState(f.root, f.snapshot, f.resolveMetadata())).toThrow();
    }
  );
  it('refuses a version source changed after capture and an ambiguous declaration', () => {
    const f = fixture('ops');
    writeFileSync(join(f.root, f.snapshot.manifest), f.snapshot.source + '# changed\n');
    expect(() => injectVersion(f.root, f.snapshot)).toThrow('changed before injection');
    f.snapshot.source = f.snapshot.source.replace(
      'version = "0.1.0-dev"',
      'version = "0.1.0-dev"\nversion = "0.1.0-dev"'
    );
    writeFileSync(join(f.root, f.snapshot.manifest), f.snapshot.source);
    expect(() => injectVersion(f.root, f.snapshot)).toThrow('toml: key version is already defined');
  });
});

describe('dist and binary version agreement', () => {
  it.each(['cli', 'ops', 'remote', 'page'])(
    'accepts only %s tag/plan/build/binary agreement',
    (product) => {
      const { snapshot } = fixture(product);
      const manifest = {
        announcement_tag: snapshot.tag,
        releases: [{ app_name: `tmt-${product}`, app_version: snapshot.version }],
      };
      const reported = product === 'cli' ? snapshot.version : `${product} ${snapshot.version}`;
      expect(() => verifyDistVersions(snapshot, manifest, manifest, reported)).not.toThrow();
      for (const wrong of [
        { ...manifest, announcement_tag: 'v9.0.0' },
        { ...manifest, releases: [{ app_name: 'tmt-office', app_version: snapshot.version }] },
        { ...manifest, releases: [{ app_name: `tmt-${product}`, app_version: '5.0.0-dev' }] },
        { ...manifest, releases: [...manifest.releases, ...manifest.releases] },
      ]) {
        expect(() => verifyDistVersions(snapshot, manifest, wrong, reported)).toThrow();
      }
      expect(() => verifyDistVersions(snapshot, manifest, manifest, '5.0.0-dev')).toThrow(
        'binary version'
      );
    }
  );
});

describe('Herdr archive version protocol', () => {
  function artifact(product = 'driver-herdr') {
    const { root, snapshot } = fixture(product, true);
    const manifest = {
      announcement_tag: snapshot.tag,
      releases: [{ app_name: `tmt-${product}`, app_version: snapshot.version }],
    };
    const declaration = { name: 'herdr', kind: 'host', version: snapshot.version, protocols: [1] };
    return { root, snapshot, manifest, declaration };
  }

  it('requires the exact compiled capability version and retains tag/plan/build equality', () => {
    const { snapshot, manifest, declaration } = artifact();
    const raw = JSON.stringify({ ok: declaration });
    expect(() => verifyDistVersions(snapshot, manifest, manifest, raw)).not.toThrow();
    for (const mutation of [
      { name: 'other' },
      { kind: 'provider' },
      { version: '0.1.0-dev' },
      { protocols: [2] },
    ]) {
      expect(() =>
        verifyDistVersions(
          snapshot,
          manifest,
          manifest,
          JSON.stringify({ ok: { ...declaration, ...mutation } })
        )
      ).toThrow('Herdr driver');
    }
    for (const rejected of ['not JSON', '{}', JSON.stringify({ error: { code: 'invalid' } })]) {
      expect(() => verifyDistVersions(snapshot, manifest, manifest, rejected)).toThrow();
    }
    for (const wrong of [
      { ...manifest, announcement_tag: 'tmt-driver-herdr-v9.0.0' },
      { ...manifest, releases: [{ app_name: 'tmt-cli', app_version: snapshot.version }] },
      { ...manifest, releases: [{ app_name: 'tmt-driver-herdr', app_version: '0.1.0-dev' }] },
      { ...manifest, releases: [...manifest.releases, ...manifest.releases] },
    ]) {
      expect(() => verifyDistVersions(snapshot, wrong, manifest, raw)).toThrow();
      expect(() => verifyDistVersions(snapshot, manifest, wrong, raw)).toThrow();
    }
  });

  it.each(['driver-herdr', 'cli', 'ops', 'remote', 'page'])(
    'uses the existing %s query ABI with unchanged command bounds',
    (product) => {
      const { root, snapshot, manifest, declaration } = artifact(product);
      const stdout =
        product === 'driver-herdr'
          ? JSON.stringify({ ok: declaration })
          : product === 'cli'
            ? snapshot.version
            : `${product} ${snapshot.version}`;
      const spawn = vi.spyOn(childProcess, 'spawnSync').mockReturnValueOnce({
        pid: 0,
        output: [],
        stdout: `${stdout}\n`,
        stderr: '',
        status: 0,
        signal: null,
      });
      syncBuiltinESMExports();
      verifyDistArtifact(root, snapshot, manifest, manifest, '/archive/binary');
      expect(spawn).toHaveBeenCalledExactlyOnceWith(
        '/archive/binary',
        product === 'driver-herdr' ? ['__tmt-driver', '1', 'capabilities'] : ['--version'],
        {
          cwd: root,
          env: process.env,
          encoding: 'utf8',
          timeout: 60_000,
          maxBuffer: 64 * 1024 * 1024,
        }
      );
    }
  );

  it.each(['timeout', 'exit', 'signal'])('refuses an unsuccessful Herdr query: %s', (failure) => {
    const { root, snapshot, manifest, declaration } = artifact();
    vi.spyOn(childProcess, 'spawnSync').mockReturnValueOnce({
      pid: 0,
      output: [],
      stdout: JSON.stringify({ ok: declaration }),
      stderr: '',
      status: failure === 'exit' ? 2 : null,
      signal: failure === 'signal' ? 'SIGTERM' : null,
      ...(failure === 'timeout' ? { error: new Error('ETIMEDOUT') } : {}),
    });
    syncBuiltinESMExports();
    expect(() =>
      verifyDistArtifact(root, snapshot, manifest, manifest, '/archive/binary')
    ).toThrow();
  });
});
