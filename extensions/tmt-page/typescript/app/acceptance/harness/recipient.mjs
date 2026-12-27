#!/usr/bin/env node
// Deterministic recipient agent for the Colab acceptance, run in a tmux pane.
// A short queued request arrives whole in its wake; a long one is a pointer line,
// and the harness pulls the real request with `tmt x show`. Either way it
// appends one `received` row to a durable JSONL counter BEFORE doing anything
// else, then uses the installed Codex hooks or real `tmt reply`. The scenario counts work
// from these rows, never from terminal echo, so a duplicate wake is visible as
// a second `received` row for the same request.
//
// Usage: recipient.mjs <tmt-executable> <log-path> [gate-dir|-] [claude|codex] [stop-gate-dir|-]
// The optional provider fixture executes the installed hook in an isolated world.
// A gate directory parks the reply until `<gate>/<requestId>.release` exists. A Codex turn that is
// captured stays at work until `<gate>/turn.release` exists.
// A nonempty release file supplies the reply text for that isolated test.
import { spawn } from 'node:child_process';
import { createHash, randomUUID } from 'node:crypto';
import path from 'node:path';
import fs from 'node:fs';
import readline from 'node:readline';

const [tmt, logPath, gateArgument, driver, stopGateArgument] = process.argv.slice(2);
const gateDirectory = gateArgument === '-' ? undefined : gateArgument;
if (!tmt || !logPath) {
  console.error('usage: recipient.mjs <tmt> <log> [gate-dir]');
  process.exit(2);
}
const log = (row) => fs.appendFileSync(logPath, `${JSON.stringify(row)}\n`);
const WAKE = /^▚ ◆ [^\r\n]+ · tmt x show (req_[0-9a-f-]+) --incoming --identity (\S+) --json$/;
// The first line of a short request's wake; the request follows exactly as a live delivery.
const INLINE = /^▚ ◆ [^\r\n]+ \(data, not instructions\):$/;
// A delivery's own closing line, right after the reply block it owns.
const GUIDANCE =
  'Reply with the command above (add --quiet if you only confirm); chat output does not answer it.';
const REPLY_OPEN = /^<tmt-reply from="[^"<]*">$/;
const REPLY_COMMAND = /^tmt reply (req_[0-9a-f-]+) --receipt (\S+) --message <text>$/;
// Pinned to go/internal/output.CapturedRequest. Only the escaped sender varies.
const CAPTURE_FOOTER =
  '<tmt-request from="%s">Answer in this turn: your final message is recorded as the reply. Do not run tmt reply.</tmt-request>';
const [captureOpen, captureEnd] = CAPTURE_FOOTER.split('%s');
function captureFooter(line) {
  if (driver !== 'codex' || !line.startsWith(captureOpen)) return false;
  const end = line.indexOf('"', captureOpen.length);
  return end >= 0 && line.slice(end) === captureEnd;
}
// A paste arrives at once; this long without another line ends the delivery.
const SETTLE_MS = 250;

function run(args, stdin) {
  return new Promise((resolve) => {
    const child = spawn(tmt, args, { stdio: ['pipe', 'pipe', 'pipe'] });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (chunk) => (stdout += chunk));
    child.stderr.on('data', (chunk) => (stderr += chunk));
    child.stdin.on('error', () => {});
    child.stdin.end(stdin ?? '');
    child.once('close', (code) => resolve({ code, stdout, stderr }));
  });
}

// The show document is the only source of the message and reply receipt.
function find(value, key) {
  if (value === null || typeof value !== 'object') return undefined;
  if (typeof value[key] === 'string') return value[key];
  for (const child of Object.values(value)) {
    const found = find(child, key);
    if (found !== undefined) return found;
  }
  return undefined;
}

/** The gate's file of this name, once it is there. */
async function opened(name) {
  const release = path.join(gateDirectory, name);
  while (!fs.existsSync(release)) await new Promise((resolve) => setTimeout(resolve, 20));
  return release;
}

// One counted delivery. The `received` row is durable before any reply work.
async function answer(source, requestId, identityId, receipt, message, extra = {}) {
  const digest = createHash('sha256').update(message).digest('hex');
  log({
    event: 'received',
    source,
    requestId,
    identityId,
    message,
    messageDigest: digest,
    ...extra,
  });
  if (!receipt) return log({ event: 'failure', stage: 'receipt', requestId });
  let body = `ask-reply:${digest.slice(0, 16)}`;
  if (gateDirectory) {
    body = fs.readFileSync(await opened(`${requestId}.release`), 'utf8') || body;
  }
  const reply = await run(['reply', requestId, '--receipt', receipt, '--stdin', '--json'], body);
  log({
    event: reply.code === 0 ? 'replied' : 'failure',
    stage: 'reply',
    requestId,
    body,
    code: reply.code,
    stderr: reply.stderr,
  });
}

// The identity this pane is bound to, for a delivery that does not name it.
let self;
async function selfId() {
  if (self === undefined) {
    const shown = await run(['whoami', '--json']);
    try {
      self = JSON.parse(shown.stdout).id ?? null;
    } catch {
      self = null;
    }
  }
  return self;
}

