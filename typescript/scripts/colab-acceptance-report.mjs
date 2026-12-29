import fs from 'node:fs';
import path from 'node:path';
import { ACCEPTANCE_SHARDS, acceptanceShardFiles } from './colab-acceptance-shards.mjs';

const input = process.env.PLAYWRIGHT_JSON_OUTPUT_FILE;
const acceptance = path.resolve('extensions/tmt-page/typescript/app/acceptance');
function sourceFiles(directory) {
  return new Set(
    fs.existsSync(directory)
      ? fs
          .readdirSync(directory, { withFileTypes: true })
          .filter((entry) => entry.isFile())
          .map((entry) => entry.name)
      : []
  );
}
const sources = sourceFiles(acceptance);
const harness = path.join(acceptance, 'harness');
const helpers = sourceFiles(harness);
const tests = [];

// An attachment's JSON row by exact name, or nothing. Never follows an attachment path.
function attachedRow(attachment, name) {
  if (
    !attachment ||
    typeof attachment !== 'object' ||
    attachment.name !== name ||
    attachment.contentType !== 'application/json' ||
    typeof attachment.body !== 'string' ||
    attachment.body.length > 1024
  )
    return;
  try {
    const bytes = Buffer.from(attachment.body, 'base64');
    if (bytes.length > 512 || bytes.toString('base64') !== attachment.body) return;
    return JSON.parse(bytes.toString('utf8'));
  } catch {
    return;
  }
}

// An independent boundary check of the harness's closed Live-status diagnostic: which state a page
// stayed in, whether its renderer frame existed, the tab's visibility and the cause its terminal
// notice names. Never page text.
function liveState(attachment) {
  const row = attachedRow(attachment, 'colab-live-state');
  const states = ['live', 'opening', 'stopped', 'reconnecting', 'archived', 'none', 'other'];
  const causes = [
    'access',
    'revoked',
    'expired',
    'mismatch',
    'unpaired',
    'gone',
    'session',
    'large',
    'capacity',
    'generic',
    'none',
    'other',
  ];
  if (
    !row ||
    typeof row !== 'object' ||
    Array.isArray(row) ||
    Object.keys(row).length !== 4 ||
    !states.includes(row.state) ||
    typeof row.frame !== 'boolean' ||
    !['visible', 'hidden'].includes(row.visibility) ||
    !causes.includes(row.ended)
  )
    return;
  return { state: row.state, frame: row.frame, visibility: row.visibility, ended: row.ended };
}

// This is an independent boundary check of the app's closed own-publication diagnostic.
// Never retain an attachment path, generic error text, record key/value or unknown field.
function ownPublication(attachment) {
  const row = attachedRow(attachment, 'colab-own-publication');
  if (!row) return;
  try {
    const fields = ['root', 'kind', 'streamId', 'submittedSeq', 'admittedSeq', 'leaderReceipt'];
    const kinds = {
      threads: ['thread'],
      intents: ['ask', 'attachment-publication', 'edit-request'],
      messages: [
        'comment',
        'ask-state',
        'thread-status',
        'thread-notification',
        'proposal-decision',
      ],
      replies: ['ask-reply'],
    };
    const seq = (value) =>
      typeof value === 'string' &&
      /^(0|[1-9][0-9]{0,19})$/.test(value) &&
      BigInt(value) <= 18446744073709551615n;
    if (
      !row ||
      typeof row !== 'object' ||
      Array.isArray(row) ||
      Object.keys(row).length !== fields.length ||
      fields.some((key) => !Object.hasOwn(row, key)) ||
      typeof row.root !== 'string' ||
      !Object.hasOwn(kinds, row.root) ||
      typeof row.kind !== 'string' ||
      (row.kind !== 'unknown' && !kinds[row.root].includes(row.kind)) ||
      typeof row.streamId !== 'string' ||
      !/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(row.streamId) ||
      (row.submittedSeq !== null && !seq(row.submittedSeq)) ||
      !seq(row.admittedSeq) ||
      typeof row.leaderReceipt !== 'boolean'
    )
      return;
    return {
      root: row.root,
      kind: row.kind,
      streamId: row.streamId,
      submittedSeq: row.submittedSeq,
      admittedSeq: row.admittedSeq,
      leaderReceipt: row.leaderReceipt,
    };
  } catch {
    return;
  }
}

