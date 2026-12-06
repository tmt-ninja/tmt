#!/usr/bin/env node

// A stand-in for Claude Code 2.1.285 with development-channel support, for the
// claude-channel E2E scenario. It is not a provider test: it plays only the MCP
// client side Claude plays for a stdio channel server, and records what reaches
// it as a channel notification versus what is typed or pasted into its terminal.
//
// Environment (all set by the scenario):
//   MOCK_CHANNEL_LOG       JSON-lines event log (required)
//   MOCK_VERSION           the `--version` line (default `2.1.285 (Claude Code)`)
//   MOCK_HANDSHAKE         complete (default) | delay | never
//   MOCK_HANDSHAKE_DELAY_MS  for `delay`
//   MOCK_AUTOREPLY=1       answer a channel request with `tmt reply`
//   MOCK_RESULT_ON_HINT=1  on a reply hint, read the durable response row as the
//                          notice arrives, before it is logged (read-only SQL on
//                          MOCK_DB, no TMT command)
//   MOCK_REQUEST_ON_WAKE=1 on a request wake, read the durable request row at that
//                          moment (read-only SQL on MOCK_DB, no TMT command)
//   MOCK_DB                the TMT database, for MOCK_RESULT_ON_HINT and MOCK_REQUEST_ON_WAKE
//   MOCK_STALL_FIRST_CHANNEL_MS  block the mock once, right after it logs its first channel
//                          notice, as if it were descheduled under CI load
//   MOCK_TURN_TRANSCRIPT   private telemetry fixture; prompt follows SessionStart,
//                          then `<log>.stop-turn` explicitly releases one Stop. The
//                          mock logs `stop-hook-exited` when the hook exits and
//                          `turn-recorded` only after the queued Stop is applied
//   TMT_TEST_HOOK_QUEUE_SCHEMA  the queue schema, set by the Rust fixture parent;
//                          required by that Stop only
// Digest steps (`<log>.digest-step`, MOCK_LAUNCH_HOOKS=1) emit one installed-hook Stop:
//   message / continuationMessage  the Stop's and the continuation Stop's last_assistant_message
//   transcript                     the Stop's transcript_path
//   prompt: true                   a UserPromptSubmit instead (starts the next turn)
//   promptText                     optional provider prompt for that UserPromptSubmit
// Control files next to the log: `<log>.kill-server` kills the channel server
// (a crash while the session lives), `<log>.quit` ends the mock cleanly.

import Database from 'better-sqlite3';
import fs from 'node:fs';
import { execFile, spawn } from 'node:child_process';
import readline from 'node:readline';
import net from 'node:net';
import { resolveCliExecutables } from '../support/cli-executable.mjs';
import { hookResult, waitForLifecycle } from './mock-claude-lifecycle.mjs';

const args = process.argv.slice(2);
const version = process.env.MOCK_VERSION ?? '2.1.285 (Claude Code)';
if (args.includes('--version')) {
  process.stdout.write(`${version}\n`);
  process.exit(0);
}

const logPath = process.env.MOCK_CHANNEL_LOG;
if (!logPath) throw new Error('MOCK_CHANNEL_LOG is required.');
const log = (event) =>
  fs.appendFileSync(logPath, `${JSON.stringify({ ...event, pid: process.pid })}\n`);
const handshake = process.env.MOCK_HANDSHAKE ?? 'complete';
const { peer } = resolveCliExecutables();
const peerCompletions = new Set();
let stopping = false;

// A mock-owned hook/reply can write fixture state after its caller disappears.
// Retain close receipts until graceful shutdown has settled every peer.
function execPeer(args, callback) {
  const child = execFile(peer.executable, [...peer.args, ...args], { env: process.env }, callback);
  const closed = new Promise((resolve) => child.once('close', resolve));
  peerCompletions.add(closed);
  void closed.then(() => peerCompletions.delete(closed));
  return child;
}

