import { spawnSync } from 'node:child_process';
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from 'vite-plus/test';
import { writeExecutable } from '../support/executable-fixture.mjs';

const script = fileURLToPath(new URL('../../../scripts/host-health.sh', import.meta.url));

/** `vm_stat` of macOS, cut to a few of its lines, with this many pages swapped out since the start. */
const vmStat = (
  swapouts: number | string
) => `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                              812345.
Pages occupied by compressor:            123456.
Compressions:                          98765432.
Swapins:                                 654321.
Swapouts:                       ${swapouts}.
`;

/** A healthy host; each case replaces the readings it is about. */
const HEALTHY = {
  load: '{ 2.50 3.00 4.00 }',
  swap: 'total = 2048.00M  used = 532.48M  free = 1515.52M  (encrypted)',
  level: '1',
  memory: 'The system has 51539607552 (3145728 pages).\nSystem-wide memory free percentage: 76%',
  cores: '12',
  physmem: 'PhysMem: 20G used (3G wired, 1G compressor), 12G unused.',
  vmstat: vmStat(12345),
  /** The exit code of `vm_stat`. */
  vmexit: '0',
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
  // The fake nap records itself and moves on: no case waits. From then on the later readings count.
  tool('sleep', 'echo "$*" >>"$D/naps"\n[ ! -f "$D/nap-fails" ]');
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
  tool('vm_stat', `${set}\ncat "$D/$S-vmstat"\nexit "$(cat "$D/$S-vmexit")"`);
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

const OLD_SWAP = 'total = 10240.00M  used = 9011.20M  free = 1228.80M  (encrypted)';
const free = (percent: number) => ({
  memory: `System-wide memory free percentage: ${percent}%`,
});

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
    [{ ...free(49), swap: OLD_SWAP }, 'swap 8.8 GB >= 4 without clear room (free 49%, level 1)'],
    [
      { level: '2', swap: OLD_SWAP },
      'memory pressure: free 76%, level 2; swap 8.8 GB >= 4 without clear room (free 76%, level 2)',
    ],
    [{ swap: '' }, 'swap unreadable'],
    [{ vmstat: '' }, 'swap-outs unreadable'],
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

  describe('with swap from an earlier peak (#9805)', () => {
    const APART = '(two readings 60 s apart)';
    const SECOND = '(second reading, 60 s after GO)';

    it('says GO with clear room and no swap-outs between the readings, and prints the swap', () => {
      const result = gate('--gate', { ...free(82), swap: OLD_SWAP });
      expect(result).toEqual({
        status: 0,
        line: `GO load1 2.5, memory free 82% (pressure level 1), swap 8.80 GB, unused 12.0 GB (info) ${APART}`,
        naps: '60\n',
      });
      expect(gate(['--gate', '--calm'], { ...free(82), swap: OLD_SWAP }).status).toBe(0);
    });

    it.each<[string, Partial<Readings>, string | null]>([
      ['50% free', free(50), null],
      ['49% free', free(49), 'swap 4.0 GB >= 4 without clear room (free 49%, level 1)'],
      ['49% free and less swap', { ...free(49), swap: 'used = 4095.99M' }, null],
      ['pressure level 2', { level: '2' }, 'memory pressure: free 76%, level 2; swap 4.0 GB >= 4'],
      ['an unknown pressure level', { level: '0' }, 'swap 4.0 GB >= 4 without clear room'],
    ])('asks for clear room from 4 GB on, on both readings: %s', (_name, readings, why) => {
      const now = { swap: 'used = 4096.00M', ...readings };
      const first = gate('--gate', now);
      expect(first).toMatchObject(why ? { status: 1, naps: '' } : { status: 0, naps: '60\n' });
      if (why) expect(first.line).toContain(`WAIT ${why}`);
      rmSync(path.join(root, 'naps'), { force: true });
      const second = gate('--gate', {}, now);
      expect(second).toMatchObject({ status: why ? 1 : 0, naps: '60\n' });
      if (why) expect(second.line).toContain(`WAIT ${why}`);
      expect(second.line).toContain(why ? SECOND : APART);
    });

    it.each([
      ['little swap', {}],
      ['old swap and room', { ...free(82), swap: OLD_SWAP }],
    ])('refuses while pages are swapped out, with %s', (_name, readings) => {
      // The used swap is the same on both readings: only the counter shows it.
      const result = gate('--gate', readings, { ...readings, vmstat: vmStat(12346) });
      expect(result).toMatchObject({ status: 1, naps: '60\n' });
      expect(result.line).toContain('WAIT swap-outs between readings: 1 | ');
      expect(result.line).toContain(SECOND);
    });

    it('does not take more used swap for swap-outs', () => {
      const result = gate('--gate', { swap: 'used = 100.00M' }, { swap: 'used = 3.99G' });
      expect(result.status).toBe(0);
      expect(result.line).toContain('swap 3.99 GB');
    });

    it('compares the counter as a number, up to 15 digits', () => {
      const from = (before: string, after: string) => {
        rmSync(path.join(root, 'naps'), { force: true });
        return gate('--gate', { vmstat: vmStat(before) }, { vmstat: vmStat(after) });
      };
      expect(from('0', '0').status).toBe(0);
      expect(from('99', '100').line).toContain('WAIT swap-outs between readings: 1 | ');
      expect(from('999999999999998', '999999999999999').line).toContain(
        'WAIT swap-outs between readings: 1 | '
      );
      expect(from('1000000000000000', '1000000000000000').line).toContain('swap-outs unreadable');
    });

    it('refuses a counter that went backwards', () => {
      const result = gate('--gate', {}, { vmstat: vmStat(12344) });
      expect(result).toMatchObject({ status: 1, naps: '60\n' });
      expect(result.line).toContain('WAIT the swap-out counter went backwards | ');
    });

    it.each<[string, Partial<Readings>]>([
      ['nothing', { vmstat: '' }],
      ['no such line', { vmstat: vmStat(1).replace('Swapouts', 'Swapins') }],
      ['no number', { vmstat: vmStat('?') }],
      ['no pages', { vmstat: vmStat('').replace(/ +\.\n$/, '\n') }],
      ['a negative number', { vmstat: vmStat(-1) }],
      ['a fraction', { vmstat: vmStat('12345.5') }],
      ['text behind the number', { vmstat: vmStat('12345. 7') }],
      ['a cut line', { vmstat: vmStat(12345).replace(/\.\n$/, '') }],
      ['two counters', { vmstat: vmStat(12345) + vmStat(12345) }],
      ['a good listing from a failed tool', { vmexit: '1' }],
    ])('refuses a counter that cannot be read, on either reading: %s', (_name, broken) => {
      const first = gate('--gate', broken);
      expect(first).toMatchObject({ status: 1, naps: '' });
      expect(first.line).toContain('WAIT swap-outs unreadable | ');
      expect(first.line).toContain('(first reading)');
      const second = gate('--gate', {}, broken);
      expect(second).toMatchObject({ status: 1, naps: '60\n' });
      expect(second.line).toContain('WAIT swap-outs unreadable | ');
      expect(second.line).toContain(SECOND);
    });

    it('refuses when the time between the readings did not pass', () => {
      writeFileSync(path.join(root, 'nap-fails'), '');
      const result = gate('--gate');
      expect(result).toMatchObject({ status: 1, naps: '60\n' });
      expect(result.line).toBe(
        `WAIT the 60 s between the readings failed | ${INFO} (first reading)`
      );
    });

    it('keeps the 4 GB limit for one reading, which cannot show swap-outs', () => {
      const result = gate('--gate-once', { ...free(100), swap: 'used = 4096.00M' });
      expect(result).toMatchObject({ status: 1, naps: '' });
      expect(result.line).toContain('WAIT swap 4.0 GB >= 4 | ');
      // It asks for no counter, as before.
      expect(gate('--gate-once', { vmstat: '', vmexit: '1' }).line).toBe(`GO ${INFO}`);
    });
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
