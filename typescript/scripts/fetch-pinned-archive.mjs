/**
 * Downloads one pinned release archive with bounded transport-only retries.
 *
 * Digest verification stays in the action's separate `Check the pinned digest` step and runs on
 * every path. Standard HTTP/transport failures keep the previous `curl` bounds (4 attempts, 5 s
 * delay, 150 s retry window). Rate-limited or transient 403/429 responses from the GitHub release
 * CDN widen to at most 6 attempts over a 180 s retry window (`5, 15, 30, 60, 60` s = 170 s total
 * backoff, or `Retry-After` within the 180 s cap; worst-case wall time <= 240 s including a final
 * 60 s curl timeout, fitting inside the shortest 5-minute CI job). Plain auth/permission 403s
 * fail at once without retrying.
 */
import { spawnSync } from 'node:child_process';
import {
  closeSync,
  existsSync,
  mkdirSync,
  openSync,
  readFileSync,
  readSync,
  renameSync,
  unlinkSync,
} from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

export const CURL_CONNECT_TIMEOUT_SECONDS = 10;
export const CURL_MAX_TIME_SECONDS = 60;

export const STANDARD_RETRY_POLICY = Object.freeze({
  maxAttempts: 4,
  delayMs: 5_000,
  maxTotalMs: 150_000,
});

export const RATE_LIMIT_RETRY_POLICY = Object.freeze({
  maxAttempts: 6,
  backoffMs: Object.freeze([5_000, 15_000, 30_000, 60_000, 60_000]),
  maxTotalMs: 180_000,
});

const GITHUB_RELEASE_CDN_HOSTS = new Set([
  'release-assets.githubusercontent.com',
  'objects.githubusercontent.com',
  'github-releases.githubusercontent.com',
]);

const RETRYABLE_403_BODY_PATTERN =
  /rate[- ]limit|secondary rate limit|abuse detection|too many requests|temporarily unavailable|temporarily blocked|please retry|try again later|try again in|service unavailable|throttl/i;

const MAX_ERROR_BODY_BYTES = 4096;

/** True when `url` targets the github.com release-asset download path or its release CDN hosts. */
export function isGitHubReleaseUrl(url) {
  let parsed;
  try {
    parsed = new URL(url);
  } catch {
    return false;
  }
  if (parsed.protocol !== 'https:') return false;
  const host = parsed.hostname.toLowerCase();
  if (host === 'github.com') return parsed.pathname.includes('/releases/download/');
  return GITHUB_RELEASE_CDN_HOSTS.has(host);
}

/** Parses `curl --dump-header` output across redirects, returning the final response's headers. */
export function parseLastResponseHeaders(raw) {
  let headers = Object.create(null);
  for (const line of String(raw ?? '').split(/\r?\n/)) {
    if (/^HTTP\/\d/i.test(line)) {
      headers = Object.create(null);
      continue;
    }
    const colon = line.indexOf(':');
    if (colon <= 0) continue;
    const name = line.slice(0, colon).trim().toLowerCase();
    const value = line.slice(colon + 1).trim();
    if (!name) continue;
    headers[name] = Object.hasOwn(headers, name) ? `${headers[name]}, ${value}` : value;
  }
  return headers;
}

/** Parses an RFC 9110 Retry-After value (delta-seconds or HTTP-date) into non-negative ms. */
export function parseRetryAfterMs(value, nowMs) {
  if (typeof value !== 'string') return null;
  const trimmed = value.trim();
  if (!trimmed) return null;
  if (/^\d+$/.test(trimmed)) {
    const seconds = Number(trimmed);
    return Number.isFinite(seconds) ? seconds * 1000 : null;
  }
  if (/^[+-]?\d+(?:\.\d+)?$/.test(trimmed)) return null;
  const timestamp = Date.parse(trimmed);
  if (!Number.isFinite(timestamp)) return null;
  return Math.max(0, timestamp - nowMs);
}

function normalizeHeaders(headers) {
  const normalized = Object.create(null);
  if (!headers || typeof headers !== 'object') return normalized;
  for (const [key, value] of Object.entries(headers)) {
    if (value === undefined || value === null) continue;
    normalized[key.toLowerCase()] = String(value);
  }
  return normalized;
}

/**
 * True only when a 403 response carries header or body evidence of a rate limit or transient CDN
 * refusal. Plain auth/permission 403s return false so the caller fails at once.
 */
