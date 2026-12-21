export const CONNECT_TIMEOUT_SECONDS: number;
export const ATTEMPT_TIMEOUT_SECONDS: number;

export const LEGACY_MAX_ATTEMPTS: number;
export const LEGACY_RETRY_DELAY_MS: number;
export const LEGACY_MAX_TOTAL_MS: number;

export const CDN_BACKOFF_MS: number[];
export const CDN_MAX_ATTEMPTS: number;
export const CDN_MAX_TOTAL_MS: number;

export interface CurlAttemptRequest {
  url: string;
  outputPath: string;
  headerPath: string;
  maxTimeSeconds: number;
}

export interface CurlAttemptResult {
  exitCode: number;
  status: number;
  headers: Record<string, string>;
  body: string;
  stderr?: string;
}

export type DownloadFailureClassification =
  | { retry: false; reason: string }
  | {
      retry: true;
      policy: 'cdn' | 'legacy';
      retryAfterMs: number | null;
      reason: string;
    };

export type RetryDecision =
  | { retry: false; reason: string }
  | {
      retry: true;
      delayMs: number;
      nextCdnRetryIndex: number;
      maxAttempts: number;
      maxTotalMs: number;
    };

export function isGithubReleaseDownloadUrl(rawUrl: string): boolean;
export function parseFinalHeaders(rawHeaders: string): {
  statusLine: string;
  headers: Record<string, string>;
};
export function parseRetryAfterMs(value: string | undefined, nowMs: number): number | null;
export function hasTransient403Evidence(
  headers: Record<string, string> | undefined,
  body: string | undefined
): boolean;
export function classifyDownloadFailure(input: {
  url: string;
  status: number;
  exitCode: number;
  headers?: Record<string, string>;
  body?: string;
  nowMs: number;
}): DownloadFailureClassification;
export function decideRetryWait(input: {
  failure: DownloadFailureClassification;
  attempt: number;
  cdnRetryIndex: number;
  elapsedMs: number;
}): RetryDecision;
export function buildCurlArgs(input: CurlAttemptRequest): string[];
export function downloadPinnedArchive(
  url: string,
  archivePath: string,
  options?: {
    runCurl?: (request: CurlAttemptRequest) => CurlAttemptResult;
    now?: () => number;
    sleep?: (ms: number) => void;
    log?: (line: string) => void;
  }
): { attempts: number; elapsedMs: number; status: number };
