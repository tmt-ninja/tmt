// Mechanical release-checkout edits; nothing is committed or tagged.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import {
  closeSync,
  lstatSync,
  mkdtempSync,
  openSync,
  readFileSync,
  readlinkSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';
import { parseComponentMap } from './ci-scope.mjs';
import { componentOfProduct, releasePolicy } from './native-release-policy.mjs';
import { assertHerdrCapabilities } from './native-runtime-proof.mjs';
import {
  DECLARATION_OUTPUT,
  writeDeclaration,
  verifyDeclarationBytes,
} from './release-declaration.mjs';
import { syntheticAlphaVersion, versionOfTag } from './release-versions.mjs';

const LOCK = 'rust/Cargo.lock';
const WORKSPACE = 'rust/Cargo.toml';
// The shipped CLI is the Go tmt (#6938): go/VERSION is its only version source, so a cli
// injection captures, edits and verifies that file alone, without Cargo or the TOML helper.
const GO_VERSION = 'go/VERSION';
function isGoSnapshot(snapshot) {
  const file = goManifest(snapshot.product);
  return file !== undefined && snapshot.manifest === file;
}
const goManifest = (product) =>
  ({
    cli: GO_VERSION,
    'driver-herdr': 'go/cmd/tmt-driver-herdr/VERSION',
    ops: 'go/internal/ops/VERSION',
    digest: 'go/internal/digestcmd/VERSION',
    remote: 'go/internal/remotecmd/VERSION',
    colab: 'go/internal/colabcmd/VERSION',
  })[product];
const SEMVER = /^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$/;
const hash = (root, file) =>
  createHash('sha256')
    .update(
      lstatSync(resolve(root, file)).isSymbolicLink()
        ? `symlink:${readlinkSync(resolve(root, file))}`
        : readFileSync(resolve(root, file))
    )
    .digest('hex');
const read = (root, file) => readFileSync(resolve(root, file), 'utf8');
const TOOL = fileURLToPath(new URL('../../go/bin/release-version', import.meta.url));
// The private Go release tool owns TOML parsing and formatting-preserving edits.
function tomlCommand(args, source) {
  const started = Date.now();
  // Stdin is a file descriptor, not a pipe write: on macOS runners the pipe transfer of an input
  // above the 64 KiB pipe buffer (the full Cargo.lock) intermittently stalled for the whole
  // 60s bound while smaller inputs took milliseconds (#1646).
  const directory = mkdtempSync(join(tmpdir(), 'tmt-toml-input-'));
  let fd;
  let result;
  try {
    const file = join(directory, 'input.toml');
    writeFileSync(file, source ?? '', { mode: 0o600 });
    fd = openSync(file, 'r');
    result = spawnSync(TOOL, args, {
      stdio: [fd, 'pipe', 'pipe'],
      encoding: 'utf8',
      timeout: 60_000,
      maxBuffer: 64 * 1024 * 1024,
    });
  } finally {
    if (fd !== undefined) closeSync(fd);
    rmSync(directory, { recursive: true, force: true });
  }
  // Every call is timed so a runner stall names the call and its input size.
  const outcome = result.error ? `failed (${result.error.code ?? result.error.message})` : 'ok';
  process.stderr.write(
    `release-version ${args[0]}: ${Buffer.byteLength(source ?? '')} input bytes, ${Date.now() - started}ms, ${outcome}\n`
  );
  if (result.error) throw result.error;
  if (result.status !== 0 || result.signal)
    throw new Error(`Go TOML helper failed: ${result.stderr}`);
  return result.stdout;
}
const parse = (text) => JSON.parse(tomlCommand(['parse'], text));
const normalizeLock = (lock) => ({
  ...lock,
  package: [...lock.package].sort((a, b) =>
    `${a.name}\0${a.version}\0${a.source ?? ''}`.localeCompare(
      `${b.name}\0${b.version}\0${b.source ?? ''}`
    )
  ),
});