export function isRetryableGitHub403(headers, body = '') {
  const normalized = normalizeHeaders(headers);
  if (normalized['retry-after']?.trim()) return true;
  if (normalized['x-ratelimit-remaining']?.trim() === '0') return true;
  return RETRYABLE_403_BODY_PATTERN.test(String(body ?? ''));
}

function parseRateLimitResetWaitMs(headers, nowMs) {
  if (headers['x-ratelimit-remaining']?.trim() !== '0') return null;
  const reset = headers['x-ratelimit-reset']?.trim();
  if (!reset || !/^\d+$/.test(reset)) return null;
  const resetMs = Number(reset) * 1000;
  if (!Number.isFinite(resetMs)) return null;
  return Math.max(0, resetMs - nowMs);
}

function readPrefixUtf8(filePath, maxBytes) {
  let fd;
  try {
    fd = openSync(filePath, 'r');
    const buffer = Buffer.alloc(maxBytes);
    const bytesRead = readSync(fd, buffer, 0, maxBytes, 0);
    return buffer.subarray(0, bytesRead).toString('utf8');
  } catch {
    return '';
  } finally {
    if (fd !== undefined) closeSync(fd);
  }
}

function unlinkQuietly(filePath) {
  try {
    if (existsSync(filePath)) unlinkSync(filePath);
  } catch {
    // Best-effort cleanup of temp download files.
  }
}

function syncSleep(milliseconds) {
  if (milliseconds <= 0) return;
  Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, milliseconds);
}

/** Runs one bounded `curl` download attempt without `--retry` or `--fail`. */
export function curlDownloadAttempt(url, archivePath, { curlBin = 'curl' } = {}) {
  mkdirSync(path.dirname(archivePath), { recursive: true });
  const suffix = `${process.pid}.${Math.random().toString(36).slice(2, 10)}`;
  const partPath = `${archivePath}.part.${suffix}`;
  const headerPath = `${archivePath}.headers.${suffix}`;
  try {
    const result = spawnSync(
      curlBin,
      [
        '--location',
        '--silent',
        '--show-error',
        '--connect-timeout',
        String(CURL_CONNECT_TIMEOUT_SECONDS),
        '--max-time',
        String(CURL_MAX_TIME_SECONDS),
        '--dump-header',
        headerPath,
        '--write-out',
        '%{http_code}',
        '--output',
        partPath,
        url,
      ],
      { encoding: 'utf8' }
    );
    const headers = existsSync(headerPath)
      ? parseLastResponseHeaders(readFileSync(headerPath, 'utf8'))
      : Object.create(null);
    if (result.error) {
      unlinkQuietly(partPath);
      return {
        ok: false,
        status: 0,
        headers,
        body: '',
        error: result.error.message,
      };
    }
    if (result.status !== 0) {
      unlinkQuietly(partPath);
      return {
        ok: false,
        status: 0,
        headers,
        body: '',
        error: (result.stderr || `curl exited with status ${result.status}`).trim(),
      };
    }
    const status = Number.parseInt((result.stdout || '').trim(), 10) || 0;
    if (status >= 200 && status < 300) {
      renameSync(partPath, archivePath);
      return { ok: true, status, headers, body: '', error: '' };
    }
    const body = readPrefixUtf8(partPath, MAX_ERROR_BODY_BYTES);
    unlinkQuietly(partPath);
    return {
      ok: false,
      status,
      headers,
      body,
      error: `HTTP ${status}`,
    };
  } finally {
    unlinkQuietly(headerPath);
  }
}

function classifyFailure(url, outcome) {
  const status = outcome.status ?? 0;
  const headers = normalizeHeaders(outcome.headers);
  const body = String(outcome.body ?? '');
  if (status === 403) {
    if (isGitHubReleaseUrl(url) && isRetryableGitHub403(headers, body)) {
      return { kind: 'rate-limit', headers };
    }
    return { kind: 'non-retryable', headers };
  }
  if (status === 429 && isGitHubReleaseUrl(url)) {
    return { kind: 'rate-limit', headers };
  }
  return { kind: 'standard', headers };
}

function failureError(message, details) {
  const error = new Error(message);
  Object.assign(error, details);
  return error;
}

/**
 * Downloads `url` into `archivePath` with bounded retries.
 * Only the transport download is retried; digest verification remains separate.
 */