// Stop only queues its capture; a finite flusher applies it after the hook exits
// (#5417). The queue acknowledgment follows the capture and its usage follow-up.
function waitForQueuedStop() {
  const schema = process.env.TMT_TEST_HOOK_QUEUE_SCHEMA;
  const directory = process.env.TMT_HOME;
  if (!schema || !directory)
    return Promise.reject(new Error('A turn Stop needs TMT_TEST_HOOK_QUEUE_SCHEMA and TMT_HOME.'));
  const helper = new URL('../support/wait-hook-flush.mjs', import.meta.url).pathname;
  return new Promise((resolve, reject) => {
    execFile(process.execPath, [helper, directory, schema], (error, _stdout, stderr) => {
      if (!error) return resolve();
      let pending;
      try {
        const queue = new Database(`${directory}/hook-writes.db`, {
          readonly: true,
          fileMustExist: true,
        });
        try {
          pending = queue.prepare('SELECT count(*) AS n FROM hook_writes').get().n;
        } finally {
          queue.close();
        }
      } catch (cause) {
        pending = `unavailable: ${cause.message}`;
      }
      reject(
        new Error(
          `The queued Stop was not acknowledged (pending ${pending}): ${String(stderr).slice(-2000)}`
        )
      );
    });
  });
}

function emitHook(payload, event) {
  if (stopping) return Promise.reject(new Error('fixture shutdown already started'));
  if (process.env.MOCK_LAUNCH_HOOKS === '1') return emitInstalledHooks(payload, event);
  return new Promise((resolve, reject) => {
    const child = execPeer(['__hook', 'claude'], (error, stdout, stderr) => {
      try {
        const result = hookResult(error, stdout, stderr);
        if (result.diagnostic)
          log({
            event: 'hook-diagnostic',
            hookEvent: payload.hook_event_name,
            message: result.diagnostic,
          });
        log({ event, stdout: result.stdout });
        resolve();
      } catch (error) {
        reject(error);
      }
    });
    child.stdin.end(JSON.stringify(payload));
  });
}

// Linux-only negative handoff fixture. An empty pipe with exactly 4096 bytes
// capacity is left unread until the real generated hook exits. A larger JSON
// response therefore publishes a prefix, exhausts its own deadline, and leaves
// the sealed attempt uncertain/claimed. It reports the published byte count and
// whether it parsed as JSON; the test asserts both. The fixture owns and reaps its child;
// it never substitutes a settlement or changes the product work budget.
const partialDigestHandoff = `
import fcntl, json, os, signal, subprocess, sys
payload = sys.stdin.buffer.read()
read, write = os.pipe()
assert fcntl.fcntl(write, fcntl.F_SETPIPE_SZ, 4096) == 4096
child = None
try:
    child = subprocess.Popen(['/bin/sh', '-c', 'exec ' + sys.argv[1]], stdin=subprocess.PIPE,
                             stdout=write, stderr=subprocess.PIPE, start_new_session=True)
    os.close(write)
    write = None
    _, error = child.communicate(payload, timeout=5)
    if error or child.returncode != 0:
        raise RuntimeError('generated Digest hook failed')
    chunks = []
    while True:
        chunk = os.read(read, 4096)
        if not chunk:
            break
        chunks.append(chunk)
    published = b''.join(chunks)
    try:
        json.loads(published)
        complete = True
    except (ValueError, UnicodeDecodeError):
        complete = False
    # Report, do not assert: the test names a short or complete publication.
    print(json.dumps({'partialBytes':len(published), 'complete':complete, 'code':child.returncode}))
finally:
    if child is not None and child.poll() is None:
        os.killpg(child.pid, signal.SIGKILL)
        child.wait()
    if write is not None:
        os.close(write)
    os.close(read)
`;

