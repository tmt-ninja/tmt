import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterAll, beforeAll, describe, expect, it } from 'vite-plus/test';
import { writeExecutable } from '../support/executable-fixture.mjs';

// Pinned release archives go through one action: a digest-keyed cache
// stands in for the download, a miss retries within bounds, and the sha256 check runs on every
// path before the cache is written or the tool is used (#6212).
const root = new URL('../../../', import.meta.url);
const read = (file: string) => readFileSync(new URL(file, root), 'utf8');

const action = read('.github/actions/fetch-pinned-archive/action.yml');
const downloader = read('.github/actions/fetch-pinned-archive/download.sh');

function step(source: string, name: string): string {
  const start = source.indexOf(`    - name: ${name}\n`);
  expect(start, name).toBeGreaterThanOrEqual(0);
  const next = source.indexOf('\n    - ', start + 1);
  return source.slice(start, next < 0 ? undefined : next);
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
    // The retry decision is download.sh's alone; its own cases below pin the bounds.
    expect(download).toContain('sh "$GITHUB_ACTION_PATH/download.sh" "$URL" "$ARCHIVE"');
    expect(download).not.toContain('curl');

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
    for (const source of [action, downloader]) {
      expect(source).not.toContain('--insecure');
      expect(source).not.toMatch(/curl[^\n]*\s-k\b/);
    }
  });
});

