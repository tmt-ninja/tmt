import type { DraftAsset, DraftRelease } from './release-draft-assets.mjs';

export function selectPrevious(input: {
  releases: readonly DraftRelease[];
  product: string;
  candidateTag: string;
}): DraftRelease | null;
export function selectSupportFloor(input: {
  releases: readonly DraftRelease[];
  product: string;
  candidateTag: string;
}): DraftRelease | null;
export function archiveTargets(input: { release: DraftRelease; product: string }): string[];
export function selectAssets(input: { release: DraftRelease; product: string; target: string }): {
  archive: DraftAsset;
  manifest: DraftAsset;
};
export function stageRelease(input: {
  download: (asset: DraftAsset, file: string) => void;
  release: DraftRelease;
  product: string;
  target: string;
  directory: string;
}): { archive: string; manifest: string; digests: Record<string, string> };

export function stageRecord(input: {
  download: (asset: DraftAsset, file: string) => void;
  /** The `release-index` sidecar of a release published before signing, or null. */
  readSidecar?: (tag: string) => Uint8Array | null;
  release: DraftRelease;
  directory: string;
}): Record<string, string>;

export interface UpgradePlan {
  product: string;
  tag: string;
  previous: string | null;
  floor: string | null;
  driver: string | null;
  previousDriver?: string;
  previousDriverSha?: string;
  driverSha?: string;
  requiresCliSha?: string;
  files: Record<string, string>;
}
export interface LocalCandidate {
  release: DraftRelease;
  download: (asset: DraftAsset, file: string) => void;
}
export function localCandidate(input: {
  directory: string;
  product: string;
  tag: string;
}): LocalCandidate;
export function fetchUpgrade(input: {
  releases: readonly DraftRelease[];
  download: (asset: DraftAsset, file: string) => void;
  /** Reads the index sidecar of a published release that has no sidecar asset. */
  readSidecar?: (tag: string) => Uint8Array | null;
  product: string;
  tag: string;
  directory: string;
  /** A rehearsal's verified local bundle replaces the candidate release. */
  local?: LocalCandidate;
  observeCli?: ReturnType<typeof ghCliAncestry>;
}): UpgradePlan;
export function proveStaged(input: {
  directory: string;
  product: string;
  tag: string;
  target: string;
  run: (script: string, args: string[]) => void;
  skill?: string;
  sourceRoot?: string;
  /** Rehearsal builds that stand in for the unpublished candidate and the CLI that drives it (#8127). */
  rehearsal?: {
    candidate?: { archive: string; manifest: string; bootstrap?: string | null };
    pageProof?: string;
    driver?: { archive: string; manifest: string };
  };
}): { previous: string | null };
export const ACCEPTANCE_TEST: string;
export function acceptanceApplicability(sourceRoot: string): 'applicable' | 'predates';
export function proveArchiveAcceptance(input: {
  directory: string;
  product: string;
  tag: string;
  target: string;
  sourceRoot?: string;
  execute?: (
    executable: string,
    args: string[],
    options: { cwd: string; env: NodeJS.ProcessEnv; timeoutMs: number }
  ) => string;
  environment?: NodeJS.ProcessEnv;
  /** The throwaway key a rehearsal build of the acceptance test trusts (#8127). */
  rehearsalKey?: { publicKey: string };
  report?: (message: string) => void;
  /** Monotonic milliseconds for passive stderr diagnostics only. */
  clock?: () => number;
}): { outcome: 'nothing' | 'predates' | 'proved' };
export const PROOF_FILES: readonly string[];
export function assessUpgrade(input: {
  plan: { previous: string | null; product?: string };
  hasFileAt: (file: string) => boolean;
}): { outcome: 'nothing' | 'predates' | 'proved'; reason: string };
export function releaseCommit(input: {
  release: DraftRelease;
  commitOfTag: (tag: string) => string;
}): string;
export function ghAssetDownloader(input: {
  repository: string;
  env?: NodeJS.ProcessEnv;
  sleep?: (milliseconds: number) => void;
  spawn?: (
    command: string,
    args: string[],
    options: object
  ) => { error?: Error; status: number | null; stdout: Buffer; stderr: Buffer };
}): (asset: DraftAsset, file: string) => void;
export function boundedCliAncestry(input: { repository: string }): ReturnType<typeof ghCliAncestry>;
export function ghCliAncestry(input: {
  repository: string;
  env?: NodeJS.ProcessEnv;
  sleep?: (milliseconds: number) => void;
  spawn?: (
    command: string,
    args: string[],
    options: object
  ) => { error?: Error; status: number | null; stdout: string; stderr?: string };
}): (
  release: DraftRelease,
  registration: string
) => { sha: string; status: 'ahead' | 'behind' | 'identical' | 'diverged' };
export function failureCause(log: string): string;
export function combineFailures(failures: readonly { target: string; log: string }[]): string;