// Digest scenarios execute the actual per-launch configuration. Other channel
// scenarios deliberately retain their observation-only fake provider contract.
async function emitInstalledHooks(
  payload,
  event,
  rejectDigestOutput = false,
  partialOutput = false,
  continuationMessage = undefined
) {
  const index = args.indexOf('--settings');
  if (index < 0) throw new Error('tmt run did not install launch settings');
  const globalFile = `${process.env.CLAUDE_CONFIG_DIR ?? `${process.env.HOME}/.claude`}/settings.json`;
  const global = fs.existsSync(globalFile) ? JSON.parse(fs.readFileSync(globalFile, 'utf8')) : {};
  const inline = JSON.parse(args[index + 1]);
  const commands = new Set(
    [global, inline].flatMap((settings) =>
      (settings.hooks?.[payload.hook_event_name] ?? []).flatMap((entry) =>
        entry.hooks.map((hook) =>
          process.env.MOCK_LEGACY_HOOKS === '1'
            ? hook.command.replace(' __digest-hook ', ' __focus-hook ')
            : hook.command
        )
      )
    )
  );
  const outputs = await Promise.all(
    [...commands].map(
      (command) =>
        new Promise((resolve, reject) => {
          const effectiveCommand =
            rejectDigestOutput && command.includes(' __digest-hook ')
              ? `${command} >/dev/full`
              : command;
          const partial = partialOutput && command.includes(' __digest-hook ');
          const child = execFile(
            partial ? 'python3' : '/bin/sh',
            partial ? ['-c', partialDigestHandoff, command] : ['-c', effectiveCommand],
            { env: process.env },
            (error, stdout, stderr) => {
              try {
                // Record process facts even if hookResult rejects. Never add command or body text.
                log({
                  event: 'hook-outcome',
                  hookEvent: payload.hook_event_name,
                  ok: !error,
                  exitCode: typeof error?.code === 'number' ? error.code : error ? undefined : 0,
                  signal: error?.signal,
                  stdoutBytes: Buffer.byteLength(stdout),
                  stderrBytes: Buffer.byteLength(stderr),
                });
                const result = hookResult(error, stdout, stderr);
                if (result.diagnostic)
                  log({
                    event: 'hook-diagnostic',
                    hookEvent: payload.hook_event_name,
                    message: result.diagnostic,
                  });
                log({
                  event: 'installed-hook',
                  hookEvent: payload.hook_event_name,
                  command,
                  stdout,
                });
                if (partial) {
                  log({ event: 'digest-partial-handoff', ...JSON.parse(stdout) });
                  resolve('');
                } else resolve(stdout);
              } catch (error) {
                reject(error);
              }
            }
          );
          const closed = new Promise((resolve) => child.once('close', resolve));
          peerCompletions.add(closed);
          void closed.then(() => peerCompletions.delete(closed));
          child.stdin.end(JSON.stringify(payload));
        })
    )
  );
  const continuations = outputs
    .filter(Boolean)
    .map((text) => JSON.parse(text))
    .filter((value) => value.decision === 'block');
  log({ event, stdout: outputs.join('') });
  for (const continuation of continuations) {
    log({ event: 'digest-continuation', reason: continuation.reason });
    // The provider's causal continuation invokes Stop again with its loop guard.
    // That second event must not claim a later arrival or repeat the batch.
    await emitInstalledHooks(
      {
        ...payload,
        stop_hook_active: true,
        ...(continuationMessage === undefined
          ? {}
          : { last_assistant_message: continuationMessage }),
      },
      'recursive-stop'
    );
  }
}

// The durable response a reply hint points at, or undefined: a notice whose first line
// ends in its request's correlation token and whose request already has a stored final.
// A reply shown with its body ends in the full request ID; one without a body ends in
// `tmt result <operand>` (#6985).
function readHintResponse(content) {
  const token = /(?:\btmt result (\S+)| · (req_[0-9a-f-]{36}))$/.exec(content.split('\n')[0]);
  if (!token) return undefined;
  const hint = [token[0], token[1] ?? token[2]];
  // The response is committed before the hint is sent, so the row exists by
  // the time the hint first reaches the provider. Read-only, no side effects.
  const database = new Database(process.env.MOCK_DB, { readonly: true });
  try {
    // Correlate a short result operand independently against request IDs,
    // with exact IDs taking precedence. A timeout also carries a result
    // command; it must not manufacture response evidence before a final.
    const ids = database
      .prepare(
        'SELECT request_id FROM request_attempts WHERE request_id = ? OR substr(request_id, 1, 12) = ?'
      )
      .all(hint[1], /^[0-9a-f]{8}$/.test(hint[1]) ? `req_${hint[1]}` : '');
    const exact = ids.find((row) => row.request_id === hint[1]);
    const selected = exact ?? (ids.length === 1 ? ids[0] : undefined);
    if (!selected) return undefined;
    const row = database
      .prepare('SELECT body FROM request_responses WHERE request_id = ?')
      .get(selected.request_id);
    return row ? { requestId: selected.request_id, body: row.body } : undefined;
  } finally {
    database.close();
  }
}

let turnReady = false;
let turnSubmitted = false;
let digestStepRunning = false;
let stalled = false;

