import { spawnSync } from 'node:child_process';
import {
  closeSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  openSync,
  readFileSync,
  readSync,
  renameSync,
  rmSync,
} from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

export const CONNECT_TIMEOUT_SECONDS = 10;
export const ATTEMPT_TIMEOUT_SECONDS = 60;

// Non-403/429 errors (and non-github.com URLs) keep the previous curl retry bounds:
// 1 initial attempt + 3 retries, 5 s fixed delay, no new attempt after 150 s.
export const LEGACY_MAX_ATTEMPTS = 4;
export const LEGACY_RETRY_DELAY_MS = 5_000;
export const LEGACY_MAX_TOTAL_MS = 150_000;

// Retryable 403 and 429 responses from the github.com release CDN cover a window of minutes,
// bounded in both attempts and total elapsed time. The backoff schedule sums to 190 s
// (10 + 20 + 40 + 60 + 60) inside a 210 s (3.5 min) total deadline, leaving 90 s of headroom
// in the shortest callers' 5-minute job timeouts (ci.yml:changes, ci.yml:unit-tests) and
// ~6.5 min in the 10-minute publication gates job.
export const CDN_BACKOFF_MS = [10_000, 20_000, 40_000, 60_000, 60_000];
export const CDN_MAX_ATTEMPTS = CDN_BACKOFF_MS.length + 1;
export const CDN_MAX_TOTAL_MS = 210_000;

const MAX_ERROR_BODY_BYTES = 8 * 1024;

const TRANSIENT_403_BODY_PATTERNS = [
  'api rate limit exceeded',
  'secondary rate limit',
  'rate limit exceeded',
  'too many requests',
  'abuse detection',
  'temporarily unavailable',
  'temporarily blocked',
  'try again later',
  'retry later',
  'service unavailable',
];

export function isGithubReleaseDownloadUrl(rawUrl) {
  let parsed;
  try {
    parsed = new URL(rawUrl);
  } catch {
    return false;
  }
  return (
    parsed.protocol === 'https:' &&
    parsed.hostname === 'github.com' &&
    /^\/[^/]+\/[^/]+\/releases\/download\/[^/]+\/.+/.test(parsed.pathname)
  );
}

/**
 * Parses only the final HTTP response block from `curl --location --dump-header`,
 * so headers from earlier 3xx redirect hops cannot influence the final decision.
 */
export function parseFinalHeaders(rawHeaders) {
  const lines = String(rawHeaders ?? '').split(/\r?\n/);
  let start = -1;
  for (let i = 0; i < lines.length; i += 1) {
    if (/^HTTP\/\d(?:\.\d)?\s+\d{3}\b/i.test(lines[i])) start = i;
  }
  if (start < 0) return { statusLine: '', headers: Object.create(null) };
  const headers = Object.create(null);
  for (let i = start + 1; i < lines.length; i += 1) {
    const line = lines[i];
    if (line === '') break;
    const colon = line.indexOf(':');
    if (colon <= 0) continue;
    const key = line.slice(0, colon).trim().toLowerCase();
    const value = line.slice(colon + 1).trim();
    headers[key] = value;
  }
  return { statusLine: lines[start], headers };
}

/** Parses RFC 9110 Retry-After (delay-seconds or HTTP-date) into ms >= 0, or null if absent/invalid. */
export function parseRetryAfterMs(value, nowMs) {
  if (typeof value !== 'string') return null;
  const trimmed = value.trim();
  if (!trimmed) return null;
  if (/^\d+$/.test(trimmed)) {
    const seconds = Number(trimmed);
    const ms = seconds * 1000;
    return Number.isFinite(ms) ? ms : Number.MAX_SAFE_INTEGER;
  }
  if (/^[+-]?\d+(?:\.\d+)?$/.test(trimmed)) return null;
  const timestamp = Date.parse(trimmed);
  if (Number.isNaN(timestamp)) return null;
  return Math.max(0, timestamp - nowMs);
}

/**
 * Returns true only when a 403 carries header or body evidence of a rate limit or
 * transient refusal; plain auth/permission 403 responses return false.
 */
export function hasTransient403Evidence(headers, body) {
  const normalized = headers ?? {};
  if (typeof normalized['x-ratelimit-remaining'] === 'string') {
    if (normalized['x-ratelimit-remaining'].trim() === '0') return true;
  }
  if (typeof normalized['retry-after'] === 'string' && normalized['retry-after'].trim() !== '') {
    return true;
  }
  if (typeof body === 'string' && body.length > 0) {
    const lower = body.slice(0, MAX_ERROR_BODY_BYTES).toLowerCase();
    if (TRANSIENT_403_BODY_PATTERNS.some((pattern) => lower.includes(pattern))) return true;
  }
  return false;
}