/** Builds a version-only edit contract from the source, not a release manifest/config. */
export function captureVersionState({
  root,
  files,
  metadata,
  product,
  tag,
  cut,
  map,
  declaration = null,
}) {
  const component = componentOfProduct(map, product);
  if (!component?.package || component.release === false)
    throw new Error('Injection requires a released component package.');
  if (product === 'cli' || component.go)
    return captureGoVersionState({ product, root, files, tag, cut, declaration });
  const crates = metadata.packages.filter((p) => metadata.workspace_members.includes(p.id));
  const selected = crates.filter((p) => p.name === component.package);
  if (selected.length !== 1) throw new Error('Missing or ambiguous product Cargo package.');
  // Tagless preparation uses the shared synthetic proof version; it creates no release tag.
  tag ||= `${releasePolicy(product).tagPrefix}${syntheticAlphaVersion(selected[0].version)}`;
  const version = versionOfTag(tag, product);
  if (!SEMVER.test(version)) throw new Error('Invalid injection tag version.');
  const manifest = relative(root, selected[0].manifest_path);
  if (!files.includes(manifest)) throw new Error('Product manifest is not tracked source.');
  const source = read(root, manifest);
  // Only the Rust CLI inherited the workspace version; every other product owns its own.
  const oldVersion = parse(source).package.version;
  if (typeof oldVersion !== 'string') throw new Error('Product package must own its version.');
  if (oldVersion !== selected[0].version)
    throw new Error('Product version must match captured Cargo metadata.');
  if (!files.includes(LOCK)) throw new Error('Version source/lock must be tracked.');
  return {
    schema: 1,
    cut,
    product,
    tag,
    version,
    oldVersion,
    declaration,
    manifest,
    source,
    packages: [component.package],
    lock: read(root, LOCK),
    hashes: Object.fromEntries(files.map((file) => [file, hash(root, file)])),
  };
}

/** For a Go snapshot the version file is the manifest and its bytes the source; no Cargo state. */
function captureGoVersionState({ product, root, files, tag, cut, declaration }) {
  const manifest = goManifest(product);
  if (!files.includes(manifest)) throw new Error(`${manifest} must be tracked.`);
  const source = read(root, manifest);
  const oldVersion = source.slice(0, -1);
  if (source !== `${oldVersion}\n` || !SEMVER.test(oldVersion))
    throw new Error(`${manifest} must hold one version line.`);
  tag ||= `${releasePolicy(product).tagPrefix}${syntheticAlphaVersion(oldVersion)}`;
  const version = versionOfTag(tag, product);
  if (!SEMVER.test(version)) throw new Error('Invalid injection tag version.');
  return {
    schema: 1,
    cut,
    product,
    tag,
    version,
    oldVersion,
    declaration,
    manifest,
    source,
    hashes: Object.fromEntries(files.map((file) => [file, hash(root, file)])),
  };
}

/** The helper preserves surrounding formatting and rejects invalid/ambiguous TOML. */
function versionEditedSource(snapshot) {
  if (snapshot.oldVersion === snapshot.version) return snapshot.source;
  if (isGoSnapshot(snapshot)) return `${snapshot.version}\n`;
  return tomlCommand(['edit', 'package', snapshot.oldVersion, snapshot.version], snapshot.source);
}

export function injectVersion(root, snapshot) {
  assert.equal(
    read(root, snapshot.manifest),
    snapshot.source,
    'Version source changed before injection.'
  );
  if (snapshot.oldVersion === snapshot.version) return;
  writeFileSync(resolve(root, snapshot.manifest), versionEditedSource(snapshot));
}

