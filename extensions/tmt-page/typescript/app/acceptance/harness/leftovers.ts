import { execFileSync } from 'node:child_process';
import fs from 'node:fs';

interface ProcessRow {
  pid: string;
  ppid: string;
  pgid: string;
  age: string;
  command: string;
}

/** The seconds in the age that ps prints, `[[days-]hours:]minutes:seconds`. */
function seconds(age: string): number {
  const [clock, days = '0'] = age.split('-').reverse();
  return (
    clock!.split(':').reduce((sum, part) => sum * 60 + Number(part), 0) + 86_400 * Number(days)
  );
}

/**
 * Whether a program outside this test run started `row`: one of its ancestors is older than this
 * process, and this process is none of them. What a test starts is younger than its process, and
 * a leftover whose parent has ended belongs to init, which starts nothing by itself.
 */
function startedElsewhere(rows: readonly ProcessRow[], row: ProcessRow): boolean {
  const self = String(process.pid);
  const own = rows.find((candidate) => candidate.pid === self);
  if (!own) return false;
  const seen = new Set<string>();
  for (let at: ProcessRow | undefined = row; at && !seen.has(at.pid);) {
    if (at.pid === self || at.pid === '1') return false;
    if (seconds(at.age) > seconds(own.age)) return true;
    seen.add(at.pid);
    const parent: string = at.ppid;
    at = rows.find((candidate) => candidate.pid === parent);
  }
  return false;
}

/**
 * Linux can give a leftover to a session manager in place of init, and that one is older than the
 * test. There a program is only another's when its environment does not name the world, which every
 * child of a world has. An environment that cannot be read excuses nothing.
 */
function startedInside(pid: string, root: string): boolean {
  if (process.platform !== 'linux') return false;
  try {
    return fs.readFileSync(`/proc/${pid}/environ`, 'utf8').includes(root);
  } catch {
    return true;
  }
}

/**
 * Processes whose command line still names a world's root, each with who owns it: its parent,
 * process group and age, and the parent's command while that is still running. The detail is for
 * the report only. Another program of this machine may name the root too, as a tool that lists
 * /tmp does (#9725): only one that the test provably did not start is left out.
 */
export function leftovers(root: string): string[] {
  const listing = execFileSync('/bin/ps', ['-axo', 'pid=,ppid=,pgid=,etime=,command='], {
    encoding: 'utf8',
  });
  const rows = listing
    .split('\n')
    .map((line) => /^\s*(\d+)\s+(\d+)\s+(\d+)\s+(\S+)\s+(.*)$/.exec(line))
    .filter((row): row is RegExpExecArray => row !== null)
    .map((row): ProcessRow => {
      const [pid, ppid, pgid, age, command] = row.slice(1) as [
        string,
        string,
        string,
        string,
        string,
      ];
      return { pid, ppid, pgid, age, command };
    });
  return rows
    .filter((row) => row.command.includes(root) && !row.command.includes('/bin/ps -axo'))
    .filter((row) => !startedElsewhere(rows, row) || startedInside(row.pid, root))
    .map((row) => {
      const parent = rows.find((candidate) => candidate.pid === row.ppid)?.command ?? 'gone';
      return `${row.pid} ${row.command} (ppid ${row.ppid}, pgid ${row.pgid}, age ${row.age}, parent ${parent})`;
    });
}
