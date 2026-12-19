import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import { readCoreDatabase } from './native-database-layout.mjs';
import { bootstrapTools } from './native-bootstrap-proof.mjs';
import { runPackedCommand } from './packed-command.mjs';
import { candidateVersion } from './rehearsal-label.mjs';
import { readBoundedFile } from './native-artifact-policy.mjs';
import {
  parseIndexSignature,
  RELEASE_RECORD,
  SIGNATURE_LIMIT,
  signaturePath,
} from './release-index.mjs';
import { compareVersions } from './release-versions.mjs';
import { assertMacOsArchitecture } from './native-runtime-proof.mjs';
import { checkMigratedState, snapshotState, writePriorState } from './migrated-state.mjs';
import { CLI_NAMESPACE, readCliLayout } from './native-install-layout.mjs';

export const HANDOFF_PROBE = ['__native-install', '--handoff-version', '1', '--probe', '--json'];

function goInstallerSource(sourceRoot) {
  if (!fs.existsSync(new URL('go/VERSION', sourceRoot))) return;
  const owner = new URL('go/internal/adapters/install/', sourceRoot);
  const handoff = fs.readFileSync(new URL('native_handoff.go', owner), 'utf8');
  assert.match(
    handoff,
    /^const nativeLegacyHandoffVersion = 1$/m,
    'Candidate source must declare installer handoff protocol 1'
  );
  return { owner, handoff };
}

/** Candidate source owns historical applicability; malformed/new protocols never become legacy. */
export function hasInstallerHandoff(sourceRoot) {
  if (goInstallerSource(sourceRoot)) return true;
  const directory = new URL('rust/crates/tmt-adapters/src/native_install/', sourceRoot);
  assert(fs.statSync(directory).isDirectory(), 'Candidate installer source is required');
  const marker = new URL('handoff.rs', directory);
  if (!fs.existsSync(marker)) return false;
  assert.match(
    fs.readFileSync(marker, 'utf8'),
    /pub const VERSION: u32 = 1;/,
    'Candidate source must declare installer handoff protocol 1'
  );
  return true;
}

/** Source declares the moved-prefix protocols; a failed probe never selects historical mode. */
export function hasMovedInstallerHandoff(sourceRoot) {
  const go = goInstallerSource(sourceRoot);
  if (go) {
    const pr = fs.readFileSync(new URL('native_pr_handoff_parent.go', go.owner), 'utf8');
    assert(
      /^const NativeHandoffVersion = 3$/m.test(go.handoff) &&
        /^const nativeMovedPRHandoffVersion = 4$/m.test(pr),
      'Candidate source must declare moved installer protocols 3 and 4'
    );
    return true;
  }
  if (!hasInstallerHandoff(sourceRoot)) return false;
  const source = fs.readFileSync(
    new URL('rust/crates/tmt-adapters/src/native_install/handoff.rs', sourceRoot),
    'utf8'
  );
  if (!/pub const MOVED_(?:PR_)?VERSION\b/.test(source)) return false;
  assert(
    /pub const MOVED_VERSION: u32 = 3;/.test(source) &&
      /pub const MOVED_PR_VERSION: u32 = 4;/.test(source),
    'Candidate source must declare moved installer protocols 3 and 4'
  );
  return true;
}

export function requireMovedInstallerProtocol(executable, options, execute = runPackedCommand) {
  const output = execute(
    executable,
    ['__native-install', '--handoff-version', '3', '--probe', '--json'],
    options
  );
  assert(
    output === '{"protocol":3}' || output === '{"protocol":3}\n',
    'Installer must answer exactly {"protocol":3}'
  );
}

/** Exact protocol response: malformed output and unrelated failures never identify a legacy source. */
export function installerProtocol(executable, options, execute = runPackedCommand) {
  try {
    const output = execute(executable, HANDOFF_PROBE, options);
    assert(
      output === '{"protocol":1}' || output === '{"protocol":1}\n',
      'Installer must answer exactly {"protocol":1}'
    );
    return 'handoff';
  } catch (error) {
    const cause = error.cause;
    if (cause?.status === 1 && cause.stderr === '') {
      const failure = JSON.parse(cause.stdout);
      if (
        failure.error?.code === 'USAGE_ERROR' &&
        typeof failure.error.message === 'string' &&
        failure.error.message.startsWith("error: unexpected argument '--handoff-version' found\n")
      )
        return 'legacy';
    }
    throw error;
  }
}

