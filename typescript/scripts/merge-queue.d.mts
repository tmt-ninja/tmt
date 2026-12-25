export interface CiRun {
  readonly head_sha: string;
  readonly event: string;
  readonly path: string;
  readonly status: string;
  readonly conclusion: string | null;
  readonly created_at: string;
}
type Git = (args: string[]) => string;
export function staleReason(input: {
  head: string;
  runs: readonly CiRun[];
  now: number;
  git: Git;
}): string;
export function stalePullRequests(input: {
  pulls: readonly { readonly number: number }[];
  rest: (route: string) => unknown;
  git: Git;
  now?: number;
}): { number: number; reason: string }[];
