import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { describe, expect, it, vi } from 'vite-plus/test';
import { paneLeader } from '../acceptance/harness/process.js';

it('leaves sibling worker records for the checkout sweep, even when a worker exits', async () => {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'colab-sweep-'));
  const tmpdir = vi.spyOn(os, 'tmpdir').mockReturnValue(directory);
  try {
    const { recordWorld, sweepWorlds } = await import('../acceptance/harness/world-registry.js');
    const stop = vi.fn();
    const record = { root: directory, socket: path.join(directory, 'absent.sock') };
    recordWorld(record);
    const [name] = fs.readdirSync(directory);
    expect(name).toMatch(new RegExp(`-${process.pid}[.]jsonl$`));
    const sibling = name.replace(`-${process.pid}.`, `-${process.pid + 1}.`);
    fs.renameSync(path.join(directory, name), path.join(directory, sibling));
    recordWorld(record);
    expect(await sweepWorlds(stop, 'process')).toEqual([]);
    expect(fs.readdirSync(directory)).toEqual([sibling]);
    expect(await sweepWorlds(stop, 'checkout')).toEqual([]);
    expect(fs.readdirSync(directory)).toEqual([]);
    expect(stop).not.toHaveBeenCalled();
  } finally {
    tmpdir.mockRestore();
    fs.rmSync(directory, { recursive: true, force: true });
  }
});

describe('acceptance pane leaders', () => {
  // Teardown signals the leader's process group; for pid 1 that is kill(-1), every process
  // this user owns on the host.
  it('refuses init and every value that is not a real process group', () => {
    for (const reported of ['1', '0', '-1', '-4242', '', 'NaN', '1.5', 'undefined'])
      expect(() => paneLeader(reported)).toThrow(`Invalid agent pane leader: ${reported}`);
  });

  it('accepts a reported pane pid above init', () => {
    expect(paneLeader('2')).toBe(2);
    expect(paneLeader('63424')).toBe(63424);
  });
});