// Retain only a closed failure phase, typed cause and elapsed duration for a block file.
function blockFileFailure(attachment) {
  const row = attachedRow(attachment, 'colab-block-file-failure');
  const codes = [
    'denied',
    'unavailable',
    'no-object-channel',
    'invalid',
    'conflict',
    'capacity',
    'too-large',
    'unknown',
    'gone',
    'not-found',
    'changed',
    'stale',
    'held',
    'not-applied',
    'other',
    'COLAB_STALE_BASE',
    'COLAB_UNAVAILABLE',
    'COLAB_CAPACITY',
    'COLAB_DENIED',
    'COLAB_CONFLICT',
    'COLAB_INVALID',
  ];
  if (
    !row ||
    typeof row !== 'object' ||
    Array.isArray(row) ||
    Object.keys(row).length !== 3 ||
    !['upload', 'publication'].includes(row.phase) ||
    !codes.includes(row.code) ||
    !Number.isSafeInteger(row.elapsedMs) ||
    row.elapsedMs < 0 ||
    row.elapsedMs > 240_000
  )
    return;
  return { phase: row.phase, code: row.code, elapsedMs: row.elapsedMs };
}

// Temporary #7830 and #8077. Only these five scalar fields may leave the private run.
const refusalCodes = [
  'none',
  'unavailable',
  'no-object-channel',
  'denied',
  'conflict',
  'invalid',
  'capacity',
  'unknown',
  'other',
];
function viewerPreview(attachment) {
  const row = attachedRow(attachment, 'colab-viewer-preview');
  if (!row || typeof row !== 'object' || Array.isArray(row) || Object.keys(row).length !== 5)
    return;
  const { load, visibility, mint, code, http } = row;
  if (
    !['first', 'reload'].includes(load) ||
    !['absent', 'hidden', 'visible', 'unknown'].includes(visibility) ||
    !['none', 'pending', 'minted', 'unavailable', 'refused', 'other'].includes(mint) ||
    !refusalCodes.includes(code) ||
    (code !== 'none') !== (mint === 'refused') ||
    !(
      ['none', 'pending', 'failed'].includes(http) ||
      (Number.isInteger(http) && http >= 100 && http <= 599)
    )
  )
    return;
  return { load, visibility, mint, code, http };
}

// A helper can also run during world setup or disposal. Only the scenario call
// in runWorld proves which phase called it. Read a fixed checkout path, never
// one supplied by a stack. A changed call site loses the exemption safely.
function scenarioCall(line) {
  if (!helpers.has('with-world.ts')) return false;
  const source = path.join(harness, 'with-world.ts');
  return (
    fs.readFileSync(source, 'utf8').split('\n')[line - 1]?.trim() ===
    'result = await scenario(world);'
  );
}