export function requireInstallerProtocol(executable, options, execute = runPackedCommand) {
  assert.equal(
    installerProtocol(executable, options, execute),
    'handoff',
    'Candidate must support installer handoff protocol 1 before publication'
  );
}

/** Only the historical inventory rejection satisfies the recovery control. */
export function requireLegacyInventoryError(result) {
  assert.equal(result.error?.code, 'NATIVE_INSTALL_FAILED');
  assert.equal(result.error.message, 'Unexpected native archive asset inventory.');
}

// Alpha.872 was the first published CLI with the offline record gate (#8127).
// The published source must reject the rehearsal key. Only the candidate can
// authenticate that same record, which its bootstrap must do after the refusal.
export function rehearsalSourceRefusal(version, rehearsal, archive) {
  if (!rehearsal || compareVersions(version, '5.0.0-alpha.872') < 0) return null;
  const name = path.basename(archive);
  const sidecar = path.join(path.dirname(archive), signaturePath(RELEASE_RECORD));
  const { keyId } = parseIndexSignature(readBoundedFile(sidecar, SIGNATURE_LIMIT));
  return {
    error: {
      code: 'RELEASE_KEY_UNTRUSTED',
      message: `The release index for ${name} could not be authenticated: it is signed by key ${keyId}, which this version of tmt does not trust (the record next to ${name}). Nothing was installed.`,
    },
  };
}

