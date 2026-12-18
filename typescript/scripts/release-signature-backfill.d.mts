import type { DraftRelease } from './release-draft-assets.mjs';
import type { IndexKey, IndexSigner, SignatureIndexApi } from './release-index.mjs';

export interface BackfillResult {
  product: string;
  published: number;
  withoutRecord: number;
  signedAsset: number;
  legacy: number;
  existing: number;
  tags: string[];
  tip: string;
  written: boolean;
}
export function downloadPublic(
  url: string,
  limit: number,
  options?: {
    fetch?: (url: string, init: { signal: AbortSignal }) => Promise<Response>;
    sleep?: (milliseconds: number) => Promise<void>;
  }
): Promise<Buffer>;
export function backfillRecordSignatures(input: {
  product: string;
  releases: readonly DraftRelease[];
  indexApi: SignatureIndexApi;
  keys: readonly IndexKey[];
  signer?: IndexSigner | null;
  download?: (url: string, limit: number) => Promise<Buffer>;
  sleep?: (milliseconds: number) => void;
}): Promise<BackfillResult>;
export function renderSummary(result: BackfillResult, options: { dryRun: boolean }): string;
