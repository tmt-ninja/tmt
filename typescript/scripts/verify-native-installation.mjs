#!/usr/bin/env node
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { readCoreDatabase } from './native-database-layout.mjs';
import { pathToFileURL } from 'node:url';
import { parseArgs } from 'node:util';
import { selectNativeArtifact, withNativeArtifact } from './native-artifact-policy.mjs';
import {
  checkMigratedState,
  expectedMigrations,
  snapshotState,
  writePriorState,
} from './migrated-state.mjs';
import { runPackedCommand } from './packed-command.mjs';
import { candidateVersion, expectRehearsalCandidate } from './rehearsal-label.mjs';
import { assertMacOsArchitecture } from './native-runtime-proof.mjs';
import {
  hasInstallerHandoff,
  hasMovedInstallerHandoff,
  proveSourceBootstrap,
  requireInstallerProtocol,
  requireMovedInstallerProtocol,
} from './native-upgrade-proof.mjs';
import { CLI_NAMESPACE, readCliLayout } from './native-install-layout.mjs';

const { values } = parseArgs({
  options: {
    ...Object.fromEntries(
      [
        'archive',
        'manifest',
        'previous-archive',
        'previous-manifest',
        'target',
        'skill',
        'source-root',
        'bootstrap',
      ].map((name) => [name, { type: 'string' }])
    ),
    // The candidate is a rehearsal build with its signed record beside it (#8127).
    rehearsal: { type: 'boolean', default: false },
  },
});
expectRehearsalCandidate(values.rehearsal);
for (const name of [
  'archive',
  'manifest',
  'previous-archive',
  'previous-manifest',
  'target',
  'skill',
]) {
  assert(values[name], `--${name} is required`);
}
// Tooling may be newer than the candidate; expected skills and migrations are candidate data.
const sourceRoot = values['source-root']
  ? pathToFileURL(`${path.resolve(values['source-root'])}/`)
  : new URL('../../', import.meta.url);
const current = selectNativeArtifact(values.manifest, values.archive, values.target, 'cli', {
  release: true,
});
const previous = selectNativeArtifact(
  values['previous-manifest'],
  values['previous-archive'],
  values.target
);
assert.notEqual(
  previous.version,
  current.version,
  'Use actual separately versioned release artifacts'
);
const architecture = { arm64: 'aarch64', x64: 'x86_64' }[process.arch];
const platform = { darwin: 'apple-darwin', linux: 'unknown-linux-musl' }[process.platform];
assert(architecture && platform, 'Unsupported verification host');
assert.equal(values.target, `${architecture}-${platform}`, 'Use matching-host artifacts');