export function classifyDownloadFailure({ url, status, exitCode, headers, body, nowMs }) {
  const isCdn = isGithubReleaseDownloadUrl(url);
  const retryAfterMs = parseRetryAfterMs(headers?.['retry-after'], nowMs);

  if (status === 403) {
    if (!hasTransient403Evidence(headers, body)) {
      return {
        retry: false,
        reason: 'HTTP 403 without rate-limit or transient refusal evidence',
      };
    }
    return isCdn
      ? {
          retry: true,
          policy: 'cdn',
          retryAfterMs,
          reason: 'HTTP 403 rate-limit or transient refusal',
        }
      : { retry: true, policy: 'legacy', retryAfterMs: null, reason: 'HTTP 403' };
  }

  if (status === 429) {
    return isCdn
      ? { retry: true, policy: 'cdn', retryAfterMs, reason: 'HTTP 429 rate-limit' }
      : { retry: true, policy: 'legacy', retryAfterMs: null, reason: 'HTTP 429' };
  }

  const reason = status > 0 ? `HTTP ${status}` : `curl exit ${exitCode}`;
  return { retry: true, policy: 'legacy', retryAfterMs: null, reason };
}

export function decideRetryWait({ failure, attempt, cdnRetryIndex, elapsedMs }) {
  if (!failure.retry) return { retry: false, reason: failure.reason };

  if (failure.policy === 'cdn') {
    if (attempt >= CDN_MAX_ATTEMPTS) {
      return {
        retry: false,
        reason: `${failure.reason} (exhausted ${CDN_MAX_ATTEMPTS} attempts)`,
      };
    }
    const hasRetryAfter = failure.retryAfterMs !== null && failure.retryAfterMs !== undefined;
    const delayMs = hasRetryAfter
      ? failure.retryAfterMs
      : CDN_BACKOFF_MS[Math.min(cdnRetryIndex, CDN_BACKOFF_MS.length - 1)];
    if (elapsedMs + delayMs >= CDN_MAX_TOTAL_MS) {
      const detail = hasRetryAfter
        ? `Retry-After ${Math.ceil(delayMs / 1000)} s exceeds remaining ${Math.max(0, Math.floor((CDN_MAX_TOTAL_MS - elapsedMs) / 1000))} s budget`
        : `next delay ${Math.ceil(delayMs / 1000)} s reaches ${Math.floor(CDN_MAX_TOTAL_MS / 1000)} s total cap`;
      return { retry: false, reason: `${failure.reason} (${detail})` };
    }
    return {
      retry: true,
      delayMs,
      nextCdnRetryIndex: cdnRetryIndex + 1,
      maxAttempts: CDN_MAX_ATTEMPTS,
      maxTotalMs: CDN_MAX_TOTAL_MS,
    };
  }

  if (attempt >= LEGACY_MAX_ATTEMPTS) {
    return {
      retry: false,
      reason: `${failure.reason} (exhausted ${LEGACY_MAX_ATTEMPTS} attempts)`,
    };
  }
  if (elapsedMs + LEGACY_RETRY_DELAY_MS >= LEGACY_MAX_TOTAL_MS) {
    return {
      retry: false,
      reason: `${failure.reason} (reached ${Math.floor(LEGACY_MAX_TOTAL_MS / 1000)} s legacy retry cap)`,
    };
  }
  return {
    retry: true,
    delayMs: LEGACY_RETRY_DELAY_MS,
    nextCdnRetryIndex: cdnRetryIndex,
    maxAttempts: LEGACY_MAX_ATTEMPTS,
    maxTotalMs: LEGACY_MAX_TOTAL_MS,
  };
}

export function buildCurlArgs({ url, outputPath, headerPath, maxTimeSeconds }) {
  return [
    '--location',
    '--silent',
    '--show-error',
    '--connect-timeout',
    String(CONNECT_TIMEOUT_SECONDS),
    '--max-time',
    String(maxTimeSeconds),
    '--dump-header',
    headerPath,
    '--output',
    outputPath,
    '--write-out',
    '%{http_code}',
    url,
  ];
}