export function fetchPinnedArchive(
  url,
  archivePath,
  {
    download = curlDownloadAttempt,
    now = Date.now,
    sleep = syncSleep,
    log = (line) => process.stderr.write(line),
  } = {}
) {
  const startMs = now();
  let waitedMs = 0;
  let rateLimitRetries = 0;

  for (let attempt = 1; ; attempt += 1) {
    const outcome = download(url, archivePath, attempt);
    const elapsedMs = Math.max(0, now() - startMs);
    if (outcome.ok) {
      return { attempts: attempt, status: outcome.status ?? 200, waitedMs, elapsedMs };
    }

    const status = outcome.status ?? 0;
    const summary = outcome.error || (status ? `HTTP ${status}` : 'transport failure');
    const { kind, headers } = classifyFailure(url, outcome);

    if (kind === 'non-retryable') {
      throw failureError(
        `Pinned archive download refused without retry (${summary}) after ${attempt} attempt (${elapsedMs} ms).`,
        { attempts: attempt, status, waitedMs, elapsedMs, reason: 'non-retryable-403' }
      );
    }

    if (kind === 'rate-limit') {
      const { maxAttempts, backoffMs, maxTotalMs } = RATE_LIMIT_RETRY_POLICY;
      if (attempt >= maxAttempts) {
        throw failureError(
          `Pinned archive download failed (${summary}) after ${attempt}/${maxAttempts} attempts (${elapsedMs} ms).`,
          { attempts: attempt, status, waitedMs, elapsedMs, reason: 'attempts-exhausted' }
        );
      }
      const scheduledDelay = backoffMs[Math.min(rateLimitRetries, backoffMs.length - 1)];
      const retryAfterMs = parseRetryAfterMs(headers['retry-after'], now());
      const resetWaitMs = parseRateLimitResetWaitMs(headers, now());
      const delayMs =
        retryAfterMs !== null
          ? retryAfterMs
          : resetWaitMs !== null
            ? Math.max(scheduledDelay, resetWaitMs)
            : scheduledDelay;
      if (elapsedMs + delayMs > maxTotalMs) {
        throw failureError(
          `Pinned archive download failed (${summary}): next wait ${delayMs} ms would exceed the ${maxTotalMs} ms retry cap (elapsed ${elapsedMs} ms, attempt ${attempt}/${maxAttempts}).`,
          { attempts: attempt, status, waitedMs, elapsedMs, reason: 'time-cap-exceeded' }
        );
      }
      log(
        `fetch-pinned-archive: attempt ${attempt}/${maxAttempts} failed (${summary}); retrying in ${Math.round(delayMs / 1000)} s (elapsed ${Math.round(elapsedMs / 1000)} s / ${maxTotalMs / 1000} s cap).\n`
      );
      sleep(delayMs);
      waitedMs += delayMs;
      rateLimitRetries += 1;
      continue;
    }

    const { maxAttempts, delayMs, maxTotalMs } = STANDARD_RETRY_POLICY;
    if (attempt >= maxAttempts) {
      throw failureError(
        `Pinned archive download failed (${summary}) after ${attempt}/${maxAttempts} attempts (${elapsedMs} ms).`,
        { attempts: attempt, status, waitedMs, elapsedMs, reason: 'attempts-exhausted' }
      );
    }
    if (elapsedMs + delayMs > maxTotalMs) {
      throw failureError(
        `Pinned archive download failed (${summary}): next wait ${delayMs} ms would exceed the ${maxTotalMs} ms retry cap (elapsed ${elapsedMs} ms, attempt ${attempt}/${maxAttempts}).`,
        { attempts: attempt, status, waitedMs, elapsedMs, reason: 'time-cap-exceeded' }
      );
    }
    log(
      `fetch-pinned-archive: attempt ${attempt}/${maxAttempts} failed (${summary}); retrying in ${delayMs / 1000} s (elapsed ${Math.round(elapsedMs / 1000)} s / ${maxTotalMs / 1000} s cap).\n`
    );
    sleep(delayMs);
    waitedMs += delayMs;
  }
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const [url, archivePath, ...extra] = process.argv.slice(2);
  if (!url || !archivePath || extra.length > 0) {
    process.stderr.write('usage: fetch-pinned-archive.mjs <url> <archive-path>\n');
    process.exit(2);
  }
  try {
    fetchPinnedArchive(url, archivePath);
  } catch (error) {
    const message = error instanceof Error ? error.message : String(error);
    process.stderr.write(`::error::${message}\n`);
    process.exit(1);
  }
}
