// Reviewed against the whole file. A new or unrecognized file can never exempt a product.
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';

const colabOnly = ['page'];
const withRemote = [...colabOnly, 'remote'];
// Add Core only for a cross-program contract proved here. Calling the CLI as setup is insufficient.
// None of these flows exercises Ops, Digest or the Herdr driver.
const withCore = [...withRemote, 'cli'];
export const SPEC_HOLDS = {
  'acceptance/agent-attachments.spec.ts': withRemote,
  'acceptance/agent-pages.spec.ts': withRemote,
  'acceptance/agent-status.spec.ts': withRemote,
  'acceptance/archived-topic.spec.ts': withRemote,
  'acceptance/archived-topics.spec.ts': withRemote,
  'acceptance/ask-again.spec.ts': withRemote,
  'acceptance/ask.spec.ts': withCore, // a question reaches the agent and tmt reply returns to the browser
  'acceptance/attachments.spec.ts': withRemote,
  'acceptance/block-draws.spec.ts': colabOnly,
  'acceptance/block-locks.spec.ts': withRemote,
  'acceptance/card-in-its-space.spec.ts': colabOnly,
  'acceptance/chat-order.spec.ts': withRemote,
  'acceptance/chat.spec.ts': withRemote,
  'acceptance/clock.spec.ts': withRemote,
  'acceptance/comment-button.spec.ts': colabOnly,
  'acceptance/connection-readmit.spec.ts': withRemote,
  'acceptance/connection-reconnect.spec.ts': withRemote,
  'acceptance/design-point-and-fix.spec.ts': withRemote,
  'acceptance/discussion.spec.ts': withRemote,
  'acceptance/document-images.spec.ts': withRemote,
  'acceptance/export.spec.ts': withRemote,
  'acceptance/harness.spec.ts': withRemote,
  'acceptance/hosted-routes.spec.ts': withRemote,
  'acceptance/kept-pages-serve.spec.ts': withRemote,
  'acceptance/kept-pages.spec.ts': withRemote,
  'acceptance/keys-in-order.spec.ts': withRemote,
  'acceptance/large-paste.spec.ts': withRemote,
  'acceptance/layout-shift.spec.ts': withRemote,
  'acceptance/left-page.spec.ts': withRemote,
  'acceptance/live-ui-world.spec.ts': withRemote,
  'acceptance/live-ui.spec.ts': withRemote,
  'acceptance/management.spec.ts': withRemote,
  'acceptance/mention-send.spec.ts': withCore, // one turn reaches live agents and the offline inbox once
  'acceptance/mockup-load.spec.ts': colabOnly,
  'acceptance/object-channel.spec.ts': withRemote,
  'acceptance/one-command.spec.ts': withCore, // installed upgrade hands the same link to the new CLI
  'acceptance/open-launch.spec.ts': withCore, // CLI opens an unpaired browser through Remote
  'acceptance/other-version.spec.ts': withRemote,
  'acceptance/owner-phone.spec.ts': withRemote,
  'acceptance/page-author.spec.ts': withRemote,
  'acceptance/page-check.spec.ts': withRemote,
  'acceptance/page-compact-own.spec.ts': withRemote,
  'acceptance/page-compact.spec.ts': withRemote,
  'acceptance/page-conversion.spec.ts': withCore, // conversion and restore preserve the stored page
  'acceptance/page-list-return.spec.ts': colabOnly,
  'acceptance/page-panels.spec.ts': withRemote,
  'acceptance/page-reentry.spec.ts': withRemote,
  'acceptance/page-revision-parity.spec.ts': withRemote,
  'acceptance/page-save.spec.ts': withRemote,
  'acceptance/page-size-create.spec.ts': withRemote,
  'acceptance/page-store.spec.ts': withRemote,
  'acceptance/popover.spec.ts': withRemote,
  'acceptance/projects.spec.ts': withRemote,
  'acceptance/quick-switcher.spec.ts': withRemote,
  'acceptance/reader.spec.ts': withRemote,
  'acceptance/reload-place.spec.ts': withRemote,
  'acceptance/remote-owner.spec.ts': withCore, // device removal during a cross-machine upload
  'acceptance/reply-notifications.spec.ts': withRemote,
  'acceptance/resources.spec.ts': withRemote,
  'acceptance/return-place.spec.ts': colabOnly,
  'acceptance/reviews.spec.ts': withRemote,
  'acceptance/serve-restart.spec.ts': withCore, // live client resumes a serve upgrade and sends once
  'acceptance/shell-readings.spec.ts': withRemote,
  'acceptance/short-links.spec.ts': withRemote,
  'acceptance/storage-lifecycle.spec.ts': withCore, // paired and revoked readers of persisted files
  'acceptance/structured-page-editing.spec.ts': withRemote,
  'acceptance/structured-page-questions.spec.ts': withRemote,
  'acceptance/structured-page-remote.spec.ts': withRemote,
  'acceptance/structured-page.spec.ts': withRemote,
  'acceptance/tab-place.spec.ts': withRemote,
  'acceptance/tab-switch-wait.spec.ts': withRemote,
  'acceptance/tab-update-marks.spec.ts': colabOnly,
  'acceptance/tabs.spec.ts': withCore, // session limit and revocation across active tabs
  'acceptance/talk-scope.spec.ts': withCore, // paired read access cannot send through Core
  'acceptance/team-work.spec.ts': withRemote,
  'acceptance/thread-status.spec.ts': withRemote,
  'acceptance/titles.spec.ts': withRemote,
  'acceptance/topic-alone.spec.ts': withCore, // topic and page turns reach only their own agent
  'acceptance/topic-archive.spec.ts': withRemote,
  'acceptance/topic-convert.spec.ts': withRemote,
  'acceptance/topic-link.spec.ts': withRemote,
  'acceptance/topic-undo.spec.ts': withRemote,
  'acceptance/typing-busy.spec.ts': colabOnly,
  'acceptance/undo-slow-line.spec.ts': withRemote,
  'acceptance/whiteboard-agent.spec.ts': withRemote,
  'acceptance/whiteboard-keep.spec.ts': withRemote,
  'acceptance/whiteboard-look.spec.ts': withRemote,
  'acceptance/whiteboard-pointer.spec.ts': colabOnly,
  'acceptance/whiteboard-store.spec.ts': withRemote,
  'acceptance/work-numbers.spec.ts': withRemote,
  'acceptance/work-panel.spec.ts': withRemote,
};