function helperCaller(result, specFile) {
  const { error, errorLocation: origin } = result;
  if (
    result.status !== 'failed' ||
    !Array.isArray(result.errors) ||
    result.errors.length !== 1 ||
    typeof error?.stack !== 'string' ||
    typeof error.message !== 'string' ||
    !error.message ||
    /(?:^|\n)\s*at /.test(error.message) ||
    !error.stack.startsWith(`${error.message}\n`) ||
    origin?.file !== path.join(harness, 'ask.ts') ||
    !helpers.has('ask.ts')
  )
    return;

  // The message may contain arbitrary output, including apparent stack frames.
  // Accept only complete V8 frames and a single, exact spec path throughout.
  let caller;
  let inScenario = false;
  const stack = error.stack.slice(error.message.length + 1);
  if (stack.length > 64 * 1024) return;
  const frames = stack.split('\n');
  for (const [index, frame] of frames.entries()) {
    const match = /^    at (?:(?:[\w. ]+) \((\/[^()]+)\)|(\/[^()]+))$/.exec(frame);
    const location = match && /^([^:]+):([1-9]\d*):([1-9]\d*)$/.exec(match[1] ?? match[2]);
    if (!location) return;
    const [, file, row, col] = location;
    const line = Number(row);
    const column = Number(col);
    if (!Number.isSafeInteger(line) || !Number.isSafeInteger(column)) return;
    if (index === 0) {
      if (
        !frame.startsWith('    at run (') ||
        file !== origin.file ||
        line !== origin.line ||
        column !== origin.column
      )
        return;
      continue;
    }
    // run also starts Core and Remote. Require its immediate caller to pass
    // the Pages binary at this exact source position. Never infer it from
    // command output, a different call on the line or a later spec frame.
    if (index === 1) {
      if (file !== specFile) return;
      const call = fs
        .readFileSync(specFile, 'utf8')
        .split('\n')
        [line - 1]?.slice(column - 1);
      if (!call?.startsWith('run(world, world.binaries.colab,')) return;
      caller = { file, line, column };
    }
    // No other launchers in the chain, including world.ts (tmt and startAgent).
    if (file === specFile) continue;
    if (file !== path.join(harness, 'with-world.ts')) return;
    if (frame.startsWith('    at runWorld (')) {
      if (!caller || inScenario || !scenarioCall(line)) return;
      inScenario = true;
    }
  }
  if (inScenario) return caller;
}

// Public diagnostics identify the checked-out assertion, never its private values.
function outcome(spec, result) {
  const value = { status: result.status, duration: result.duration };
  if (['failed', 'timedOut', 'interrupted'].includes(result.status)) {
    const attachments = Array.isArray(result.attachments) ? result.attachments : [];
    const diagnostics = attachments
      .slice(0, 64)
      .flatMap((attachment) => {
        const diagnostic = ownPublication(attachment);
        return diagnostic ? [diagnostic] : [];
      })
      .slice(0, 8);
    if (diagnostics.length) value.ownPublications = diagnostics;
    const states = attachments
      .slice(0, 64)
      .flatMap((attachment) => {
        const state = liveState(attachment);
        return state ? [state] : [];
      })
      .slice(0, 4);
    if (states.length) value.liveStates = states;
    const blockFile = attachments.slice(0, 64).map(blockFileFailure).find(Boolean);
    if (blockFile) value.blockFileFailure = blockFile;
    const preview = attachments.slice(0, 64).map(viewerPreview).find(Boolean);
    if (preview) value.viewerPreview = preview;
  }
  const name = path.basename(spec.file ?? '');
  if (!/^[a-z0-9-]+\.spec\.ts$/.test(name) || !sources.has(name)) return value;
  const specFile = path.join(acceptance, name);
  const location =
    result.errorLocation?.file === specFile ? result.errorLocation : helperCaller(result, specFile);
  if (
    !location ||
    location.file !== specFile ||
    !Number.isSafeInteger(location.line) ||
    location.line < 1 ||
    !Number.isSafeInteger(location.column) ||
    location.column < 1
  )
    return value;
  const timeout = /Timeout (\d+)ms exceeded/.exec(result.error?.message ?? '');
  const timeoutMs = timeout ? Number(timeout[1]) : 0;
  value.failure = {
    file: `acceptance/${name}`,
    line: location.line,
    column: location.column,
    ...(Number.isSafeInteger(timeoutMs) && timeoutMs > 0 && timeoutMs <= 1800000
      ? { timeoutMs }
      : {}),
  };
  return value;
}

// Playwright also prints a timeout when a locator assertion fails. Only the
// structured result distinguishes that wait from the test running out of time.
function namedCase(spec, test, value) {
  if (
    test.projectName !== 'acceptance' ||
    typeof spec.id !== 'string' ||
    !spec.id ||
    typeof spec.title !== 'string' ||
    !spec.title.trim() ||
    !/^(?:acceptance\/)?[a-z0-9-]+\.spec\.ts$/.test(spec.file) ||
    test.results.length !== 1
  )
    return false;
  const [result] = test.results;
  if (result.retry !== 0 || !Array.isArray(result.errors)) return false;
  if (test.status !== 'unexpected') return result.errors.length === 0;
  return (
    result.status === 'failed' &&
    result.errors.length === 1 &&
    typeof result.error?.message === 'string' &&
    Boolean(value.results[0].failure)
  );
}

