/** Retained tooling projects share one source inventory and evidence verifier. */
import assert from 'node:assert/strict';
import { mkdirSync, readFileSync, readdirSync, statSync, writeFileSync } from 'node:fs';
import { isAbsolute, join, relative, resolve, sep } from 'node:path';
import { fileURLToPath } from 'node:url';

export const SHELL_TEST = 'test/tooling/onboarding.test.ts';
export const UNIT_CONSUMER_NAMES = {
  tooling: 'Retained tooling tests',
  shell: 'Shell onboarding contracts',
  release: 'Release subprocess tests',
};
const groups = Object.keys(UNIT_CONSUMER_NAMES);
const releaseTests = [
  'test/tooling/publication-gates-script.test.ts',
  'test/tooling/release-cut-live.test.ts',
];
export function toolingGroup(file) {
  assert(
    /^test\/tooling\/(?:[\w.-]+\/)*[\w.-]+\.test\.ts$/.test(file),
    `Not a tooling test: ${file}`
  );
  if (file === SHELL_TEST) return 'shell';
  return releaseTests.includes(file) ? 'release' : 'tooling';
}
export function readToolingGroups(cwd) {
  const files = [];
  function visit(directory) {
    for (const entry of readdirSync(join(cwd, directory), { withFileTypes: true })) {
      const file = `${directory}/${entry.name}`;
      assert(!entry.isSymbolicLink(), `Tooling discovery refuses a symlink: ${file}`);
      if (entry.isDirectory()) visit(file);
      else if (entry.isFile() && file.endsWith('.test.ts')) files.push(file);
    }
  }
  visit('test/tooling');
  const result = Object.fromEntries(groups.map((group) => [group, []]));
  for (const file of files.sort()) result[toolingGroup(file)].push(file);
  assert(
    groups.every((group) => result[group].length > 0),
    'Empty tooling project discovery.'
  );
  equal(result.release, releaseTests, 'Incomplete release test inventory.');
  return result;
}

