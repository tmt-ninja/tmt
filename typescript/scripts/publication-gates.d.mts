export const REQUIRED_CONTEXTS: readonly string[];
export const EARLY_GATES: readonly string[];
export const GATES: readonly string[];
export const FINISH_GATES: readonly string[];
export const COLAB_WORKFLOW: string;
export const COLAB_MAX_ATTEMPT: number;
export const COLAB_WAIT_MS: number;
export const UNSKIPPABLE_GATE: string;

export interface GateOutcome {
  readonly ok: boolean;
  readonly reason: string;
}
export interface GateResult extends GateOutcome {
  readonly gate: string;
  readonly skipped?: boolean;
}

export function checkCommit(input: {
  sha: string;
  onMain: boolean;
  pullRequest?: { number: number } | null;
  checkRuns: readonly {
    name: string;
    status: string;
    conclusion: string | null;
    completed_at: string;
  }[];
}): GateOutcome;
export function checkChannel(input: { product: string; tag: string }): GateOutcome;
export function checkImmutability(input: {
  releases: readonly {
    tag_name: string;
    draft?: boolean;
    published_at?: string;
    immutable?: boolean;
  }[];
}): GateOutcome;
export function checkMonotonic(input: {
  releases: readonly { tag_name: string; draft?: boolean }[];
  product: string;
  tag: string;
}): GateOutcome;
export function countMigrations(source: string): number;
export function isBreaking(input: { subject: string; body?: string; breaking?: boolean }): boolean;
export function checkMigration(input: {
  files: readonly string[];
  counts: Record<string, number>;
  previous: { tag: string; counts: Record<string, number> } | null;
  commits: readonly { sha: string; subject: string; body?: string; breaking?: boolean }[];
  /** An alpha publishes new migrations; any other release is held for them. Defaults to false. */
  alpha?: boolean;
}): GateOutcome;
export function checkUpgrade(input: {
  result: string;
  outcome: string;
  reason?: string;
  url?: string;
}): GateOutcome;
export interface ColabRun {
  readonly display_title: string;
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
export type ColabOutcome = GateOutcome & { readonly pending?: boolean };
export function isColabCutRun(run: unknown, sha: string): boolean;
export interface ColabJob {
  readonly name: string;
  readonly conclusion: string | null;
  readonly run_id?: number;
  readonly run_attempt?: number;
  readonly head_sha?: string;
  readonly status?: string;
  readonly steps?: readonly { name: string; conclusion: string | null }[];
}
export function colabRunSha(run: unknown): string;
export function latestFullRun<T>(runs: readonly T[]): (T & ColabRun) | undefined;
export const COLAB_CUT_JOBS: readonly string[];
export function colabJobProblem(jobs: readonly ColabJob[]): string;
interface ColabEvidence {
  product?: string;
  readOutcomes?: (run: ColabRun, shards: readonly number[]) => readonly unknown[];
  sha: string;
  readJobs: (run: ColabRun) => readonly ColabJob[];
}
export function checkColabRun(
  input: ColabEvidence & {
    runs: readonly ColabRun[];
  }
): ColabOutcome;
export function waitForColabRun(
  input: ColabEvidence & {
    read: () => readonly ColabRun[];
    deadline: number;
    now?: () => number;
    sleep: (ms: number) => void;
    intervalMs?: number;
  }
): GateOutcome;
export function checkColab(input: { result: string; reason?: string }): GateOutcome;
export function runGates(input: {
  order: readonly string[];
  checks: Record<string, () => GateOutcome>;
  skip?: string;
}): { held: { gate: string; reason: string } | null; results: GateResult[] };
export function renderGateSummary(input: {
  tag: string;
  results: readonly GateResult[];
  held: { gate: string; reason: string } | null;
}): string;