/** Strict semantic Cargo.lock equality, allowing only the selected local version changes. */
export function verifyVersionState(root, snapshot, metadata) {
  assert.equal(snapshot.schema, 1);
  const changed = Object.entries(snapshot.hashes)
    .filter(([file, before]) => hash(root, file) !== before)
    .map(([file]) => file)
    .sort();
  const manifest = goManifest(snapshot.product);
  if (snapshot.product === 'cli') assert.equal(snapshot.manifest, GO_VERSION);
  const go = isGoSnapshot(snapshot);
  assert.deepEqual(
    changed,
    snapshot.oldVersion === snapshot.version
      ? []
      : go
        ? [manifest]
        : [LOCK, snapshot.manifest].sort(),
    'Source differs beyond version manifest and implied lock entries.'
  );
  if (go) {
    assert.equal(read(root, manifest), `${snapshot.version}\n`, `${manifest} differs from tag.`);
    return {
      product: snapshot.product,
      tag: snapshot.tag,
      cut: snapshot.cut,
      changed,
    };
  }
  assert.equal(
    read(root, snapshot.manifest),
    versionEditedSource(snapshot),
    'Cargo manifest differs beyond the exact version field.'
  );
  const expectedManifest = parse(snapshot.source);
  expectedManifest.package.version = snapshot.version;
  assert.deepEqual(
    parse(read(root, snapshot.manifest)),
    expectedManifest,
    'Non-version Cargo manifest edit.'
  );
  const expectedLock = parse(snapshot.lock);
  const updated = new Set();
  for (const entry of expectedLock.package) {
    if (!entry.source && snapshot.packages.includes(entry.name)) {
      assert.equal(entry.version, snapshot.oldVersion);
      entry.version = snapshot.version;
      updated.add(entry.name);
    }
    if (entry.dependencies)
      entry.dependencies = entry.dependencies.map((dependency) => {
        const name = snapshot.packages.find(
          (name) => dependency === `${name} ${snapshot.oldVersion}`
        );
        return name ? `${name} ${snapshot.version}` : dependency;
      });
  }
  assert.deepEqual(
    [...updated].sort(),
    [...snapshot.packages].sort(),
    'Missing implied local Cargo.lock entry.'
  );
  assert.deepEqual(
    normalizeLock(parse(read(root, LOCK))),
    normalizeLock(expectedLock),
    'Non-implied Cargo.lock change.'
  );
  const crates = metadata.packages.filter((p) => metadata.workspace_members.includes(p.id));
  for (const name of snapshot.packages) {
    const found = crates.filter((p) => p.name === name);
    assert.equal(found.length, 1);
    assert.equal(found[0].version, snapshot.version, 'Resolved product version differs from tag.');
  }
  return {
    product: snapshot.product,
    tag: snapshot.tag,
    cut: snapshot.cut,
    changed,
    packages: snapshot.packages,
  };
}

export function verifyDistManifests(snapshot, plan, build) {
  for (const manifest of [plan, build]) {
    assert.equal(manifest.announcement_tag, snapshot.tag, 'dist tag differs from injected tag.');
    assert.equal(manifest.releases.length, 1, 'dist selected unexpected products.');
    const release = manifest.releases[0];
    assert.equal(
      release.app_name,
      snapshot.product === 'cli' ? 'tmt-cli' : `tmt-${snapshot.product}`
    );
    assert.equal(release.app_version, snapshot.version, 'dist version differs from tag.');
  }
}

export function verifyDistVersions(snapshot, plan, build, reportedVersion) {
  verifyDistManifests(snapshot, plan, build);
  if (snapshot.product === 'driver-herdr') {
    assertHerdrCapabilities(reportedVersion, snapshot.version, 'Built binary');
    return;
  }
  const expected =
    snapshot.product === 'cli' ? snapshot.version : `${snapshot.product} ${snapshot.version}`;
  assert.equal(reportedVersion.trim(), expected, 'Built binary version differs from tag.');
}

export function verifyDistArtifact(root, snapshot, plan, build, executable) {
  const args =
    snapshot.product === 'driver-herdr' ? ['__tmt-driver', '1', 'capabilities'] : ['--version'];
  verifyDistVersions(snapshot, plan, build, command(root, executable, args));
  if (snapshot.declaration)
    verifyDeclarationBytes(
      join(dirname(executable), 'TMT-USES.json'),
      snapshot,
      parseComponentMap(read(root, '.github/components.json'))
    );
}