function readPrefix(filePath, maxBytes) {
  if (!existsSync(filePath)) return '';
  const fd = openSync(filePath, 'r');
  try {
    const buffer = Buffer.alloc(maxBytes);
    const bytesRead = readSync(fd, buffer, 0, maxBytes, 0);
    return buffer.subarray(0, bytesRead).toString('utf8');
  } finally {
    closeSync(fd);
  }
}

function defaultSleep(ms) {
  if (ms <= 0) return;
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, ms);
}

function defaultRunCurl({ url, outputPath, headerPath, maxTimeSeconds }) {
  const args = buildCurlArgs({ url, outputPath, headerPath, maxTimeSeconds });
  const result = spawnSync('curl', args, { encoding: 'utf8' });
  const exitCode = result.status ?? (result.error ? 1 : 0);
  const statusText = (result.stdout ?? '').trim();
  const parsedStatus = /^\d{3}$/.test(statusText) ? Number(statusText) : 0;
  const rawHeaders = existsSync(headerPath) ? readFileSync(headerPath, 'utf8') : '';
  const { headers } = parseFinalHeaders(rawHeaders);
  const body = parsedStatus === 403 ? readPrefix(outputPath, MAX_ERROR_BODY_BYTES) : '';
  return {
    exitCode,
    status: parsedStatus,
    headers,
    body,
    stderr: result.stderr ?? result.error?.message ?? '',
  };
}

export function downloadPinnedArchive(
  url,
  archivePath,
  {
    runCurl = defaultRunCurl,
    now = () => Date.now(),
    sleep = defaultSleep,
    log = (line) => process.stderr.write(`${line}\n`),
  } = {}
) {
  const directory = path.dirname(archivePath);
  mkdirSync(directory, { recursive: true });
  const startMs = now();
  let cdnRetryIndex = 0;

  for (let attempt = 1; ; attempt += 1) {
    const workDir = mkdtempSync(path.join(directory, '.fetch-pinned-archive-'));
    const partPath = path.join(workDir, 'archive.part');
    const headerPath = path.join(workDir, 'headers.txt');
    try {
      const elapsedBefore = Math.max(0, now() - startMs);
      const remainingBefore = CDN_MAX_TOTAL_MS - elapsedBefore;
      const maxTimeSeconds = Math.max(
        1,
        Math.min(ATTEMPT_TIMEOUT_SECONDS, Math.floor(remainingBefore / 1000))
      );

      const response = runCurl({ url, outputPath: partPath, headerPath, maxTimeSeconds });
      const status = response.status ?? 0;
      const exitCode = response.exitCode ?? 0;
      if (exitCode === 0 && status >= 200 && status < 300) {
        if (!existsSync(partPath)) {
          throw new Error(`curl reported HTTP ${status} but wrote no file for ${url}`);
        }
        renameSync(partPath, archivePath);
        return { attempts: attempt, elapsedMs: Math.max(0, now() - startMs), status };
      }

      const elapsedAfter = Math.max(0, now() - startMs);
      const failure = classifyDownloadFailure({
        url,
        status,
        exitCode,
        headers: response.headers ?? {},
        body: response.body ?? '',
        nowMs: now(),
      });
      const decision = decideRetryWait({
        failure,
        attempt,
        cdnRetryIndex,
        elapsedMs: elapsedAfter,
      });
      if (!decision.retry) {
        throw new Error(
          `Failed to download ${url} on attempt ${attempt}: ${decision.reason} (elapsed ${Math.round(elapsedAfter / 1000)} s)`
        );
      }

      const retryAfterNote =
        failure.retryAfterMs !== null && failure.retryAfterMs !== undefined
          ? ` (Retry-After ${Math.ceil(failure.retryAfterMs / 1000)} s)`
          : '';
      log(
        `fetch-pinned-archive: attempt ${attempt}/${decision.maxAttempts} failed (${failure.reason}); retrying in ${Math.round(decision.delayMs / 1000)} s${retryAfterNote}.`
      );
      cdnRetryIndex = decision.nextCdnRetryIndex;
      sleep(decision.delayMs);
    } finally {
      rmSync(workDir, { recursive: true, force: true });
    }
  }
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [url, archivePath, ...extra] = process.argv.slice(2);
  if (!url || !archivePath || extra.length > 0) {
    process.stderr.write('usage: fetch-pinned-archive.mjs <url> <archive-path>\n');
    process.exit(2);
  }
  try {
    downloadPinnedArchive(url, archivePath);
  } catch (error) {
    process.stderr.write(`::error::${error.message}\n`);
    process.exit(1);
  }
}
