export interface Result {
  status: number | null;
  stdout?: string;
  stderr?: string;
}
export type Run = (name: string, args: string[], options?: Record<string, unknown>) => Result;
export interface Package {
  path: string;
  dir: string;
  imports: string[];
}
export const EXIT: Record<
  'passed' | 'failed' | 'usage' | 'refused' | 'cancelled' | 'unknown' | 'nothing' | 'busy',
  number
>;
export const WORKFLOW: string;
export const JOBS: { go: string; ts: string };
export const FAIL_MARK: string;
export const TIMEOUT_MARK: string;
export function goEvents(jsonLines: string): Record<string, string>[];
export function parseArguments(args: string[]): { go: string[]; ts: string[] };
export function affectedPackages(changed: string[], packages: Package[]): string[];
export function selectTests(
  paths: string[],
  readPackages: () => Package[],
  exists?: (path: string) => boolean
): { go: string[]; ts: string[]; uncovered: string[] };
export function failedNames(log: string): string[];
export function goFailures(jsonLines: string): string[];
export function goTimeouts(jsonLines: string): string[];
export function selectsPackage(pattern: string, name: string): boolean;
export function goParts(
  patterns: string[],
  split: { package: string; shards: string[] }
): string[];
export function workspaceBudget(workflow: string): { tests: string; packages: string[] };
export function tsFailures(report: unknown, root: string): string[];
export function dispatch(
  args: string[],
  ports: {
    run: Run;
    root: string;
    sleep: (seconds: number) => void;
    print: (line: string) => void;
    nonce?: string;
    now?: () => number;
  }
): number;
export function readGoPackages(run: Run, root: string): Package[];
export function runGo(
  env: Record<string, string | undefined>,
  ports: { run: Run; root: string; print: (line: string) => void }
): number;
export function readJobLog(run: Run, id: number): string;