let server;
let serverClosed;
const configIndex = args.indexOf('--mcp-config');
if (configIndex >= 0) {
  const flagIndex = args.indexOf('--dangerously-load-development-channels');
  const config = JSON.parse(args[configIndex + 1]);
  const { command, args: serverArgs } = config.mcpServers.tmt;
  log({
    event: 'launch',
    channel: flagIndex >= 0 ? args[flagIndex + 1] : null,
    strictMcpConfig: args.includes('--strict-mcp-config'),
    serverArgs,
  });
  if (process.env.TMT_TEST_CLAUDE_MCP_SOCKET) {
    // The native fixture owns the actual MCP child, matching the admitted
    // provider incarnation. This socket forwards only its real stdio bytes.
    const socket = net.createConnection(process.env.TMT_TEST_CLAUDE_MCP_SOCKET);
    server = { stdin: socket, stdout: socket };
    serverClosed = new Promise((resolve) => socket.once('close', resolve));
  } else {
    server = spawn(command, serverArgs, { stdio: ['pipe', 'pipe', 'inherit'], env: process.env });
    server.on('exit', (code, signal) => log({ event: 'server-exit', code, signal }));
    serverClosed = new Promise((resolve) => server.once('close', resolve));
  }
  const send = (message) => server.stdin.write(`${JSON.stringify(message)}\n`);
  const announce = () => {
    send({ jsonrpc: '2.0', method: 'notifications/initialized' });
    log({ event: 'initialized-sent' });
  };
  readline.createInterface({ input: server.stdout }).on('line', (line) => {
    const message = JSON.parse(line);
    if (message.id === 1) {
      log({ event: 'initialize-result', capabilities: message.result.capabilities });
      if (handshake === 'complete') announce();
      if (handshake === 'delay') {
        setTimeout(announce, Number(process.env.MOCK_HANDSHAKE_DELAY_MS ?? 1000));
      }
      return;
    }
    if (message.method === 'notifications/claude/channel') {
      const content = message.params.content;
      // Read as the notice arrives, before it is logged: whoever sees the notice
      // logged may answer at once, and that must not change what this notice found.
      const hintResponse =
        process.env.MOCK_RESULT_ON_HINT === '1' ? readHintResponse(content) : undefined;
      log({ event: 'channel', content });
      const stall = Number(process.env.MOCK_STALL_FIRST_CHANNEL_MS ?? 0);
      if (stall > 0 && !stalled) {
        stalled = true;
        Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, stall);
      }
      const reply = /tmt reply (\S+) --receipt (\S+) --message <text>/.exec(content);
      if (process.env.MOCK_AUTOREPLY === '1' && reply) {
        execPeer(
          ['reply', reply[1], '--receipt', reply[2], '--message', 'channel-ok', '--json'],
          (error, stdout, stderr) =>
            log({
              event: 'reply',
              ok: error === null,
              requestId: reply[1],
              status: error === null ? 0 : (error.code ?? null),
              signal: error?.signal ?? null,
              stderr,
              stdout,
            })
        );
      }
      const wake = /\breq_[0-9a-f-]{36}\b/.exec(content);
      if (process.env.MOCK_REQUEST_ON_WAKE === '1' && wake) {
        // A request is committed to the recipient's inbox before it is announced.
        const database = new Database(process.env.MOCK_DB, { readonly: true });
        try {
          const row = database
            .prepare('SELECT message_text FROM request_attempts WHERE request_id = ?')
            .get(wake[0]);
          log({
            event: 'wake-request',
            requestId: wake[0],
            messageText: row?.message_text ?? null,
          });
        } finally {
          database.close();
        }
      }
      if (hintResponse) log({ event: 'hint-response', ...hintResponse });
    }
  });
  send({
    jsonrpc: '2.0',
    id: 1,
    method: 'initialize',
    params: {
      protocolVersion: '2025-11-25',
      capabilities: {},
      clientInfo: { name: 'claude-code', version: version.split(' ')[0] },
    },
  });
} else {
  log({ event: 'launch', channel: null });
}

// What is typed or pasted into the terminal is a paste, whatever else happens. Claude
// submits a typed line as the next prompt; for a TMT Digest wake line the mock does the
// same, so the installed UserPromptSubmit hook hands the checklist over (#6985).
readline.createInterface({ input: process.stdin }).on('line', (line) => {
  log({ event: 'paste', line });
  if (!line.startsWith('▚ TMT Digest · ') || !args.includes('--settings')) return;
  void emitInstalledHooks(
    {
      hook_event_name: 'UserPromptSubmit',
      session_id: process.env.MOCK_SESSION_ID,
      ...(process.env.MOCK_TURN_TRANSCRIPT
        ? { transcript_path: process.env.MOCK_TURN_TRANSCRIPT }
        : {}),
      prompt: line,
    },
    'wake-line-submitted'
  ).catch((error) => {
    log({ event: 'hook-error', message: error.message });
    process.exitCode = 1;
  });
});