await withNativeArtifact(values.archive, current, async (source) => {
  await withNativeArtifact(values['previous-archive'], previous, async (oldSource) => {
    const root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), "tmt managed install's ")));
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
      const options = { cwd: root, env, timeoutMs: 60_000 };
      const inspectionOptions = { cwd: root, env };
      const installer = path.join(source, 'tmt');
      assertMacOsArchitecture(installer, values.target, inspectionOptions);
      assertMacOsArchitecture(path.join(oldSource, 'tmt'), values.target, inspectionOptions);
      if (values.bootstrap) {
        if (hasInstallerHandoff(sourceRoot)) {
          requireInstallerProtocol(installer, options);
          if (hasMovedInstallerHandoff(sourceRoot))
            requireMovedInstallerProtocol(installer, options);
        } else
          console.log(
            'Candidate source predates installer handoff; protocol gate not applicable (historical proof).'
          );
        proveSourceBootstrap({
          root: path.join(root, 'source proof'),
          source: path.join(oldSource, 'tmt'),
          rehearsal: values.rehearsal,
          current,
          previous,
          bootstrap: values.bootstrap,
          archive: values.archive,
          manifest: values.manifest,
          previousArchive: values['previous-archive'],
          previousManifest: values['previous-manifest'],
          expectedMigrations: expectedMigrations(sourceRoot),
          sourceRoot,
        });
      }
      assert.equal(
        runPackedCommand(installer, ['--version'], options).trim(),
        candidateVersion(current.version)
      );
      assert.equal(
        runPackedCommand(path.join(oldSource, 'tmt'), ['--version'], options).trim(),
        previous.version
      );
      const managed = path.join(prefix, 'bin/tmt');
      const run = (args) => runPackedCommand(managed, args, options);
      const install = (archive, manifest, flags = [], expectedStatus = 0) =>
        JSON.parse(
          runPackedCommand(
            installer,
            [
              '__native-install',
              '--archive',
              path.resolve(archive),
              '--manifest',
              path.resolve(manifest),
              '--prefix',
              prefix,
              '--channel',
              'alpha',
              ...flags,
              '--json',
            ],
            { ...options, expectedStatus }
          )
        );
      const initial = install(values['previous-archive'], values['previous-manifest'], ['--pin']);
      const initialLayout = readCliLayout(prefix);
      const pointer = initialLayout.current;
      if (hasMovedInstallerHandoff(sourceRoot)) {
        assert.equal(
          initialLayout.namespace,
          CLI_NAMESPACE,
          'Fresh install did not use the CLI namespace.'
        );
        for (const command of ['tmt', 'tmux-team'])
          assert.equal(
            fs.readlinkSync(path.join(prefix, 'bin', command)),
            `../${CLI_NAMESPACE}/current/tmt`
          );
      }
      assertMacOsArchitecture(managed, values.target, inspectionOptions);
      assert.equal(initial.changed, true);
      assert.equal(run(['--version']).trim(), previous.version);
      assert(
        !fs.existsSync(state),
        'Binary installation must not discover or create application state'
      );
      const originalPointer = fs.readlinkSync(pointer);
      const identity = JSON.parse(
        run(['identity', 'create', 'installation-proof', '--json'])
      ).identity;
      // Richer state than one identity: the candidate migrates it when it first opens it below.
      const written = [identity.id, ...writePriorState(run)];
      const database = readCoreDatabase(state);
      const originalDatabase = fs.readFileSync(database);
      const before = snapshotState(database, written);
      assert.deepEqual(
        before.missing,
        [],
        'The previous release did not keep what the proof wrote'
      );

      const blocked = install(values.archive, values.manifest, [], 1);
      assert.equal(blocked.error.code, 'NATIVE_INSTALL_FAILED');
      assert.match(blocked.error.message, /pinned/);
      assert.equal(fs.readlinkSync(pointer), originalPointer);
      assert.deepEqual(fs.readFileSync(readCoreDatabase(state)), originalDatabase);

      const upgraded = install(values.archive, values.manifest, ['--unpin']);
      const upgradedLayout = readCliLayout(prefix);
      assertMacOsArchitecture(managed, values.target, inspectionOptions);
      assert.equal(upgraded.changed, true);
      assert.notEqual(upgradedLayout.executable, initialLayout.executable);
      assert.equal(run(['--version']).trim(), candidateVersion(current.version));
      assert.equal(run(['learn', '--skill']), fs.readFileSync(values.skill, 'utf8'));
      assert.deepEqual(
        fs.readFileSync(readCoreDatabase(state)),
        originalDatabase,
        'Installation must not migrate or write SQLite'
      );
      assert.deepEqual(
        JSON.parse(run(['identity', 'show', 'installation-proof', '--json'])).identity,
        identity
      );
      assert.deepEqual(
        checkMigratedState({
          before,
          after: snapshotState(readCoreDatabase(state), written),
          expected: expectedMigrations(sourceRoot),
        }),
        [],
        `The candidate did not migrate the state ${previous.version} wrote cleanly`
      );
      const oldExecutable = initialLayout.executable;
      assert.equal(
        runPackedCommand(oldExecutable, ['--version'], options).trim(),
        previous.version
      );

      const activePointer = fs.readlinkSync(upgradedLayout.current);
      assert.equal(install(values.archive, values.manifest).changed, false);
      const downgrade = install(
        values['previous-archive'],
        values['previous-manifest'],
        ['--pin'],
        1
      );
      assert.match(downgrade.error.message, /downgrade/);
      assert.equal(fs.readlinkSync(readCliLayout(prefix).current), activePointer);
      assert.equal(run(['--version']).trim(), candidateVersion(current.version));
      assert.equal(fs.readdirSync(path.join(readCliLayout(prefix).root, 'releases')).length, 2);
      console.log(
        `Managed native lifecycle verified: ${previous.version} -> ${current.version} (${values.target})`
      );
    } finally {
      fs.rmSync(root, { recursive: true, force: true });
    }
  });
});
