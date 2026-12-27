import { spawnSync } from 'node:child_process';
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from 'vite-plus/test';
import { writeExecutable } from '../support/executable-fixture.mjs';

const script = fileURLToPath(new URL('../../../scripts/host-health.sh', import.meta.url));

/** A healthy host; each case replaces the readings it is about. */
const HEALTHY = {
  load: '{ 2.50 3.00 4.00 }',
  swap: 'total = 2048.00M  used = 532.48M  free = 1515.52M  (encrypted)',
  level: '1',
  memory: 'The system has 51539607552 (3145728 pages).\nSystem-wide memory free percentage: 76%',
  cores: '12',
  physmem: 'PhysMem: 20G used (3G wired, 1G compressor), 12G unused.',
};
type Readings = typeof HEALTHY;
const INFO = 'load1 2.5, memory free 76% (pressure level 1), swap 0.52 GB, unused 12.0 GB (info)';

let root: string;
let bin: string;

/** The fake system commands, published once and read-only; each case has its folder in FAKE_ROOT. */
beforeAll(() => {
  bin = mkdtempSync(path.join(os.tmpdir(), 'host-health-bin-'));
  const tool = (name: string, body: string) =>
    writeExecutable(path.join(bin, name), `#!/bin/sh\nD="$FAKE_ROOT"\n${body}\n`, 0o555);
  // The fake nap records itself and moves on: no case waits.
  tool('sleep', 'echo "$*" >>"$D/naps"');
  const set = 'S=first; [ -f "$D/naps" ] && S=later';
  tool(
    'sysctl',
    `${set}
case $2 in
  vm.loadavg) cat "$D/$S-load" ;;
  vm.swapusage) cat "$D/$S-swap" ;;
  hw.ncpu) cat "$D/$S-cores" ;;
  *) cat "$D/$S-level" ;;
esac`
  );
  tool('memory_pressure', `${set}\ncat "$D/$S-memory"`);
  tool('top', `${set}\ncat "$D/$S-physmem"`);
});
afterAll(() => rmSync(bin, { recursive: true, force: true }));

beforeEach(() => {
  root = mkdtempSync(path.join(os.tmpdir(), 'host-health-'));
});
afterEach(() => rmSync(root, { recursive: true, force: true }));

/** Runs the gate with fake system commands; `later` answers from the second reading on. */
function gate(
  mode: string | string[],
  first: Partial<Readings> = {},
  later: Partial<Readings> = first
) {
  for (const [set, readings] of [
    ['first', { ...HEALTHY, ...first }],
    ['later', { ...HEALTHY, ...later }],
  ] as const) {
    for (const [name, value] of Object.entries(readings)) {
      writeFileSync(path.join(root, `${set}-${name}`), value);
    }
  }
  const result = spawnSync(script, [mode].flat(), {
    encoding: 'utf8',
    env: { ...process.env, FAKE_ROOT: root, PATH: `${bin}:${process.env.PATH}` },
  });
  const naps = path.join(root, 'naps');
  return {
    status: result.status,
    line: result.stdout.trim(),
    naps: existsSync(naps) ? readFileSync(naps, 'utf8') : '',
  };
}

describe('host-health gate', () => {
  it('says GO after two readings 60 s apart', () => {
    expect(gate('--gate')).toEqual({
      status: 0,
      line: `GO ${INFO} (two readings 60 s apart)`,
      naps: '60\n',
    });
    expect(gate('--gate-once').line).toBe(`GO ${INFO}`);
  });

  it.each<[Partial<Readings>, string]>([
    [{ load: '{ 12.00 1.00 1.00 }' }, 'load1 12.0 >= 12'],
    [{ memory: 'System-wide memory free percentage: 19%' }, 'memory pressure: free 19%, level 1'],
    [{ level: '2' }, 'memory pressure: free 76%, level 2'],
    [{ swap: 'total = 8192.00M  used = 4096.00M' }, 'swap 4.0 GB >= 4'],
  ])('returns a first WAIT at once: %o', (readings, why) => {
    const result = gate('--gate', readings);
    expect(result).toMatchObject({ status: 1, naps: '' });
    expect(result.line).toContain(`WAIT ${why} | `);
    expect(result.line).toContain('(first reading)');
  });

  it('passes each limit just below its bound', () => {
    const result = gate('--gate-once', {
      load: '{ 11.99 13.00 13.00 }',
      memory: 'System-wide memory free percentage: 20%',
      swap: 'used = 3.99G',
    });
    expect(result.status).toBe(0);
  });

  it('says WAIT when the second reading fails', () => {
    const result = gate('--gate', {}, { load: '{ 12.50 3.00 3.00 }' });
    expect(result).toMatchObject({ status: 1, naps: '60\n' });
    expect(result.line).toContain('WAIT load1 12.5 >= 12');
    expect(result.line).toContain('(second reading, 60 s after GO)');
  });

  it('keeps the limit of 8 for a run that asks for a calm host, on both readings', () => {
    expect(gate('--gate', { load: '{ 9.00 1.00 1.00 }' }).status).toBe(0);
    const result = gate(['--gate-once', '--calm'], { load: '{ 8.00 1.00 1.00 }' });
    expect(result.status).toBe(1);
    expect(result.line).toContain('WAIT load1 8.0 >= 8');
    rmSync(path.join(root, 'naps'));
    const later = gate(['--gate', '--calm'], {}, { load: '{ 9.00 1.00 1.00 }' });
    expect(later).toMatchObject({ status: 1, naps: '60\n' });
  });

  it.each<[keyof Readings, string]>([
    ['load', 'load1 unreadable'],
    ['swap', 'swap unreadable'],
    ['cores', 'core count unreadable'],
    ['level', 'memory pressure unreadable'],
    ['memory', 'memory pressure unreadable'],
  ])('never says GO when %s cannot be read', (name, why) => {
    for (const value of ['', 'unexpected output']) {
      const result = gate('--gate-once', { [name]: value });
      expect(result.status).toBe(1);
      expect(result.line).toContain(`WAIT ${why}`);
    }
  });

  it('keeps unused memory as information only', () => {
    const result = gate('--gate-once', { physmem: '' });
    expect(result).toMatchObject({ status: 0 });
    expect(result.line).toContain('unused ? GB (info)');
  });

  it('refuses any other arguments', () => {
    expect(gate('--report').status).toBe(2);
  });
});
