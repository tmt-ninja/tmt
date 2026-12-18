import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import path from 'node:path';

// gh 2.107.0 sends this advisory even for a successful, read-only PR lookup.
// Match the entire block and the requested resource. Other diagnostics stay fatal.
function stripPullRequestHint(executable, args, stderr) {
  if (path.basename(executable) !== 'gh' || args[0] !== 'api') return stderr;
  const endpoint =
    args.length === 2
      ? args[1]
      : args.length === 4 && args[1] === '--method' && args[2] === 'GET'
        ? args[3]
        : '';
  const match = /^repos\/([\w.-]+\/[\w.-]+)\/pulls\/([1-9]\d*)(?:\/[\w-]+)?(?:\?[^#\s]+)?$/.exec(
    endpoint
  );
  if (!match) return stderr;
  const hint = [
    'hint: if you need to wait for this pull request to be reviewed, merged, or closed before continuing, use this instead of polling:',
    `    gh event listen --resource https://github.com/${match[1]}/pull/${match[2]} --event com.github.pull_request.review.submitted.v1,com.github.pull_request.state.changed.v1`,
    '  - It prints the first event as a JSON line on stdout and exits; run it again to wait for the next one.',
    '  - Add `--timeout` to stop waiting after a while, for example `--timeout 30m`; it then exits with status 8.',
    '  - Events carry no details; read the pull request to see what changed.',
    '  - It misses changes made before it starts, so read the pull request once it is running.',
    '  - See `gh event listen --help` for other event types.',
    '',
  ].join('\n');
  const start = stderr.indexOf(hint);
  if (start < 0 || (start > 0 && stderr[start - 1] !== '\n')) return stderr;
  return stderr.slice(0, start) + stderr.slice(start + hint.length);
}

/** Bounded process contract shared by packed CLI and storage verification. */
export function runPackedCommand(
  executable,
  args,
  {
    cwd,
    env,
    input,
    expectedStatus = 0,
    timeoutMs = 10_000,
    isolateProcessGroup = true,
    maxBuffer = 2 * 1024 * 1024,
  }
) {
  assert(
    Number.isSafeInteger(maxBuffer) && maxBuffer > 0 && maxBuffer <= 16 * 1024 * 1024,
    'Packed command output bound must be positive and at most 16 MiB'
  );
  const result = spawnSync(executable, args, {
    cwd,
    env,
    encoding: 'utf8',
    input,
    stdio: [input === undefined ? 'ignore' : 'pipe', 'pipe', 'pipe'],
    timeout: timeoutMs,
    killSignal: 'SIGKILL',
    detached: isolateProcessGroup,
    maxBuffer,
  });
  // The verifier owns this process group, including wrapper/probe children.
  // Kill remaining descendants before its temporary home can be removed.
  if (result.pid && isolateProcessGroup) {
    try {
      process.kill(-result.pid, 'SIGKILL');
    } catch (error) {
      // spawnSync reaps its direct child before returning a terminated result.
      // Darwin can deny a signal to an exiting group; only observed absence
      // after direct termination excuses that denial, never a successful wait alone.
      let absent = error.code === 'ESRCH';
      const closed = Number.isInteger(result.status) || typeof result.signal === 'string';
      if (error.code === 'EPERM' && closed) {
        // Darwin keeps denying an exiting group for a few milliseconds; a live one fails at once.
        const deadline = performance.now() + 1_000;
        let exiting = true;
        while (exiting) {
          exiting = false;
          try {
            process.kill(-result.pid, 0);
          } catch (inspectionError) {
            absent = inspectionError.code === 'ESRCH';
            exiting = inspectionError.code === 'EPERM' && performance.now() < deadline;
          }
          if (exiting) Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 2);
        }
      }
      if (!absent) throw error;
    }
  }
  if (result.error) throw result.error;
  const command = bounded([executable, ...args].join(' '), 300);
  assert.equal(result.signal, null, `Packed command terminated: ${result.signal}: ${command}`);
  // The first line carries the cause, because the release hold reason keeps only that line. A CLI
  // run with `--json` reports its error on stdout, so the failure shows both streams.
  const failure = (what, streams) => {
    const error = new assert.AssertionError({
      message:
        `Packed command ${what}: ${shortName(executable, args)}${firstDetail(result.stdout, result.stderr)}\n` +
        `command: ${command}\n${streams}`,
    });
    // Structured streams let callers classify a failure without parsing truncated log text.
    error.cause = { status: result.status, stdout: result.stdout, stderr: result.stderr };
    throw error;
  };
  if (result.status !== expectedStatus) {
    failure(
      `failed (exited ${result.status}, expected ${expectedStatus})`,
      `stdout: ${bounded(result.stdout)}\nstderr: ${bounded(result.stderr)}`
    );
  }
  if (result.status === 0 && result.stderr !== '') {
    result.stderr = stripPullRequestHint(executable, args, result.stderr);
  }
  if (result.stderr !== '') {
    failure('emitted unexpected diagnostics', `stderr: ${bounded(result.stderr)}`);
  }
  return result.stdout;
}

/** `text` cut to `limit` characters, so a failure message stays readable. */
function bounded(text, limit = 2000) {
  return text.length > limit ? `${text.slice(0, limit)}... (${text.length} characters)` : text;
}

/** The executable's name and its leading subcommand words (at most three): `tmt extension install`. */
function shortName(executable, args) {
  const words = [];
  for (const arg of args) {
    if (arg.startsWith('-') || words.length === 3) break;
    words.push(arg);
  }
  return [path.basename(executable), ...words].join(' ');
}

/** `: ` and the first line the command said about the failure (its `--json` error first), or ''. */
function firstDetail(stdout, stderr) {
  let jsonError = '';
  try {
    const message = JSON.parse(stdout)?.error?.message;
    if (typeof message === 'string') jsonError = message;
  } catch {
    // Not JSON: the streams below are the detail.
  }
  const line = [jsonError, stderr, stdout]
    .flatMap((text) => text.split('\n'))
    .map((text) => text.trim())
    .find((text) => text !== '');
  return line === undefined ? '' : `: ${bounded(line, 160)}`;
}
