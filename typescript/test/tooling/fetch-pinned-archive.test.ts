import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { existsSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { afterAll, describe, expect, it } from 'vite-plus/test';
import {
  ATTEMPT_TIMEOUT_SECONDS,
  CDN_BACKOFF_MS,
  CDN_MAX_ATTEMPTS,
  CDN_MAX_TOTAL_MS,
  CONNECT_TIMEOUT_SECONDS,
  LEGACY_MAX_ATTEMPTS,
  LEGACY_MAX_TOTAL_MS,
  LEGACY_RETRY_DELAY_MS,
  buildCurlArgs,
  classifyDownloadFailure,
  downloadPinnedArchive,
  hasTransient403Evidence,
  isGithubReleaseDownloadUrl,
  parseFinalHeaders,
  parseRetryAfterMs,
} from '../../scripts/fetch-pinned-archive.mjs';

const NODE_CDN_URL =
  'https://github.com/actions/node-versions/releases/download/26.15.1-50210310702/node-26.15.1-linux-x64.tar.gz';
const OTHER_URL = 'https://example.com/archive.tar.gz';

const fetchAction = readFileSync(
  new URL('../../../.github/actions/fetch-pinned-archive/action.yml', import.meta.url),
  'utf8'
);

function digestCheckScript(): string {
  const start = fetchAction.indexOf('    - name: Check the pinned digest\n');
  expect(start).toBeGreaterThanOrEqual(0);
  const next = fetchAction.indexOf('\n    - ', start + 1);
  return fetchAction
    .slice(start, next < 0 ? undefined : next)
    .split('      run: |\n')[1]!
    .split('\n')
    .map((line) => line.replace(/^ {8}/, ''))
    .join('\n');
}

function makeHarness(
  responses: Array<{
    exitCode?: number;
    status: number;
    headers?: Record<string, string>;
    body?: string;
    durationMs?: number;
    content?: string;
  }>
) {
  let clockMs = 1_700_000_000_000;
  const startMs = clockMs;
  const sleeps: number[] = [];
  const calls: Array<{ maxTimeSeconds: number; url: string; atMs: number }> = [];
  const logs: string[] = [];
  let index = 0;

  return {
    sleeps,
    calls,
    logs,
    elapsed: () => clockMs - startMs,
    options: {
      now: () => clockMs,
      sleep: (ms: number) => {
        sleeps.push(ms);
        clockMs += ms;
      },
      log: (line: string) => {
        logs.push(line);
      },
      runCurl: ({
        url,
        outputPath,
        maxTimeSeconds,
      }: {
        url: string;
        outputPath: string;
        maxTimeSeconds: number;
      }) => {
        calls.push({ url, maxTimeSeconds, atMs: clockMs - startMs });
        const reply = responses[Math.min(index, responses.length - 1)]!;
        index += 1;
        clockMs += reply.durationMs ?? 0;
        if (reply.content !== undefined) writeFileSync(outputPath, reply.content);
        return {
          exitCode: reply.exitCode ?? 0,
          status: reply.status,
          headers: reply.headers ?? {},
          body: reply.body ?? '',
        };
      },
    },
  };
}

describe('fetch-pinned-archive helpers', () => {
  it('matches only HTTPS github.com release download URLs', () => {
    expect(isGithubReleaseDownloadUrl(NODE_CDN_URL)).toBe(true);
    expect(
      isGithubReleaseDownloadUrl(
        'https://github.com/tmt-ninja/tmt/releases/download/v1.0.0/dist-manifest.json'
      )
    ).toBe(true);
    expect(isGithubReleaseDownloadUrl('http://github.com/a/b/releases/download/v1/f')).toBe(false);
    expect(
      isGithubReleaseDownloadUrl('https://github.com.evil.test/a/b/releases/download/v1/f')
    ).toBe(false);
    expect(isGithubReleaseDownloadUrl('https://github.com/a/b/archive/v1.tar.gz')).toBe(false);
    expect(isGithubReleaseDownloadUrl(OTHER_URL)).toBe(false);
    expect(isGithubReleaseDownloadUrl('not a url')).toBe(false);
  });

  it('parses only the final HTTP response header block across redirects', () => {
    const raw = [
      'HTTP/2 302 ',
      'location: https://objects.githubusercontent.com/asset',
      'x-ratelimit-remaining: 0',
      '',
      'HTTP/2 403 ',
      'Content-Type: text/plain',
      'X-RateLimit-Remaining: 4999',
      '',
      '',
    ].join('\r\n');
    const parsed = parseFinalHeaders(raw);
    expect(parsed.statusLine).toBe('HTTP/2 403 ');
    expect(parsed.headers).toEqual({
      'content-type': 'text/plain',
      'x-ratelimit-remaining': '4999',
    });
    expect(hasTransient403Evidence(parsed.headers, 'Forbidden')).toBe(false);
  });

  it('parses Retry-After seconds and HTTP-date values and ignores invalid ones', () => {
    const nowMs = Date.parse('2026-12-21T10:00:00Z');
    expect(parseRetryAfterMs('45', nowMs)).toBe(45_000);
    expect(parseRetryAfterMs('0', nowMs)).toBe(0);
    expect(parseRetryAfterMs('Mon, 21 Dec 2026 10:01:30 GMT', nowMs)).toBe(90_000);
    expect(parseRetryAfterMs('Mon, 21 Dec 2026 09:59:00 GMT', nowMs)).toBe(0);
    expect(parseRetryAfterMs('-5', nowMs)).toBeNull();
    expect(parseRetryAfterMs('later', nowMs)).toBeNull();
    expect(parseRetryAfterMs('', nowMs)).toBeNull();
    expect(parseRetryAfterMs(undefined, nowMs)).toBeNull();
  });

  it('distinguishes rate-limit/transient 403 responses from plain auth/permission 403s', () => {
    expect(hasTransient403Evidence({ 'x-ratelimit-remaining': '0' }, '')).toBe(true);
    expect(hasTransient403Evidence({ 'retry-after': '20' }, 'Forbidden')).toBe(true);
    expect(hasTransient403Evidence({}, '{"message":"API rate limit exceeded for 1.2.3.4"}')).toBe(
      true
    );
    expect(
      hasTransient403Evidence({}, 'You have exceeded a secondary rate limit. Please wait.')
    ).toBe(true);
    expect(hasTransient403Evidence({}, 'Service temporarily unavailable, try again later.')).toBe(
      true
    );

    expect(hasTransient403Evidence({}, '')).toBe(false);
    expect(hasTransient403Evidence({}, 'Forbidden')).toBe(false);
    expect(hasTransient403Evidence({}, 'Access Denied')).toBe(false);
    expect(hasTransient403Evidence({}, 'Bad credentials')).toBe(false);
    expect(hasTransient403Evidence({}, 'Resource not accessible by integration')).toBe(false);
    expect(hasTransient403Evidence({ 'x-ratelimit-remaining': '4999' }, 'Forbidden')).toBe(false);
  });

  it('builds curl args without inline retry flags and with bounded timeouts', () => {
    const args = buildCurlArgs({
      url: NODE_CDN_URL,
      outputPath: '/tmp/a.part',
      headerPath: '/tmp/h.txt',
      maxTimeSeconds: 42,
    });
    expect(args).toContain('--location');
    expect(args).toContain('--connect-timeout');
    expect(args[args.indexOf('--connect-timeout') + 1]).toBe(String(CONNECT_TIMEOUT_SECONDS));
    expect(args[args.indexOf('--max-time') + 1]).toBe('42');
    expect(args).not.toContain('--retry');
    expect(args).not.toContain('--retry-all-errors');
    expect(args).not.toContain('--insecure');
  });
});

describe('downloadPinnedArchive', () => {
  const root = mkdtempSync(path.join(tmpdir(), 'fetch-pinned-archive-test-'));
  afterAll(() => rmSync(root, { recursive: true, force: true }));

  it('retries a rate-limit 403 from the github.com CDN with widened backoff and succeeds', () => {
    const dir = mkdtempSync(path.join(root, 'case-'));
    const archive = path.join(dir, 'node.tar.gz');
    const harness = makeHarness([
      { status: 403, headers: { 'x-ratelimit-remaining': '0' } },
      { status: 403, body: 'You have exceeded a secondary rate limit.' },
      { status: 200, content: 'verified-bytes' },
    ]);

    const result = downloadPinnedArchive(NODE_CDN_URL, archive, harness.options);
    expect(result.attempts).toBe(3);
    expect(result.status).toBe(200);
    expect(harness.sleeps).toEqual([CDN_BACKOFF_MS[0], CDN_BACKOFF_MS[1]]);
    expect(readFileSync(archive, 'utf8')).toBe('verified-bytes');
    expect(readdirSync(dir)).toEqual(['node.tar.gz']);
  });

  it('retries a 429 with widened backoff and succeeds', () => {
    const archive = path.join(mkdtempSync(path.join(root, 'case-')), 'node.tar.gz');
    const harness = makeHarness([
      { status: 429 },
      { status: 429 },
      { status: 429 },
      { status: 200, content: 'ok' },
    ]);

    const result = downloadPinnedArchive(NODE_CDN_URL, archive, harness.options);
    expect(result.attempts).toBe(4);
    expect(harness.sleeps).toEqual(CDN_BACKOFF_MS.slice(0, 3));
    expect(readFileSync(archive, 'utf8')).toBe('ok');
  });

  it('honours Retry-After (seconds and HTTP-date) on 429 within the cap', () => {
    const archive = path.join(mkdtempSync(path.join(root, 'case-')), 'node.tar.gz');
    const httpDate = new Date(1_700_000_000_000 + 25_000 + 35_000).toUTCString();
    const harness = makeHarness([
      { status: 429, headers: { 'retry-after': '25' } },
      { status: 429, headers: { 'retry-after': httpDate } },
      { status: 200, content: 'ok' },
    ]);

    const result = downloadPinnedArchive(NODE_CDN_URL, archive, harness.options);
    expect(result.attempts).toBe(3);
    expect(harness.sleeps).toEqual([25_000, 35_000]);
  });

  it('fails immediately when Retry-After exceeds the remaining total budget', () => {
    const dir = mkdtempSync(path.join(root, 'case-'));
    const archive = path.join(dir, 'node.tar.gz');
    const harness = makeHarness([{ status: 429, headers: { 'retry-after': '3600' } }]);

    expect(() => downloadPinnedArchive(NODE_CDN_URL, archive, harness.options)).toThrow(
      /Retry-After 3600 s exceeds remaining/
    );
    expect(harness.calls).toHaveLength(1);
    expect(harness.sleeps).toEqual([]);
    expect(existsSync(archive)).toBe(false);
    expect(readdirSync(dir)).toEqual([]);
  });

  it('fails at once on a plain auth/permission 403 without sleeping or retrying', () => {
    const dir = mkdtempSync(path.join(root, 'case-'));
    const archive = path.join(dir, 'node.tar.gz');
    const harness = makeHarness([
      { status: 403, headers: { 'x-ratelimit-remaining': '4999' }, body: 'Forbidden' },
    ]);

    expect(() => downloadPinnedArchive(NODE_CDN_URL, archive, harness.options)).toThrow(
      /HTTP 403 without rate-limit or transient refusal evidence/
    );
    expect(harness.calls).toHaveLength(1);
    expect(harness.sleeps).toEqual([]);
    expect(existsSync(archive)).toBe(false);
    expect(readdirSync(dir)).toEqual([]);
  });

  it('stops retrying immediately if a retryable 403 is followed by a plain auth 403', () => {
    const archive = path.join(mkdtempSync(path.join(root, 'case-')), 'node.tar.gz');
    const harness = makeHarness([
      { status: 403, headers: { 'x-ratelimit-remaining': '0' } },
      { status: 403, body: 'Access Denied' },
    ]);

    expect(() => downloadPinnedArchive(NODE_CDN_URL, archive, harness.options)).toThrow(
      /attempt 2: HTTP 403 without rate-limit or transient refusal evidence/
    );
    expect(harness.calls).toHaveLength(2);
    expect(harness.sleeps).toEqual([CDN_BACKOFF_MS[0]]);
  });

  it('exhausts CDN retries at the attempt cap with the full bounded backoff', () => {
    const archive = path.join(mkdtempSync(path.join(root, 'case-')), 'node.tar.gz');
    const harness = makeHarness([{ status: 429 }]);

    expect(() => downloadPinnedArchive(NODE_CDN_URL, archive, harness.options)).toThrow(
      new RegExp(`exhausted ${CDN_MAX_ATTEMPTS} attempts`)
    );
    expect(harness.calls).toHaveLength(CDN_MAX_ATTEMPTS);
    expect(harness.sleeps).toEqual(CDN_BACKOFF_MS);
    const totalSleep = harness.sleeps.reduce((sum, ms) => sum + ms, 0);
    expect(totalSleep).toBeLessThan(CDN_MAX_TOTAL_MS);
  });

  it('respects the attempt cap even when Retry-After is 0', () => {
    const archive = path.join(mkdtempSync(path.join(root, 'case-')), 'node.tar.gz');
    const harness = makeHarness([{ status: 429, headers: { 'retry-after': '0' } }]);

    expect(() => downloadPinnedArchive(NODE_CDN_URL, archive, harness.options)).toThrow(
      new RegExp(`exhausted ${CDN_MAX_ATTEMPTS} attempts`)
    );
    expect(harness.calls).toHaveLength(CDN_MAX_ATTEMPTS);
    expect(harness.sleeps).toEqual(Array(CDN_MAX_ATTEMPTS - 1).fill(0));
  });

  it('respects the total elapsed-time cap and clamps per-attempt max-time when attempts are slow', () => {
    const archive = path.join(mkdtempSync(path.join(root, 'case-')), 'node.tar.gz');
    const harness = makeHarness([{ status: 429, durationMs: ATTEMPT_TIMEOUT_SECONDS * 1000 }]);

    expect(() => downloadPinnedArchive(NODE_CDN_URL, archive, harness.options)).toThrow(
      /total cap/
    );
    expect(harness.calls.map((c) => c.maxTimeSeconds)).toEqual([60, 60, 60]);
    expect(harness.sleeps).toEqual([CDN_BACKOFF_MS[0], CDN_BACKOFF_MS[1]]);
    expect(harness.elapsed()).toBe(210_000);
    expect(harness.elapsed()).toBeLessThanOrEqual(CDN_MAX_TOTAL_MS);
  });

  it('keeps legacy retry bounds for other HTTP errors, curl failures, and non-github URLs', () => {
    for (const [url, reply] of [
      [NODE_CDN_URL, { status: 502 }],
      [NODE_CDN_URL, { status: 404 }],
      [NODE_CDN_URL, { status: 0, exitCode: 28 }],
      [OTHER_URL, { status: 429 }],
    ] as const) {
      const archive = path.join(mkdtempSync(path.join(root, 'case-')), 'node.tar.gz');
      const harness = makeHarness([reply]);
      expect(() => downloadPinnedArchive(url, archive, harness.options)).toThrow(
        new RegExp(`exhausted ${LEGACY_MAX_ATTEMPTS} attempts`)
      );
      expect(harness.calls).toHaveLength(LEGACY_MAX_ATTEMPTS);
      expect(harness.sleeps).toEqual(Array(LEGACY_MAX_ATTEMPTS - 1).fill(LEGACY_RETRY_DELAY_MS));
    }

    const slowArchive = path.join(mkdtempSync(path.join(root, 'case-')), 'node.tar.gz');
    const slow = makeHarness([{ status: 503, durationMs: 60_000 }]);
    expect(() => downloadPinnedArchive(NODE_CDN_URL, slowArchive, slow.options)).toThrow(
      new RegExp(`${LEGACY_MAX_TOTAL_MS / 1000} s legacy retry cap`)
    );
    expect(slow.calls).toHaveLength(3);
  });

  it('rejects a truncated transfer even if curl printed HTTP 200', () => {
    const dir = mkdtempSync(path.join(root, 'case-'));
    const archive = path.join(dir, 'node.tar.gz');
    const harness = makeHarness([
      { status: 200, exitCode: 18, content: 'partial' },
      { status: 200, exitCode: 0, content: 'complete' },
    ]);

    const result = downloadPinnedArchive(NODE_CDN_URL, archive, harness.options);
    expect(result.attempts).toBe(2);
    expect(harness.sleeps).toEqual([LEGACY_RETRY_DELAY_MS]);
    expect(readFileSync(archive, 'utf8')).toBe('complete');
    expect(readdirSync(dir)).toEqual(['node.tar.gz']);
  });

  it('still fails the untouched digest check when downloaded bytes do not match', () => {
    const archive = path.join(mkdtempSync(path.join(root, 'case-')), 'node.tar.gz');
    const harness = makeHarness([{ status: 200, content: 'tampered-archive' }]);
    downloadPinnedArchive(NODE_CDN_URL, archive, harness.options);

    const expected = createHash('sha256').update('real-archive').digest('hex');
    const actual = createHash('sha256').update('tampered-archive').digest('hex');
    const check = (sha256: string) =>
      spawnSync('bash', ['--noprofile', '--norc', '-e', '-o', 'pipefail'], {
        input: digestCheckScript(),
        env: { PATH: process.env.PATH, ARCHIVE: archive, SHA256: sha256 },
        encoding: 'utf8',
      });

    const bad = check(expected);
    expect(bad.status).toBe(1);
    expect(bad.stderr).toContain(`expected ${expected}`);
    expect(check(actual).status).toBe(0);
  });

  it('classifies non-github 403 with rate-limit headers under legacy policy', () => {
    const failure = classifyDownloadFailure({
      url: OTHER_URL,
      status: 403,
      exitCode: 0,
      headers: { 'x-ratelimit-remaining': '0' },
      body: '',
      nowMs: 1_000,
    });
    expect(failure).toMatchObject({ retry: true, policy: 'legacy', retryAfterMs: null });
  });
});
