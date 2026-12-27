#!/usr/bin/env node
// Install real archives through their CLI drivers in an isolated home, state and prefix.
// The first Pages release also resumes Core's cross-product replacement after activation.
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { parseArgs } from 'node:util';
import { fileURLToPath } from 'node:url';
import { selectNativeArtifact, withNativeArtifact } from './native-artifact-policy.mjs';
import { runPackedCommand } from './packed-command.mjs';
import { compareVersions } from './release-versions.mjs';
import { assertMacOsArchitecture } from './native-runtime-proof.mjs';

const OPTIONS = [
  'product',
  'archive',
  'manifest',
  'previous-archive',
  'previous-manifest',
  'driver-archive',
  'driver-manifest',
  'target',
];
/** Validate extension proof inputs, including the optional signed predecessor. */
export function extensionUpgradeOptions(args) {
  const { values } = parseArgs({
    args,
    options: {
      ...Object.fromEntries(OPTIONS.map((name) => [name, { type: 'string' }])),
      'page-store': { type: 'boolean' },
      'predecessor-cli': { type: 'string' },
      'page-proof': { type: 'string' },
      'predecessor-manifest': { type: 'string' },
    },
  });
  for (const name of OPTIONS) assert(values[name], `--${name} is required`);
  assert(
    ['ops', 'remote', 'page', 'digest'].includes(values.product),
    'Only extension products have this proof'
  );
  assert(!values['page-store'] || values.product === 'page', '--page-store requires Pages');
  if (
    ['page-proof', 'predecessor-cli', 'predecessor-manifest'].some(
      (key) => values[key] !== undefined
    )
  )
    assert(
      values['page-store'] &&
        values['predecessor-cli'] &&
        values['predecessor-manifest'] &&
        values['page-proof'],
      'The Pages predecessor needs its CLI archive, manifest and replacement proof'
    );
  return values;
}

// Run the release-source verifier with the same trust root as the rehearsal CLI.
function resumePageUpgrade({ values, root, env, prefix, driver, previous, current, channel, run }) {
  const proof = path.join(root, 'page-upgrade');
  fs.copyFileSync(values['page-proof'], proof, fs.constants.COPYFILE_EXCL);
  assertMacOsArchitecture(proof, values.target, { cwd: root, env });
  run(
    proof,
    [
      prefix,
      driver.version,
      previous.version,
      current.version,
      channel,
      path.resolve(values.archive),
      path.resolve(values.manifest),
    ],
    {
      cwd: root,
      env,
      timeoutMs: 60_000,
    }
  );
  for (const retired of ['bin/tmt-colab', 'lib/tmt-colab/current']) {
    assert.equal(
      fs.lstatSync(path.join(prefix, retired), { throwIfNoEntry: false }),
      undefined,
      `Retired activation remains: ${retired}`
    );
  }
}

// Run the installed predecessor again by its retained release path. The installer must
// still refuse a downgrade and keep the candidate selected throughout this round trip.
function seedRemote(link, version, run) {
  const retained = fs.realpathSync(link);
  const json = (binary, ...args) => JSON.parse(run(binary, [...args, '--json']));
  const checkVersion = (binary, expected) =>
    assert.equal(run(binary, ['--version']).trim(), `remote ${expected}`);
  checkVersion(retained, version);
  json(retained, 'settings', 'remote-name', 'Before upgrade');
  const { remoteId } = json(retained, 'members');
  assert.equal(typeof remoteId, 'string');
  assert(remoteId.length > 0);
  const check = (binary, name) => {
    assert.equal(json(binary, 'settings').remoteName, name);
    const members = json(binary, 'members');
    assert.equal(members.remoteId, remoteId, 'Remote database identity changed');
    assert.equal(members.displayName, name);
  };
  check(retained, 'Before upgrade');
  return (candidateVersion) => {
    const candidate = fs.realpathSync(link);
    assert.notEqual(candidate, retained);
    checkVersion(link, candidateVersion);
    check(link, 'Before upgrade');
    json(link, 'settings', 'remote-name', 'After upgrade');
    checkVersion(retained, version);
    check(retained, 'After upgrade');
    json(retained, 'settings', 'remote-name', 'After rollback');
    check(link, 'After rollback');
    assert.equal(fs.realpathSync(link), candidate);
  };
}