// download.sh runs against a fake clock: `date` reads it, `sleep` advances it, and `curl` plays
// one scripted response per attempt (HTTP code, exit status, seconds taken and an optional
// response: `limit` for x-ratelimit-remaining: 0, `body` for a rate-limit body, `after=N` for
// Retry-After: N, `dated` for an HTTP-date Retry-After), so no case waits.
describe('fetch-pinned-archive download.sh', () => {
  const script = fileURLToPath(
    new URL('../../../.github/actions/fetch-pinned-archive/download.sh', import.meta.url)
  );
  const RELEASE =
    'https://github.com/actions/node-versions/releases/download/26.15.1-50210310702/node-26.15.1-linux-x64.tar.gz';
  const BODY = 'pinned archive bytes\n';
  let root: string;
  let bin: string;

  beforeAll(() => {
    root = mkdtempSync(path.join(os.tmpdir(), 'pinned-archive-'));
    bin = path.join(root, 'bin');
    mkdirSync(bin);
    const tool = (name: string, body: string) =>
      writeExecutable(path.join(bin, name), `#!/bin/sh\n${body}\n`, 0o755);
    tool('date', '[ "$*" = +%s ] || exit 9\ncat "$CASE/clock"');
    tool(
      'sleep',
      'echo "$1" >> "$CASE/sleeps.log"\necho $(($(cat "$CASE/clock") + $1)) > "$CASE/clock"'
    );
    tool(
      'curl',
      `echo "$(cat "$CASE/clock") $*" >> "$CASE/runs.log"
out=
dump=
while [ "$#" -gt 0 ]; do
  case $1 in --output) out=$2; shift ;; --dump-header) dump=$2; shift ;; esac
  shift
done
attempt=$(wc -l < "$CASE/runs.log" | tr -d ' ')
line=$(sed -n "\${attempt}p" "$CASE/responses")
[ -n "$line" ] || line=$(tail -n 1 "$CASE/responses")
set -- $line
echo $(($(cat "$CASE/clock") + $3)) > "$CASE/clock"
printf 'HTTP/2 %s\r\n' "$1" > "$dump"
case \${4:-} in
  limit) printf 'x-ratelimit-remaining: 0\r\n' >> "$dump" ;;
  after=*) printf 'Retry-After: %s\r\n' "\${4#after=}" >> "$dump" ;;
  dated) printf 'Retry-After: Mon, 21 Dec 2026 07:30:00 GMT\r\n' >> "$dump" ;;
esac
if [ "$2" -eq 0 ]; then cat "$CASE/body" > "$out"; else
  if [ "\${4:-}" = body ]; then echo 'API rate limit exceeded' > "$out"; else echo 'Forbidden' > "$out"; fi
  echo "curl: ($2) HTTP $1" >&2
fi
printf '%s' "$1"
exit "$2"`
    );
  });
  afterAll(() => rmSync(root, { recursive: true, force: true }));

  /** Runs download.sh once; `responses` are "code status seconds", the last one repeating. */
  function download(responses: string[], url = RELEASE, body = BODY) {
    const dir = mkdtempSync(path.join(root, 'case-'));
    writeFileSync(path.join(dir, 'clock'), '1000\n');
    writeFileSync(path.join(dir, 'responses'), responses.join('\n') + '\n');
    writeFileSync(path.join(dir, 'body'), body);
    const archive = path.join(dir, 'archive.tar.gz');
    const result = spawnSync('/bin/sh', [script, url, archive], {
      env: { PATH: `${bin}${path.delimiter}/usr/bin:/bin`, CASE: dir },
      encoding: 'utf8',
      timeout: 10_000,
    });
    const lines = (name: string) =>
      existsSync(path.join(dir, name))
        ? readFileSync(path.join(dir, name), 'utf8').split('\n').filter(Boolean)
        : [];
    const runs = lines('runs.log');
    return {
      status: result.status,
      stderr: result.stderr,
      archive,
      /** Files left in the case directory besides the fakes' own. */
      left: readdirSync(dir).filter(
        (name) => !['clock', 'responses', 'body', 'runs.log', 'sleeps.log'].includes(name)
      ),
      /** Seconds after the first attempt at which each attempt started. */
      starts: runs.map((run) => Number(run.split(' ')[0]) - 1000),
      args: runs.map((run) => run.split(' ').slice(1).join(' ')),
      sleeps: lines('sleeps.log').map(Number),
      ended: Number(readFileSync(path.join(dir, 'clock'), 'utf8')) - 1000,
    };
  }

  const digestCheck = step(action, 'Check the pinned digest')
    .split('      run: |\n')[1]!
    .replace(/^ {8}/gm, '');
  const check = (archive: string, sha256: string) =>
    spawnSync('bash', ['--noprofile', '--norc', '-e', '-o', 'pipefail'], {
      input: digestCheck,
      env: { PATH: process.env.PATH, ARCHIVE: archive, SHA256: sha256 },
      encoding: 'utf8',
    });
  const sha256 = (text: string) => createHash('sha256').update(text).digest('hex');

  it('downloads once with a bounded attempt and no retry of its own in curl', () => {
    const result = download(['200 0 2']);
    expect(result.status, result.stderr).toBe(0);
    expect(result.sleeps).toEqual([]);
    expect(result.args).toHaveLength(1);
    for (const flag of ['--fail-with-body', '--location', '--connect-timeout 10', '--max-time 60'])
      expect(result.args[0], flag).toContain(flag);
    expect(result.args[0]).not.toContain('--retry');
    expect(result.args[0]!.endsWith(RELEASE)).toBe(true);
    expect(readFileSync(result.archive, 'utf8')).toBe(BODY);
    expect(result.left).toEqual(['archive.tar.gz']);
    expect(check(result.archive, sha256(BODY)).status).toBe(0);
  });

  it.each([
    ['429', ''],
    ['403', 'limit'],
    ['403', 'body'],
  ])(
    'waits out a %s %s refusal of a github.com release download with a widening backoff',
    (code, evidence) => {
      const refused = `${code} 22 1 ${evidence}`;
      const result = download([refused, refused, refused, '200 0 1']);
      expect(result.status, result.stderr).toBe(0);
      expect(result.sleeps).toEqual([15, 30, 60]);
      expect(result.starts).toEqual([0, 16, 47, 108]);
      expect(result.stderr).toContain(`HTTP ${code} from ${RELEASE}; retrying in 60 s.`);
      // The digest check still runs on the downloaded file.
      expect(check(result.archive, sha256(BODY)).status).toBe(0);
    }
  );

  it('fails a 403 without rate-limit evidence at once, leaving no file', () => {
    const result = download(['403 22 1']);
    expect(result.status).toBe(22);
    expect(result.starts).toEqual([0]);
    expect(result.sleeps).toEqual([]);
    expect(result.stderr).toContain('shows no rate limit; not retried');
    expect(result.left).toEqual([]);
  });

  it('honours Retry-After within the 180 s cap', () => {
    const honoured = download(['429 22 1 after=7', '403 22 1 after=0', '200 0 1']);
    expect(honoured.status, honoured.stderr).toBe(0);
    expect(honoured.sleeps).toEqual([7, 1]);
    const beyond = download(['429 22 1 after=3600']);
    expect(beyond.status).toBe(22);
    expect(beyond.sleeps).toEqual([]);
    expect(beyond.stderr).toContain('no attempt starts after 180 s');
    // An HTTP-date Retry-After keeps the backoff.
    expect(download(['429 22 1 dated', '200 0 1']).sleeps).toEqual([15]);
  });

  it('retries at most five refusals', () => {
    const result = download(['429 22 1 after=1']);
    expect(result.status).toBe(22);
    expect(result.starts).toHaveLength(6);
    expect(result.sleeps).toEqual([1, 1, 1, 1, 1]);
    expect(result.stderr).toContain('after five retried refusals');
    expect(result.left).toEqual([]);
  });

  it('gives up a lasting refusal once the next attempt would start after 180 s', () => {
    const quick = download(['403 22 0 limit']);
    expect(quick.status).toBe(22);
    expect(quick.sleeps).toEqual([15, 30, 60, 60]);
    expect(quick.starts).toEqual([0, 15, 45, 105, 165]);
    expect(quick.stderr).toContain('no attempt starts after 180 s');
    // Each attempt takes its full 60 s cut: the 4-minute bound holds as well.
    const slow = download(['429 22 60']);
    expect(slow.status).toBe(22);
    expect(slow.starts).toEqual([0, 75, 165]);
    for (const result of [quick, slow]) {
      expect(Math.max(...result.starts)).toBeLessThanOrEqual(180);
      expect(result.ended).toBeLessThanOrEqual(240);
    }
  });

  it('does not spend the ordinary retries on refusals', () => {
    const result = download(['403 22 1 limit', '000 28 1', '429 22 1', '000 7 1', '200 0 1']);
    expect(result.status, result.stderr).toBe(0);
    expect(result.sleeps).toEqual([15, 5, 30, 5]);
  });

  it.each([
    ['another HTTP error', ['404 22 1'], RELEASE, 22],
    ['a server error', ['502 22 1'], RELEASE, 22],
    ['a transport error', ['000 28 1'], RELEASE, 28],
    ['a 403 from another host', ['403 22 1'], 'https://example.test/releases/download/a.tgz', 22],
    ['a 429 outside a release download', ['429 22 1'], 'https://github.com/actions/node', 22],
  ])('keeps the four attempts 5 s apart for %s', (_, responses, url, status) => {
    const result = download(responses, url);
    expect(result.status).toBe(status);
    expect(result.sleeps).toEqual([5, 5, 5]);
    expect(result.starts).toEqual([0, 6, 12, 18]);
    expect(result.stderr).toContain('after four attempts');
    expect(result.left).toEqual([]);
  });

  it('starts no ordinary retry after 150 s and fails within 210 s', () => {
    const result = download(['500 22 60']);
    expect(result.status).toBe(22);
    expect(result.starts).toEqual([0, 65, 130]);
    expect(result.stderr).toContain('no attempt starts after 150 s');
    const last = download(['500 22 45']);
    expect(last.starts).toEqual([0, 50, 100, 150]);
    for (const run of [result, last]) expect(run.ended).toBeLessThanOrEqual(210);
  });

  it('still fails on a digest mismatch after a successful download', () => {
    const result = download(['403 22 1 limit', '200 0 1'], RELEASE, 'other bytes\n');
    expect(result.status, result.stderr).toBe(0);
    const refused = check(result.archive, sha256(BODY));
    expect(refused.status).toBe(1);
    expect(refused.stderr).toContain(`expected ${sha256(BODY)}`);
  });

  it('refuses a call without exactly a URL and a file', () => {
    for (const args of [[], [RELEASE], [RELEASE, 'a', 'b']]) {
      const result = spawnSync('/bin/sh', [script, ...args], { encoding: 'utf8' });
      expect(result.status, args.join(' ')).toBe(2);
      expect(result.stderr).toContain('usage: download.sh <url> <file>');
    }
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
