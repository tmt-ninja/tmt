import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { DatabaseSync } from 'node:sqlite';
import { describe, expect, it } from 'vite-plus/test';
import { readCoreDatabase } from '../../scripts/native-database-layout.mjs';
import { snapshotState } from '../../scripts/migrated-state.mjs';
import { rehearsalKey } from '../../scripts/release-rehearsal-build.mjs';

const {
  HANDOFF_PROBE,
  hasInstallerHandoff,
  hasMovedInstallerHandoff,
  installerProtocol,
  requireInstallerProtocol,
  requireMovedInstallerProtocol,
  requireLegacyInventoryError,
  rehearsalSourceRefusal,
} = await import('../../scripts/native-upgrade-proof.mjs');
const options = { cwd: '/fixture', env: {} };
const legacy = () => {
  const error = new assert.AssertionError({ message: 'nonzero probe' });
  error.cause = {
    status: 1,
    stderr: '',
    stdout: JSON.stringify({
      error: {
        code: 'USAGE_ERROR',
        message:
          "error: unexpected argument '--handoff-version' found\n\nUsage: tmt __native-install",
      },
    }),
  };
  throw error;
};

describe('native installer protocol and legacy recovery controls', () => {
  it('snapshots the selected prior and current store through the existing observation-copy seam', () => {
    const root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'database-snapshot-')));
    const former = path.join(root, 'tmux-team.db');
    const current = path.join(root, 'tmt.db');
    const database = new DatabaseSync(former);
    try {
      database.exec(
        'CREATE TABLE _migrations (id INTEGER); INSERT INTO _migrations VALUES (1);' +
          "CREATE TABLE identities (id TEXT); INSERT INTO identities VALUES ('preserved');"
      );
    } finally {
      database.close();
    }
    try {
      const beforeBytes = fs.readFileSync(former);
      const before = snapshotState(readCoreDatabase(root), ['preserved']);
      expect(before.missing).toEqual([]);
      expect(fs.readFileSync(former)).toEqual(beforeBytes);
      // A fixture layout change exercises observation, not the public upgrade or rename engine.
      fs.renameSync(former, current);
      fs.symlinkSync('tmt.db', former);
      expect(snapshotState(readCoreDatabase(root), ['preserved'])).toEqual(before);
      expect(fs.readFileSync(current)).toEqual(beforeBytes);
      fs.writeFileSync(current, 'corrupt selected store');
      expect(() => snapshotState(readCoreDatabase(root), ['preserved'])).toThrow(
        'invalid SQLite header'
      );
    } finally {
      fs.rmSync(root, { recursive: true, force: true });
    }
  });

  it('checks the Go installer declarations and never falls back to Rust for a broken Go cut', () => {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), 'installer-go-source-'));
    const source = pathToFileURL(root + '/');
    const dir = path.join(root, 'go/internal/adapters/install');
    const published = path.join(dir, 'native_handoff.go');
    const pr = path.join(dir, 'native_pr_handoff_parent.go');
    try {
      fs.mkdirSync(dir, { recursive: true });
      fs.writeFileSync(path.join(root, 'go/VERSION'), '5.0.0-dev\n');
      const old = path.join(root, 'rust/crates/tmt-adapters/src/native_install');
      fs.mkdirSync(old, { recursive: true });
      fs.writeFileSync(path.join(old, 'handoff.rs'), 'pub const VERSION: u32 = 1;');
      expect(() => hasInstallerHandoff(source)).toThrow();
      for (const file of [published, pr])
        fs.copyFileSync(path.resolve('..', path.relative(root, file)), file);
      expect(hasInstallerHandoff(source)).toBe(true);
      expect(hasMovedInstallerHandoff(source)).toBe(true);
      for (const [file, version] of [
        [pr, 4],
        [published, 3],
        [published, 1],
      ] as const) {
        const bytes = fs.readFileSync(file, 'utf8');
        fs.writeFileSync(file, bytes.replace('Version = ' + version + '\n', 'Version = 99\n'));
        expect(() => hasMovedInstallerHandoff(source)).toThrow(
          version === 1 ? 'protocol 1' : 'protocols 3 and 4'
        );
        fs.writeFileSync(file, bytes);
      }
    } finally {
      fs.rmSync(root, { recursive: true, force: true });
    }
  });

  it('requires both source-declared moved protocols without treating malformed declarations as historical', () => {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), 'installer-move-source-'));
    const directory = path.join(root, 'rust/crates/tmt-adapters/src/native_install');
    const sourceRoot = pathToFileURL(`${root}/`);
    try {
      fs.mkdirSync(directory, { recursive: true });
      expect(hasMovedInstallerHandoff(sourceRoot)).toBe(false);
      const marker = path.join(directory, 'handoff.rs');
      const original = 'pub const VERSION: u32 = 1;\n';
      fs.writeFileSync(marker, original);
      expect(hasMovedInstallerHandoff(sourceRoot)).toBe(false);
      const moved = 'pub const MOVED_VERSION: u32 = 3;\npub const MOVED_PR_VERSION: u32 = 4;\n';
      fs.writeFileSync(marker, original + moved);
      expect(hasMovedInstallerHandoff(sourceRoot)).toBe(true);
      expect(hasInstallerHandoff(sourceRoot)).toBe(true);
      for (const content of [
        moved.replace('3', '5'),
        moved.replace('4', '2'),
        moved.split('\n')[0],
      ]) {
        fs.writeFileSync(marker, original + content);
        expect(() => hasMovedInstallerHandoff(sourceRoot)).toThrow('protocols 3 and 4');
      }
    } finally {
      fs.rmSync(root, { recursive: true, force: true });
    }
  });

  it('requires the exact moved probe while retaining the released protocol-one control', () => {
    const execute = (command: string, args: string[]) => {
      expect(command).toBe('/candidate/tmt');
      expect(args).toEqual(['__native-install', '--handoff-version', '3', '--probe', '--json']);
      return '{"protocol":3}\n';
    };
    expect(() => requireMovedInstallerProtocol('/candidate/tmt', options, execute)).not.toThrow();
    for (const output of [
      '{"protocol":1}',
      '{"protocol":4}',
      '{"protocol":3,"extra":true}',
      'invalid',
    ])
      expect(() => requireMovedInstallerProtocol('/candidate/tmt', options, () => output)).toThrow(
        'exactly'
      );
    expect(() => requireMovedInstallerProtocol('/candidate/tmt', options, legacy)).toThrow(
      'nonzero probe'
    );
  });

  it('uses candidate-source applicability, not a failed probe or mutable release version', () => {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), 'installer-source-'));
    const directory = path.join(root, 'rust/crates/tmt-adapters/src/native_install');
    const sourceRoot = pathToFileURL(`${root}/`);
    try {
      expect(() => hasInstallerHandoff(sourceRoot)).toThrow();
      fs.mkdirSync(directory, { recursive: true });
      expect(hasInstallerHandoff(sourceRoot)).toBe(false);
      for (const content of ['', 'pub const VERSION: u32 = 2;']) {
        fs.writeFileSync(path.join(directory, 'handoff.rs'), content);
        expect(() => hasInstallerHandoff(sourceRoot)).toThrow('protocol 1');
      }
      fs.writeFileSync(path.join(directory, 'handoff.rs'), 'pub const VERSION: u32 = 1;\n');
      expect(hasInstallerHandoff(sourceRoot)).toBe(true);
      // Source applicability never converts a legacy candidate response into a passing probe.
      expect(() => requireInstallerProtocol('/candidate/tmt', options, legacy)).toThrow(
        'before publication'
      );
    } finally {
      fs.rmSync(root, { recursive: true, force: true });
    }
  });
  it('probes the exact contract and requires it from a candidate', () => {
    const execute = (command: string, args: string[]) => {
      expect(command).toBe('/candidate/tmt');
      expect(args).toEqual(['__native-install', '--handoff-version', '1', '--probe', '--json']);
      return '{"protocol":1}\n';
    };
    expect(HANDOFF_PROBE).toHaveLength(5);
    expect(installerProtocol('/candidate/tmt', options, execute)).toBe('handoff');
    expect(() => requireInstallerProtocol('/candidate/tmt', options, execute)).not.toThrow();
    expect(installerProtocol('/old/tmt', options, legacy)).toBe('legacy');
    expect(() => requireInstallerProtocol('/old/tmt', options, legacy)).toThrow(
      'before publication'
    );
  });

  it.each([
    '{"protocol":2}',
    '{"protocol":1,"extra":true}',
    '{}',
    'invalid',
    '{"protocol":1}\nprogress',
    ' {"protocol":1}',
    '{"protocol":1}\n\n',
  ])('refuses malformed or unsupported candidate response %s', (output) => {
    expect(() => requireInstallerProtocol('/candidate/tmt', options, () => output)).toThrow(
      'exactly'
    );
  });

  it.each([
    { status: 1, stdout: '{"error":{"code":"IO_ERROR","message":"disk error"}}', stderr: '' },
    {
      status: 1,
      stdout: '{"error":{"code":"USAGE_ERROR","message":"another argument failed"}}',
      stderr: '',
    },
    { status: 1, stdout: 'not JSON', stderr: '' },
    { status: 1, stdout: '', stderr: 'permission denied' },
    { status: 137, stdout: '', stderr: '' },
  ])('never downgrades an unrelated probe failure to legacy', (cause) => {
    expect(() =>
      installerProtocol('/source/tmt', options, () => {
        const error = new Error('probe failed', { cause });
        throw error;
      })
    ).toThrow();
  });

  it('requires the published source to reject only the rehearsal sidecar key from alpha.872', () => {
    const root = fs.mkdtempSync(path.join(os.tmpdir(), 'source-record-'));
    try {
      const name = 'tmt-cli-x86_64-unknown-linux-musl.tar.gz';
      const archive = path.join(root, name);
      const sidecar = path.join(root, 'tmt-release-record.json.sig');
      const first = '5.0.0-alpha.872';
      for (const version of ['5.0.0-alpha.150', '5.0.0-alpha.870'])
        expect(rehearsalSourceRefusal(version, true, archive)).toBeNull();
      expect(rehearsalSourceRefusal(first, false, archive)).toBeNull();
      expect(() => rehearsalSourceRefusal(first, true, archive)).toThrow(/ENOENT/);
      fs.writeFileSync(sidecar, '{}');
      expect(() => rehearsalSourceRefusal(first, true, archive)).toThrow(/unsupported shape/);
      for (const version of [first, '5.0.0-alpha.1000', '5.0.0']) {
        const key = rehearsalKey();
        fs.writeFileSync(sidecar, key.signRecord(Buffer.from('fixture')));
        expect(rehearsalSourceRefusal(version, true, archive)).toEqual({
          error: {
            code: 'RELEASE_KEY_UNTRUSTED',
            message: `The release index for ${name} could not be authenticated: it is signed by key ${key.keyId}, which this version of tmt does not trust (the record next to ${name}). Nothing was installed.`,
          },
        });
      }
    } finally {
      fs.rmSync(root, { recursive: true, force: true });
    }
  });

  it('requires the actual historical error, not any failed install', () => {
    expect(() =>
      requireLegacyInventoryError({
        error: {
          code: 'NATIVE_INSTALL_FAILED',
          message: 'Unexpected native archive asset inventory.',
        },
      })
    ).not.toThrow();
    for (const error of [
      { code: 'NATIVE_INSTALL_FAILED', message: 'checksum mismatch' },
      {
        code: 'NATIVE_UPGRADE_INSTALLER_UNSUPPORTED',
        message: 'Unexpected native archive asset inventory.',
      },
      {
        code: 'NATIVE_INSTALL_FAILED',
        message: 'Unexpected native archive asset inventory. additional detail',
      },
    ])
      expect(() => requireLegacyInventoryError({ error })).toThrow();
  });
});
