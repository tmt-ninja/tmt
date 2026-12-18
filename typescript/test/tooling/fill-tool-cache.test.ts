import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import {
  chmodSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterAll, describe, expect, it } from 'vite-plus/test';

// The setup actions download nothing when the runner's tool cache already holds the release.
// Their own downloader can hang a step until the job limit (#8185).
const repository = fileURLToPath(new URL('../../../', import.meta.url));
const read = (relative: string) => readFileSync(path.join(repository, relative), 'utf8');

const action = read('.github/actions/fill-tool-cache/action.yml');
const fetchAction = read('.github/actions/fetch-pinned-archive/action.yml');
const PLATFORMS = ['linux-x64', 'linux-arm64', 'darwin-x64', 'darwin-arm64'];

function step(source: string, name: string): string {
  const start = source.indexOf(`    - name: ${name}\n`);
  expect(start, name).toBeGreaterThanOrEqual(0);
  const next = source.indexOf('\n    - ', start + 1);
  return source.slice(start, next < 0 ? undefined : next);
}

const script = (source: string, name: string) =>
  step(source, name)
    .split('      run: |\n')[1]!
    .split('\n')
    .map((line) => line.replace(/^ {8}/, ''))
    .join('\n');

const rows = [
  ...action.matchAll(/^ {8}(go|node) (\d+\.\d+\.\d+) (\S+) (\S+) ([0-9a-f]{64})$/gm),
].map(([, tool, version, platform, release, sha256]) => ({
  tool,
  version,
  platform,
  release,
  sha256,
}));

describe('fill-tool-cache digests', () => {
  it('holds one row per platform for every Go and Node.js version the setups install', () => {
    const wanted = new Set<string>();
    for (const file of ['go/go.mod', 'go/tools/proto/go.mod'])
      wanted.add(`go ${read(file).match(/^toolchain go(\d+\.\d+\.\d+)$/m)![1]}`);
    const tooling = read('.github/actions/setup-tooling/action.yml');
    wanted.add(`node ${tooling.match(/node-version:\n.*\n {4}default: (\S+)/)![1]}`);
    let direct = 0;
    for (const name of readdirSync(path.join(repository, '.github/workflows')))
      for (const [, version] of read(`.github/workflows/${name}`).matchAll(
        /uses: \.\/\.github\/actions\/setup-node-toolchain\n\s+with:\n\s+node-version: (\S+)/g
      )) {
        direct += 1;
        wanted.add(`node ${version}`);
      }
    expect(direct).toBeGreaterThanOrEqual(8);
    for (const key of wanted)
      expect(
        rows.filter((row) => `${row.tool} ${row.version}` === key).map((row) => row.platform),
        key
      ).toEqual(PLATFORMS);
  });

  it('names the release each digest came from and never repeats a digest', () => {
    expect(new Set(rows.map((row) => row.sha256)).size).toBe(rows.length);
    for (const { tool, version, release } of rows) {
      expect(release.startsWith(`${version}-`), release).toBe(true);
      expect(action).toContain(
        `# https://github.com/actions/${tool}-versions/releases/tag/${release}\n`
      );
    }
  });

  it('leaves no unfilled Node.js setup in the gate workflow or the shared setup', () => {
    for (const file of ['.github/workflows/ci.yml', '.github/actions/setup-tooling/action.yml'])
      expect(read(file), file).not.toContain('actions/setup-node@');
    const node = read('.github/actions/setup-node-toolchain/action.yml');
    const fill = node.indexOf('uses: ./.github/actions/fill-tool-cache\n');
    expect(fill).toBeGreaterThan(0);
    expect(fill).toBeLessThan(node.indexOf('uses: actions/setup-node@v4'));
  });
});