const cases = new Set();
let stats;
function visit(suite) {
  for (const spec of suite.specs ?? []) {
    for (const test of spec.tests ?? []) {
      // The spec file lets shard weights be refitted from this public evidence alone.
      const name = path.basename(spec.file ?? '');
      const value = {
        title: spec.title,
        ...(/^[a-z0-9-]+\.spec\.ts$/.test(name) && sources.has(name)
          ? { file: `acceptance/${name}` }
          : {}),
        outcome: test.status,
        expectedStatus: test.expectedStatus,
        results: test.results.map((result) => outcome(spec, result)),
      };
      if (process.env.RELEASE_CUT && namedCase(spec, test, value)) cases.add(spec.id);
      tests.push(value);
      if (test.status === 'unexpected') console.log(JSON.stringify(value));
    }
  }
  for (const child of suite.suites ?? []) visit(child);
}

// A closed run verdict distinguishes an interrupted/missing report from an empty successful run.
let reportState = 'missing-report';
try {
  if (input && fs.existsSync(input)) {
    const report = JSON.parse(fs.readFileSync(input, 'utf8'));
    if (Array.isArray(report.errors) && report.errors.length === 0) stats = report.stats;
    if (!Array.isArray(report.suites)) throw new Error('Invalid report.');
    for (const suite of report.suites) visit(suite);
    reportState = tests.length ? 'complete' : 'empty-report';
    if (Array.isArray(report.errors) && report.errors.length) reportState = 'report-errors';
    if (tests.some((test) => test.results.some((result) => result.status === 'interrupted')))
      reportState = 'interrupted-report';
  }
} catch {
  reportState = 'malformed-report';
}
let executionState = 'missing-execution';
let exitCode;
try {
  const execution = JSON.parse(
    fs.readFileSync(
      path.join(process.env.RUNNER_TEMP, 'colab-acceptance-private/execution.json'),
      'utf8'
    )
  );
  if (
    ['running', 'deadline', 'interrupted', 'startup-failed', 'runner-failed'].includes(
      execution.state
    )
  )
    executionState = execution.state;
  else if (
    execution.state === 'completed' &&
    Number.isInteger(execution.exitCode) &&
    execution.exitCode >= 0 &&
    execution.exitCode <= 255
  ) {
    executionState = 'completed';
    exitCode = execution.exitCode;
  } else executionState = 'invalid-execution';
} catch {
  // Neither private parse errors nor unknown verdict fields belong in public evidence.
}
const incomplete = executionState !== 'completed' || reportState !== 'complete';
const failed = exitCode !== 0 || tests.some((test) => test.outcome === 'unexpected');
const run = {
  status: incomplete ? 'incomplete' : failed ? 'failed' : 'passed',
  reason: executionState !== 'completed' ? executionState : reportState,
};
const output = path.join(process.env.RUNNER_TEMP, 'colab-acceptance-results');
const shard = Number(process.env.ACCEPTANCE_SHARD);
const binding =
  !incomplete &&
  exitCode === 1 &&
  stats &&
  cases.size === tests.length &&
  Number.isInteger(shard) &&
  shard >= 1 &&
  shard <= ACCEPTANCE_SHARDS
    ? {
        sha: process.env.RELEASE_CUT,
        runId: process.env.GITHUB_RUN_ID,
        attempt: process.env.GITHUB_RUN_ATTEMPT,
        shard,
        files: acceptanceShardFiles(shard, ACCEPTANCE_SHARDS),
        expected: stats.expected,
        unexpected: stats.unexpected,
        skipped: stats.skipped,
        flaky: stats.flaky,
      }
    : undefined;
fs.mkdirSync(output, { recursive: true });
fs.writeFileSync(
  path.join(output, 'outcomes.json'),
  JSON.stringify({ run, tests, binding }, null, 2) + '\n'
);
if (run.status === 'incomplete') console.log(JSON.stringify({ run }));
process.exitCode = run.status === 'passed' ? 0 : 1;