/** Real source executable and receipt, then real candidate bootstrap; no public upgrade or delegation claim. */
export function proveSourceBootstrap({
  root,
  source,
  current,
  previous,
  bootstrap,
  archive,
  manifest,
  previousArchive,
  previousManifest,
  rehearsal,
  sourceRoot,
  expectedMigrations,
  report = console.log,
}) {
  const started = performance.now();
  fs.mkdirSync(root);
  const prefix = path.join(root, 'source prefix with spaces');
  const state = path.join(root, 'source state');
  const env = {
    HOME: root,
    TMT_HOME: state,
    TMPDIR: root,
    PATH: '',
    LANG: 'C',
  };
  const options = { cwd: root, env, timeoutMs: 60_000 };
  const inspectionOptions = { cwd: root, env };
  const installed = path.join(prefix, 'bin/tmt');
  const sourceInstall = (inputArchive, inputManifest, expectedStatus = 0) =>
    JSON.parse(
      runPackedCommand(
        source,
        [
          '__native-install',
          '--archive',
          path.resolve(inputArchive),
          '--manifest',
          path.resolve(inputManifest),
          '--prefix',
          prefix,
          '--channel',
          'alpha',
          '--json',
        ],
        { ...options, expectedStatus }
      )
    );
  assert.equal(sourceInstall(previousArchive, previousManifest).changed, true);
  const originalLayout = readCliLayout(prefix);
  const pointer = originalLayout.current;
  assertMacOsArchitecture(installed, previous.target, inspectionOptions);
  assert.equal(runPackedCommand(installed, ['--version'], options).trim(), previous.version);
  const protocol = installerProtocol(installed, options);
  const run = (args) => runPackedCommand(installed, args, options);
  const ids = writePriorState(run);
  const database = readCoreDatabase(state);
  const databaseBytes = fs.readFileSync(database);
  const before = snapshotState(database, ids);
  assert.deepEqual(before.missing, []);
  const priorPointer = fs.readlinkSync(pointer);
  const priorReceipt = fs.readFileSync(path.join(pointer, 'receipt.json'));
  const priorBytes = fs.readFileSync(installed);
  const installationInventory = (directory = prefix) =>
    fs
      .readdirSync(directory, { recursive: true })
      .sort()
      .map((name) => {
        const file = path.join(directory, name);
        const stat = fs.lstatSync(file);
        if (stat.isSymbolicLink()) return [name, 'symlink', fs.readlinkSync(file)];
        if (stat.isDirectory()) return [name, 'directory'];
        assert(stat.isFile(), 'Installation contains an unexpected file type');
        return [
          name,
          'file',
          stat.mode,
          createHash('sha256').update(fs.readFileSync(file)).digest('hex'),
        ];
      });
  const priorInventory = installationInventory();
  // Offline installation keeps the source's inventory policy even after #1454.
  // A protocol-capable source's self-upgrade delegation is proved by adapter acceptance.
  const inventoryChanged = (current.companions ?? []).some(
    (name) => !(previous.companions ?? []).includes(name)
  );
  const refusal = rehearsalSourceRefusal(previous.version, rehearsal, archive);
  if (refusal || inventoryChanged) {
    const result = sourceInstall(archive, manifest, 1);
    if (refusal) assert.deepEqual(result, refusal);
    else requireLegacyInventoryError(result);
    assert.equal(fs.readlinkSync(pointer), priorPointer);
    assert(
      fs.readFileSync(installed).equals(priorBytes),
      'Rejected installation changed old bytes'
    );
    assert(fs.readFileSync(path.join(pointer, 'receipt.json')).equals(priorReceipt));
    assert.deepEqual(
      installationInventory(),
      priorInventory,
      'Rejected installation left partial files or changed permissions'
    );
    report(
      `Source offline ${refusal ? 'rehearsal key' : 'inventory'} rejection verified: ${previous.version}; ${protocol} source (not self-upgrade).`
    );
  } else {
    assert.equal(sourceInstall(archive, manifest).changed, true);
    report(
      `Source offline installation verified: ${previous.version}; ${protocol} source (not delegation).`
    );
  }
  assert(
    fs.readFileSync(readCoreDatabase(state)).equals(databaseBytes),
    'Source installer changed application state'
  );
  const tools = bootstrapTools(root);
  const rollback = readCliLayout(prefix);
  const rollbackPointer = fs.readlinkSync(rollback.current);
  const rollbackInventory = installationInventory(rollback.root);
  runPackedCommand(
    '/bin/sh',
    [path.resolve(bootstrap), '--prefix', prefix, '--no-skill', '--no-setup'],
    {
      ...options,
      timeoutMs: 30_000,
      env: {
        ...env,
        PATH: tools,
        TMT_FIXTURE_VERSION: current.version,
        TMT_FIXTURE_NAME: current.name,
        TMT_FIXTURE_MANIFEST: path.resolve(manifest),
        TMT_FIXTURE_ARCHIVE: path.resolve(archive),
        TMT_FIXTURE_RECORD: path.join(path.dirname(path.resolve(archive)), RELEASE_RECORD),
      },
    }
  );
  assert.equal(run(['--version']).trim(), candidateVersion(current.version));
  const active = readCliLayout(prefix);
  if (hasMovedInstallerHandoff(sourceRoot)) {
    assert.equal(active.namespace, CLI_NAMESPACE, 'Bootstrap did not move the CLI namespace.');
    for (const command of ['tmt', 'tmux-team'])
      assert.equal(
        fs.readlinkSync(path.join(prefix, 'bin', command)),
        `../${CLI_NAMESPACE}/current/tmt`
      );
    assert(
      !fs
        .readdirSync(path.join(prefix, 'bin'))
        .some((name) => name !== 'tmt' && name !== 'tmux-team'),
      'Bootstrap left a temporary command link'
    );
  }
  if (active.namespace !== rollback.namespace) {
    assert.equal(
      fs.readlinkSync(rollback.current),
      rollbackPointer,
      'Bootstrap changed rollback current'
    );
    assert.deepEqual(
      installationInventory(rollback.root),
      rollbackInventory,
      'Bootstrap changed rollback prefix'
    );
  }
  assertMacOsArchitecture(installed, current.target, inspectionOptions);
  assert(
    fs.readFileSync(readCoreDatabase(state)).equals(databaseBytes),
    'Bootstrap changed application state'
  );
  const oldExecutable = originalLayout.executable;
  assert(fs.readFileSync(oldExecutable).equals(priorBytes), 'Bootstrap lost old executable');
  run(['identity', 'ls', '--json']);
  assert.deepEqual(
    checkMigratedState({
      before,
      after: snapshotState(readCoreDatabase(state), ids),
      expected: expectedMigrations,
    }),
    []
  );
  assert(
    !fs.readdirSync(root).some((name) => name.startsWith('tmt-bootstrap.')),
    'Bootstrap staging leaked'
  );
  report(
    `Source/bootstrap proof: ${previous.version} -> ${current.version} (${current.target}), ${Math.ceil((performance.now() - started) / 1000)} seconds; curl acquisition injected.`
  );
}