describe('filling the tool cache', () => {
  const root = mkdtempSync(path.join(tmpdir(), 'fill-tool-cache-'));
  afterAll(() => rmSync(root, { recursive: true, force: true }));
  let runs = 0;

  const sha256 = (file: string) => createHash('sha256').update(readFileSync(file)).digest('hex');

  /** A release archive whose executable reports `reported`. */
  function archive(tool: 'go' | 'node', reported: string): string {
    const source = mkdtempSync(path.join(root, 'source-'));
    mkdirSync(path.join(source, 'bin'));
    writeFileSync(path.join(source, 'bin', tool), `#!/bin/sh\necho '${reported}'\n`);
    chmodSync(path.join(source, 'bin', tool), 0o755);
    const file = `${source}.tar.gz`;
    expect(spawnSync('tar', ['-czf', file, '-C', source, '.']).status).toBe(0);
    return file;
  }

  function runner() {
    const home = path.join(root, `runner-${(runs += 1)}`);
    mkdirSync(home);
    const cache = path.join(home, 'cache');
    const run = (body: string, env: Record<string, string>) => {
      const output = path.join(home, 'output');
      writeFileSync(output, '');
      const result = spawnSync('bash', ['--noprofile', '--norc', '-e', '-o', 'pipefail'], {
        input: body,
        env: { PATH: process.env.PATH, GITHUB_OUTPUT: output, RUNNER_TOOL_CACHE: cache, ...env },
        encoding: 'utf8',
      });
      const values = Object.fromEntries(
        readFileSync(output, 'utf8')
          .split('\n')
          .filter(Boolean)
          .map((line) => line.split(/=(.*)/s).slice(0, 2))
      ) as Record<string, string>;
      return { status: result.status, stderr: result.stderr, values };
    };
    const find = (env: Record<string, string>) =>
      run(script(action, 'Find the pinned release'), {
        RUNNER_OS: 'Linux',
        RUNNER_ARCH: 'X64',
        ARCHITECTURE: '',
        TOOL: 'go',
        VERSION: '1.27.4',
        ...env,
      });
    /** The check and unpack steps, in the action's order: a failed step ends the action. */
    const install = (tool: string, version: string, file: string, digest: string) => {
      const checked = run(script(fetchAction, 'Check the pinned digest'), {
        ARCHIVE: file,
        SHA256: digest,
      });
      if (checked.status !== 0) return checked;
      return run(script(action, 'Unpack it into the tool cache'), {
        TOOL: tool,
        VERSION: version,
        ARCHIVE: file,
        DIRECTORY: path.join(cache, tool, version, 'x64'),
      });
    };
    const marker = (tool: string, version: string) =>
      path.join(cache, tool, version, 'x64.complete');
    return { cache, find, install, marker };
  }

  it('selects the release for the runner, and an explicit architecture over it', () => {
    const { cache, find } = runner();
    const linux = rows.find((row) => row.tool === 'go' && row.platform === 'linux-x64')!;
    expect(find({})).toMatchObject({
      status: 0,
      values: {
        missing: 'true',
        directory: path.join(cache, 'go/1.27.4/x64'),
        release: linux.release,
        sha256: linux.sha256,
        file: 'go-1.27.4-linux-x64.tar.gz',
      },
    });
    const mac = { RUNNER_OS: 'macOS', RUNNER_ARCH: 'ARM64' };
    expect(find(mac).values.file).toBe('go-1.27.4-darwin-arm64.tar.gz');
    expect(find({ ...mac, ARCHITECTURE: 'x64' }).values.file).toBe('go-1.27.4-darwin-x64.tar.gz');
  });

  it('fails for a version or system without a digest', () => {
    const { find } = runner();
    const unknown: Record<string, string>[] = [
      { VERSION: '1.27.3' },
      { VERSION: '1.27' },
      { RUNNER_OS: 'Windows' },
    ];
    for (const env of unknown) {
      const result = find(env);
      expect(result.status, JSON.stringify(env)).not.toBe(0);
      expect(result.values).toEqual({});
    }
  });

  it.each([
    ['go', '1.27.4', 'go1.27.4'],
    ['node', '26.15.1', 'v26.15.1'],
  ] as const)('installs %s and then needs no fetch', (tool, version, reported) => {
    const { find, install, marker } = runner();
    const file = archive(tool, reported);
    expect(install(tool, version, file, sha256(file))).toMatchObject({ status: 0 });
    expect(existsSync(marker(tool, version))).toBe(true);
    expect(find({ TOOL: tool, VERSION: version })).toMatchObject({
      status: 0,
      values: { missing: 'false' },
    });
  });

  it('fails closed on a wrong digest, before anything is unpacked', () => {
    const { cache, find, install } = runner();
    const pinned = find({}).values.sha256!;
    const refused = install('go', '1.27.4', archive('go', 'go1.27.4'), pinned);
    expect(refused.status).toBe(1);
    expect(refused.stderr).toContain(`expected ${pinned}`);
    expect(existsSync(cache)).toBe(false);
    // Nothing in either action continues past a failed step.
    for (const source of [action, fetchAction])
      expect(source).not.toMatch(/continue-on-error|always\(\)|failure\(\)|cancelled\(\)/);
  });

  it('writes no marker for a broken archive or another version, and fetches again', () => {
    const { find, install, marker } = runner();
    const broken = path.join(root, 'broken.tar.gz');
    writeFileSync(broken, 'not an archive');
    for (const file of [broken, archive('go', 'go1.27.5')]) {
      expect(install('go', '1.27.4', file, sha256(file)).status).not.toBe(0);
      expect(existsSync(marker('go', '1.27.4'))).toBe(false);
      expect(find({}).values.missing).toBe('true');
    }
  });

  it('fetches within the shared bounds and without the Actions cache', () => {
    const fetch = step(action, 'Fetch the pinned release');
    expect(fetch).toContain('uses: ./.github/actions/fetch-pinned-archive');
    expect(fetch).toContain('sha256: ${{ steps.release.outputs.sha256 }}');
    expect(fetch).toContain("cache: 'false'");
    const order = ['Find the pinned release', 'Fetch the pinned release', 'Unpack it into'];
    const at = order.map((name) => action.indexOf(`- name: ${name}`));
    expect(at).toEqual([...at].sort((a, b) => a - b));
  });
});
