export const BATCH_LIMIT_MS: number;
export const BATCH_HISTORY: number;
export function decideColabBatch(input: {
  history: readonly { readonly sha: string }[];
  runs: readonly unknown[];
  pushes: readonly {
    readonly id: number;
    readonly head_sha: string;
    readonly created_at: string;
    readonly status: string;
    readonly conclusion: string | null;
  }[];
  affects: (base: string, head: string) => boolean;
  now: number;
}): { action: 'wait' | 'dispatch'; sha?: string; reason: string };
export function redColabReport(input: {
  runs: readonly unknown[];
  lineage: (sha: string) => readonly { readonly sha: string; readonly subject: string }[];
}): string;
