import type { Selection } from './repeat-select.mjs';
export const RUNS: number;
export const QUEUE_LIMIT: number;
export interface Command {
  build: 'nativecompat' | 'standalone' | 'nativecompat,colabshare';
  once: boolean;
  label: string;
  program: string;
  args: string[];
  cwd: string;
  env: Record<string, string | undefined>;
  report?: string;
  ran: (output: string) => { missing: string[]; skipped: string[] };
  text: (output: string) => string;
}
/** `unbuilt` names the tests that no known build has. */
export interface Work {
  list: Command[];
  unbuilt: string[];
}
export function waitingJobs(api: (route: string) => any, now: number): number;
export function startCommand(branch?: string): string;
export function describePlan(
  selection: Selection,
  waiting: number,
  branch?: string
): { run: boolean; skipped: string; lines: string[] };
export function commands(
  selection: Selection,
  root: string,
  env: Record<string, string | undefined>,
  temp: string,
  execute: (command: Command) => { status: number; output: string; errors: string }
): Work;
export function parseRuns(text?: string): number[];
export function repeat(
  work: Work,
  runs: number[],
  ports: {
    execute: (command: Command) => { status: number; output: string; errors: string };
    load: () => () => void;
    print: (line: string) => void;
    now: () => number;
  }
): number;
export function plan(
  env: Record<string, string | undefined>,
  root: string,
  now?: number,
  api?: (route: string) => any
): { selection: Selection; run: boolean; skipped: string; lines: string[] };
