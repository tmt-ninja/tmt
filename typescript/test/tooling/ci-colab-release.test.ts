import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterAll, beforeAll, expect, it } from 'vite-plus/test';
import { writeExecutable } from '../support/executable-fixture.mjs';

let testHome: string;
beforeAll(() => {
  testHome = mkdtempSync(join(tmpdir(), 'ci-colab-'));
});
afterAll(() => rmSync(testHome, { recursive: true, force: true }));
const script = fileURLToPath(new URL('../../scripts/ci-colab-release.mjs', import.meta.url));
const ci = readFileSync(new URL('../../../.github/workflows/ci.yml', import.meta.url), 'utf8');
const worker = ci.split('\n  go-tests:\n')[1]!.split('\n  go-race:')[0]!;
const target = 'x86_64-unknown-linux-musl';
const root = `tmt-colab-${target}`;
const archive = root + '.tar.gz';
const tag = 'tmt-colab-v0.1.0-alpha.10';
const digest = 'a'.repeat(64);
const release = {
  tag_name: tag,
  draft: false,
  published_at: '2026-12-18T10:00:00Z',
  assets: [
    { name: archive, state: 'uploaded' },
    { name: 'dist-manifest.json', state: 'uploaded', digest: 'sha256:' + digest },
  ],
};
function run(mode: string, input: unknown, ...args: string[]) {
  const file = join(testHome, 'input.json');
  writeFileSync(file, JSON.stringify(input));
  return spawnSync(process.execPath, [script, mode, file, ...args], {
    encoding: 'utf8',
    timeout: 5000,
    env: {},
  });
}

it('resolves one numeric alpha across the matrix, excluding unpublished, held and other releases', () => {
  const newer = { ...release, tag_name: 'tmt-colab-v0.1.0-alpha.11' };
  const result = run('resolve', [
    { ...newer, draft: true },
    { ...newer, published_at: null },
    { ...newer, assets: [...release.assets, { name: 'publication-held.json' }] },
    { ...release, tag_name: 'tmt-ops-v1.0.0-alpha.99' },
    { ...release, tag_name: 'tmt-colab-v1.0.0' },
    { ...release, tag_name: 'tmt-colab-v0.1.0-alpha.9' },
    release,
  ]);
  expect(result.status, result.stderr).toBe(0);
  expect(result.stdout).toBe(`binary=tmt-colab\ntag=${tag}\nmanifest_sha256=${digest}\n`);
  expect(run('resolve', Array(100).fill({ ...release, draft: true }))).toMatchObject({
    status: 0,
    stdout: '',
  });
  expect(run('resolve', []).stderr).toContain('No published Pages alpha');
});

it('selects the new identity and never uses the predecessor to hide missing page assets', () => {
  const next = {
    ...release,
    tag_name: 'tmt-page-v0.1.0-alpha.11',
    assets: release.assets.map((asset) => ({
      ...asset,
      name: asset.name.replace('tmt-colab-', 'tmt-page-'),
    })),
  };
  expect(run('resolve', [release, next]).stdout).toBe(
    `binary=tmt-page\ntag=${next.tag_name}\nmanifest_sha256=${digest}\n`
  );
  expect(run('resolve', [release, { ...next, assets: release.assets }]).stderr).toContain(
    'Expected one uploaded tmt-page-'
  );
});

it('does not downgrade when either required asset or the manifest digest is missing', () => {
  for (const asset of release.assets) {
    const result = run('resolve', [
      { ...release, assets: [asset] },
      { ...release, tag_name: 'tmt-colab-v0.1.0-alpha.9' },
    ]);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('Expected one uploaded');
  }
  expect(
    run('resolve', [
      { ...release, assets: release.assets.map(({ name, state }) => ({ name, state })) },
    ]).stderr
  ).toContain('Missing dist-manifest.json SHA-256');
});

