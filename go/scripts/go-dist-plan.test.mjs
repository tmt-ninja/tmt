// go-dist-plan.py writes the plan `dist plan` wrote for the Go CLI (#6938). Each fixture in
// testdata/dist-plan is a manifest a release run produced from cargo-dist's plan; see its README.
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { cpSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';

const script = new URL('go-dist-plan.py', import.meta.url).pathname;
const fixtures = new URL('testdata/dist-plan/', import.meta.url);
const repository = new URL('../../', import.meta.url);
const run = (...args) => execFileSync('python3', ['-I', script, ...args], { encoding: 'utf8', stdio: 'pipe' });

// What the release run added to cargo-dist's plan, and the run's host facts nothing reads.
function planOf(manifest) {
  const { systems, tmt_application_schema: schema, ...plan } = manifest;
  assert.ok(systems, 'a recorded manifest keeps cargo-dist systems');
  for (const artifact of Object.values(plan.artifacts)) delete artifact.checksums;
  return plan;
}

const recorded = readdirSync(fixtures).filter((name) => name.endsWith('.json'));

test('records whole-release and per-target manifests', () => {
  assert.ok(recorded.some((name) => /^v[^-]+-[^-]+\.\d+\.json$/.test(name)));
  assert.ok(recorded.filter((name) => name.includes('-apple-') || name.includes('-linux-')).length >= 3);
});

for (const name of recorded) {
  test(`writes the recorded plan of ${name}`, () => {
    const [, tag, target] = /^(v\d+\.\d+\.\d+(?:-[a-z]+\.\d+)?)(?:-(.+))?\.json$/.exec(name);
    const manifest = JSON.parse(readFileSync(new URL(name, fixtures), 'utf8'));
    const written = JSON.parse(target ? run(tag, target) : run(tag));
    assert.deepEqual(written, planOf(manifest));
    // Key order too, so the published manifest keeps cargo-dist's layout.
    assert.equal(JSON.stringify(written), JSON.stringify(planOf(manifest)));
  });
}

// While cargo-dist still plans the other products, dist-workspace.toml declares the targets and
// included files; the writer's copies must equal it (delete with that file).
test('keeps the targets and included files of dist-workspace.toml', () => {
  const toml = readFileSync(new URL('dist-workspace.toml', repository), 'utf8');
  const list = (key) => {
    const match = new RegExp(`^${key} = \\[([^\\]]*)\\]$`, 'm').exec(toml);
    assert.ok(match, `dist-workspace.toml declares ${key}`);
    return [...match[1].matchAll(/"([^"]+)"/g)].map((entry) => entry[1]);
  };
  const constants = JSON.parse(
    execFileSync(
      'python3',
      [
        '-I',
        '-c',
        [
          'import importlib.util, json, sys',
          'spec = importlib.util.spec_from_file_location("plan", sys.argv[1])',
          'plan = importlib.util.module_from_spec(spec)',
          'spec.loader.exec_module(plan)',
          'print(json.dumps({"targets": plan.TARGETS, "includes": plan.INCLUDES}))',
        ].join('\n'),
        script,
      ],
      { encoding: 'utf8', stdio: 'pipe' }
    )
  );
  assert.equal(new Set(constants.targets).size, constants.targets.length);
  assert.deepEqual([...constants.targets].sort(), [...list('targets')].sort());
  // The archive keeps each included file under its base name, in the declared order.
  assert.deepEqual(
    constants.includes,
    list('include').map((path) => path.split('/').at(-1))
  );
});

test('marks only a version with a prerelease part as a prerelease', () => {
  assert.equal(JSON.parse(run('v5.0.0')).announcement_is_prerelease, false);
  assert.equal(JSON.parse(run('v5.0.0-alpha.1')).announcement_is_prerelease, true);
});

test('refuses a tag or target the CLI does not release', () => {
  for (const args of [['5.0.0'], ['tmt-ops-v0.1.0'], ['v5.0'], ['v5.0.0', 'x86_64-pc-windows-msvc']])
    assert.throws(() => run(...args), undefined, args.join(' '));
});

for (const product of ['ops', 'digest', 'page']) {
  test('plans the independent ' + product + ' binary, declaration and skill tree for every target', () => {
    const app = 'tmt-' + product;
    const flag = '--' + product;
    const plan = JSON.parse(run(flag, app + '-v0.1.0-alpha.123'));
    assert.equal(plan.releases[0].app_name, app);
    assert.equal(plan.releases[0].app_version, '0.1.0-alpha.123');
    const archives = Object.values(plan.artifacts).filter((a) => a.kind === 'executable-zip');
    assert.equal(archives.length, 3);
    for (const archive of archives) {
      assert.equal(archive.name, `${app}-${archive.target_triples[0]}.tar.gz`);
      assert.deepEqual(archive.assets.map((a) => a.path), [
        'LICENSE', 'NATIVE-INSTALL.md', 'THIRD-PARTY-NOTICES.txt', app, 'TMT-USES.json', 'skills',
      ]);
    }
    for (const tag of ['v5.0.0', 'tmt-remote-v0.1.0', app + '-v0.1'])
      assert.throws(() => run(flag, tag));
  });
}

test('assembles a Pages archive against the checked-out skills inventory', (t) => {
  const out = mkdtempSync(join(tmpdir(), 'tmt-page-manifest-'));
  t.after(() => rmSync(out, { recursive: true, force: true }));
  const target = 'aarch64-apple-darwin';
  const plan = JSON.parse(run('--page', 'tmt-page-v0.1.0-alpha.123', target));
  const root = `tmt-page-${target}`;
  const name = `${root}.tar.gz`;
  const stage = join(out, root);
  mkdirSync(stage);
  writeFileSync(join(out, 'plan.json'), JSON.stringify(plan));
  // Only the skill inventory comes from the cut. Other assets are placeholders.
  for (const { path } of plan.artifacts[name].assets) {
    if (path !== 'skills') writeFileSync(join(stage, path), path);
  }
  const skills = join(stage, 'skills');
  cpSync(new URL('extensions/tmt-colab/skills', repository), skills, { recursive: true });
  const assemble = () => {
    execFileSync('tar', ['-czf', name, root], {
      cwd: out, env: { PATH: process.env.PATH, COPYFILE_DISABLE: '1' }, timeout: 10000,
    });
    const digest = createHash('sha256').update(readFileSync(join(out, name))).digest('hex');
    writeFileSync(join(out, `${name}.sha256`), `${digest} *${name}\n\n`);
    execFileSync('python3', ['-I', 'go/scripts/go-dist-manifest.py', join(out, 'plan.json'), out], {
      cwd: repository, stdio: 'pipe', timeout: 10000,
    });
    return digest;
  };
  const digest = assemble();
  const manifest = JSON.parse(readFileSync(join(out, 'dist-manifest.json'), 'utf8'));
  assert.equal(manifest.releases[0].app_name, 'tmt-page');
  assert.deepEqual(manifest.artifacts[name].checksums, { sha256: digest });
  assert.equal(readFileSync(join(out, 'sha256.sum'), 'utf8'), `${digest} *${name}\n\n`);
  rmSync(join(skills, 'tmt-design-system', 'SKILL.md'));
  assert.throws(assemble, /are not the planned assets/);
});

test('Remote ships its executable and declaration for each target', () => {
  const plan = JSON.parse(run('--remote', 'tmt-remote-v0.1.0-alpha.123'));
  assert.equal(plan.releases[0].app_name, 'tmt-remote');
  assert.equal(plan.releases[0].env.install_dir_env_var, 'TMT_REMOTE_INSTALL_DIR');
  const archives = Object.values(plan.artifacts).filter((a) => a.kind === 'executable-zip');
  assert.equal(archives.length, 3);
  for (const archive of archives) {
    assert.equal(archive.name, `tmt-remote-${archive.target_triples[0]}.tar.gz`);
    assert.deepEqual(archive.assets.map((a) => a.path), [
      'LICENSE', 'NATIVE-INSTALL.md', 'THIRD-PARTY-NOTICES.txt', 'tmt-remote', 'TMT-USES.json',
    ]);
  }
  for (const tag of ['v5.0.0', 'tmt-ops-v0.1.0', 'tmt-remote-v0.1'])
    assert.throws(() => run('--remote', tag));
});

test('plans only the standalone Herdr executable and release documents on every target', () => {
  const tag = 'tmt-driver-herdr-v0.1.0-alpha.7';
  const plan = JSON.parse(run('--driver-herdr', tag));
  assert.equal(plan.releases.length, 1);
  assert.equal(plan.releases[0].app_name, 'tmt-driver-herdr');
  assert.equal(plan.releases[0].app_version, '0.1.0-alpha.7');
  const archives = Object.values(plan.artifacts).filter((a) => a.kind === 'executable-zip');
  assert.equal(archives.length, 3);
  for (const archive of archives) {
    const [target] = archive.target_triples;
    assert.equal(archive.name, `tmt-driver-herdr-${target}.tar.gz`);
    assert.deepEqual(archive.assets.map((a) => a.path), [
      'LICENSE', 'NATIVE-INSTALL.md', 'THIRD-PARTY-NOTICES.txt', 'tmt-driver-herdr',
    ]);
    assert.deepEqual(JSON.parse(run('--driver-herdr', tag, target)).artifacts[archive.name], archive);
  }
  for (const other of ['v5.0.0', 'tmt-ops-v0.1.0', 'tmt-driver-herdr-v0.1'])
    assert.throws(() => run('--driver-herdr', other));
});