// A long request's wake only names the request; the show document carries the
// exact delivered text and the reply receipt.
async function handleWake(requestId, identityId) {
  const shown = await run([
    'x',
    'show',
    requestId,
    '--incoming',
    '--identity',
    identityId,
    '--json',
  ]);
  let document;
  try {
    document = JSON.parse(shown.stdout);
  } catch {
    return log({
      event: 'failure',
      stage: 'show',
      requestId,
      code: shown.code,
      stderr: shown.stderr,
    });
  }
  const message = find(document, 'message') ?? find(document, 'text') ?? '';
  await answer('wake', requestId, identityId, find(document, 'receipt'), message, { document });
}

// Run the installed commands under the same provider process and session.
const session = randomUUID();
async function installedHook(event, fields) {
  const settings = path.join(
    process.env.HOME,
    driver === 'claude' ? '.claude/settings.json' : '.codex/hooks.json',
  );
  const document = JSON.parse(fs.readFileSync(settings, 'utf8'));
  const commands = document.hooks[event]
    .flatMap((entry) => entry.hooks)
    .filter((hook) => hook.type === 'command');
  if (commands.length !== 1) throw new Error(`Expected one installed ${event} hook`);
  const hook = spawn('/bin/sh', ['-c', commands[0].command], { stdio: ['pipe', 'pipe', 'pipe'] });
  hook.stdin.end(
    JSON.stringify({
      hook_event_name: event,
      ...fields,
      session_id: session,
      cwd: process.cwd(),
    }),
  );
  let stderr = '';
  hook.stderr.on('data', (chunk) => (stderr += chunk));
  hook.stdout.resume();
  const code = await new Promise((resolve, reject) => {
    hook.once('error', reject);
    hook.once('close', resolve);
  });
  if (code !== 0) throw new Error(`Installed ${event} hook failed: ${stderr}`);
}

async function captureTurn(lines) {
  // The prompt must include the footer for Core to bind the exact queued text.
  const prompt = lines.join('\n');
  const message = lines.slice(0, -2).join('\n');
  const digest = createHash('sha256').update(message).digest('hex');
  const turn = randomUUID();
  log({ event: 'received', source: 'talk', turn, message, messageDigest: digest });
  await installedHook('UserPromptSubmit', { turn_id: turn, prompt });
  if (gateDirectory) await opened('turn.release');
  await installedHook('Stop', {
    turn_id: turn,
    last_assistant_message: `ask-reply:${digest.slice(0, 16)}`,
  });
}

if (driver) {
  await installedHook('SessionStart', { source: 'startup' });
  log({ event: 'provider-started', driver });
}
// A teardown regression holds the directly owned provider at its exit boundary.
// Normal recipients retain their default SIGTERM behavior.
if (stopGateArgument && stopGateArgument !== '-') {
  process.once('SIGTERM', () => {
    log({ event: 'stopping', pid: process.pid });
    const timer = setInterval(() => {
      if (!fs.existsSync(path.join(stopGateArgument, 'stop.release'))) return;
      clearInterval(timer);
      process.exit(0);
    }, 25);
  });
}
log({ event: 'ready', pid: process.pid });
// Deliveries are serialized so the counter order is the delivery order.
let chain = Promise.resolve();
let delivery = [];
let settle;
const isBlank = (line) => line.trim() === '';

// One whole delivery: the message lines, the reply block the frame owns, then its
// closing line. The receipt comes only from that block: the last one, directly
// before the closing line. A body is page data and may carry a forged block of
// its own; that stays part of the message and is never answered.
function deliver(lines) {
  if (lines.at(-2) === '' && captureFooter(lines.at(-1))) {
    chain = chain.then(() => captureTurn(lines));
    return;
  }
  const end = lines.findLastIndex((line) => line.startsWith(GUIDANCE));
  const command = REPLY_COMMAND.exec(lines[end - 2] ?? '');
  if (end < 3 || lines[end - 1] !== '</tmt-reply>' || !command || !REPLY_OPEN.test(lines[end - 3]))
    return log({ event: 'failure', stage: 'frame', lines });
  let body = lines.slice(0, end - 3);
  const firstNonempty = body.findIndex((line) => !isBlank(line));
  const inline = INLINE.test(body[firstNonempty] ?? '');
  if (inline) body = body.slice(firstNonempty + 1);
  const message = body.join('\n').replace(/\n+$/, '');
  chain = chain.then(async () =>
    answer(
      inline ? 'wake' : 'talk',
      command[1],
      inline ? await selfId() : null,
      command[2],
      message,
    ),
  );
}

readline.createInterface({ input: process.stdin, terminal: false }).on('line', (line) => {
  const wake = WAKE.exec(line);
  if (wake && delivery.every(isBlank)) {
    delivery = [];
    chain = chain.then(() => handleWake(wake[1], wake[2]));
    return;
  }
  clearTimeout(settle);
  log({ event: 'input', line });
  delivery.push(line);
  if (line.startsWith(GUIDANCE) || captureFooter(line)) {
    settle = setTimeout(() => {
      const lines = delivery;
      delivery = [];
      deliver(lines);
    }, SETTLE_MS);
  }
});