it('pins both assets by tag and digest only for nativecompat ordinary-rest shards', () => {
  expect(ci.match(/ci-colab-release\.mjs resolve/g)).toHaveLength(1);
  expect(ci.split('\n  code-quality:')[0]).toContain(
    "sh scripts/retry-command.sh 3 5 sh -c 'timeout 15s gh api"
  );
  const steps = worker.split('      - name: Test the shard')[0]!;
  expect(steps).toContain(
    "if: &released-colab matrix.flavour == 'nativecompat' && startsWith(matrix.shard, 'ordinary-rest-')"
  );
  expect(steps.match(/if: \*released-colab/g)).toHaveLength(3);
  expect(steps.match(/uses: \.\/\.github\/actions\/fetch-pinned-archive/g)).toHaveLength(2);
  expect(steps).toContain('sha256: ${{ needs.changes.outputs.colab_manifest_sha256 }}');
  expect(steps).toContain('sha256: ${{ steps.colab-checksum.outputs.sha256 }}');
  expect(steps).toContain('name: ${{ needs.changes.outputs.colab_tag }}-' + target);
  expect(steps).toContain('"$TAG" >> "$GITHUB_STEP_SUMMARY"');
  expect(steps).not.toMatch(/continue-on-error|retry-command/);
});

it.each(['tmt-colab', 'tmt-page'])(
  'binds the archive to the manifest version and checks cached bytes before exporting a binary for %s',
  (binary) => {
    const home = mkdtempSync(join(testHome, 'extract-'));
    const root = `${binary}-${target}`;
    const archive = root + '.tar.gz';
    const tag = `${binary}-v0.1.0-alpha.10`;
    const dir = join(home, 'released-colab');
    const file = join(dir, archive);
    mkdirSync(join(home, root));
    mkdirSync(dir);
    writeExecutable(join(home, root, binary), 'fixture');
    expect(spawnSync('tar', ['-czf', file, '-C', home, root], { timeout: 5000 }).status).toBe(0);
    const sha256 = createHash('sha256').update(readFileSync(file)).digest('hex');
    const manifest = {
      releases: [{ app_name: binary, app_version: '0.1.0-alpha.10', artifacts: [archive] }],
      artifacts: {
        [archive]: {
          kind: 'executable-zip',
          name: archive,
          target_triples: [target],
          checksums: { sha256 },
          assets: [binary, 'LICENSE', 'NATIVE-INSTALL.md', 'THIRD-PARTY-NOTICES.txt'].map(
            (path) => ({ path })
          ),
        },
      },
    };
    const pin = run('checksum', manifest, tag);
    expect(pin.status, pin.stderr).toBe(0);
    expect(pin.stdout, pin.stderr).toBe('sha256=' + sha256 + '\n');
    expect(run('checksum', manifest, tag + '1').stderr).toContain('Pages release version mismatch');
    expect(run('checksum', { ...manifest, artifacts: {} }, tag).stderr).toContain(
      'Manifest is missing'
    );
    const check = readFileSync(
      new URL('../../../.github/actions/fetch-pinned-archive/action.yml', import.meta.url),
      'utf8'
    )
      .split('    - name: Check the pinned digest')[1]!
      .split('      run: |\n')[1]!
      .split('\n    - name:')[0]!;
    const extract = worker
      .split('      - name: Provide the released Pages binary to the shard')[1]!
      .split('        run: |\n')[1]!
      .split('\n      - name:')[0]!;
    const env = join(home, 'env');
    const provision = () =>
      spawnSync('bash', ['-ec', check + '\n' + extract], {
        encoding: 'utf8',
        timeout: 5000,
        env: {
          PATH: process.env.PATH,
          BINARY: binary,
          RUNNER_TEMP: home,
          GITHUB_ENV: env,
          ARCHIVE: file,
          SHA256: pin.stdout.trim().slice('sha256='.length),
        },
      });
    const valid = provision();
    expect(valid.status, valid.stderr).toBe(0);
    expect(readFileSync(env, 'utf8')).toBe(`TMT_COLAB_RELEASED_BINARY=${dir}/${binary}\n`);
    expect(readFileSync(join(dir, binary), 'utf8')).toBe('fixture');
    writeFileSync(file, 'corrupt');
    writeFileSync(env, '');
    const corrupt = provision();
    expect(corrupt.status).toBe(1);
    expect(corrupt.stderr).toContain('expected ' + sha256);
    expect(readFileSync(env, 'utf8')).toBe('');
  }
);