// Exercise both installed versions against one private store. Use the retained
// executable directly for rollback so the installer never selects an older version.
export function seedColab(initialLink, version, run, previousProduct = 'page', link = initialLink) {
  const retained = fs.realpathSync(initialLink);
  const json = (binary, ...args) => JSON.parse(run(binary, [...args, '--json']));
  const checkVersion = (binary, expected, product) =>
    assert.equal(run(binary, ['--version']).trim(), `${product} ${expected}`);
  checkVersion(retained, version, previousProduct);
  const title = 'Pages upgrade proof';
  const { pageId } = json(
    retained,
    ...(previousProduct === 'colab' ? ['page'] : []),
    'create',
    '--structured',
    '--no-open',
    '--title',
    title
  );
  assert.ok(typeof pageId === 'string' && pageId.length > 0);
  const expected = [];
  let revision;
  const insert = (binary, text) => {
    const receipt = json(binary, 'block', 'insert', pageId, '--type', 'paragraph', '--text', text);
    assert.equal(receipt.blockIds.length, 1);
    const [id] = receipt.blockIds;
    assert.ok(typeof id === 'string' && id.length > 0);
    assert.ok(typeof receipt.revision === 'string' && receipt.revision.length > 0);
    assert.notEqual(receipt.revision, revision);
    revision = receipt.revision;
    expected.push({ id, text });
  };
  const read = (binary) => {
    const page = json(binary, 'block', 'ls', pageId);
    assert.equal(page.pageId, pageId);
    assert.equal(page.title, title);
    assert.equal(page.revision, revision, 'Pages revision changed on reopen');
    assert.deepEqual(
      page.blocks.map(({ id, text }) => ({ id, text: text.s })),
      expected
    );
  };
  insert(retained, 'Before upgrade');
  return (candidateVersion) => {
    const candidate = fs.realpathSync(link);
    assert.notEqual(candidate, retained);
    checkVersion(link, candidateVersion, 'page');
    read(link);
    insert(link, 'After upgrade');
    checkVersion(retained, version, previousProduct);
    read(retained);
    insert(retained, 'After rollback');
    read(link);
    assert.equal(fs.realpathSync(link), candidate);
  };
}