function command(root, executable, args) {
  const result = spawnSync(executable, args, {
    cwd: root,
    env: process.env,
    encoding: 'utf8',
    timeout: 60_000,
    maxBuffer: 64 * 1024 * 1024,
  });
  if (result.error) throw result.error;
  if (result.status !== 0 || result.signal)
    throw new Error(`${executable} ${args.join(' ')} failed: ${result.stderr}`);
  return result.stdout.trimEnd();
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  try {
    const [action, rootArg, snapshotFile, ...args] = process.argv.slice(2);
    const root = resolve(rootArg ?? '.');
    if (!snapshotFile || resolve(snapshotFile).startsWith(`${root}/`))
      throw new Error('Injection snapshot must be outside the source checkout.');
    const git = (args) => command(root, 'git', args);
    if (action === 'prepare' && args.length === 2) {
      const [product, tag] = args;
      releasePolicy(product);
      const cut = git(['rev-parse', 'HEAD']);
      git(['diff', '--exit-code', cut, '--']);
      if (git(['ls-files', '--others', '--exclude-standard', '-z']))
        throw new Error('Untracked source before injection.');
      // --no-deps is sufficient for inheritance discovery ONLY. Verification below resolves fully.
      const map = parseComponentMap(read(root, '.github/components.json'));
      const metadata =
        product === 'cli' || componentOfProduct(map, product).go
          ? null
          : JSON.parse(
              command(root, 'cargo', [
                'metadata',
                '--offline',
                '--locked',
                '--no-deps',
                '--format-version',
                '1',
                '--manifest-path',
                WORKSPACE,
              ])
            );
      const declaration = JSON.parse(process.env.TMT_RELEASE_DECLARATION || 'null');
      const snapshot = captureVersionState({
        root,
        files: git(['ls-files', '-z']).split('\0').filter(Boolean),
        metadata,
        product,
        tag,
        cut,
        map,
        declaration,
      });
      writeFileSync(snapshotFile, `${JSON.stringify(snapshot)}\n`);
      writeDeclaration(root, snapshot, map);
      injectVersion(root, snapshot);
    } else if (action === 'verify' && !args.length) {
      const snapshot = JSON.parse(readFileSync(snapshotFile, 'utf8'));
      assert.equal(git(['rev-parse', 'HEAD']), snapshot.cut, 'Checkout moved after injection.');
      assert.deepEqual(
        git(['ls-files', '-z']).split('\0').filter(Boolean).sort(),
        Object.keys(snapshot.hashes).sort()
      );
      if (git(['ls-files', '--others', '--exclude-standard', '-z']))
        throw new Error('Untracked source after injection.');
      const metadata = isGoSnapshot(snapshot)
        ? null
        : JSON.parse(
            command(root, 'cargo', [
              'metadata',
              '--offline',
              '--locked',
              '--format-version',
              '1',
              '--manifest-path',
              WORKSPACE,
            ])
          );
      verifyDeclarationBytes(
        join(root, DECLARATION_OUTPUT),
        snapshot,
        parseComponentMap(read(root, '.github/components.json'))
      );
      console.log(JSON.stringify(verifyVersionState(root, snapshot, metadata), null, 2));
    } else if (action === 'manifests' && args.length === 2) {
      const snapshot = JSON.parse(readFileSync(snapshotFile, 'utf8'));
      verifyDistManifests(
        snapshot,
        JSON.parse(readFileSync(args[0], 'utf8')),
        JSON.parse(readFileSync(args[1], 'utf8'))
      );
      console.log(`Verified ${snapshot.tag}: plan and build agree.`);
    } else if (action === 'artifact' && args.length === 3) {
      const snapshot = JSON.parse(readFileSync(snapshotFile, 'utf8'));
      verifyDistArtifact(
        root,
        snapshot,
        JSON.parse(readFileSync(args[0], 'utf8')),
        JSON.parse(readFileSync(args[1], 'utf8')),
        resolve(args[2])
      );
      console.log(`Verified ${snapshot.tag}: plan, build and binary agree.`);
    } else
      throw new Error(
        'Usage: release-version-injection.mjs prepare <root> <snapshot> <product> <tag> | verify <root> <snapshot> | manifests <root> <snapshot> <plan> <build> | artifact <root> <snapshot> <plan> <build> <binary>'
      );
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