function fileName(name, cwd) {
  assert.equal(typeof name, 'string', 'Missing test file identity.');
  const file = (isAbsolute(name) ? relative(cwd, name) : name).split(sep).join('/');
  toolingGroup(file);
  return file;
}
const sorted = (rows) => rows.map((row) => JSON.stringify(row)).sort();
function equal(actual, expected, label) {
  if (JSON.stringify(sorted(actual)) !== JSON.stringify(sorted(expected))) throw new Error(label);
}
export function createUnitPlan(discovery, cwd) {
  assert(Array.isArray(discovery) && discovery.length > 0, 'Empty unit test discovery.');
  const files = readToolingGroups(cwd);
  const tests = discovery.map((test) => {
    assert(typeof test.name === 'string' && test.name.length > 0, 'Missing discovered test name.');
    const file = fileName(test.file, cwd);
    assert(files[toolingGroup(file)].includes(file), `Undeclared test file: ${file}`);
    assert(['run', 'skip', 'todo'].includes(test.mode), `Unsupported test mode: ${test.name}`);
    return [file, test.name, test.mode === 'run' ? 'passed' : 'skipped'];
  });
  return { files, tests };
}
export function checkUnitResults(results) {
  equal(
    Object.keys(results),
    Object.keys(UNIT_CONSUMER_NAMES),
    'Unexpected unit consumer inventory.'
  );
  for (const group of groups)
    assert.equal(results[group], 'success', `Selected ${group} consumer did not succeed.`);
}
function readJson(file) {
  assert(statSync(file).size <= 16 * 1024 * 1024, `Unit report exceeds 16 MiB: ${file}`);
  return JSON.parse(readFileSync(file, 'utf8'));
}
export function verifyUnitReports(plan, consumers, { cwd, sha, runId }) {
  assert(/^[a-f0-9]{40}$/.test(sha ?? ''), 'Missing exact unit head.');
  assert(/^\d+$/.test(runId ?? ''), 'Missing unit workflow run.');
  assert(Array.isArray(plan.tests) && plan.tests.length > 0, 'Missing unit discovery plan.');
  equal(Object.keys(consumers), groups, 'Missing or extra test consumers.');
  const actualFiles = [],
    passed = [],
    skipped = [];
  for (const group of groups) {
    const { context, report } = consumers[group];
    assert.equal(context.consumer, group, 'Wrong unit report consumer.');
    assert.equal(context.sha, sha, 'Unit report belongs to another head.');
    assert.equal(context.runId, runId, 'Unit report belongs to another workflow run.');
    assert.equal(report.success, true, `${group} test execution failed.`);
    assert(
      Array.isArray(report.testResults) && report.testResults.length > 0,
      `Empty ${group} report.`
    );
    const files = [];
    for (const result of report.testResults) {
      const file = fileName(result.name, cwd);
      assert.equal(toolingGroup(file), group, `Wrong consumer for ${file}`);
      assert(!actualFiles.includes(file), `Duplicate test file: ${file}`);
      actualFiles.push(file);
      files.push(file);
      assert(
        Array.isArray(result.assertionResults) && result.assertionResults.length > 0,
        `Empty test file: ${file}`
      );
      for (const test of result.assertionResults) {
        assert(
          typeof test.title === 'string' &&
            test.title.length > 0 &&
            Array.isArray(test.ancestorTitles) &&
            test.ancestorTitles.every((title) => typeof title === 'string'),
          'Missing executed test identity.'
        );
        assert(
          ['passed', 'skipped', 'pending', 'todo', 'disabled'].includes(test.status),
          `Unsuccessful test: ${test.title}`
        );
        (test.status === 'passed' ? passed : skipped).push([
          file,
          [...test.ancestorTitles, test.title].join(' > '),
          test.status === 'passed' ? 'passed' : 'skipped',
        ]);
      }
    }
    equal(files, plan.files[group], `Missing or extra ${group} test files.`);
  }
  equal(
    [...passed, ...skipped],
    plan.tests,
    'Executed test identity union differs from full discovery.'
  );
  return { files: actualFiles.length, passed: passed.length, skipped: skipped.length };
}
/** Capture declarations before each module executes, using the ordinary test run. */
export default class UnitDeclarationReporter {
  #discovery = [];
  #directory;
  constructor() {
    this.#directory = process.env.UNIT_TEST_EVIDENCE;
    assert(this.#directory, 'Missing unit evidence directory.');
  }
  onTestModuleCollected(module) {
    for (const test of module.children.allTests())
      this.#discovery.push({ file: module.moduleId, name: test.fullName, mode: test.options.mode });
  }
  onTestRunEnd() {
    writeFileSync(join(this.#directory, 'declarations.json'), JSON.stringify(this.#discovery));
  }
}

function main(args) {
  const cwd = process.cwd();
  const [command, ...paths] = args;
  if (command === 'context' && paths.length === 2 && groups.includes(paths[0])) {
    assert(/^[a-f0-9]{40}$/.test(process.env.GITHUB_SHA ?? ''), 'Missing exact unit head.');
    assert(/^\d+$/.test(process.env.GITHUB_RUN_ID ?? ''), 'Missing unit workflow run.');
    mkdirSync(paths[1], { recursive: true });
    writeFileSync(
      join(paths[1], 'context.json'),
      JSON.stringify({
        consumer: paths[0],
        sha: process.env.GITHUB_SHA,
        runId: process.env.GITHUB_RUN_ID,
      })
    );
  } else if (command === 'results' && paths.length === 0) {
    checkUnitResults({
      tooling: process.env.TOOLING_RESULT,
      shell: process.env.SHELL_RESULT,
      release: process.env.RELEASE_RESULT,
    });
  } else if (command === 'verify' && paths.length === groups.length) {
    const consumers = Object.fromEntries(
      groups.map((group, index) => [
        group,
        {
          context: readJson(join(paths[index], 'context.json')),
          report: readJson(join(paths[index], 'results.json')),
        },
      ])
    );
    const plan = createUnitPlan(
      paths.flatMap((directory) => readJson(join(directory, 'declarations.json'))),
      cwd
    );
    const result = verifyUnitReports(plan, consumers, {
      cwd,
      sha: process.env.GITHUB_SHA,
      runId: process.env.GITHUB_RUN_ID,
    });
    console.log(
      `Unit coverage union: ${result.files} files, ${result.passed} passed, ${result.skipped} declared skips.`
    );
  } else
    throw new Error(
      'Usage: unit-test-consumers.mjs context <tooling|shell|release> <directory> | results | verify <tooling-directory> <shell-directory> <release-directory>'
    );
}
if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url))
  main(process.argv.slice(2));
