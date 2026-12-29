import {
  copyFileSync,
  cpSync,
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  symlinkSync,
  writeFileSync,
} from 'node:fs';
import { writeExecutable } from '../support/executable-fixture.mjs';
import { execFileSync, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { ACCEPTANCE_SHARDS, acceptanceShardFiles } from '../../scripts/colab-acceptance-shards.mjs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterAll, beforeAll, describe, expect, it } from 'vite-plus/test';
import { componentMap } from '../../scripts/ci-scope.mjs';
import { publishDraft } from '../../scripts/release-publish.mjs';
import { planReleaseBuilds } from '../../scripts/plan-release-builds.mjs';
import type { DraftRelease } from '../../scripts/release-draft-assets.mjs';
import { MAIN_FULL_JOB } from '../../scripts/main-verification.mjs';
import {
  checkColabRun,
  COLAB_CUT_JOBS,
  REQUIRED_CONTEXTS,
} from '../../scripts/publication-gates.mjs';

import { writeReleaseWorkspace } from '../support/release-workspace-fixture.js';

const script = fileURLToPath(new URL('../../scripts/publication-gates.mjs', import.meta.url));
const repositoryRoot = fileURLToPath(new URL('../../../', import.meta.url));
const MIGRATIONS = 'go/internal/adapters/storage/migration_names.go';
const PRICING_SOURCE = 'extensions/tmt-digest/pricing/pricing-v2.json';

let root: string;
let predecessorScript: string;
let decisionScript: string;
const publishedRepositories = new Map<string, { root: string; previous: string }>();
beforeAll(() => {
  root = mkdtempSync(path.join(os.tmpdir(), 'publication-gates-'));
  // The executable is immutable; each scenario still owns its state and call log.
  writeExecutable(path.join(root, 'gh'), FAKE_GH, 0o755);
  writeExecutable(path.join(root, 'go'), FIXTURE_GO);
  // Decide has no workspace install. Exercise its commands from an isolated script tree.
  const decision = path.join(root, 'decision/typescript/scripts');
  cpSync(path.join(repositoryRoot, 'typescript/scripts'), decision, { recursive: true });
  decisionScript = realpathSync(path.join(decision, 'publication-gates.mjs'));
  // Real gate code; only private registry data is synthetic, as in release-predecessor.test.ts.
  const tooling = path.join(root, 'synthetic/typescript');
  cpSync(path.join(repositoryRoot, 'typescript/scripts'), path.join(tooling, 'scripts'), {
    recursive: true,
  });
  symlinkSync(
    path.join(repositoryRoot, 'typescript/node_modules'),
    path.join(tooling, 'node_modules'),
    'dir'
  );
  const policy = path.join(tooling, 'scripts/native-release-policy.mjs');
  const source = readFileSync(policy, 'utf8');
  expect(source.split('const PRODUCTS = {')).toHaveLength(2);
  writeFileSync(
    policy,
    source.replace(
      'const PRODUCTS = {',
      `const PRODUCTS = {
    'fixture-old': { tagPrefix: 'tmt-fixture-old-v', prerelease: true, latest: false, retired: true },
    'fixture-new': { tagPrefix: 'tmt-fixture-new-v', prerelease: true, latest: false },`
    )
  );
  // Node canonicalizes import.meta.url; its CLI guard needs the same path through macOS /var.
  predecessorScript = realpathSync(path.join(tooling, 'scripts/publication-gates.mjs'));
});
afterAll(() => rmSync(root, { recursive: true, force: true }));

// The fixture commands are import-free on every target. Report only requested packages
// from the exported cut, without priming a cold Go build cache on the first early gate.
const FIXTURE_GO = `#!/bin/sh
set -eu
list='list -deps -tags nativecompat -json=Dir,Standard,Module,EmbedFiles'
case "$*" in
  "$list ./cmd/tmt ./cmd/tmt-driver-herdr") set -- tmt tmt-driver-herdr ;;
  "$list ./cmd/tmt-digest") set -- tmt-digest ;;
  *) echo "unexpected go invocation: $*" >&2; exit 1 ;;
esac
for command do
  test -f "cmd/$command/main.go"
  printf '{"Dir":"%s/cmd/%s","Module":{"Path":"github.com/tmt-ninja/tmt/go"}}\\n' "$(pwd -P)" "$command"
done
`;

/** A fake `gh` that answers from a state file, records every call and keeps every upload. */
const FAKE_GH = `#!/usr/bin/env node
const fs = require('node:fs');
const path = require('node:path');
const state = JSON.parse(fs.readFileSync(process.env.FAKE_GH_STATE, 'utf8'));
const args = process.argv.slice(2);
fs.appendFileSync(state.calls, JSON.stringify(args) + '\\n');
const joined = args.join(' ');
const out = (value) => process.stdout.write(typeof value === 'string' ? value : JSON.stringify(value));
const method = args.includes('--method') ? args[args.indexOf('--method') + 1] : 'GET';
if (method === 'POST') {
  const url = new URL(args.find((arg) => arg.startsWith('https://uploads')));
  const name = url.searchParams.get('name');
  const input = args[args.indexOf('--input') + 1];
  fs.copyFileSync(input, path.join(state.uploads, name));
  const release = state.releases.find((row) => row.id === Number(url.pathname.split('/releases/')[1].split('/')[0]));
  release.assets.push({ id: 151, name });
  state.assetTexts[151] = fs.readFileSync(input, 'utf8');
  fs.writeFileSync(process.env.FAKE_GH_STATE, JSON.stringify(state));
  out('{}');
} else if (method === 'DELETE') {
  const id = Number(args.find((arg) => arg.includes('/assets/')).split('/assets/')[1]);
  for (const release of state.releases) release.assets = release.assets.filter((asset) => asset.id !== id);
  fs.writeFileSync(process.env.FAKE_GH_STATE, JSON.stringify(state));
  out('{}');
} else if (joined.includes('releases/assets/')) {
  if (!args.includes('--allow-escape-sequences')) {
    process.stderr.write('the response contains terminal escape sequences');
    process.exit(1);
  }
  out(state.assetTexts[joined.split('releases/assets/')[1]] ?? '');
} else if (joined.includes('/check-runs')) {
  out([{ check_runs: state.checkRuns }]);
} else if (joined.includes('/contents/')) {
  const url = new URL('https://api.github.com/' + args[1]);
  const file = url.pathname.split('/contents/')[1];
  const read = require('node:child_process').spawnSync('git', ['show', url.searchParams.get('ref') + ':' + file]);
  if (read.status !== 0) { process.stderr.write('missing source file'); process.exit(1); }
  out({ type: 'file', path: file, encoding: 'base64', size: read.stdout.length, content: read.stdout.toString('base64') });
} else if (joined.includes('/pulls')) {
  out(state.pulls);
} else if (args[1].includes('/commits/')) {
  const ref = decodeURIComponent(args[1].split('/commits/')[1]);
  const read = require('node:child_process').spawnSync('git', ['rev-parse', ref + '^{commit}'], { encoding: 'utf8' });
  if (read.status !== 0) process.exit(1);
  out({ sha: read.stdout.trim() });
} else if (args[1].includes('/compare/')) {
  const [base, head] = args[1].split('/compare/')[1].split('...');
  const read = require('node:child_process').spawnSync('git', ['merge-base', base, head], { encoding: 'utf8' });
  if (read.status !== 0) process.exit(1);
  const ancestor = read.stdout.trim();
  out({ status: base === head ? 'identical' : ancestor === base ? 'ahead' : ancestor === head ? 'behind' : 'diverged',
    base_commit: { sha: base }, merge_base_commit: { sha: ancestor } });
} else if (args[1].includes('/actions/runs/8000/')) {
  out({ total_count: state.mainJobs.length, jobs: state.mainJobs });
} else if (joined.includes('/actions/workflows/ci.yml/runs?')) {
  // Answer every stored row: the gate, not the query, decides which run counts.
  out({ workflow_runs: state.mainRuns });
} else if (/\\/actions\\/runs\\/\\d+\\/attempts\\/\\d+\\/jobs\\?/.test(args[1])) {
  out({ total_count: state.colabJobs.length, jobs: state.colabJobs });
} else if (args[1].endsWith('/actions/runs/9000/artifacts?per_page=100')) {
  out({ total_count: 1, artifacts: [state.acceptance.artifact] });
} else if (args[1].endsWith('/actions/artifacts/77/zip')) {
  process.stdout.write(Buffer.from(state.acceptance.zip, 'base64'));
} else if (joined.includes('/actions/workflows/page-browser.yml/runs?')) {
  const query = new URL('https://api.github.com/' + args[1]).searchParams;
  out({ workflow_runs: state.colabRuns.filter((run) => run.head_branch === query.get('branch') && !query.has('head_sha') && run.event === query.get('event')) });
} else if (args[1] === 'graphql') {
  const row = state.releases.find((r) => args.includes('tag=' + r.tag_name));
  out({data:{repository:{release:row ? {databaseId:row.id,tagName:row.tag_name} : null}}});
} else if (args[1]?.startsWith('repos/wkh237/tmt/releases/')) {
  out(state.releases.find((r) => args[1] === 'repos/wkh237/tmt/releases/' + r.id));
} else if (args[1].includes('/releases?')) {
  const size = Number(new URL(args[1], 'https://fixture.test').searchParams.get('per_page'));
  const link = size === 1 ? 'Link: <https://fixture.test/releases?per_page=1&page=' + state.releases.length + '>; rel="last"\\r\\n' : '';
  out('HTTP/2.0 200 OK\\r\\n' + link + '\\r\\n' + JSON.stringify(state.releases.slice(0, size)) + '\\n');
} else {
  process.stderr.write('unexpected gh call: ' + joined);
  process.exit(9);
}
`;

const list = (count: number) =>
  `package storage\nvar migrationNames = [...]string{\n${Array.from({ length: count }, (_, index) => `  "m${index}",`).join('\n')}\n}\n`;

const isWrite = (call: string[]) =>
  call.includes('--method') && call[call.indexOf('--method') + 1] !== 'GET';

const green = REQUIRED_CONTEXTS.map((name) => ({
  name,
  status: 'completed',
  conclusion: 'success',
  completed_at: '2026-09-30T01:00:00Z',
  check_suite: { id: 100 },
  app: { slug: 'github-actions' },
}));

interface Scenario {
  rustBaseline?: boolean;
  digestPricing?: 'valid' | 'missing' | 'oversized';
  predecessor?: boolean;
  migrations?: number;
  failedCut?: 'breaking' | 'migration';
  subject?: string;
  body?: string;
  checkRuns?: typeof green;
  immutable?: boolean;
  hold?: { gate: string; reason: string; tag?: string; sha?: string } | null;
  draftCommit?: 'candidate' | 'branch';
  published?: boolean;
  draftTag?: string;
  page?: { status?: string; conclusion?: string | null; attempt?: number }[];
  /** Changes to the candidate's green full main run; null means that there is no run. */
  main?: Record<string, unknown> | null;
  mainJob?: string;
  /** The one cut job that did not succeed in those runs. */
  colabSkippedJob?: string;
  topicCommand?: 'run-tmt' | 'world.tmt' | 'startAgent' | 'unknown';
  acceptance?:
    | 'valid'
    | 'digest'
    | 'head'
    | 'timeout'
    | 'setup'
    | 'multiple'
    | 'interrupted'
    | keyof typeof incidents;
}

// Public job excerpts from #9607. Both export jobs have the same message.
// Hosted routes had a stack in the log but no errorLocation in the public result.
const incidents = {
  // #9749, job 161438783154. Preserve the call sites, never the command output.
  'topic-link': 'Error: block get failed',
  export:
    "Error: expect(locator).toContainText(expected) failed\nTimeout: 5000ms\nError: element(s) not found\n- Expect \"toContainText\" getByRole('region', { name: 'Export page' }).getByRole('status') with timeout 5000ms", // 160880395128, 160896812670
  chat: 'Error: expect(locator).toHaveText(expected) failed\nExpected: "A different unsent draft."\nReceived: "@board-agentRemove mention: @board-agent · This machine · Online A different unsent draft."\nTimeout:  5000ms', // 159992512118
  'whiteboard-store':
    'Error: expect(locator).toBeEnabled() failed\nExpected: enabled\nTimeout: 30000ms\nError: element(s) not found', // 160699770471
  'hosted-routes':
    'Error: locator.evaluate: Error: Populated List, Work and To-dos must scroll without fixture padding', // 160523918559
};

// Generate the same public artifact as the acceptance worker, from a private
// synthetic report. The release process sees only its fake REST responses.
function acceptanceFailure(
  directory: string,
  cut: string,
  fault: NonNullable<Scenario['acceptance']>,
  topicCommand?: Scenario['topicCommand']
) {
  const incident = Object.hasOwn(incidents, fault);
  const failed = incident ? `acceptance/${fault}.spec.ts` : 'acceptance/page-list-return.spec.ts';
  const shard = incident
    ? 1
    : Array.from({ length: ACCEPTANCE_SHARDS }, (_, index) => index + 1).find((n) =>
        acceptanceShardFiles(n, ACCEPTANCE_SHARDS).includes(failed)
      )!;
  const files = incident ? [failed] : acceptanceShardFiles(shard, ACCEPTANCE_SHARDS);
  const app = path.join(realpathSync(directory), 'extensions/tmt-page/typescript/app');
  mkdirSync(path.join(app, 'acceptance'), { recursive: true });
  // Replay a historical file even if it does not exist at this checkout.
  const scripts = path.join(incident ? directory : repositoryRoot, 'typescript/scripts');
  if (incident) {
    mkdirSync(scripts, { recursive: true });
    for (const name of ['colab-acceptance-report.mjs', 'colab-acceptance-shards.mjs'])
      copyFileSync(path.join(repositoryRoot, 'typescript/scripts', name), path.join(scripts, name));
    writeFileSync(
      path.join(app, 'acceptance/shard-weights.json'),
      JSON.stringify({ defaultSeconds: 1, files: {} })
    );
  }
  const located = !topicCommand && fault !== 'setup' && fault !== 'hosted-routes';
  const specs = files.map((file, index) => {
    const location = path.join(app, file);
    writeFileSync(location, '// fixture');
    const fails = file === failed;
    const message = incident
      ? incidents[fault as keyof typeof incidents]
      : fault === 'timeout'
        ? 'expect(value) timed out'
        : fault === 'setup'
          ? 'Failed to launch browser'
          : 'expect(value).toBe(42)\nTimeout 5000ms exceeded';
    const error = { message: message + ' PRIVATE_CASE_TEXT' };
    let errorLocation = located ? { file: location, line: 7, column: 3 } : undefined;
    if (fault === 'setup') errorLocation = { file: path.join(app, 'setup.ts'), line: 7, column: 3 };
    if (fault === 'topic-link') {
      const harness = path.join(app, 'acceptance/harness');
      mkdirSync(harness);
      copyFileSync(
        path.join(
          repositoryRoot,
          'extensions/tmt-page/typescript/app/acceptance/harness/with-world.ts'
        ),
        path.join(harness, 'with-world.ts')
      );
      // #9749 at f5a20a9e. Vary the command but keep identical error output.
      const method =
        topicCommand === 'world.tmt'
          ? 'tmt'
          : topicCommand === 'startAgent'
            ? 'startAgent'
            : undefined;
      const binary =
        topicCommand === 'run-tmt'
          ? 'world.binaries.tmt'
          : topicCommand === 'unknown'
            ? 'program'
            : 'world.binaries.colab';
      const call = method ? `world.${method}(args)` : `run(world, ${binary}, [...args, '--json'])`;
      writeFileSync(location, '\n'.repeat(50) + `      JSON.parse(${call});`);
      errorLocation = method
        ? { file: path.join(harness, 'world.ts'), line: method === 'tmt' ? 387 : 461, column: 11 }
        : { file: path.join(harness, 'ask.ts'), line: 40, column: 11 };
      writeFileSync(errorLocation.file, '// helper');
      // Keep the recorded scenario frame aligned if unrelated source lines move.
      const scenarioLine =
        readFileSync(path.join(harness, 'with-world.ts'), 'utf8')
          .split('\n')
          .findIndex((line) => line.includes('await scenario(world)')) + 1;
      expect(scenarioLine).toBeGreaterThan(0);
      const stack = [
        error.message,
        `    at ${method ? `AcceptanceWorld.${method}` : 'run'} (${errorLocation.file}:${errorLocation.line}:11)`,
        `    at cli (${location}:51:18)`,
        `    at saved (${location}:74:35)`,
        `    at ${location}:87:21`,
        `    at linked (${location}:86:7)`,
        `    at ${location}:103:18`,
        `    at runWorld (${harness}/with-world.ts:${scenarioLine}:14)`,
        `    at withWorld (${harness}/with-world.ts:22:12)`,
        `    at ${location}:44:3`,
      ].join('\n');
      Object.assign(error, { stack, cause: { message: 'PRIVATE_CASE_TEXT' } });
    }
    return {
      file,
      id: String(index),
      title: 'position ' + index,
      tests: [
        {
          projectName: 'acceptance',
          expectedStatus: 'passed',
          status: fails ? 'unexpected' : 'expected',
          results: [
            {
              retry: 0,
              status: !fails
                ? 'passed'
                : fault === 'timeout'
                  ? 'timedOut'
                  : fault === 'interrupted'
                    ? 'interrupted'
                    : 'failed',
              duration: 1,
              errors: !fails ? [] : fault === 'multiple' ? [error, error] : [error],
              ...(fails ? { error, errorLocation } : {}),
            },
          ],
        },
      ],
    };
  });
  const input = path.join(directory, 'results.json');
  writeFileSync(
    input,
    JSON.stringify({
      errors: [],
      suites: [{ specs }],
      stats: { unexpected: 1, expected: files.length - 1, skipped: 0, flaky: 0 },
    })
  );
  const privateDir = path.join(directory, 'colab-acceptance-private');
  mkdirSync(privateDir);
  writeFileSync(
    path.join(privateDir, 'execution.json'),
    JSON.stringify({ state: 'completed', exitCode: 1 })
  );
  const result = spawnSync(process.execPath, [path.join(scripts, 'colab-acceptance-report.mjs')], {
    cwd: directory,
    encoding: 'utf8',
    env: {
      RUNNER_TEMP: directory,
      PLAYWRIGHT_JSON_OUTPUT_FILE: input,
      RELEASE_CUT: cut,
      GITHUB_RUN_ID: '9000',
      GITHUB_RUN_ATTEMPT: '1',
      ACCEPTANCE_SHARD: String(shard),
    },
  });
  expect(result.status, result.stderr).toBe(1);
  const outcomes = readFileSync(
    path.join(directory, 'colab-acceptance-results/outcomes.json'),
    'utf8'
  );
  expect(outcomes + result.stdout).not.toContain('PRIVATE_CASE_TEXT');
  const report = JSON.parse(outcomes);
  const location = report.tests.find((test: { file: string }) => test.file === failed).results[0]
    .failure;
  if (fault === 'topic-link' && located)
    expect(location).toEqual({ file: failed, line: 51, column: 18 });
  else if (located) expect(location).toMatchObject({ file: failed, line: 7, column: 3 });
  else expect(location).toBeUndefined();
  if (fault === 'valid') expect(location.timeoutMs).toBe(5000);
  expect(Boolean(report.binding)).toBe(
    located && !['timeout', 'multiple', 'interrupted'].includes(fault)
  );
  const zip = execFileSync(
    'python3',
    [
      '-I',
      '-c',
      `import io, sys, zipfile
buffer = io.BytesIO()
with zipfile.ZipFile(buffer, 'w', zipfile.ZIP_DEFLATED) as archive:
    archive.writestr('tested-head.txt', 'pr-head: \\ntested-merge: ' + sys.argv[1] + '\\n')
    archive.writestr('outcomes.json', sys.stdin.buffer.read())
sys.stdout.buffer.write(buffer.getvalue())`,
      fault === 'head' ? 'd'.repeat(40) : cut,
    ],
    { input: outcomes, timeout: 5000 }
  );
  return {
    shard,
    zip: zip.toString('base64'),
    artifact: {
      id: 77,
      name: 'colab-acceptance-results-' + shard,
      expired: false,
      size_in_bytes: zip.length,
      digest:
        'sha256:' +
        (fault === 'digest' ? '0'.repeat(64) : createHash('sha256').update(zip).digest('hex')),
      workflow_run: { id: 9000, head_sha: 'b'.repeat(40), head_branch: 'main' },
    },
  };
}

function scenario(options: Scenario = {}) {
  const directory = mkdtempSync(path.join(root, 'case-'));
  const repo = path.join(directory, 'repo');
  mkdirSync(repo);
  const git = (...args: string[]) => {
    const result = spawnSync('git', args, { cwd: repo, encoding: 'utf8' });
    expect(result.status, `git ${args.join(' ')}: ${result.stderr}`).toBe(0);
    return result.stdout.trim();
  };
  const previousTag = options.predecessor ? 'tmt-fixture-old-v0.1.0-alpha.8' : 'v5.0.0-alpha.8';
  const candidateTag =
    options.draftTag ?? (options.predecessor ? 'tmt-fixture-new-v0.1.0-alpha.9' : 'v5.0.0-alpha.9');
  const key = `${options.rustBaseline ?? false}:${options.predecessor ?? false}:${options.digestPricing ?? 'none'}`;
  let published = publishedRepositories.get(key);
  if (published) {
    // Only the immutable published baseline is reused; all later history is private.
    cpSync(published.root, repo, { recursive: true });
  } else {
    git('init', '-q', '-b', 'main');
    git('config', 'user.email', 'test@example.test');
    git('config', 'user.name', 'Test');
    mkdirSync(path.join(repo, '.github'));
    mkdirSync(path.join(repo, path.dirname(MIGRATIONS)), { recursive: true });
    copyFileSync(
      path.join(repositoryRoot, '.github/components.json'),
      path.join(repo, '.github/components.json')
    );
    if (options.predecessor)
      writeFileSync(
        path.join(repo, '.github/components.json'),
        JSON.stringify({
          components: {
            'fixture-new': {
              owns: ['rust/lib.rs'],
              package: 'tmt-fixture-new',
              predecessor: 'fixture-old',
              migrations: [MIGRATIONS],
            },
          },
        })
      );
    writeReleaseWorkspace(repo, [
      'remote',
      'page',
      'driver-herdr',
      ...(options.predecessor ? ['fixture-new'] : []),
    ]);
    // Exact-ref metadata must use the checkout's installed toolchain, not the host default.
    copyFileSync(
      path.join(repositoryRoot, 'typescript/test/fixtures/cargo/rust-toolchain.toml'),
      path.join(repo, 'rust/rust-toolchain.toml')
    );
    // Exact-ref release attribution runs go list for the cut's Go commands.
    for (const command of componentMap().components.flatMap(
      (component) => component.go?.commands ?? []
    )) {
      const dir = path.join(repo, 'go', command);
      mkdirSync(dir, { recursive: true });
      writeFileSync(path.join(dir, 'main.go'), 'package main\n\nfunc main() {}\n');
    }
    writeFileSync(path.join(repo, 'go/go.mod'), 'module github.com/tmt-ninja/tmt/go\n\ngo 1.22\n');
    if (options.rustBaseline) {
      const old = 'rust/crates/tmt-adapters/src/storage/migrations.rs';
      mkdirSync(path.dirname(path.join(repo, old)), { recursive: true });
      writeFileSync(
        path.join(repo, old),
        'const MIGRATIONS: &[Migration] = &[migration!("a"), migration!("b")];'
      );
      const mapFile = path.join(repo, '.github/components.json');
      writeFileSync(mapFile, readFileSync(mapFile, 'utf8').replace(MIGRATIONS, old));
    } else writeFileSync(path.join(repo, MIGRATIONS), list(2));
    writeFileSync(path.join(repo, 'rust/lib.rs'), 'fn a() {}\n');
    if (options.digestPricing && options.digestPricing !== 'missing') {
      mkdirSync(path.join(repo, path.dirname(PRICING_SOURCE)), { recursive: true });
      writeFileSync(
        path.join(repo, PRICING_SOURCE),
        options.digestPricing === 'oversized'
          ? 'x'.repeat(65537)
          : readFileSync(path.join(repositoryRoot, PRICING_SOURCE))
      );
    }
    git('add', '-A');
    git('commit', '-q', '-m', 'feat: the published release');
    git('tag', previousTag);
    const previous = git('rev-parse', 'HEAD');
    const template = mkdtempSync(path.join(root, 'published-'));
    cpSync(repo, template, { recursive: true });
    published = { root: template, previous };
    publishedRepositories.set(key, published);
  }
  const { previous } = published;
  if (options.rustBaseline) {
    copyFileSync(
      path.join(repositoryRoot, '.github/components.json'),
      path.join(repo, '.github/components.json')
    );
    mkdirSync(path.join(repo, path.dirname(MIGRATIONS)), { recursive: true });
    writeFileSync(path.join(repo, MIGRATIONS), list(2));
    git('add', MIGRATIONS);
  }
  let digestScript: string | undefined;
  if (options.digestPricing) {
    const mapFile = path.join(repo, '.github/components.json');
    const map = JSON.parse(readFileSync(mapFile, 'utf8'));
    map.components.digest.requiresCliSha = previous;
    writeFileSync(mapFile, JSON.stringify(map));
    // Isolated Git history uses its published baseline for both registration floors.
    // Real declaration, source reader and dry CLI remain in the exercised flow.
    const tooling = path.join(directory, 'tooling/typescript');
    cpSync(path.join(repositoryRoot, 'typescript/scripts'), path.join(tooling, 'scripts'), {
      recursive: true,
    });
    symlinkSync(
      path.join(repositoryRoot, 'typescript/node_modules'),
      path.join(tooling, 'node_modules'),
      'dir'
    );
    const declaration = path.join(tooling, 'scripts/release-declaration.mjs');
    writeFileSync(
      declaration,
      readFileSync(declaration, 'utf8').replace(
        "export const DECLARATION_SUPPORT = 'cb5ca3d09c584dc78d333b548208a2ca90498cb0';",
        `export const DECLARATION_SUPPORT = '${previous}';`
      )
    );
    digestScript = realpathSync(path.join(tooling, 'scripts/publication-gates.mjs'));
  }
  writeFileSync(path.join(repo, 'rust/lib.rs'), 'fn a() { 1; }\n');
  if (options.failedCut === 'migration') writeFileSync(path.join(repo, MIGRATIONS), list(3));
  git(
    'commit',
    '-q',
    '-am',
    options.failedCut === 'breaking' ? 'feat!: remove the old API' : 'fix: a bug',
    '-m',
    'Co-authored-by: Codex <codex@openai.com>'
  );
  const failed = git('rev-parse', 'HEAD');
  writeFileSync(
    path.join(repo, MIGRATIONS),
    list(options.migrations ?? (options.failedCut === 'migration' ? 3 : 2))
  );
  writeFileSync(path.join(repo, 'rust/lib.rs'), 'fn a() { 2; }\n');
  git(
    'commit',
    '-q',
    '-am',
    options.subject ?? 'fix: the candidate',
    ...(options.body ? ['-m', options.body] : [])
  );
  const candidate = git('rev-parse', 'HEAD');
  const acceptance =
    options.acceptance &&
    acceptanceFailure(directory, candidate, options.acceptance, options.topicCommand);

  const assets = (names: string[]) => names.map((name, index) => ({ id: 100 + index, name }));
  const state = {
    calls: path.join(directory, 'calls'),
    uploads: path.join(directory, 'uploads'),
    pulls: [
      {
        number: 7,
        merged_at: '2026-09-30T00:30:00Z',
        merge_commit_sha: candidate,
        head: { sha: 'f'.repeat(40) },
      },
    ],
    checkRuns: options.checkRuns ?? green,
    acceptance,
    colabJobs: COLAB_CUT_JOBS.map((name, index) =>
      acceptance && index === 3 + acceptance.shard
        ? {
            name,
            conclusion: 'failure',
            status: 'completed',
            run_id: 9000,
            run_attempt: 1,
            head_sha: 'b'.repeat(40),
            steps: [
              { name: 'Verify checked out release cut', conclusion: 'success' },
              {
                name: 'Run this shard of the real-binary suite with one worker',
                conclusion: 'failure',
              },
              {
                name: 'Retain only test outcomes without credentials or trace payloads',
                conclusion: 'failure',
              },
              { name: 'Upload public acceptance evidence', conclusion: 'success' },
            ],
          }
        : {
            name,
            conclusion: name === options.colabSkippedJob ? 'skipped' : 'success',
          }
    ),
    mainJobs: [{ name: MAIN_FULL_JOB, conclusion: options.mainJob ?? 'success' }],
    mainRuns:
      options.main === null
        ? []
        : [
            {
              id: 8000,
              head_sha: candidate,
              head_branch: 'main',
              event: 'push',
              path: '.github/workflows/ci.yml',
              status: 'completed',
              conclusion: 'success',
              run_attempt: 1,
              html_url: 'https://github.test/wkh237/tmt/actions/runs/8000',
              ...options.main,
            },
          ],
    // The candidate's release-dispatched Pages browser runs, oldest first.
    colabRuns: (options.page ?? [{}]).map((run, index) => ({
      id: 9000 + index,
      head_sha: 'b'.repeat(40), // main advanced after capture
      head_branch: 'main',
      event: 'workflow_dispatch',
      display_title: `Pages pinned release cut ${candidate}`,
      path: '.github/workflows/page-browser.yml',
      status: run.status ?? 'completed',
      conclusion: run.conclusion === undefined ? 'success' : run.conclusion,
      run_attempt: run.attempt ?? 1,
      html_url: `https://github.test/wkh237/tmt/actions/runs/${9000 + index}`,
    })),
    assetTexts: {
      '150': JSON.stringify({
        tag: candidateTag,
        sha: candidate,
        ...(options.hold ?? { gate: 'migration', reason: 'held earlier' }),
      }),
    } as Record<string, string>,
    releases: [
      {
        id: 1,
        draft: false,
        tag_name: previousTag,
        target_commitish: previous,
        created_at: '2026-09-29T00:00:00Z',
        published_at: '2026-09-29T15:00:00Z',
        immutable: options.immutable ?? true,
        assets: [],
      },
      {
        id: 2,
        draft: options.published !== true,
        tag_name: candidateTag,
        target_commitish: options.draftCommit === 'branch' ? 'main' : candidate,
        created_at: '2026-09-30T00:40:00Z',
        published_at: options.published ? '2026-09-30T02:00:00Z' : null,
        immutable: false,
        assets: assets([
          'release-publication.json',
          'tmt-release-record.json.sig',
          ...(options.hold === null ? [] : ['publication-held.json']),
        ]).map((asset) => (asset.name === 'publication-held.json' ? { ...asset, id: 150 } : asset)),
      },
    ],
  };
  if (options.failedCut)
    state.releases.push({
      id: 3,
      draft: true,
      tag_name: 'v5.0.0-alpha.9',
      target_commitish: failed,
      created_at: '2026-09-30T00:35:00Z',
      published_at: null,
      immutable: false,
      assets: assets(['verification-failed.json']),
    });
  mkdirSync(state.uploads);
  writeFileSync(state.calls, '');
  const stateFile = path.join(directory, 'state.json');
  writeFileSync(stateFile, JSON.stringify(state));
  const bin = path.join(directory, 'bin');
  mkdirSync(bin);
  symlinkSync(path.join(root, 'gh'), path.join(bin, 'gh'));
  symlinkSync(path.join(root, 'go'), path.join(bin, 'go'));
  const output = path.join(directory, 'output');
  const summary = path.join(directory, 'summary');
  writeFileSync(output, '');
  writeFileSync(summary, '');
  const run = (args: string[], environment: NodeJS.ProcessEnv = process.env) => {
    const entry =
      args[0] === 'page' || args[0] === 'finish'
        ? decisionScript
        : (digestScript ?? (options.predecessor ? predecessorScript : script));
    const evidence = args[0] === 'finish' && !args.includes('--sha') ? ['--sha', candidate] : [];
    const result = spawnSync(process.execPath, [entry, ...args, ...evidence], {
      cwd: repo,
      encoding: 'utf8',
      env: {
        ...environment,
        // This dependency-free workspace needs no shared cache or caller Cargo configuration.
        CARGO_HOME: path.join(directory, 'cargo'),
        PATH: `${bin}${path.delimiter}${environment.PATH}`,
        FAKE_GH_STATE: stateFile,
        GITHUB_REPOSITORY: 'wkh237/tmt',
        GITHUB_OUTPUT: output,
        GITHUB_STEP_SUMMARY: summary,
        GITHUB_SERVER_URL: 'https://github.test',
        GITHUB_RUN_ID: '4242',
      },
      timeout: 30_000,
    });
    return {
      status: result.status,
      stderr: result.stderr,
      output: readFileSync(output, 'utf8'),
      summary: readFileSync(summary, 'utf8'),
    };
  };
  const calls = () =>
    readFileSync(state.calls, 'utf8')
      .split('\n')
      .filter(Boolean)
      .map((line) => JSON.parse(line) as string[]);
  const uploaded = (name: string) => {
    const file = path.join(state.uploads, name);
    return existsSync(file) ? JSON.parse(readFileSync(file, 'utf8')) : null;
  };
  const readState = () =>
    JSON.parse(readFileSync(stateFile, 'utf8')) as {
      releases: DraftRelease[];
      assetTexts: Record<string, string>;
    };
  const publication = () =>
    publishDraft({
      api: {
        upload: () => {
          throw new Error('Unexpected publication upload');
        },
        deleteAsset: () => {
          throw new Error('Unexpected publication delete');
        },
        readRelease: (tag) =>
          readState().releases.find((release) => release.tag_name === tag) ?? null,
        listReleases: () => readState().releases,
        latestRelease: () => ({ tag_name: 'v5.0.0-alpha.9' }),
        setLatest: () => {
          throw new Error('Unexpected latest correction in the gate fixture');
        },
        publish: (tag) => {
          const current = readState();
          current.releases = current.releases.map((release) =>
            release.tag_name === tag ? { ...release, draft: false } : release
          );
          writeFileSync(stateFile, JSON.stringify(current));
        },
      },
      product: 'cli',
      tag: 'v5.0.0-alpha.9',
    });
  return {
    run,
    calls,
    uploaded,
    candidate,
    readState,
    judgePage: (product: string) =>
      checkColabRun({
        product,
        runs: state.colabRuns,
        sha: candidate,
        readJobs: () => state.colabJobs,
        readOutcomes: () => [
          JSON.parse(
            readFileSync(path.join(directory, 'colab-acceptance-results/outcomes.json'), 'utf8')
          ),
        ],
      }),
    publication,
    git,
    repo,
    previous,
    previousTag,
  };
}

const early = ['early', '--product', 'cli', '--tag', 'v5.0.0-alpha.9'];
const finish = (result: string, outcome: string, more: string[] = []) => [
  'finish',
  '--product',
  'cli',
  '--tag',
  'v5.0.0-alpha.9',
  '--page-result',
  'success',
  '--page-reason',
  'https://github.test/wkh237/tmt/actions/runs/9000 (attempt 1) passed',
  '--upgrade-result',
  result,
  '--upgrade-outcome',
  outcome,
  ...more,
];

describe('publication-gates.mjs early', () => {
  it('holds the first successor publication for a breaking commit after its predecessor', () => {
    const { run, uploaded, candidate } = scenario({
      predecessor: true,
      subject: 'feat!: remove predecessor API',
      hold: null,
    });
    const result = run([
      'early',
      '--product',
      'fixture-new',
      '--tag',
      'tmt-fixture-new-v0.1.0-alpha.9',
    ]);
    expect(result.status, result.stderr).toBe(0);
    expect(result.output).toBe('held=migration\nskip=\n');
    expect(result.summary).toContain('- FAILED `migration`');
    expect(uploaded('publication-held.json')).toMatchObject({
      tag: 'tmt-fixture-new-v0.1.0-alpha.9',
      sha: candidate,
      gate: 'migration',
      reason: `commit ${candidate.slice(0, 8)} is a breaking change: feat!: remove predecessor API`,
    });
  });

  it('passes a draft whose commit, immutability, order and migrations are all in order', () => {
    const { run, uploaded, calls } = scenario({ hold: null });
    const result = run(early);
    expect(result.status, result.stderr).toBe(0);
    expect(result.output).toMatch(/^held=\nskip=\npage_sha=[a-f0-9]{40}\npage_started=\d{13}\n$/);
    for (const gate of ['channel', 'commit', 'main', 'immutability', 'monotonic', 'migration']) {
      expect(result.summary).toContain(`- passed \`${gate}\``);
    }
    expect(result.summary).toContain(
      'Early gates passed. Publication still requires the final decision.'
    );
    expect(uploaded('publication-held.json')).toBeNull();
    expect(calls().filter(isWrite)).toEqual([]);
  });

  it.each([
    ['missing', { main: null }, 'main has no full run of'],
    ['red', { main: { conclusion: 'failure' } }, 'concluded failure'],
    ['cancelled', { main: { conclusion: 'cancelled' } }, 'concluded cancelled'],
    ['running', { main: { status: 'in_progress', conclusion: null } }, 'is in_progress'],
    ['another commit', { main: { head_sha: 'c'.repeat(40) } }, 'main has no full run of'],
    ['another workflow', { main: { path: '.github/workflows/go.yml' } }, 'main has no full run of'],
    ['pull request', { main: { event: 'pull_request' } }, 'main has no full run of'],
    ['merge group', { main: { event: 'merge_group' } }, 'main has no full run of'],
    ['another branch', { main: { head_branch: 'topic' } }, 'main has no full run of'],
    ['incomplete', { mainJob: 'skipped' }, 'concluded skipped'],
  ])('holds a draft whose commit has no green full main run: %s', (_name, options, reason) => {
    const { run, uploaded, candidate } = scenario({ hold: null, ...options });
    const result = run(early);
    expect(result.status, result.stderr).toBe(0);
    expect(result.output).toBe('held=main\nskip=\n');
    const hold = uploaded('publication-held.json');
    expect(hold).toMatchObject({ tag: 'v5.0.0-alpha.9', sha: candidate, gate: 'main' });
    expect(hold.reason).toContain(reason);
  });

  it('passes a scope-skipped required check using the same-suite native aggregate from REST', () => {
    const checkRuns = green.map((entry) =>
      entry.name === 'Unit tests' ? { ...entry, conclusion: 'skipped' } : entry
    );
    const { run, uploaded, calls } = scenario({ checkRuns, hold: null });
    const result = run(early);
    expect(result.status, result.stderr).toBe(0);
    expect(result.output).toMatch(/^held=\nskip=\npage_sha=[a-f0-9]{40}\npage_started=\d{13}\n$/);
    expect(result.summary).toContain('- passed `commit`');
    expect(uploaded('publication-held.json')).toBeNull();
    expect(calls()).toContainEqual([
      'api',
      '--paginate',
      '--slurp',
      `repos/wkh237/tmt/commits/${'f'.repeat(40)}/check-runs`,
    ]);
  });

  it('resolves captured metadata independently of caller Cargo configuration', () => {
    const callerCargo = mkdtempSync(path.join(root, 'caller-cargo-'));
    writeFileSync(path.join(callerCargo, 'config.toml'), 'invalid caller Cargo configuration');
    const { run, uploaded, calls } = scenario({ hold: null });
    const result = run(early, { ...process.env, CARGO_HOME: callerCargo });
    expect(result.status, result.stderr).toBe(0);
    expect(result.output).toMatch(/^held=\nskip=\npage_sha=[a-f0-9]{40}\npage_started=\d{13}\n$/);
    expect(result.summary).toContain('- passed `migration`');
    expect(uploaded('publication-held.json')).toBeNull();
    expect(calls().filter(isWrite)).toEqual([]);
  });

  it.each(['missing', 'failure', 'cancelled', 'unexpected-skip'])(
    'keeps a durable commit hold for %s required-check evidence',
    (evidence) => {
      const checkRuns = green.flatMap((entry) => {
        if (entry.name === 'Unit tests') {
          if (evidence === 'missing') return [];
          return [{ ...entry, conclusion: evidence === 'unexpected-skip' ? 'skipped' : evidence }];
        }
        return [
          evidence === 'unexpected-skip' && entry.name === 'Native package matrix'
            ? { ...entry, check_suite: { id: 101 } }
            : entry,
        ];
      });
      const { run, uploaded, candidate } = scenario({ checkRuns, hold: null });
      const result = run(early);
      expect(result.status, result.stderr).toBe(0);
      expect(result.output).toBe('held=commit\nskip=\n');
      expect(uploaded('publication-held.json')).toMatchObject({
        tag: 'v5.0.0-alpha.9',
        sha: candidate,
        gate: 'commit',
        reason:
          evidence === 'missing'
            ? 'required check "Unit tests" did not complete on #7'
            : `required check "Unit tests" ${evidence === 'unexpected-skip' ? 'skipped' : evidence} on #7`,
      });
    }
  );

  it.each(['v5.0.0', 'v5.0.0-beta.1', 'v5.0.0-rc.2'])(
    'holds the release %s at the channel gate, without gathering any other evidence',
    (tag) => {
      const { run, uploaded, calls } = scenario({ hold: null, draftTag: tag });
      const result = run(['early', '--product', 'cli', '--tag', tag]);
      expect(result.status, result.stderr).toBe(0);
      expect(result.output).toBe('held=channel\nskip=\n');
      expect(result.summary).toContain('- FAILED `channel`');
      expect(result.summary).toContain('**Held** at `channel`');
      expect(uploaded('publication-held.json')).toMatchObject({ tag, gate: 'channel' });
      expect(uploaded('publication-held.json').reason).toContain('not an alpha release');
      // Nothing after the channel gate ran: no pull request and no check-run lookup.
      expect(calls().filter((call) => call.join(' ').match(/\/pulls|\/check-runs/))).toEqual([]);
    }
  );

  it('never releases a hold of the channel gate, since a release that is not an alpha is published by hand', () => {
    const { run, uploaded } = scenario({
      draftTag: 'v5.0.0',
      hold: { gate: 'channel', reason: 'v5.0.0 is not an alpha release' },
    });
    const result = run(['early', '--product', 'cli', '--tag', 'v5.0.0', '--release-hold']);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('held by the channel gate');
    expect(result.stderr).toContain('published by hand');
    expect(result.output).toBe('');
    expect(uploaded('publication-held.json')).toBeNull();
  });

  it('holds a draft whose pull request failed a required check, with the marker on the draft', () => {
    const failed = green.map((run) =>
      run.name === 'Unit tests' ? { ...run, conclusion: 'failure' } : run
    );
    const { run, uploaded, candidate } = scenario({ checkRuns: failed, hold: null });
    const result = run(early);
    expect(result.status, result.stderr).toBe(0);
    expect(result.output).toBe('held=commit\nskip=\n');
    expect(result.summary).toContain('**Held** at `commit`');
    const marker = uploaded('publication-held.json');
    expect(marker).toMatchObject({
      tag: 'v5.0.0-alpha.9',
      sha: candidate,
      gate: 'commit',
      reason: 'required check "Unit tests" failure on #7',
      runUrl: 'https://github.test/wkh237/tmt/actions/runs/4242',
    });
    expect(Date.parse(marker.recordedAt)).not.toBeNaN();
  });

  it('compares a Go candidate to the previous Rust-only migration ledger', () => {
    const result = scenario({ rustBaseline: true, migrations: 3, hold: null }).run(early);
    expect(result.status, result.stderr).toBe(0);
    expect(result.summary).toContain(`${MIGRATIONS} has 3 migrations, 2 in v5.0.0-alpha.8`);
  });

  it('publishes an alpha draft that adds migrations and reports the count in the summary', () => {
    const migration = scenario({ migrations: 3, hold: null });
    const result = migration.run(early);
    expect(result.output).toMatch(/^held=\nskip=\npage_sha=[a-f0-9]{40}\npage_started=\d{13}\n$/);
    expect(result.summary).toContain(`${MIGRATIONS} has 3 migrations, 2 in v5.0.0-alpha.8`);
    expect(migration.uploaded('publication-held.json')).toBeNull();
  });

  it('keeps an unpublished failed draft out of the breaking-change boundary', () => {
    const fixture = scenario({ failedCut: 'breaking', draftTag: 'v5.0.0-alpha.10', hold: null });
    const result = fixture.run(['early', '--product', 'cli', '--tag', 'v5.0.0-alpha.10']);
    expect(result.status, result.stderr).toBe(0);
    expect(result.output).toBe('held=migration\nskip=\n');
    expect(fixture.uploaded('publication-held.json')?.reason).toContain(
      'feat!: remove the old API'
    );
    expect(
      fixture.readState().releases.find((release) => release.tag_name === 'v5.0.0-alpha.9')?.draft
    ).toBe(true);
  });

  it('counts migrations from the published ancestor despite a newer failed draft', () => {
    const fixture = scenario({ failedCut: 'migration', draftTag: 'v5.0.0-alpha.10', hold: null });
    const result = fixture.run(['early', '--product', 'cli', '--tag', 'v5.0.0-alpha.10']);
    expect(result.status, result.stderr).toBe(0);
    expect(result.output).toMatch(/^held=\nskip=\npage_sha=[a-f0-9]{40}\npage_started=\d{13}\n$/);
    expect(result.summary).toContain(`${MIGRATIONS} has 3 migrations, 2 in v5.0.0-alpha.8`);
    expect(fixture.uploaded('publication-held.json')).toBeNull();
  });

  it('holds a draft that carries a breaking commit, with or without a new migration', () => {
    const both = scenario({ migrations: 3, subject: 'feat!: drop a table', hold: null });
    expect(both.run(early).output).toBe('held=migration\nskip=\n');
    expect(both.uploaded('publication-held.json')?.reason).toContain('is a breaking change');
    const breaking = scenario({ subject: 'feat(api)!: drop a flag', hold: null });
    expect(breaking.run(early).output).toBe('held=migration\nskip=\n');
    expect(breaking.uploaded('publication-held.json')?.reason).toContain('is a breaking change');
    const footer = scenario({ body: 'BREAKING CHANGE: it is gone', hold: null });
    expect(footer.run(early).output).toBe('held=migration\nskip=\n');
  });

  it('holds when the newest published release is not immutable', () => {
    const { run, uploaded } = scenario({ immutable: false, hold: null });
    expect(run(early).output).toBe('held=immutability\nskip=\n');
    expect(uploaded('publication-held.json')?.reason).toContain('v5.0.0-alpha.8 is not immutable');
  });

  it('holds a draft that points at a branch, so no commit can be checked', () => {
    const { run } = scenario({ draftCommit: 'branch', hold: null });
    const result = run(early);
    expect(result.status, result.stderr).toBe(0);
    expect(result.output).toBe('held=commit\nskip=\n');
  });

  it('refuses a published release and a missing one', () => {
    expect(scenario({ published: true, hold: null }).run(early).stderr).toContain(
      'already published'
    );
    const { run } = scenario({ hold: null });
    expect(run(['early', '--product', 'cli', '--tag', 'v9.9.9']).stderr).toContain(
      'There is no release v9.9.9.'
    );
    expect(run(['bogus', '--product', 'cli', '--tag', 'v5.0.0-alpha.9']).stderr).toContain(
      'Usage:'
    );
  });
});

describe('publication-gates.mjs dry', () => {
  const dry = (sha: string, more: string[] = []) => [
    'dry',
    '--product',
    'cli',
    '--tag',
    'v5.0.0-alpha.999999',
    '--sha',
    sha,
    ...more,
  ];

  const publishAfterCheckout = (fixture: ReturnType<typeof scenario>, publish = true) => {
    const origin = path.join(fixture.repo, '..', 'origin.git');
    fixture.git('init', '--bare', '-q', origin);
    fixture.git('remote', 'add', 'origin', origin);
    fixture.git('-c', 'push.followTags=false', 'push', '-q', 'origin', 'HEAD:refs/heads/main');
    fixture.git('tag', '-d', fixture.previousTag);
    expect(fixture.git('tag', '--list', fixture.previousTag)).toBe('');
    // The published REST row arrives after the checkout's ref snapshot.
    if (publish) {
      fixture.git(
        '--git-dir',
        origin,
        '-c',
        'user.name=Test',
        '-c',
        'user.email=test@example.test',
        'tag',
        '-a',
        '-m',
        'published after checkout',
        fixture.previousTag,
        fixture.previous
      );
      fixture.git('--git-dir', origin, 'tag', 'v5.0.0-alpha.77', fixture.previous);
    }
  };

  it.each([
    [[{}], 'would pass: https://github.test/wkh237/tmt/actions/runs/9000 (attempt 1) passed'],
    [[{ conclusion: 'failure' }], 'would hold: https://github.test/wkh237/tmt/actions/runs/9000'],
    [[{ status: 'in_progress', conclusion: null }], 'still running: https://github.test/'],
    [[], 'would hold: no release-dispatched Pages browser run exists'],
  ] as const)(
    'reports the Pages lookup for runs %j and never holds a rehearsal on it',
    (runs, line) => {
      const fixture = scenario({ hold: null, page: [...runs] });
      publishAfterCheckout(fixture);
      const result = fixture.run(dry(fixture.candidate));
      expect(result.status, result.stderr).toBe(0);
      expect(result.summary).toContain(`- reported, never held in a rehearsal: \`page\` ${line}`);
      expect(fixture.calls().filter(isWrite)).toEqual([]);
    }
  );

  it('reports the same out-of-scope case during rehearsal without writing', () => {
    const fixture = scenario({
      hold: null,
      page: [{ conclusion: 'failure' }],
      acceptance: 'valid',
    });
    publishAfterCheckout(fixture);
    const result = fixture.run(dry(fixture.candidate));
    expect(result.status, result.stderr).toBe(0);
    expect(result.summary).toContain('failed outside cli in acceptance/page-list-return.spec.ts');
    expect(fixture.calls().filter(isWrite)).toEqual([]);
  });

  it('reconciles a tag published after checkout before evaluating the captured dry gates', () => {
    const fixture = scenario({ hold: null });
    publishAfterCheckout(fixture);
    const result = fixture.run(dry(fixture.candidate));
    expect(result.status, result.stderr).toBe(0);
    expect(result.summary).toContain('- passed `migration`');
    expect(fixture.git('rev-parse', `refs/tags/${fixture.previousTag}^{commit}`)).toBe(
      fixture.previous
    );
    expect(fixture.git('tag', '--list', 'v5.0.0-alpha.77')).toBe('');
    expect(fixture.calls().filter(isWrite)).toEqual([]);
    expect(fixture.uploaded('publication-held.json')).toBeNull();
  });

  it('fails closed when the captured publication has no resolvable remote tag', () => {
    const fixture = scenario({ hold: null });
    publishAfterCheckout(fixture, false);
    const result = fixture.run(dry(fixture.candidate));
    expect(result.status).toBe(1);
    expect(result.stderr).toContain(
      `published tag(s) do not resolve to a commit: ${fixture.previousTag}`
    );
    expect(fixture.git('tag', '--list', fixture.previousTag)).toBe('');
    expect(fixture.calls().filter(isWrite)).toEqual([]);
    expect(fixture.uploaded('publication-held.json')).toBeNull();
  });

  it('never replaces an existing non-commit tag while reconciling a publication', () => {
    const fixture = scenario({ hold: null });
    publishAfterCheckout(fixture);
    const tree = fixture.git('rev-parse', `${fixture.previous}^{tree}`);
    fixture.git('tag', fixture.previousTag, tree);
    const result = fixture.run(dry(fixture.candidate));
    expect(result.status).toBe(1);
    expect(result.stderr).toContain(
      `published tag(s) do not resolve to a commit: ${fixture.previousTag}`
    );
    expect(fixture.git('rev-parse', `refs/tags/${fixture.previousTag}`)).toBe(tree);
    expect(fixture.calls().filter(isWrite)).toEqual([]);
    expect(fixture.uploaded('publication-held.json')).toBeNull();
  });

  it('imports a newly published supporting CLI before freezing declaration ancestry', () => {
    const fixture = scenario({ digestPricing: 'valid', hold: null });
    publishAfterCheckout(fixture);
    const result = fixture.run([
      'dry',
      '--product',
      'digest',
      '--tag',
      'tmt-digest-v0.1.0-alpha.999999',
      '--sha',
      fixture.candidate,
    ]);
    expect(result.status, result.stderr).toBe(0);
    expect(result.summary).toContain('- passed `migration`');
    expect(fixture.git('rev-parse', `refs/tags/${fixture.previousTag}^{commit}`)).toBe(
      fixture.previous
    );
    expect(fixture.calls().filter(isWrite)).toEqual([]);
    expect(fixture.uploaded('publication-held.json')).toBeNull();
  });

  it('still refuses a breaking change after importing the new published tag', () => {
    const fixture = scenario({ failedCut: 'breaking', hold: null });
    publishAfterCheckout(fixture);
    const result = fixture.run(dry(fixture.candidate));
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('at migration');
    expect(fixture.git('rev-parse', `refs/tags/${fixture.previousTag}^{commit}`)).toBe(
      fixture.previous
    );
    expect(fixture.calls().filter(isWrite)).toEqual([]);
    expect(fixture.uploaded('publication-held.json')).toBeNull();
  });

  it.each(['valid', 'missing', 'oversized'] as const)(
    'rehearses the Digest source requirement without a draft: %s',
    (digestPricing) => {
      const { run, candidate, calls, uploaded } = scenario({ digestPricing, hold: null });
      const result = run([
        'dry',
        '--product',
        'digest',
        '--tag',
        'tmt-digest-v0.1.0-alpha.999999',
        '--sha',
        candidate,
      ]);
      if (digestPricing === 'valid') {
        expect(result.status, result.stderr).toBe(0);
        expect(result.summary).toContain('nothing was recorded or published');
      } else {
        expect(result.status).toBe(1);
        expect(result.stderr).toMatch(/missing source file|oversized Digest pricing source/);
      }
      expect(calls()).toContainEqual([
        'api',
        `repos/wkh237/tmt/contents/${PRICING_SOURCE}?ref=${candidate}`,
      ]);
      expect(calls().filter(isWrite)).toEqual([]);
      expect(uploaded('publication-held.json')).toBeNull();
    }
  );

  it('evaluates the gates for a synthetic candidate without a commit gate or any write', () => {
    const { run, uploaded, calls, candidate } = scenario({ hold: null });
    const result = run(dry(candidate));
    expect(result.status, result.stderr).toBe(0);
    for (const gate of ['channel', 'immutability', 'monotonic', 'migration']) {
      expect(result.summary).toContain(`- passed \`${gate}\``);
    }
    expect(result.summary).not.toContain('`commit`');
    expect(result.summary).toContain('(dry run)');
    expect(result.summary).toContain('nothing was recorded or published');
    expect(result.output).toBe('');
    expect(uploaded('publication-held.json')).toBeNull();
    expect(calls().filter(isWrite)).toEqual([]);
  });

  it('runs the commit gate on main, where the candidate is a merged commit', () => {
    const { run, candidate } = scenario({ hold: null });
    const result = run(dry(candidate, ['--on-main']));
    expect(result.status, result.stderr).toBe(0);
    expect(result.summary).toContain('- passed `commit`');
  });

  it('fails the run for a breaking change, naming the gate, and records no hold', () => {
    const { run, uploaded, calls, candidate } = scenario({ failedCut: 'breaking', hold: null });
    const result = run(dry(candidate));
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('would hold v5.0.0-alpha.999999 at migration');
    expect(result.summary).toContain('**Would hold** at `migration`');
    expect(uploaded('publication-held.json')).toBeNull();
    expect(calls().filter(isWrite)).toEqual([]);
  });

  it('holds when the newest published release is not immutable', () => {
    const { run, candidate } = scenario({ immutable: false, hold: null });
    const result = run(dry(candidate));
    expect(result.status).toBe(1);
    expect(result.summary).toContain('**Would hold** at `immutability`');
  });

  it('requires the candidate commit', () => {
    const { run } = scenario({ hold: null });
    const result = run(dry('').slice(0, 5));
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('--sha is required');
  });
});

describe('publication-gates.mjs early --release-hold', () => {
  it('skips exactly the gate the marker names and runs the others', () => {
    const { run, uploaded } = scenario({
      subject: 'feat!: drop a flag',
      hold: { gate: 'migration', reason: 'held earlier' },
    });
    const result = run([...early, '--release-hold']);
    expect(result.status, result.stderr).toBe(0);
    expect(result.output).toMatch(
      /^held=\nskip=migration\npage_sha=[a-f0-9]{40}\npage_started=\d{13}\n$/
    );
    expect(result.summary).toContain('- skipped `migration`');
    expect(uploaded('publication-held.json')).toBeNull();
  });

  it('never skips a different gate: another failure replaces the marker', () => {
    const { run, uploaded } = scenario({
      subject: 'feat!: drop a flag',
      immutable: false,
      hold: { gate: 'migration', reason: 'held earlier' },
    });
    const result = run([...early, '--release-hold']);
    expect(result.output).toBe('held=immutability\nskip=migration\n');
    expect(uploaded('publication-held.json')?.gate).toBe('immutability');
  });

  it('reports the upgrade gate as the one to skip, without running a gate of its own', () => {
    const { run } = scenario({ hold: { gate: 'upgrade', reason: 'predates' } });
    expect(run([...early, '--release-hold']).output).toMatch(
      /^held=\nskip=upgrade\npage_sha=[a-f0-9]{40}\npage_started=\d{13}\n$/
    );
  });

  it('refuses a draft that carries no hold marker', () => {
    const { run } = scenario({ hold: null });
    const result = run([...early, '--release-hold']);
    expect(result.status).toBe(1);
    expect(result.stderr).toContain('carries no publication-held.json to release');
  });
});

describe('publication-gates.mjs page', () => {
  const page = ['page', '--product', 'cli', '--tag', 'v5.0.0-alpha.9'];

  it.each([
    'valid',
    'digest',
    'head',
    'timeout',
    'setup',
    'multiple',
    'interrupted',
    'export',
    'chat',
    'whiteboard-store',
    'topic-link',
    'hosted-routes',
  ] as const)('checks the exact public ZIP and report (%s)', (acceptance) => {
    const { run, candidate, calls } = scenario({
      hold: null,
      page: [{ conclusion: 'failure' }],
      acceptance,
    });
    const outcome = run([...page, '--sha', candidate, '--started', String(Date.now())]);
    expect(outcome.status, outcome.stderr).toBe(0);
    expect(outcome.output).toContain(
      'page_result=' +
        (['valid', 'export', 'chat', 'whiteboard-store', 'topic-link'].includes(acceptance)
          ? 'success'
          : 'failure')
    );
    expect(outcome.summary + outcome.output).not.toContain('PRIVATE_CASE_TEXT');
    if (acceptance === 'digest')
      expect(outcome.summary).toContain('No exemption: artifact size or digest mismatch');
    if (acceptance === 'head')
      expect(outcome.summary).toContain(
        'No exemption: could not verify tested head and public outcomes'
      );
    if (['setup', 'timeout', 'multiple', 'hosted-routes'].includes(acceptance))
      expect(outcome.summary).toContain('No exemption: missing shard binding');
    if (acceptance === 'topic-link')
      expect(outcome.summary).toContain('failed outside cli in acceptance/topic-link.spec.ts');
    if (acceptance === 'valid')
      expect(outcome.summary).toContain(
        'failed outside cli in acceptance/page-list-return.spec.ts'
      );
    expect(calls().some((args) => args[1].endsWith('/actions/artifacts/77/zip'))).toBe(true);
    expect(calls().filter(isWrite)).toEqual([]);
  });

  it.each([undefined, 'run-tmt', 'world.tmt', 'startAgent', 'unknown'] as const)(
    'narrows a topic-link failure only for the proven Pages command (%s)',
    (topicCommand) => {
      const { judgePage } = scenario({
        page: [{ conclusion: 'failure' }],
        acceptance: 'topic-link',
        topicCommand,
      });
      for (const product of ['cli', 'remote', 'ops', 'digest', 'driver-herdr', 'page']) {
        const result = judgePage(product);
        expect(result.ok, product).toBe(!topicCommand && !['remote', 'page'].includes(product));
        if (topicCommand && product !== 'page')
          expect(result.reason).toContain('No exemption: missing shard binding');
      }
    }
  );

  it('holds a successful run in which a cut job was skipped', () => {
    const { run, candidate } = scenario({
      hold: null,
      colabSkippedJob: 'Pages native served specs (Chromium)',
    });
    const outcome = run([...page, '--sha', candidate, '--started', String(Date.now())]);
    expect(outcome.output).toContain('page_result=failure');
    expect(outcome.output).toContain('concluded skipped');
  });

  it.each(['', 'invalid', '0', '9999999999999'])(
    'rejects a missing, malformed or future early timestamp %s without reading GitHub',
    (started) => {
      const { run, calls, candidate } = scenario({ hold: null });
      const outcome = run([...page, '--sha', candidate, '--started', started]);
      expect(outcome.output).toContain('page_result=failure');
      expect(calls()).toEqual([]);
    }
  );

  it.each([
    [[{}], 'success', '/runs/9000 (attempt 1) passed'],
    // The one rerun a tracked flake gets still publishes.
    [[{ attempt: 2 }], 'success', '/runs/9000 (attempt 2) passed'],
    [[{ attempt: 3 }], 'failure', 'passed only after more than the one rerun'],
    [[{ conclusion: 'failure' }], 'failure', '/runs/9000 (attempt 1) concluded failure'],
    [[{ conclusion: 'cancelled' }], 'failure', 'concluded cancelled'],
    [[], 'failure', 'no release-dispatched Pages browser run exists'],
    // The newest run decides.
    [[{}, { conclusion: 'failure' }], 'failure', '/runs/9001 (attempt 1) concluded failure'],
  ] as const)('reads the draft commit runs %j as %s', (runs, result, reason) => {
    const { run, calls, candidate } = scenario({ hold: null, page: [...runs] });
    // Even if upgrade proof outlasts the wait window, a completed verdict still decides.
    const outcome = run([
      ...page,
      '--sha',
      candidate,
      '--started',
      String(Date.now() - 40 * 60_000),
    ]);
    // A completed red also needs a job read to distinguish a named case from setup failure.
    expect(calls()).toHaveLength(
      result === 'success' || reason.endsWith('concluded failure') ? 2 : 1
    );
    expect(outcome.status, outcome.stderr).toBe(0);
    expect(outcome.output).toMatch(new RegExp(`^page_result=${result}\npage_reason=.*\n$`));
    expect(outcome.output).toContain(reason);
    // It only reads: no run is started, rerun or cancelled.
    const workflowCalls = calls().filter((call) => call.join(' ').includes('/actions/'));
    expect(workflowCalls.length).toBeGreaterThan(0);
    expect(calls().filter(isWrite)).toEqual([]);
    for (const call of workflowCalls) expect(call.join(' ')).not.toMatch(/rerun|dispatches|cancel/);
  });
});

describe('publication-gates.mjs finish', () => {
  it.each(['', 'b'.repeat(40)])(
    'holds even a passing verdict for missing or changed draft SHA %s',
    (sha) => {
      const { run, uploaded, publication } = scenario({ hold: null });
      expect(run(finish('success', 'proved', ['--sha', sha])).output).toBe('held=page\n');
      expect(uploaded('publication-held.json')).toMatchObject({
        gate: 'page',
        reason: expect.stringContaining('draft commit'),
      });
      expect(publication).toThrow('is held');
    }
  );

  it('holds at the Pages gate before the upgrade gate, naming the run', () => {
    const { run, uploaded } = scenario({ hold: null });
    const reason = 'https://github.test/wkh237/tmt/actions/runs/9000 (attempt 1) concluded failure';
    const result = run(
      finish('success', 'proved', ['--page-result', 'failure', '--page-reason', reason])
    );
    expect(result.output).toBe('held=page\n');
    expect(uploaded('publication-held.json')).toMatchObject({ gate: 'page', reason });
    expect(result.summary).toContain(`- FAILED \`page\`: ${reason}`);
    expect(result.summary).not.toContain('`upgrade`');
  });

  it('holds when the Pages gate did not run, and skips only the gate a released hold names', () => {
    const { run, uploaded } = scenario({ hold: null });
    expect(run(finish('success', 'proved', ['--page-result', ''])).output).toBe('held=page\n');
    expect(uploaded('publication-held.json')?.reason).toBe('the Pages browser gate did not run');
    const released = run(finish('success', 'proved', ['--page-result', '', '--skip', 'page']));
    expect(released.output).toContain('held=\n');
    expect(released.summary).toContain('- skipped `page`');
    expect(released.summary).toContain('- passed `upgrade`');
  });

  it('reports that every gate passed when the upgrade was proved, and removes no marker that is not there', () => {
    const { run, uploaded, calls } = scenario({ hold: null });
    const result = run(finish('success', 'proved'));
    expect(result.output).toBe('held=\n');
    expect(result.summary).toContain('- passed `upgrade`');
    expect(uploaded('publication-held.json')).toBeNull();
    expect(calls().map((call) => call[1])).toEqual([
      'graphql',
      'repos/wkh237/tmt/releases/2',
      'graphql',
      'repos/wkh237/tmt/releases/2',
    ]);
    expect(calls().filter((call) => call.includes('DELETE'))).toEqual([]);
  });

  it('passes a first release that has nothing to upgrade from', () => {
    const { run } = scenario({ hold: null });
    const result = run(finish('success', 'nothing'));
    expect(result.output).toBe('held=\n');
    expect(result.summary).toContain('nothing to upgrade from');
  });

  it('holds a draft whose commit predates the proof with the reason verbatim', () => {
    const reason =
      "This release's commit has no release-upgrade.mjs: it predates the automated upgrade proof, so prove the upgrade by hand, as the native release verification guide describes.";
    const { run, uploaded } = scenario({ hold: null });
    const result = run(finish('failure', 'predates', ['--upgrade-reason', reason]));
    expect(result.output).toBe('held=upgrade\n');
    expect(uploaded('publication-held.json')).toMatchObject({ gate: 'upgrade', reason });
    expect(result.summary).toContain(reason);
  });

  it('holds a draft whose proof failed, naming the run', () => {
    const { run, uploaded } = scenario({ hold: null });
    expect(run(finish('failure', '')).output).toBe('held=upgrade\n');
    expect(uploaded('publication-held.json')?.reason).toBe(
      'the upgrade proof failure: https://github.test/wkh237/tmt/actions/runs/4242'
    );
  });

  it('removes the marker once a released hold passes, and never runs the proof it skipped', () => {
    const { run, uploaded, calls } = scenario({ hold: { gate: 'upgrade', reason: 'predates' } });
    const result = run(finish('skipped', '', ['--skip', 'upgrade']));
    expect(result.output).toBe('held=\n');
    expect(result.summary).toContain('- skipped `upgrade`');
    expect(uploaded('publication-held.json')).toBeNull();
    expect(
      calls().some(
        (call) => call.includes('DELETE') && call.some((arg) => arg.endsWith('/assets/150'))
      )
    ).toBe(true);
  });
});

// Planner selection and gate effects are separate evidence: a planned rerun cannot publish
// until early and upgrade proof pass, and failure must not rewrite the original marker.
describe('held-draft rerun publication decisions', () => {
  it('retains the original hold on a rerun without Pages evidence', () => {
    const { run, calls, publication } = scenario({
      hold: { gate: 'page', reason: 'original failure' },
    });
    const planned = run([...early, '--rerun']);
    expect(planned.output).toContain('rerun_gate=page\npage_sha=');
    const decision = run(
      finish('success', 'proved', ['--rerun-gate', 'page', '--page-result', ''])
    );
    expect(decision.output).toContain('held=page\n');
    expect(calls().filter(isWrite)).toEqual([]);
    expect(publication).toThrow('is held');
  });

  it('reruns every early gate, then clears the marker only after upgrade passes', () => {
    const { run, calls, readState, publication } = scenario({
      hold: { gate: 'upgrade', reason: 'old tooling failed' },
    });
    expect(
      planReleaseBuilds({ releases: readState().releases, product: 'cli', rerun: 'v5.0.0-alpha.9' })
        .builds
    ).toHaveLength(1);
    expect(publication).toThrow('is held');
    const planned = run([...early, '--rerun']);
    expect(planned.status).toBe(0);
    expect(planned.output).toContain('held=\nskip=\nrerun_gate=upgrade\n');
    for (const gate of ['channel', 'commit', 'immutability', 'monotonic', 'migration']) {
      expect(planned.summary).toContain(`- passed \`${gate}\``);
    }
    expect(calls().filter(isWrite)).toEqual([]);
    const result = run(finish('success', 'proved', ['--rerun-gate', 'upgrade']));
    expect(result.status, result.stderr).toBe(0);
    expect(result.summary).toContain('Every gate passed. The next step publishes the release.');
    expect(calls().filter((call) => call.includes('DELETE'))).toHaveLength(1);
    expect(publication().flags).toContain('--latest=false');
    expect(
      readState().releases.find((release) => release.tag_name === 'v5.0.0-alpha.9')?.draft
    ).toBe(false);
  });

  it.each(['failure', 'cancelled', 'skipped'])(
    'keeps the original marker when upgrade is %s',
    (result) => {
      const { run, calls, uploaded, readState, publication } = scenario({
        hold: { gate: 'upgrade', reason: 'original cause' },
      });
      const marker = readState().assetTexts['150'];
      const planned = run([...early, '--rerun']);
      expect(planned.status, planned.stderr).toBe(0);
      const decision = run(finish(result, 'proved', ['--rerun-gate', 'upgrade']));
      expect(decision.status).toBe(0);
      expect(decision.output).toContain('held=upgrade');
      expect(calls().filter(isWrite)).toEqual([]);
      expect(uploaded('publication-held.json')).toBeNull();
      expect(readState().assetTexts['150']).toBe(marker);
      expect(publication).toThrow('is held');
    }
  );

  it('keeps the original marker when an early gate still fails', () => {
    const { run, calls } = scenario({
      subject: 'feat!: still breaking',
      hold: { gate: 'migration', reason: 'original cause' },
    });
    const result = run([...early, '--rerun']);
    expect(result.output).toContain('held=migration');
    expect(result.summary).toContain('- FAILED `migration`');
    expect(calls().filter(isWrite)).toEqual([]);
  });

  it.each([
    { gate: 'unknown', reason: 'invalid gate' },
    { gate: 'upgrade', reason: 'wrong tag', tag: 'v5.0.0-alpha.8' },
    { gate: 'upgrade', reason: 'wrong SHA', sha: 'a'.repeat(40) },
  ])('refuses mismatching marker %o without mutations', (hold) => {
    const { run, calls } = scenario({ hold });
    expect(run([...early, '--rerun']).status).toBe(1);
    expect(calls().filter(isWrite)).toEqual([]);
  });

  it('refuses a non-held draft and a finish gate mismatch or skip', () => {
    expect(scenario({ hold: null }).run([...early, '--rerun']).status).toBe(1);
    const { run, calls } = scenario({ hold: { gate: 'upgrade', reason: 'original' } });
    expect(run(finish('success', 'proved', ['--rerun-gate', 'migration'])).status).toBe(1);
    expect(
      run(finish('success', 'proved', ['--rerun-gate', 'upgrade', '--skip', 'upgrade'])).status
    ).toBe(1);
    expect(calls().filter(isWrite)).toEqual([]);
    expect(run([...early, '--rerun', '--release-hold']).status).toBe(1);
  });
});
