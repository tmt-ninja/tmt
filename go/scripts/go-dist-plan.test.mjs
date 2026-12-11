// go-dist-plan.py writes the plan `dist plan` wrote for the Go CLI (#6938). Each fixture in
// testdata/dist-plan is a manifest a release run produced from cargo-dist's plan; see its README.
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { readdirSync, readFileSync } from 'node:fs';
import { test } from 'node:test';

const script = new URL('go-dist-plan.py', import.meta.url).pathname;
const fixtures = new URL('testdata/dist-plan/', import.meta.url);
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

test('marks only a version with a prerelease part as a prerelease', () => {
  assert.equal(JSON.parse(run('v5.0.0')).announcement_is_prerelease, false);
  assert.equal(JSON.parse(run('v5.0.0-alpha.1')).announcement_is_prerelease, true);
});

test('refuses a tag or target the CLI does not release', () => {
  for (const args of [['5.0.0'], ['tmt-ops-v0.1.0'], ['v5.0'], ['v5.0.0', 'x86_64-pc-windows-msvc']])
    assert.throws(() => run(...args), undefined, args.join(' '));
});
