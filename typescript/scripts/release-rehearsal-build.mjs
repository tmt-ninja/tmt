#!/usr/bin/env node
// Rehearsal builds for the offline signed-record gate (#8127). An archive install needs a signed
// release record next to the archive, and an unpublished candidate cannot have one: the release key
// signs only after the gates. A proof that must install a candidate therefore runs a rehearsal build
// of the same source, which trusts the production keys plus one throwaway key made here, in this
// process, and never written, uploaded, logged or passed on. The record of the candidate is signed
// with that throwaway key; real published releases keep their real signatures.
//
// A rehearsal build says "(rehearsal build)" in `--version` and in every refusal, is never published,
// and is named in no step that uploads an artifact (go/internal/archtest checks all three).
//
//   node release-rehearsal-build.mjs cli --bundle DIR --target T --out DIR [--source-root R]
//        [--bootstrap] [--go-test]
//     Builds the CLI for T from R as a rehearsal build at the bundle's version and writes, to OUT, its
//     archive, a one-target manifest, a record naming it and the bundle's other archives, the
//     record's throwaway sidecar and, with --bootstrap, the installer generated for them.
import assert from 'node:assert/strict';
import { createHash, generateKeyPairSync, sign as cryptoSign } from 'node:crypto';
import { spawnSync } from 'node:child_process';
import { copyFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { parseArgs } from 'node:util';
import { runPackedCommand } from './packed-command.mjs';
import { generateNativeBootstrap } from './native-bootstrap.mjs';
import { archivePrefix, productOfTag } from './native-release-policy.mjs';
import {
  RELEASE_RECORD,
  RELEASE_TARGETS,
  indexSignatureBytes,
  indexSignatureMessage,
  releaseRecordBytes,
  signaturePath,
} from './release-index.mjs';

const here = path.dirname(fileURLToPath(import.meta.url));
const RELEASE_BASE = 'https://github.com/tmt-ninja/tmt/releases/download/';
const sha256 = (bytes) => createHash('sha256').update(bytes).digest('hex');

/** A throwaway Ed25519 key: its private half lives only in this closure. */
export function rehearsalKey() {
  const { privateKey, publicKey } = generateKeyPairSync('ed25519');
  const raw = Buffer.from(publicKey.export({ format: 'jwk' }).x, 'base64url');
  const keyId = sha256(raw).slice(0, 16);
  return {
    keyId,
    publicKey: raw.toString('base64url'),
    /** The sidecar bytes Core verifies for a record. */
    signRecord: (bytes) =>
      indexSignatureBytes({
        keyId,
        signature: cryptoSign(null, indexSignatureMessage('record', bytes), privateKey),
      }),
  };
}

function run(command, args, { cwd, env = process.env } = {}) {
  const result = spawnSync(command, args, { cwd, env, stdio: ['ignore', 'inherit', 'inherit'] });
  if (result.error) throw result.error;
  if (result.status !== 0)
    throw new Error(`${path.basename(command)} failed with ${result.status}.`);
}

/** Builds the CLI archive and its one-target manifest as a rehearsal build trusting `key`. */
export function buildRehearsalCli({ sourceRoot, version, target, key, out }) {
  mkdirSync(out, { recursive: true });
  run(
    path.join(sourceRoot, 'go/scripts/go-native-artifact.sh'),
    ['--rehearsal-index-key', key.publicKey, target, version, out],
    { cwd: sourceRoot, env: { ...process.env, MACOSX_DEPLOYMENT_TARGET: '11.0' } }
  );
  const plan = path.join(out, 'rehearsal-plan.json');
  const planned = spawnSync(
    'python3',
    ['-I', path.join(sourceRoot, 'go/scripts/go-dist-plan.py'), `v${version}`, target],
    { cwd: sourceRoot, encoding: 'utf8' }
  );
  if (planned.error || planned.status !== 0)
    throw new Error(`go-dist-plan.py failed: ${planned.stderr ?? planned.error}`);
  writeFileSync(plan, planned.stdout);
  run('python3', ['-I', path.join(sourceRoot, 'go/scripts/go-dist-manifest.py'), plan, out], {
    cwd: sourceRoot,
  });
}

/**
 * Writes `tmt-release-record.json` and its throwaway sidecar into `out`. `archives` maps each
 * supported target to the archive file the record names, `manifest` is the manifest it names.
 */
export function writeRehearsalRecord({ product, tag, sourceSha, archives, manifest, out, key }) {
  const asset = (name, file) => {
    const bytes = readFileSync(file);
    return {
      name,
      url: `${RELEASE_BASE}${tag}/${name}`,
      size: bytes.length,
      sha256: sha256(bytes),
    };
  };
  const record = releaseRecordBytes({
    schemaVersion: 1,
    product,
    version: tag.slice(tag.lastIndexOf('v') + 1),
    tag,
    releaseId: 1,
    sourceSha,
    manifest: asset('dist-manifest.json', manifest),
    archives: Object.fromEntries(
      RELEASE_TARGETS.map((target) => {
        assert(archives[target], `The record needs an archive for ${target}.`);
        return [target, asset(`${archivePrefix(product)}-${target}.tar.gz`, archives[target])];
      })
    ),
  });
  mkdirSync(out, { recursive: true });
  writeFileSync(path.join(out, RELEASE_RECORD), record);
  writeFileSync(path.join(out, signaturePath(RELEASE_RECORD)), key.signRecord(record));
}

/** True when the release source carries the signed-record gate (#8127); older sources have none. */
export function sourceHasRecordGate(sourceRoot) {
  return existsSync(path.join(sourceRoot, 'go/internal/adapters/release/local_release.go'));
}

const sourceSha = () => process.env.GITHUB_SHA?.match(/^[a-f0-9]{40}$/)?.[0] ?? 'a'.repeat(40);

/**
 * The rehearsal candidate of a CLI release for the host target; see the header. `manifest` is the
 * candidate's real manifest (it names the tag) and `archiveOf` finds its real archive of a target.
 */
export async function rehearseCli({
  manifest,
  archiveOf,
  target,
  out,
  sourceRoot,
  bootstrap,
  goTest,
  key,
}) {
  const tag = JSON.parse(readFileSync(manifest, 'utf8')).announcement_tag;
  assert(/^v\d+\.\d+\.\d+(-alpha\.\d+)?$/.test(tag), `Unexpected candidate tag ${tag}.`);
  key ??= rehearsalKey();
  buildRehearsalCli({ sourceRoot, version: tag.slice(1), target, key, out });
  const archives = Object.fromEntries(
    RELEASE_TARGETS.map((name) => {
      const file =
        name === target
          ? path.join(out, `${archivePrefix('cli')}-${name}.tar.gz`)
          : archiveOf(name);
      assert(existsSync(file), `The candidate has no ${path.basename(file)}.`);
      return [name, file];
    })
  );
  writeRehearsalRecord({
    product: 'cli',
    tag,
    sourceSha: sourceSha(),
    archives,
    manifest: path.join(out, 'dist-manifest.json'),
    out,
    key,
  });
  if (bootstrap) {
    writeFileSync(
      path.join(out, 'install.sh'),
      await generateNativeBootstrap(path.join(out, 'dist-manifest.json'), out),
      { mode: 0o755 }
    );
  }
  if (goTest) {
    run(
      'go',
      [
        'test',
        '-tags',
        'releaserehearsal',
        '-ldflags',
        `-X github.com/tmt-ninja/tmt/go/internal/adapters/release.rehearsalIndexKey=${key.publicKey}`,
        './internal/adapters/release',
        '-run',
        'TestRehearsalBuild',
      ],
      { cwd: path.join(sourceRoot, 'go') }
    );
  }
  return {
    archive: path.join(out, `${archivePrefix('cli')}-${target}.tar.gz`),
    manifest: path.join(out, 'dist-manifest.json'),
    bootstrap: bootstrap ? path.join(out, 'install.sh') : null,
    keyId: key.keyId,
    tag,
  };
}

/**
 * Gives each staged published release that carries no signed record a throwaway-signed one beside
 * its archive, for the real bytes (a release published before records, such as the support floor,
 * has none, and the key that signs a real record is not here). `releases` maps a staged kind
 * (`previous`, `floor`, `driver`) to `{ product, tag }`. A release that has both files is left
 * as published; the record's other targets name this target's archive, which no install reads.
 */
const REHEARSAL_RECORD_MARK = '.rehearsal-record';

export function recordUnrecordedReleases({ directory, target, releases, key }) {
  for (const [kind, { product, tag }] of Object.entries(releases)) {
    const dir = path.join(directory, target, kind);
    const archive = path.join(dir, `${archivePrefix(product)}-${target}.tar.gz`);
    const manifest = path.join(dir, 'dist-manifest.json');
    if (!existsSync(archive) || !existsSync(manifest)) continue;
    // A record written here is marked, so a later proof in another process re-signs it with its
    // own throwaway key; a published record carries no mark and is never replaced.
    const mark = path.join(dir, REHEARSAL_RECORD_MARK);
    if (
      !existsSync(mark) &&
      existsSync(path.join(dir, RELEASE_RECORD)) &&
      existsSync(path.join(dir, signaturePath(RELEASE_RECORD)))
    )
      continue;
    writeRehearsalRecord({
      product,
      tag,
      sourceSha: sourceSha(),
      archives: Object.fromEntries(RELEASE_TARGETS.map((name) => [name, archive])),
      manifest,
      out: dir,
      key,
    });
    writeFileSync(mark, 'signed with a throwaway key; never published\n');
  }
}

// The first Pages verifier uses the same throwaway public key as its driver.
// Its output stays in the private rehearsal directory alongside that driver.
function buildPageProof({ sourceRoot, out, key }) {
  const proof = path.resolve(out, 'page-upgrade');
  runPackedCommand(
    'go',
    [
      'build',
      '-trimpath',
      '-mod=readonly',
      '-p',
      '2',
      '-tags',
      'nativecompat,releaseproof,releaserehearsal',
      '-ldflags',
      `-X github.com/tmt-ninja/tmt/go/internal/adapters/release.rehearsalIndexKey=${key.publicKey}`,
      '-o',
      proof,
      './scripts',
    ],
    {
      cwd: path.resolve(sourceRoot, 'go'),
      env: {
        ...process.env,
        CGO_ENABLED: '0',
        GOWORK: 'off',
        GOPROXY: 'off',
        GOTOOLCHAIN: 'local',
      },
      timeoutMs: 60_000,
    }
  );
  return proof;
}

/**
 * What the staged cut proof of `product` uses in place of its unpublished candidate or published
 * driver, built under `<directory>/<target>/rehearsal-build/`. A CLI candidate is rebuilt as a
 * rehearsal build with its record and installer. An extension candidate keeps its real bytes, gets
 * a record signed with the throwaway key and is driven by a rehearsal build of the CLI at the
 * driver's published version. Returns `{ candidate, driver }`, each `{ archive, manifest, ... }`.
 */
export async function rehearseStaged({
  directory,
  product,
  tag,
  target,
  sourceRoot,
  driverTag,
  previousTag,
  floorTag,
}) {
  const out = path.join(directory, target, 'rehearsal-build');
  const staged = (name, kind) => path.join(directory, name, kind);
  const key = rehearsalKey();
  recordUnrecordedReleases({
    directory,
    target,
    key,
    releases: {
      // The retired predecessor must keep its published record and signature.
      ...(previousTag && productOfTag(previousTag) === product
        ? { previous: { product, tag: previousTag } }
        : {}),
      ...(floorTag ? { floor: { product, tag: floorTag } } : {}),
      ...(driverTag ? { driver: { product: 'cli', tag: driverTag } } : {}),
    },
  });
  if (product === 'cli') {
    const candidate = await rehearseCli({
      manifest: path.join(staged(target, 'candidate'), 'dist-manifest.json'),
      archiveOf: (name) =>
        path.join(staged(name, 'candidate'), `${archivePrefix('cli')}-${name}.tar.gz`),
      target,
      out: path.join(out, 'candidate'),
      sourceRoot,
      bootstrap: true,
      key,
    });
    return { candidate };
  }
  assert(driverTag?.startsWith('v'), 'An extension proof needs the published CLI driver tag.');
  const driverOut = path.join(out, 'driver');
  buildRehearsalCli({ sourceRoot, version: driverTag.slice(1), target, key, out: driverOut });
  const real = staged(target, 'candidate');
  const candidateOut = path.join(out, 'candidate');
  mkdirSync(candidateOut, { recursive: true });
  const archive = `${archivePrefix(product)}-${target}.tar.gz`;
  copyFileSync(path.join(real, archive), path.join(candidateOut, archive));
  copyFileSync(
    path.join(real, 'dist-manifest.json'),
    path.join(candidateOut, 'dist-manifest.json')
  );
  writeRehearsalRecord({
    product,
    tag,
    sourceSha: sourceSha(),
    archives: Object.fromEntries(
      RELEASE_TARGETS.map((name) => [
        name,
        path.join(staged(name, 'candidate'), `${archivePrefix(product)}-${name}.tar.gz`),
      ])
    ),
    manifest: path.join(real, 'dist-manifest.json'),
    out: candidateOut,
    key,
  });
  return {
    ...(product === 'page' && previousTag && productOfTag(previousTag) === 'colab'
      ? { pageProof: buildPageProof({ sourceRoot, out, key }) }
      : {}),
    candidate: {
      archive: path.join(candidateOut, archive),
      manifest: path.join(candidateOut, 'dist-manifest.json'),
    },
    driver: {
      archive: path.join(driverOut, `${archivePrefix('cli')}-${target}.tar.gz`),
      manifest: path.join(driverOut, 'dist-manifest.json'),
    },
  };
}

async function main(argv) {
  const [command, ...rest] = argv;
  const { values } = parseArgs({
    args: rest,
    options: {
      bundle: { type: 'string' },
      target: { type: 'string' },
      out: { type: 'string' },
      'source-root': { type: 'string' },
      bootstrap: { type: 'boolean', default: false },
      'go-test': { type: 'boolean', default: false },
    },
  });
  assert.equal(
    command,
    'cli',
    'Usage: release-rehearsal-build.mjs cli --bundle D --target T --out D'
  );
  for (const name of ['bundle', 'target', 'out']) assert(values[name], `--${name} is required`);
  const bundle = path.resolve(values.bundle);
  const result = await rehearseCli({
    manifest: path.join(bundle, 'dist-manifest.json'),
    archiveOf: (name) => path.join(bundle, `${archivePrefix('cli')}-${name}.tar.gz`),
    target: values.target,
    out: path.resolve(values.out),
    sourceRoot: path.resolve(values['source-root'] ?? path.join(here, '../..')),
    bootstrap: values.bootstrap,
    goTest: values['go-test'],
  });
  console.log(
    `Rehearsal build of ${result.tag} for ${values.target}, trusting throwaway key ${result.keyId} (not published).`
  );
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  await main(process.argv.slice(2));
}
