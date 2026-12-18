import type { CutMetadata, CutRow } from './release-cut.mjs';
export interface DraftRelease {
  id: number;
  draft: boolean;
  tag_name: string;
  target_commitish: string;
  body?: string;
  assets?: { name: string }[];
}
export interface DispatchEvidence {
  runId: number;
  runUrl: string;
}
export interface CutAction {
  product: string;
  status: string;
  reason?: string;
  tag?: string;
  cut?: string;
  reconciled?: boolean;
  runId?: number;
  runUrl?: string;
}
interface SupersedingPush {
  head: string;
  pushRunId: number;
  colabRunId?: number;
}
export interface CutClient {
  main(): string;
  metadata(cut: string, includeNightly?: boolean): CutMetadata & { releases: DraftRelease[] };
  release(id: number): DraftRelease;
  tagged(tag: string): boolean;
  draft(input: { tag: string; cut: string; body: string; product: string }): DraftRelease;
  dispatchColab(cut: string): number | SupersedingPush;
  dispatch(product: string, tag: string): void;
  reconcileDispatch?(input: {
    id: number;
    row: CutRow;
    body: string;
    startedAt: number;
  }): DispatchEvidence;
}
export function createCutClient(
  input: {
    repository: string;
    token: string;
    ref: string;
    pushRunId?: number;
    observe?: (entry: Record<string, unknown>) => void;
  },
  execute?: (
    executable: string,
    args: string[],
    options: { cwd: string; env: NodeJS.ProcessEnv; timeoutMs: number }
  ) => string
): CutClient;
export function cutDraftBody(row: CutRow): string;
export function runReleaseCuts(input: {
  client: CutClient;
  git: (args: string[]) => string;
  live?: boolean;
  deferred?: boolean;
  date?: string;
  product?: string;
  version?: string;
  root?: string;
  observe?: (entry: Record<string, unknown>) => void;
}): Promise<{
  cut: string;
  colabRunId?: number;
  supersededBy?: SupersedingPush;
  mode: string;
  components: CutRow[];
  actions: CutAction[];
}>;

export function cutExitCode(result: { actions: CutAction[] }): 0 | 1;