const control = setInterval(() => {
  if (fs.existsSync(`${logPath}.quit`)) stopping = true;
  if (fs.existsSync(`${logPath}.kill-server`)) {
    fs.rmSync(`${logPath}.kill-server`);
    server?.kill('SIGKILL');
  }
  if (
    !stopping &&
    turnReady &&
    !digestStepRunning &&
    process.env.MOCK_LAUNCH_HOOKS === '1' &&
    fs.existsSync(`${logPath}.digest-step`)
  ) {
    const step = JSON.parse(fs.readFileSync(`${logPath}.digest-step`, 'utf8'));
    fs.rmSync(`${logPath}.digest-step`);
    digestStepRunning = true;
    void emitInstalledHooks(
      step.prompt === true
        ? {
            hook_event_name: 'UserPromptSubmit',
            session_id: step.session ?? process.env.MOCK_SESSION_ID,
            transcript_path: step.transcript,
            ...(step.promptText === undefined ? {} : { prompt: step.promptText }),
          }
        : {
            hook_event_name: 'Stop',
            session_id: step.session ?? process.env.MOCK_SESSION_ID,
            stop_hook_active: step.active ?? false,
            ...(step.transcript === undefined ? {} : { transcript_path: step.transcript }),
            ...(step.message === undefined ? {} : { last_assistant_message: step.message }),
          },
      step.event,
      step.rejectDigestOutput === true,
      step.partialDigestOutput === true,
      step.continuationMessage
    )
      .catch((error) => {
        log({ event: 'hook-error', message: error.message });
        process.exitCode = 1;
      })
      .finally(() => {
        digestStepRunning = false;
      });
  }
  if (!stopping && turnReady && !turnSubmitted && fs.existsSync(`${logPath}.stop-turn`)) {
    turnSubmitted = true;
    void emitHook(
      {
        hook_event_name: 'Stop',
        session_id: process.env.MOCK_SESSION_ID,
        transcript_path: process.env.MOCK_TURN_TRANSCRIPT,
        ...(process.env.MOCK_LAUNCH_HOOKS === '1' ? { stop_hook_active: false } : {}),
      },
      'stop-hook-exited'
    )
      .then(waitForQueuedStop)
      .then(() => log({ event: 'turn-recorded' }))
      .catch((error) => {
        log({ event: 'hook-error', message: error.message });
        process.exitCode = 1;
      });
  }
  if (fs.existsSync(`${logPath}.quit`)) {
    clearInterval(control);
    log({ event: 'shutdown-start' });
    server?.stdin.end();
    // No new channel callbacks can start peers after the server's streams close.
    void Promise.resolve(serverClosed)
      .then(() => Promise.all(peerCompletions))
      .then(() => {
        log({ event: 'stopped' });
        process.exit(process.exitCode ?? 0);
      });
  }
}, 50);
log({ event: 'started', args });

// Opt-in lifecycle scenario: the native parent is the real observed runtime.
// Wait for its admission, then emit the provider's start payload.
if (process.env.MOCK_SESSION_ID) {
  const deadline = Date.now() + 10_000;
  const attach = async () => {
    await waitForLifecycle(
      process.env.MOCK_DB,
      process.ppid,
      process.env.MOCK_SESSION_ID,
      'running',
      deadline
    );
    const payload = {
      hook_event_name: 'SessionStart',
      source: args.includes('--resume') ? 'resume' : 'startup',
      session_id: process.env.MOCK_SESSION_ID,
      model: 'model-a',
      ...(process.env.MOCK_TURN_TRANSCRIPT
        ? { transcript_path: process.env.MOCK_TURN_TRANSCRIPT }
        : {}),
    };
    await emitHook(payload, 'hook-recorded');
    await waitForLifecycle(
      process.env.MOCK_DB,
      process.ppid,
      process.env.MOCK_SESSION_ID,
      'started',
      deadline
    );
    if (process.env.MOCK_TURN_TRANSCRIPT || process.env.MOCK_LAUNCH_HOOKS === '1') {
      await emitHook({ ...payload, hook_event_name: 'UserPromptSubmit' }, 'prompt-hook-completed');
      await waitForLifecycle(
        process.env.MOCK_DB,
        process.ppid,
        process.env.MOCK_SESSION_ID,
        'working',
        deadline
      );
      log({ event: 'prompt-recorded' });
      turnReady = true;
    }
  };
  attach().catch((error) => {
    log({ event: 'hook-error', message: error.message });
    process.exitCode = 1;
  });
}
