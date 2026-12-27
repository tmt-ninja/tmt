import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { gunzipSync } from 'node:zlib';
import { shipsSkills } from './component-skills.mjs';
import { isProductRetired } from './native-release-policy.mjs';

const executables = {
  cli: 'tmt',
  ops: 'tmt-ops',
  squad: 'tmt-squad', // Published predecessor archives remain verifiable.
  remote: 'tmt-remote',
  colab: 'tmt-colab',
  page: 'tmt-page',
  digest: 'tmt-digest',
  'driver-herdr': 'tmt-driver-herdr',
};
/**
 * Executables a product's archive may carry beside its own, installed with
 * it and recorded in its receipt. Mirrors the Go CLI inventory checks in
 * go/internal/adapters/install. As in the installer,
 * an archive is read against its own manifest: a companion is optional, and
 * one the manifest declares must be archived and executable. A release built
 * here must declare them all (verify-native-artifact.mjs), while published
 * archives from before a companion existed still read.
 */
const companions = {
  cli: ['tmt-driver-herdr'],
  ops: [],
  squad: [],
  remote: [],
  colab: [],
  page: [],
  digest: [],
  'driver-herdr': [],
};
/** The agent-skills tree an extension archive carries under one directory. */
const skillsRoot = 'skills';
const hostedRoot = 'dist-hosted';
const supportsHostedTree = (product) => product === 'colab' || product === 'page';
const skillFileLimit = 1024 * 1024;
const skillTreeFileLimit = 16 * 64;

/** A product's companion executables; builds and fixtures carry them all. */
export function companionFiles(product = 'cli') {
  assert(Object.hasOwn(companions, product), 'Unknown native product');
  return [...companions[product]];
}

/** The files every archive of a product carries, its own executable first. */
export function runtimeFiles(product = 'cli') {
  assert(Object.hasOwn(executables, product), 'Unknown native product');
  return [executables[product], 'LICENSE', 'NATIVE-INSTALL.md', 'THIRD-PARTY-NOTICES.txt'];
}
const compressedLimit = 64 * 1024 * 1024;
const expandedLimit = 128 * 1024 * 1024;

/** Shared by generated-notice checks and final archive verification. */
export function assertDependencyNotices(notices) {
  assert(notices.trim().length > 0, 'Dependency notices are empty');
  assert(
    !/<year>|<copyright holders>/.test(notices),
    'Dependency notices contain placeholder attribution'
  );
}

function archiveRootName(name) {
  assert(/^[a-zA-Z0-9][a-zA-Z0-9._-]*\.tar\.gz$/.test(name), 'Invalid native archive name');
  return name.slice(0, -'.tar.gz'.length);
}

export function readBoundedFile(file, limit) {
  const descriptor = fs.openSync(
    file,
    fs.constants.O_RDONLY | fs.constants.O_NOFOLLOW | fs.constants.O_NONBLOCK
  );
  try {
    const stat = fs.fstatSync(descriptor);
    assert(stat.isFile() && stat.size <= limit, 'Artifact input must be a bounded regular file');
    const bytes = Buffer.alloc(stat.size + 1);
    let length = 0;
    while (length < bytes.length) {
      const count = fs.readSync(descriptor, bytes, length, bytes.length - length, null);
      if (!count) break;
      length += count;
    }
    assert.equal(length, stat.size, 'Artifact input changed while reading');
    return bytes.subarray(0, length);
  } finally {
    fs.closeSync(descriptor);
  }
}

/**
 * Consume cargo-dist metadata; do not maintain a second checksum/version catalog. `release`
 * marks the archive under release, which must carry every companion; a published archive
 * (an upgrade proof's previous release or driver) is read against its own manifest.
 */