export async function verifyExtensionUpgrade(values, runCommand = runPackedCommand) {
  const { product, target } = values;
  const replacing = Boolean(values['predecessor-cli']);
  const previousProduct = replacing ? 'colab' : product;
  // The archive under release is strict; the previous release and the CLI driver are published
  // archives, read against their own manifests.
  const current = selectNativeArtifact(values.manifest, values.archive, target, product, {
    release: true,
  });
  const previous = selectNativeArtifact(
    values['previous-manifest'],
    values['previous-archive'],
    target,
    previousProduct
  );
  const driverArtifact = selectNativeArtifact(
    values['driver-manifest'],
    values['driver-archive'],
    target
  );
  assert(
    compareVersions(previous.version, current.version) < 0,
    'Use actual separately versioned release artifacts, the candidate newer than the previous'
  );
  const architecture = { arm64: 'aarch64', x64: 'x86_64' }[process.arch];
  const platform = { darwin: 'apple-darwin', linux: 'unknown-linux-musl' }[process.platform];
  assert(architecture && platform, 'Unsupported verification host');
  assert.equal(target, `${architecture}-${platform}`, 'Use matching-host artifacts');
  const channel = current.version.includes('-') ? 'alpha' : 'stable';

  // The archive inventory, checksum and notices of both extension archives are checked before use.
  await withNativeArtifact(values.archive, current, async (source) => {
    assertMacOsArchitecture(path.join(source, `tmt-${product}`), target, {
      cwd: source,
      env: process.env,
    });
  });
  await withNativeArtifact(values['previous-archive'], previous, async (source) => {
    assertMacOsArchitecture(path.join(source, `tmt-${previousProduct}`), target, {
      cwd: source,
      env: process.env,
    });
  });
  await withNativeArtifact(values['driver-archive'], driverArtifact, async (driverSource) => {
    const remoteTransition = product === 'remote' && process.env.TMT_REMOTE_CANDIDATE === 'true';
    const seed = values['page-store'] ? seedColab : remoteTransition ? seedRemote : undefined;
    // Leave room for local extension sockets on Darwin.
    const root = fs.realpathSync(
      fs.mkdtempSync(
        seed ? `/tmp/tmt ${product} ` : path.join(os.tmpdir(), "tmt extension's upgrade ")
      )
    );
    try {
      const prefix = path.join(root, 'prefix with spaces');
      const state = path.join(root, 'separate application state');
      const env = {
        HOME: root,
        TMT_HOME: state,
        PATH: '',
        LANG: 'C',
        TMPDIR: root,
      };
      const driver = path.join(driverSource, 'tmt');
      assertMacOsArchitecture(driver, target, { cwd: root, env });
      const run = (args, expectedStatus = 0, cli = driver) =>
        JSON.parse(runCommand(cli, args, { cwd: root, env, expectedStatus, timeoutMs: 60_000 }));
      const install = (
        archive,
        manifest,
        { expectedStatus = 0, name = product, cli = driver, publishSkills = false } = {}
      ) =>
        run(
          [
            'extension',
            'install',
            name,
            '--yes',
            '--json',
            ...(publishSkills ? ['--skills'] : []),
            '--archive',
            path.resolve(archive),
            '--manifest',
            path.resolve(manifest),
            '--prefix',
            prefix,
            '--channel',
            channel,
          ],
          expectedStatus,
          cli
        );
      const listing = (cli = driver) =>
        run(['extension', 'list', '--json', '--prefix', prefix], 0, cli).extensions;
      const installedVersion = (name = product, cli = driver) =>
        listing(cli).find((entry) => entry.name === name)?.version;
      const releases = (name = product) =>
        fs.readdirSync(path.join(prefix, 'lib', `tmt-${name}`, 'releases')).length;

      const initialLink = path.join(prefix, 'bin', `tmt-${previousProduct}`);
      const candidateLink = path.join(prefix, 'bin', `tmt-${product}`);
      const installPrevious = (cli) => {
        assertMacOsArchitecture(cli, target, { cwd: root, env });
        const initial = install(values['previous-archive'], values['previous-manifest'], {
          name: previousProduct,
          cli,
          publishSkills: replacing,
        });
        assertMacOsArchitecture(initialLink, target, { cwd: root, env });
        assert.equal(initial.extension, previousProduct);
        assert.equal(initial.installed, true);
        assert.equal(initial.changed, true);
        assert.equal(initial.version, previous.version);
        if (replacing)
          assert.equal(initial.skills?.status, 'current', 'Colab skills were not installed');
        assert.equal(installedVersion(previousProduct, cli), previous.version);
        assert.equal(releases(previousProduct), 1);
      };
      if (replacing) {
        const oldCli = selectNativeArtifact(
          values['predecessor-manifest'],
          values['predecessor-cli'],
          target
        );
        assert(
          compareVersions(oldCli.version, driverArtifact.version) < 0,
          'Predecessor needs an older CLI'
        );
        assert(previous.skills && current.skills, 'Both releases must carry skills');
        await withNativeArtifact(values['predecessor-cli'], oldCli, async (source) =>
          installPrevious(path.join(source, 'tmt'))
        );
      } else installPrevious(driver);
      const rollback = seed
        ? seed(
            initialLink,
            previous.version,
            (binary, args) =>
              runCommand(binary, args, {
                cwd: root,
                env: { ...env, TMT_EXECUTABLE: driver },
                timeoutMs: 60_000,
              }),
            previousProduct,
            candidateLink
          )
        : undefined;
      const installedReleases = () => releases() + (replacing ? releases(previousProduct) : 0);
      if (replacing) {
        const refused = install(values.archive, values.manifest, { expectedStatus: 1 });
        assert.equal(refused.error.code, 'EXTENSION_INSTALL_FAILED');
        assert.match(refused.error.message, /Colab is already installed/);

        resumePageUpgrade({
          values,
          root,
          env,
          prefix,
          driver: driverArtifact,
          previous,
          current,
          channel,
          run: runCommand,
        });
        assert(!listing().some((entry) => entry.name === 'colab'), 'Retired Colab still listed');
      } else {
        const upgraded = install(values.archive, values.manifest);
        assert.equal(upgraded.changed, true);
        assert.equal(upgraded.version, current.version);
      }
      assertMacOsArchitecture(path.join(prefix, 'bin', `tmt-${product}`), target, {
        cwd: root,
        env,
      });
      assert.equal(installedVersion(), current.version);
      assert.equal(
        installedReleases(),
        2,
        'The previous release must stay on disk after the upgrade'
      );
      assert(
        !fs.existsSync(path.join(prefix, 'bin', 'tmt')),
        'An extension install must not create the CLI link'
      );

      rollback?.(current.version);
      assert.equal(install(values.archive, values.manifest).changed, false);
      const downgrade = install(values['previous-archive'], values['previous-manifest'], {
        expectedStatus: 1,
      });
      if (replacing) {
        // Across identities the old manifest cannot be installed as page or reactivated by name.
        assert.match(downgrade.error.message, /archive|manifest|release record/i);
        const retired = install(values['previous-archive'], values['previous-manifest'], {
          expectedStatus: 1,
          name: previousProduct,
        });
        assert.equal(retired.error.code, 'EXTENSION_UNKNOWN');
      } else assert.match(downgrade.error.message, /downgrade/);
      assert.equal(installedVersion(), current.version);
      assert.equal(installedReleases(), 2);
      if (replacing)
        console.log(`Pages skill transfer and Colab deactivation verified (${target})`);
      if (remoteTransition) console.log(`Remote rollback verified (${target})`);
      if (values['page-store']) console.log(`Pages rollback verified (${target})`);
      console.log(
        `Extension upgrade verified: ${product} ${previous.version} -> ${current.version} (${target})`
      );
    } finally {
      fs.rmSync(root, { recursive: true, force: true });
    }
  });
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  await verifyExtensionUpgrade(extensionUpgradeOptions(process.argv.slice(2)));
}
