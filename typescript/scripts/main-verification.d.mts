export const MAIN_WORKFLOW: string;
export const MAIN_FULL_JOB: string;
export const MAIN_HISTORY: number;
export const MAIN_GREEN_RUNS: number;
export interface MainRun {
  readonly id: number;
  readonly head_sha: string;
  readonly head_branch: string;
  readonly event: string;
  readonly path: string;
  readonly status: string;
  readonly conclusion: string | null;
  readonly run_attempt: number;
  readonly html_url: string;
}
export interface MainJob {
  readonly name: string;
  readonly conclusion: string | null;
}
type ReadJobs = (run: MainRun) => readonly MainJob[];
export function isMainRun(run: unknown, sha: string): boolean;
export function checkMainRun(input: {
  runs: readonly MainRun[];
  sha: string;
  readJobs: ReadJobs;
}): { ok: boolean; reason: string; pending?: boolean };
export function newestVerifiedCommit(input: {
  history: readonly string[];
  runs: readonly MainRun[];
  readJobs: ReadJobs;
}): string | null;
export function mainRunsRoute(sha: string): string;
export const greenMainRunsRoute: string;
export function mainJobsRoute(run: { id: number; run_attempt: number }): string;
export function readRuns(page: unknown): MainRun[];
export function readJobPage(page: unknown): MainJob[];
