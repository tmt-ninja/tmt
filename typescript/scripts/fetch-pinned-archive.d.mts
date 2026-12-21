export const CURL_CONNECT_TIMEOUT_SECONDS: number;
export const CURL_MAX_TIME_SECONDS: number;

export const STANDARD_RETRY_POLICY: Readonly<{
  maxAttempts: number;
  delayMs: number;
  maxTotalMs: number;
}>;

export const RATE_LIMIT_RETRY_POLICY: Readonly<{
  maxAttempts: number;
  backoffMs: readonly number[];
  maxTotalMs: number;
}>;

export interface DownloadAttemptOutcome {
  ok: boolean;
  status?: number;
  headers?: Readonly<Record<string, string>>;
  body?: string;
  error?: string;
}

export interface FetchPinnedArchiveOptions {
  download?: (url: string, archivePath: string, attempt: number) => DownloadAttemptOutcome;
  now?: () => number;
  sleep?: (milliseconds: number) => void;
  log?: (line: string) => void;
}

export interface FetchPinnedArchiveResult {
  attempts: number;
  status: number;
  waitedMs: number;
  elapsedMs: number;
}

export function isGitHubReleaseUrl(url: string): boolean;
export function parseLastResponseHeaders(raw: string): Record<string, string>;
export function parseRetryAfterMs(value: string | undefined, nowMs: number): number | null;
export function isRetryableGitHub403(
  headers: Readonly<Record<string, string>> | undefined,
  body?: string
): boolean;
export function curlDownloadAttempt(
  url: string,
  archivePath: string,
  options?: { curlBin?: string }
): DownloadAttemptOutcome;
export function fetchPinnedArchive(
  url: string,
  archivePath: string,
  options?: FetchPinnedArchiveOptions
): FetchPinnedArchiveResult;