const positive = (n) => Number.isSafeInteger(n) && n > 0;

// Only fixed phrases from this module may reach the public hold reason.
class EvidenceError extends Error {}

function requireEvidence(condition, reason) {
  if (!condition) throw new EvidenceError(reason);
}

// A failed report step is expected: it propagates the failing suite's verdict.
// A setup, cleanup, upload or unrelated job failure cannot be attributed to a case.
function failedShards(run, jobs, required, shards) {
  requireEvidence(Array.isArray(jobs), 'missing job list');
  const failed = [];
  for (const name of required)
    requireEvidence(
      jobs.filter((job) => job.name === name).length === 1,
      'missing or repeated required job'
    );
  for (const job of jobs) {
    if (
      job.conclusion === 'success' ||
      (job.conclusion === 'skipped' && !required.includes(job.name))
    )
      continue;
    const shard = shards.indexOf(job.name) + 1;
    requireEvidence(shard, 'failure outside acceptance shards');
    requireEvidence(
      job.status === 'completed' &&
        job.conclusion === 'failure' &&
        job.run_id === run.id &&
        job.run_attempt === run.run_attempt &&
        job.head_sha === run.head_sha,
      'failed job does not match the run and attempt'
    );
    requireEvidence(Array.isArray(job.steps), 'missing job steps');
    const failures = job.steps.filter((step) => !['success', 'skipped'].includes(step.conclusion));
    requireEvidence(
      failures.length === 2 &&
        failures.every((step) => step.conclusion === 'failure') &&
        failures[0].name === 'Run this shard of the real-binary suite with one worker' &&
        failures[1].name === 'Retain only test outcomes without credentials or trace payloads',
      'unexpected failing steps'
    );
    for (const name of ['Verify checked out release cut', 'Upload public acceptance evidence'])
      requireEvidence(
        job.steps.some((step) => step.name === name && step.conclusion === 'success'),
        'missing successful cut verification or evidence upload'
      );
    failed.push(shard);
  }
  requireEvidence(failed.length, 'no failed acceptance shard');
  return failed;
}

function failuresOf(report, candidate, sha, shard) {
  const { binding, run, tests } = report ?? {};
  requireEvidence(run?.status === 'failed' && run.reason === 'complete', 'incomplete failed run');
  requireEvidence(binding, 'missing shard binding');
  requireEvidence(binding.sha === sha, 'wrong release cut');
  requireEvidence(binding.runId === String(candidate.id), 'wrong run');
  requireEvidence(binding.attempt === String(candidate.run_attempt), 'wrong attempt');
  requireEvidence(binding.shard === shard, 'wrong shard');
  requireEvidence(binding.flaky === 0, 'missing or nonzero flaky count');
  requireEvidence(Array.isArray(tests) && tests.length, 'missing cases');
  requireEvidence(Array.isArray(binding.files), 'missing shard file list');
  const files = new Set();
  const failures = new Set();
  const counts = { expected: 0, skipped: 0, unexpected: 0 };
  for (const { file, title, outcome, expectedStatus, results } of tests) {
    requireEvidence(typeof file === 'string' && Object.hasOwn(SPEC_HOLDS, file), 'unmapped spec');
    requireEvidence(
      typeof title === 'string' && title.trim() && Array.isArray(results) && results.length === 1,
      'missing case name or single result'
    );
    files.add(file);
    const [result] = results;
    requireEvidence(
      Number.isFinite(result?.duration) && result.duration >= 0,
      'invalid case duration'
    );
    if (outcome === 'unexpected') {
      const location = result.failure;
      requireEvidence(
        expectedStatus === 'passed' && result.status === 'failed',
        'unexpected case status'
      );
      requireEvidence(
        location?.file === file &&
          positive(location.line) &&
          positive(location.column) &&
          (location.timeoutMs === undefined ||
            (positive(location.timeoutMs) && location.timeoutMs <= 1800000)),
        'missing or invalid spec location'
      );
      failures.add(file);
    } else {
      requireEvidence(
        (outcome === 'expected' && expectedStatus === 'passed' && result.status === 'passed') ||
          (outcome === 'skipped' && expectedStatus === 'skipped' && result.status === 'skipped'),
        'unexpected case status'
      );
    }
    counts[outcome]++;
  }
  requireEvidence(failures.size, 'no named failure');
  requireEvidence(
    files.size === binding.files.length && [...files].every((file) => binding.files.includes(file)),
    'shard file list mismatch'
  );
  requireEvidence(
    Object.entries(counts).every(([key, count]) => binding[key] === count),
    'case totals mismatch'
  );
  return failures;
}

