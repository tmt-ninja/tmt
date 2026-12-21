import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import {
  chmodSync,
  existsSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { afterAll, describe, expect, it } from 'vite-plus/test';
import {
  CURL_CONNECT_TIMEOUT_SECONDS,
  CURL_MAX_TIME_SECONDS,
  curlDownloadAttempt,
  fetchPinnedArchive,
  isGitHubReleaseUrl,
  isRetryableGitHub403,
  parseLastResponseHeaders,
  parseRetryAfterMs,
  RATE_LIMIT_RETRY_POLICY,
  STANDARD_RETRY_POLICY,
  type DownloadAttemptOutcome,
} from '../../scripts/fetch-pinned-archive.mjs';

// Pinned release archives go through one action: a digest-keyed cache
// stands in for the download, a miss retries within bounds, and the sha256 check runs on every
// path before the cache is written or the tool is used (#6212, #8554).
const root = new URL('../../../', import.meta.url);
const read = (file: string) => readFileSync(new URL(file, root), 'utf8');

const action = read('.github/actions/fetch-pinned-archive/action.yml');
const GITHUB_RELEASE_URL =
  'https://github.com/actions/node-versions/releases/download/26.15.1-50210310702/node-26.15.1-linux-x64.tar.gz';

function step(source: string, name: string): string {
  const start = source.indexOf(`    - name: ${name}\n`);
  expect(start, name).toBeGreaterThanOrEqual(0);
  const next = source.indexOf('\n    - ', start + 1);
  return source.slice(start, next < 0 ? undefined : next);
}

function fakeClock(startMs = 1_700_000_000_000) {
  let currentMs = startMs;
  const sleeps: number[] = [];
  const logs: string[] = [];
  return {
    now: () => currentMs,
    advance: (ms: number) => {
      currentMs += ms;
    },
    sleep: (ms: number) => {
      sleeps.push(ms);
      currentMs += ms;
    },
    log: (line: string) => {
      logs.push(line);
    },
    sleeps,
    logs,
  };
}

describe('fetch-pinned-archive', () => {
  it('restores by digest, downloads only on a miss, then checks, then saves', () => {
    const restore = step(action, 'Restore the pinned archive');
    const download = step(action, 'Download the pinned archive');
    const check = step(action, 'Check the pinned digest');
    const save = step(action, 'Save the pinned archive on main only');
    const order = [restore, download, check, save].map((body) => action.indexOf(body));
    expect(order, 'restore, download, check, save in that order').toEqual(
      [...order].sort((a, b) => a - b)
    );
    expect(new Set(order).size).toBe(4);
    expect(action.match(/^ {4}- name: /gm), 'no other step').toHaveLength(4);

    expect(restore).toContain('uses: actions/cache/restore@v4');
    expect(restore).toContain("SEGMENT_DOWNLOAD_TIMEOUT_MINS: '2'");
    expect(restore).toContain('path: ${{ inputs.path }}');
    // The digest is part of the key, so another digest never hits this entry.
    expect(restore).toMatch(
      /key: pinned-archive-\$\{\{ inputs\.name \}\}-\$\{\{ inputs\.sha256 \}\}/
    );
    expect(restore).not.toContain('restore-keys');
    // Without the cache the step is skipped, so cache-hit is empty and the download runs.
    expect(restore).toContain("if: inputs.cache == 'true'");

    expect(download).toContain("if: steps.cache.outputs.cache-hit != 'true'");
    expect(download).toContain(
      'node "$GITHUB_WORKSPACE/typescript/scripts/fetch-pinned-archive.mjs" "$URL" "$ARCHIVE"'
    );
    expect(download).not.toContain('curl ');

    expect(save).toContain(
      "if: inputs.cache == 'true' && github.ref == 'refs/heads/main' && steps.cache.outputs.cache-hit != 'true'"
    );
    expect(save).toContain('uses: actions/cache/save@v4');
    expect(save).toContain('key: ${{ steps.cache.outputs.cache-primary-key }}');
  });

  it('checks the exact digest on every path and never softens a failure', () => {
    const check = step(action, 'Check the pinned digest');
    expect(check).not.toMatch(/^\s+if:/m);
    expect(check).toContain('SHA256: ${{ inputs.sha256 }}');
    expect(check).toContain('set -euo pipefail');
    expect(check).toContain('actual="$(sha256sum < "$ARCHIVE" | cut -d \' \' -f 1)"');
    expect(check).toContain('test "$actual" = "$SHA256" || {');
    expect(action).not.toContain('continue-on-error');
    expect(action).not.toContain('sha256sum --ignore-missing');
    expect(action).not.toContain('--insecure');
    expect(action).not.toMatch(/curl[^\n]*\s-k\b/);
  });
});

describe('fetch-pinned-archive retry helper', () => {
  it('recognizes GitHub release CDN URLs and rejects other URLs', () => {
    expect(isGitHubReleaseUrl(GITHUB_RELEASE_URL)).toBe(true);
    expect(
      isGitHubReleaseUrl('https://release-assets.githubusercontent.com/github-production/asset')
    ).toBe(true);
    expect(
      isGitHubReleaseUrl('https://objects.githubusercontent.com/github-production/asset')
    ).toBe(true);
    expect(
      isGitHubReleaseUrl('http://github.com/actions/node-versions/releases/download/a/b')
    ).toBe(false);
    expect(isGitHubReleaseUrl('https://github.com/actions/node-versions/archive/v1.tar.gz')).toBe(
      false
    );
    expect(isGitHubReleaseUrl('https://example.com/releases/download/v1/file.tar.gz')).toBe(false);
    expect(isGitHubReleaseUrl('not a url')).toBe(false);
  });

  it('parses the final response headers across redirects and RFC 9110 Retry-After values', () => {
    const raw = [
      'HTTP/2 302 ',
      'location: https://release-assets.githubusercontent.com/asset',
      'retry-after: 999',
      '',
      'HTTP/2 429 ',
      'Retry-After: 45',
      'X-RateLimit-Remaining: 0',
      '',
    ].join('\r\n');
    expect(parseLastResponseHeaders(raw)).toEqual({
      'retry-after': '45',
      'x-ratelimit-remaining': '0',
    });

    const nowMs = Date.UTC(2026, 11, 21, 23, 0, 0);
    expect(parseRetryAfterMs('45', nowMs)).toBe(45_000);
    expect(parseRetryAfterMs('0', nowMs)).toBe(0);
    expect(parseRetryAfterMs('Mon, 21 Dec 2026 23:01:30 GMT', nowMs)).toBe(90_000);
    expect(parseRetryAfterMs('Mon, 21 Dec 2026 22:59:00 GMT', nowMs)).toBe(0);
    expect(parseRetryAfterMs('not-a-date', nowMs)).toBeNull();
    expect(parseRetryAfterMs('-5', nowMs)).toBeNull();
    expect(parseRetryAfterMs('', nowMs)).toBeNull();
  });

  it('distinguishes retryable rate-limit/transient 403s from plain auth/permission 403s', () => {
    expect(isRetryableGitHub403({ 'retry-after': '30' }, '')).toBe(true);
    expect(isRetryableGitHub403({ 'x-ratelimit-remaining': '0' }, '')).toBe(true);
    expect(isRetryableGitHub403({}, 'You have exceeded a secondary rate limit. Please wait.')).toBe(
      true
    );
    expect(isRetryableGitHub403({}, 'API rate limit exceeded for 1.2.3.4')).toBe(true);
    expect(isRetryableGitHub403({}, 'Service temporarily unavailable, try again later')).toBe(true);

    expect(isRetryableGitHub403({}, '')).toBe(false);
    expect(isRetryableGitHub403({ 'x-github-request-id': 'ABCD:1234' }, 'Forbidden')).toBe(false);
    expect(isRetryableGitHub403({}, 'Resource not accessible by integration')).toBe(false);
    expect(isRetryableGitHub403({}, 'Access denied: bad credentials')).toBe(false);
  });

  it('retries retryable GitHub 403s with widened backoff and succeeds when the CDN recovers', () => {
    const clock = fakeClock();
    const outcomes: DownloadAttemptOutcome[] = [
      { ok: false, status: 403, headers: { 'x-ratelimit-remaining': '0' }, body: '' },
      {
        ok: false,
        status: 403,
        headers: {},
        body: 'You have exceeded a secondary rate limit.',
      },
      { ok: false, status: 403, headers: {}, body: 'Temporarily blocked, please retry' },
      { ok: true, status: 200 },
    ];
    let index = 0;
    const result = fetchPinnedArchive(GITHUB_RELEASE_URL, '/tmp/archive.tar.gz', {
      download: () => outcomes[index++]!,
      now: clock.now,
      sleep: clock.sleep,
      log: clock.log,
    });
    expect(result).toEqual({ attempts: 4, status: 200, waitedMs: 50_000, elapsedMs: 50_000 });
    expect(clock.sleeps).toEqual([5_000, 15_000, 30_000]);
  });

  it('fails immediately on a plain auth/permission 403 without sleeping or retrying', () => {
    const clock = fakeClock();
    let calls = 0;
    expect(() =>
      fetchPinnedArchive(GITHUB_RELEASE_URL, '/tmp/archive.tar.gz', {
        download: () => {
          calls += 1;
          return {
            ok: false,
            status: 403,
            headers: { 'x-github-request-id': 'REQ123' },
            body: 'Resource not accessible by integration',
          };
        },
        now: clock.now,
        sleep: clock.sleep,
        log: clock.log,
      })
    ).toThrow(/refused without retry/i);
    expect(calls).toBe(1);
    expect(clock.sleeps).toEqual([]);
  });

  it('fails immediately on a 403 from a non-GitHub URL even with rate-limit headers', () => {
    const clock = fakeClock();
    let calls = 0;
    expect(() =>
      fetchPinnedArchive('https://example.com/archive.tar.gz', '/tmp/archive.tar.gz', {
        download: () => {
          calls += 1;
          return { ok: false, status: 403, headers: { 'retry-after': '10' }, body: 'rate limit' };
        },
        now: clock.now,
        sleep: clock.sleep,
        log: clock.log,
      })
    ).toThrow(/refused without retry/i);
    expect(calls).toBe(1);
    expect(clock.sleeps).toEqual([]);
  });

  it('retries GitHub 429 and honours Retry-After (delta-seconds and HTTP-date) within the cap', () => {
    const startMs = Date.UTC(2026, 11, 21, 23, 0, 0);
    const clock = fakeClock(startMs);
    const outcomes: DownloadAttemptOutcome[] = [
      { ok: false, status: 429, headers: { 'retry-after': '25' }, body: '' },
      {
        ok: false,
        status: 429,
        headers: { 'retry-after': new Date(startMs + 25_000 + 40_000).toUTCString() },
        body: '',
      },
      { ok: true, status: 200 },
    ];
    let index = 0;
    const result = fetchPinnedArchive(GITHUB_RELEASE_URL, '/tmp/archive.tar.gz', {
      download: () => outcomes[index++]!,
      now: clock.now,
      sleep: clock.sleep,
      log: clock.log,
    });
    expect(result).toEqual({ attempts: 3, status: 200, waitedMs: 65_000, elapsedMs: 65_000 });
    expect(clock.sleeps).toEqual([25_000, 40_000]);
  });

  it('stops instead of sleeping past the 180 s cap when Retry-After exceeds remaining budget', () => {
    const clock = fakeClock();
    let calls = 0;
    expect(() =>
      fetchPinnedArchive(GITHUB_RELEASE_URL, '/tmp/archive.tar.gz', {
        download: () => {
          calls += 1;
          return { ok: false, status: 429, headers: { 'retry-after': '181' }, body: '' };
        },
        now: clock.now,
        sleep: clock.sleep,
        log: clock.log,
      })
    ).toThrow(/exceed the 180000 ms retry cap/);
    expect(calls).toBe(1);
    expect(clock.sleeps).toEqual([]);
  });

  it('exhausts bounded attempts on persistent GitHub 429 within the 180 s cap', () => {
    const clock = fakeClock();
    let calls = 0;
    expect(() =>
      fetchPinnedArchive(GITHUB_RELEASE_URL, '/tmp/archive.tar.gz', {
        download: () => {
          calls += 1;
          return { ok: false, status: 429, headers: {}, body: 'Too Many Requests' };
        },
        now: clock.now,
        sleep: clock.sleep,
        log: clock.log,
      })
    ).toThrow(/after 6\/6 attempts/);
    expect(calls).toBe(RATE_LIMIT_RETRY_POLICY.maxAttempts);
    expect(clock.sleeps).toEqual([...RATE_LIMIT_RETRY_POLICY.backoffMs]);
    const totalSleep = clock.sleeps.reduce((sum, ms) => sum + ms, 0);
    expect(totalSleep).toBe(170_000);
    expect(totalSleep).toBeLessThanOrEqual(RATE_LIMIT_RETRY_POLICY.maxTotalMs);
  });

  it('respects the 180 s total time cap when slow attempts leave no room for the next backoff', () => {
    const clock = fakeClock();
    let calls = 0;
    expect(() =>
      fetchPinnedArchive(GITHUB_RELEASE_URL, '/tmp/archive.tar.gz', {
        download: () => {
          calls += 1;
          clock.advance(45_000);
          return { ok: false, status: 429, headers: {}, body: '' };
        },
        now: clock.now,
        sleep: clock.sleep,
        log: clock.log,
      })
    ).toThrow(/exceed the 180000 ms retry cap/);
    // Attempt 1 (45s) + sleep 5s = 50s; Attempt 2 (45s) = 95s + sleep 15s = 110s;
    // Attempt 3 (45s) = 155s; next scheduled sleep 30s would reach 185s > 180s -> stop.
    expect(calls).toBe(3);
    expect(clock.sleeps).toEqual([5_000, 15_000]);
  });

  it('keeps standard 4-attempt / 5 s / 150 s bounds for other HTTP and transport errors', () => {
    for (const failure of [
      { ok: false, status: 503, headers: {}, body: 'Service Unavailable' },
      { ok: false, status: 404, headers: {}, body: 'Not Found' },
      { ok: false, status: 0, headers: {}, body: '', error: 'curl: (28) Operation timed out' },
    ] satisfies DownloadAttemptOutcome[]) {
      const clock = fakeClock();
      let calls = 0;
      expect(() =>
        fetchPinnedArchive(GITHUB_RELEASE_URL, '/tmp/archive.tar.gz', {
          download: () => {
            calls += 1;
            return failure;
          },
          now: clock.now,
          sleep: clock.sleep,
          log: clock.log,
        })
      ).toThrow(/after 4\/4 attempts/);
      expect(calls).toBe(STANDARD_RETRY_POLICY.maxAttempts);
      expect(clock.sleeps).toEqual([5_000, 5_000, 5_000]);
    }
  });

  it('stops standard retries before exceeding the 150 s cap', () => {
    const clock = fakeClock();
    let calls = 0;
    expect(() =>
      fetchPinnedArchive(GITHUB_RELEASE_URL, '/tmp/archive.tar.gz', {
        download: () => {
          calls += 1;
          clock.advance(60_000);
          return { ok: false, status: 0, error: 'curl: (28) Operation timed out' };
        },
        now: clock.now,
        sleep: clock.sleep,
        log: clock.log,
      })
    ).toThrow(/exceed the 150000 ms retry cap/);
    // Attempt 1 (60s) + sleep 5s = 65s; Attempt 2 (60s) = 125s + sleep 5s = 130s;
    // Attempt 3 (60s) = 190s; next 5s sleep exceeds 150s -> stop.
    expect(calls).toBe(3);
    expect(clock.sleeps).toEqual([5_000, 5_000]);
  });
});

describe('curlDownloadAttempt and digest check integration', () => {
  const workDir = mkdtempSync(path.join(tmpdir(), 'fetch-pinned-archive-'));
  afterAll(() => rmSync(workDir, { recursive: true, force: true }));

  it('passes bounded curl flags, cleans partial files on 403, and fails closed on digest mismatch', () => {
    const argsLog = path.join(workDir, 'curl-args.log');
    const fakeCurl = path.join(workDir, 'fake-curl');
    const stateFile = path.join(workDir, 'state');
    writeFileSync(stateFile, '0');
    writeFileSync(
      fakeCurl,
      `#!/bin/sh
set -eu
printf '%s\\n' "$@" >> "${argsLog}"
header_file=""
out_file=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --dump-header) header_file="$2"; shift 2 ;;
    --output) out_file="$2"; shift 2 ;;
    *) shift ;;
  esac
done
count="$(cat "${stateFile}")"
count=$((count + 1))
printf '%s' "$count" > "${stateFile}"
if [ "$count" -eq 1 ]; then
  printf 'HTTP/2 403\\r\\nRetry-After: 12\\r\\n\\r\\n' > "$header_file"
  printf 'API rate limit exceeded' > "$out_file"
  printf '403'
  exit 0
fi
printf 'HTTP/2 200\\r\\ncontent-type: application/octet-stream\\r\\n\\r\\n' > "$header_file"
printf 'archive-payload' > "$out_file"
printf '200'
`
    );
    chmodSync(fakeCurl, 0o755);

    const archivePath = path.join(workDir, 'out', 'node.tar.gz');
    const clock = fakeClock();
    const result = fetchPinnedArchive(GITHUB_RELEASE_URL, archivePath, {
      download: (url, dest) => curlDownloadAttempt(url, dest, { curlBin: fakeCurl }),
      now: clock.now,
      sleep: clock.sleep,
      log: clock.log,
    });
    expect(result).toEqual({ attempts: 2, status: 200, waitedMs: 12_000, elapsedMs: 12_000 });
    expect(clock.sleeps).toEqual([12_000]);
    expect(readFileSync(archivePath, 'utf8')).toBe('archive-payload');
    expect(readdirSync(path.dirname(archivePath))).toEqual(['node.tar.gz']);

    const recordedArgs = readFileSync(argsLog, 'utf8');
    expect(recordedArgs).toContain('--location');
    expect(recordedArgs).toContain(`--connect-timeout\n${CURL_CONNECT_TIMEOUT_SECONDS}`);
    expect(recordedArgs).toContain(`--max-time\n${CURL_MAX_TIME_SECONDS}`);
    expect(recordedArgs).not.toContain('--insecure');

    // Run the action's untouched digest-check step against the downloaded file.
    const checkScript = step(action, 'Check the pinned digest')
      .split('      run: |\n')[1]!
      .split('\n')
      .map((line) => line.replace(/^ {8}/, ''))
      .join('\n');
    const goodDigest = createHash('sha256').update('archive-payload').digest('hex');
    const pass = spawnSync('bash', ['--noprofile', '--norc', '-e', '-o', 'pipefail'], {
      input: checkScript,
      env: { PATH: process.env.PATH, ARCHIVE: archivePath, SHA256: goodDigest },
      encoding: 'utf8',
    });
    expect(pass.status, pass.stderr).toBe(0);

    const wrongDigest = '0'.repeat(64);
    const fail = spawnSync('bash', ['--noprofile', '--norc', '-e', '-o', 'pipefail'], {
      input: checkScript,
      env: { PATH: process.env.PATH, ARCHIVE: archivePath, SHA256: wrongDigest },
      encoding: 'utf8',
    });
    expect(fail.status).toBe(1);
    expect(fail.stderr).toContain(`expected ${wrongDigest}`);
    expect(existsSync(archivePath)).toBe(true);
  });
});

describe('pinned tool callers', () => {
  it('lets no workflow or action fetch a release asset except through the shared action', () => {
    const files = (readdirSync(new URL('.github/', root), { recursive: true }) as string[])
      .filter((file) => /\.ya?ml$/.test(file))
      .map((file) => `.github/${file}`);
    const direct: string[] = [];
    for (const file of files) {
      for (const [index, line] of read(file).split('\n').entries()) {
        if (!line.includes('releases/download')) continue;
        if (!/^\s+url: https:\/\//.test(line)) direct.push(`${file}:${index + 1}`);
      }
    }
    expect(direct).toEqual([]);
  });
});