export function selectNativeArtifact(
  manifestFile,
  archiveFile,
  target,
  product = 'cli',
  { release = false } = {}
) {
  assert(!release || !isProductRetired(product), 'Retired products cannot be release candidates');
  const requiredFiles = runtimeFiles(product);
  const manifest = JSON.parse(readBoundedFile(manifestFile, 4 * 1024 * 1024));
  const name = path.basename(archiveFile);
  archiveRootName(name);
  const artifact = manifest.artifacts?.[name];
  assert.equal(artifact?.kind, 'executable-zip', 'Manifest is missing the native archive');
  assert.equal(artifact.name, name, 'Manifest archive name mismatch');
  assert.deepEqual(artifact.target_triples, [target], 'Manifest target mismatch');
  assert(/^[a-f0-9]{64}$/.test(artifact.checksums?.sha256), 'Manifest requires SHA-256');
  const releases = manifest.releases?.filter((release) => release.artifacts.includes(name));
  assert.equal(releases?.length, 1, 'Archive must belong to exactly one release');
  assert.equal(releases[0].app_name, `tmt-${product}`, 'Archive must belong to the TMT release');
  const version = releases[0].app_version;
  assert(typeof version === 'string' && version.length > 0, 'Manifest requires a version');
  const assets = artifact.assets.map((asset) => asset.path);
  // cargo-dist declares an included directory as one asset named after it. The archive under
  // release must carry the skills its component declares; a published archive (an upgrade proof's
  // previous release) is read against its own manifest, because it may predate the declaration.
  const declared = (release ? shipsSkills(product) : assets.includes(skillsRoot))
    ? [skillsRoot]
    : [];
  // The companions this archive declares, in their one order.
  const declaration =
    product !== 'cli' && product !== 'driver-herdr' && assets.includes('TMT-USES.json');
  const carried = companionFiles(product).filter((companion) => assets.includes(companion));
  // Mirror the installer for both archive identities. The manifest must declare the tree.
  const hosted = supportsHostedTree(product) && assets.includes(hostedRoot);
  assert.deepEqual(
    assets.sort(),
    [
      ...requiredFiles,
      ...carried,
      ...declared,
      ...(hosted ? [hostedRoot] : []),
      ...(declaration ? ['TMT-USES.json'] : []),
    ].sort(),
    'Manifest must describe exactly the native runtime files'
  );
  if (release) {
    assert.deepEqual(
      carried,
      companionFiles(product),
      'A release archive must carry every companion executable'
    );
  }
  return {
    name,
    version,
    target,
    sha256: artifact.checksums.sha256,
    ...(product === 'cli' ? {} : { product }),
    ...(declaration ? { declaration: true } : {}),
    ...(declared.length > 0 ? { skills: true } : {}),
    ...(hosted ? { hosted: true } : {}),
    ...(carried.length > 0 ? { companions: carried } : {}),
  };
}