/** The gate calls this only for a finished failure on an admitted attempt. */
export function unaffectedByFailure({
  product,
  run,
  sha,
  required,
  shards,
  readJobs,
  readOutcomes,
}) {
  if (!['cli', 'remote', 'ops', 'digest', 'driver-herdr'].includes(product))
    return { reason: 'product requires a passing run' };
  let unavailable = 'job evidence unavailable';
  try {
    const failed = failedShards(run, readJobs(run), required, shards);
    unavailable = 'shard artifacts unavailable';
    const reports = readOutcomes(run, failed);
    requireEvidence(
      Array.isArray(reports) && reports.length === failed.length,
      'missing or extra shard reports'
    );
    unavailable = 'malformed shard report';
    const files = new Set();
    for (const [index, shard] of failed.entries()) {
      for (const file of failuresOf(reports[index], run, sha, shard)) {
        requireEvidence(!files.has(file), 'spec repeated across shards');
        files.add(file);
      }
    }
    if ([...files].some((file) => SPEC_HOLDS[file].includes(product)))
      return { reason: 'failed spec covers this product' };
    return { files: [...files].sort().join(', ') };
  } catch (error) {
    return { reason: error instanceof EvidenceError ? error.message : unavailable };
  }
}

// Never extract entries or execute cut code in the privileged decision job.
// Read only two bounded data members from the verified Actions ZIP.
const readReport = `import io, sys, zipfile
with zipfile.ZipFile(io.BytesIO(sys.stdin.buffer.read())) as archive:
    names = archive.namelist()
    if len(names) > 8 or len(names) != len(set(names)):
        sys.exit(1)
    def read(name, limit):
        entry = archive.getinfo(name)
        if (entry.file_size > limit or entry.compress_type not in (0, 8)
                or (entry.external_attr >> 16) & 0o170000 not in (0, 0o100000)):
            sys.exit(1)
        return archive.read(name)
    if read('tested-head.txt', 256) != ('pr-head: \\ntested-merge: ' + sys.argv[1] + '\\n').encode():
        sys.exit(1)
    sys.stdout.buffer.write(read('outcomes.json', 2 * 1024 * 1024))`;

export function readFailureReports(repository, run, sha, shards) {
  const maxBuffer = 2 * 1024 * 1024;
  const options = { maxBuffer, timeout: 15000, stdio: ['pipe', 'pipe', 'pipe'] };
  const read = (path) =>
    execFileSync(
      'gh',
      ['api', 'repos/' + repository + '/actions/' + path, '--allow-escape-sequences'],
      options
    );
  const page = JSON.parse(read('runs/' + run.id + '/artifacts?per_page=100'));
  requireEvidence(
    Array.isArray(page.artifacts) && page.total_count === page.artifacts.length,
    'incomplete artifact list'
  );
  return shards.map((shard) => {
    const rows = page.artifacts.filter((row) => row.name === 'colab-acceptance-results-' + shard);
    const [artifact] = rows;
    requireEvidence(rows.length === 1, 'missing or repeated shard artifact');
    requireEvidence(
      positive(artifact.id) &&
        artifact.expired === false &&
        artifact.workflow_run?.id === run.id &&
        artifact.workflow_run.head_sha === run.head_sha &&
        artifact.workflow_run.head_branch === 'main' &&
        positive(artifact.size_in_bytes) &&
        artifact.size_in_bytes <= maxBuffer,
      'invalid or expired shard artifact'
    );
    const zip = read('artifacts/' + artifact.id + '/zip');
    requireEvidence(
      zip.length === artifact.size_in_bytes &&
        'sha256:' + createHash('sha256').update(zip).digest('hex') === artifact.digest,
      'artifact size or digest mismatch'
    );
    try {
      return JSON.parse(
        execFileSync('python3', ['-I', '-c', readReport, sha], {
          ...options,
          input: zip,
          env: { PATH: process.env.PATH },
        })
      );
    } catch {
      throw new EvidenceError('could not verify tested head and public outcomes');
    }
  });
}
