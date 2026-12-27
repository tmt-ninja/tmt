import { closeSync, mkdtempSync, openSync, realpathSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { afterEach, describe, expect, it, vi } from 'vite-plus/test';
import { serveLockOwners, signalServeLockOwner } from '../acceptance/harness/serve-lock.js';

afterEach(() => vi.restoreAllMocks());

describe('acceptance serve-lock signalling', () => {
  const lock = '/private/world/colab/serve.lock';
  const recordedPid = 12345;

  it('does not signal a recorded PID after the last holder closes the file', () => {
    const kill = vi.spyOn(process, 'kill').mockReturnValue(true);
    expect(signalServeLockOwner(lock, recordedPid, 'SIGTERM', () => new Set<number>())).toBe(false);
    expect(kill).not.toHaveBeenCalled();
  });

  it.each(['SIGTERM', 'SIGKILL'] as const)(
    'reports ambiguous ownership instead of sending %s to one of two holders',
    (signal) => {
      const kill = vi.spyOn(process, 'kill').mockReturnValue(true);
      const probe = () => new Set([recordedPid, recordedPid + 1]);
      expect(() => signalServeLockOwner(lock, recordedPid, signal, probe)).toThrow(
        'Private Colab serve lock has 2 holders: 12345, 12346',
      );
      expect(kill).not.toHaveBeenCalled();
    },
  );

  it('preserves a failed probe instead of reporting a clean exit', () => {
    const kill = vi.spyOn(process, 'kill').mockReturnValue(true);
    const failure = new Error('private lock probe failed');
    const probe = () => {
      throw failure;
    };
    expect(() => signalServeLockOwner(lock, recordedPid, 'SIGTERM', probe)).toThrow(failure);
    expect(kill).not.toHaveBeenCalled();
  });

  it('does not signal a reused recorded PID that no longer owns the private lock', () => {
    const kill = vi.spyOn(process, 'kill').mockReturnValue(true);
    const currentOwner = recordedPid + 1;
    const probe = vi.fn(() => new Set([currentOwner]));
    expect(signalServeLockOwner(lock, recordedPid, 'SIGTERM', probe)).toBe(false);
    expect(probe).toHaveBeenCalledExactlyOnceWith(lock);
    expect(kill).not.toHaveBeenCalled();
  });

  it('signals only a recorded PID confirmed by the current private-lock probe', () => {
    const kill = vi.spyOn(process, 'kill').mockReturnValue(true);
    expect(signalServeLockOwner(lock, recordedPid, 'SIGTERM', () => new Set([recordedPid]))).toBe(
      true,
    );
    expect(kill).toHaveBeenCalledExactlyOnceWith(recordedPid, 'SIGTERM');
  });

  it('does not wait for a lock holder that exited before the signal', () => {
    vi.spyOn(process, 'kill').mockImplementation(() => {
      throw Object.assign(new Error('exited'), { code: 'ESRCH' });
    });
    expect(signalServeLockOwner(lock, recordedPid, 'SIGTERM', () => new Set([recordedPid]))).toBe(
      false,
    );
  });

  it('a missing private lock attests no owner', () => {
    expect(serveLockOwners('/nonexistent-colab-test-world/serve.lock')).toEqual(new Set());
  });

  it('counts a real holder once across duplicate opens and forgets it on final close', () => {
    const root = mkdtempSync(path.join(realpathSync(tmpdir()), 'colab-serve-lock-'));
    const file = path.join(root, 'serve.lock');
    try {
      const first = openSync(file, 'wx', 0o600);
      try {
        const second = openSync(file, 'r');
        try {
          expect(serveLockOwners(file)).toEqual(new Set([process.pid]));
        } finally {
          closeSync(second);
        }
        expect(serveLockOwners(file)).toEqual(new Set([process.pid]));
      } finally {
        closeSync(first);
      }
      expect(serveLockOwners(file)).toEqual(new Set());
    } finally {
      rmSync(root, { recursive: true, force: true });
    }
  });
});