/** Extract only verified regular files into an owned directory and always remove it. */
export async function withNativeArtifact(archiveFile, metadata, inspect) {
  // Notice-only callers need no archive dependencies or Node package installation.
  const tar = await import('tar');
  const requiredFiles = runtimeFiles(metadata.product);
  const rootName = archiveRootName(metadata.name);
  const compressed = readBoundedFile(archiveFile, compressedLimit);
  assert.equal(
    createHash('sha256').update(compressed).digest('hex'),
    metadata.sha256,
    'Native archive checksum mismatch'
  );
  // Bound the whole stream, including metadata and padding, before tar parsing.
  const expanded = gunzipSync(compressed, { maxOutputLength: expandedLimit });
  const staging = fs.mkdtempSync(path.join(os.tmpdir(), 'tmt native archive '));
  try {
    const snapshot = path.join(staging, 'snapshot.tar');
    fs.writeFileSync(snapshot, expanded, { flag: 'wx', mode: 0o600 });
    const executables = [requiredFiles[0], ...(metadata.companions ?? [])];
    const expected = new Set(
      [
        ...requiredFiles,
        ...(metadata.companions ?? []),
        ...(metadata.declaration ? ['TMT-USES.json'] : []),
      ].map((name) => `${rootName}/${name}`)
    );
    const tree = `${rootName}/${skillsRoot}`;
    assert(
      !metadata.hosted || supportsHostedTree(metadata.product),
      'Unexpected hosted tree for this product'
    );
    const hostedTree = `${rootName}/${hostedRoot}`;
    const hostedFiles = new Set();
    const hostedDirectories = new Set();
    const seen = new Set();
    let skillFiles = 0;
    tar.t({
      file: snapshot,
      sync: true,
      strict: true,
      onReadEntry(entry) {
        assert(!seen.has(entry.path), `Duplicate native archive entry: ${entry.path}`);
        seen.add(entry.path);
        if (entry.path === `${rootName}/` && entry.type === 'Directory') return;
        const inTree =
          metadata.skills && (entry.path === tree || entry.path.startsWith(`${tree}/`));
        const inHosted = metadata.hosted && entry.path.startsWith(`${hostedTree}/`);
        const hostedDirectory = metadata.hosted && (entry.path === hostedTree || inHosted);
        if (hostedDirectory) {
          const relative = entry.path
            .slice(hostedTree.length)
            .replace(/^\//, '')
            .replace(/\/$/, '');
          assert(relative.length + 1 <= 1024, 'Hosted path exceeds its route bound');
          assert(
            !relative ||
              relative.split('/').every((part) => /^[A-Za-z0-9_-][A-Za-z0-9._-]*$/.test(part)),
            'Invalid hosted archive path'
          );
          if (entry.type === 'Directory') {
            assert.equal(entry.mode & 0o7000, 0, 'Hosted directories must not set special bits');
            hostedDirectories.add(entry.path.replace(/\/$/, ''));
            return;
          }
          assert(inHosted, 'Hosted tree root must be a directory');
          assert.equal(entry.mode & 0o111, 0, 'Hosted files must not be executable');
          hostedFiles.add(entry.path);
        }
        if (inTree && entry.type === 'Directory') {
          assert.equal(entry.mode & 0o7000, 0, 'Skill directories must not set special bits');
          return;
        }
        if (inTree) {
          skillFiles += 1;
          assert(skillFiles <= skillTreeFileLimit, 'Native archive carries too many skill files');
          assert(entry.size <= skillFileLimit, `Skill file exceeds its bound: ${entry.path}`);
        }
        assert(
          expected.has(entry.path) || inTree || inHosted,
          `Unexpected native archive entry: ${entry.path}`
        );
        assert.equal(entry.type, 'File', `Native archive entry must be regular: ${entry.path}`);
        assert.equal(entry.mode & 0o7000, 0, 'Native archive must not set special permission bits');
        if (entry.path === `${rootName}/TMT-USES.json`)
          assert(entry.size <= 4096, 'Extension declaration exceeds 4 KiB.');
        assert(inHosted || entry.size > 0, `Empty native archive entry: ${entry.path}`);
        if (executables.some((name) => entry.path === `${rootName}/${name}`)) {
          assert(entry.mode & 0o111, 'Native executable lacks execute permission');
        }
      },
    });
    for (const entry of expected) assert(seen.has(entry), `Missing native archive entry: ${entry}`);
    assert(!metadata.skills || skillFiles > 0, 'Native archive declares skills but carries none');
    if (metadata.hosted) {
      for (const required of ['index.html', 'THIRD-PARTY-NOTICES.txt'])
        assert(hostedFiles.has(`${hostedTree}/${required}`), 'Hosted entry or notices missing');
      for (const directory of hostedDirectories)
        assert(
          [...hostedFiles].some((file) => file.startsWith(`${directory}/`)),
          'Empty hosted archive directory'
        );
      for (const file of hostedFiles)
        assert(
          ![...hostedFiles].some((other) => other.startsWith(`${file}/`)),
          'Conflicting hosted archive paths'
        );
    }
    const extracted = path.join(staging, 'extracted');
    fs.mkdirSync(extracted);
    tar.x({ file: snapshot, cwd: extracted, sync: true, strict: true, preserveOwner: false });
    return await inspect(path.join(extracted, rootName));
  } finally {
    fs.rmSync(staging, { recursive: true, force: true });
  }
}
