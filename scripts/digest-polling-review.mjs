#!/usr/bin/env node
// Review evidence for the Digest polling enforce gate (#7913). Read-only except
// for its own verdict file.
//
//   digest-polling-review.mjs list  [--since ISO] [--all]
//   digest-polling-review.mjs mark REF true|false [--note TEXT]
//   digest-polling-review.mjs codex --since ISO
//   digest-polling-review.mjs gate  --since ISO [--json]
//
// `--since` starts the observe window: the release of the matcher under review.
// A recorded event holds no command, so `list` joins it by seat and time to the
// local provider session records. What it prints comes from those private
// records: read it on this machine and never paste it into an issue or a PR.
//
// `gate` passes (exit 0) only with a window of at least 7 days, at least 60
// reviewed events, no unreviewed event, no false positive and a Codex wait-guard
// log to compare with; otherwise it prints FAIL with every reason (exit 1).
// Passing means the evidence is ready for tmt-lead, not that enforce is on.
//
// The wait guard logs only calls inside this repository.
//
// Paths, for tests and other installs: --root (TMT data root), --claude and
// --codex (session record directories), --guard-log (directory), --verdicts.

import { createHash } from 'node:crypto';
import { execFileSync } from 'node:child_process';
import {
  appendFileSync,
  closeSync,
  existsSync,
  mkdirSync,
  openSync,
  readdirSync,
  readSync,
  statSync,
} from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { StringDecoder } from 'node:string_decoder';
import { parseArgs } from 'node:util';

const { DatabaseSync } = process.getBuiltinModule('node:sqlite');

const DAYS = 7;
const REVIEWED = 60;
/** The hook stamps an event after proving its caller, shortly after the call is recorded. */
const BEFORE_MS = 10_000;
const AFTER_MS = 2_000;
const NEIGHBORS = 2;
const SHOWN = 600;
const GUARD_LOG = /^codex-wait-guard(-\d{4}-\d{2})?\.jsonl$/;
const IDENTITY = /(?:--identity '?|\/notes\/)([0-9a-f]{8}-[0-9a-f-]{27})/;
const NAME = /TMT identity: \\?"([^"\\]+)/;

class Usage extends Error {}

function options() {
  const { values, positionals } = parseArgs({
    allowPositionals: true,
    options: {
      since: { type: 'string' },
      all: { type: 'boolean' },
      json: { type: 'boolean' },
      note: { type: 'string' },
      root: { type: 'string' },
      claude: { type: 'string' },
      codex: { type: 'string' },
      'guard-log': { type: 'string' },
      verdicts: { type: 'string' },
    },
  });
  const state = path.join(
    process.env.XDG_STATE_HOME || path.join(os.homedir(), '.local', 'state'),
    'tmt'
  );
  let since = 0;
  if (values.since !== undefined) {
    since = Date.parse(values.since);
    if (Number.isNaN(since)) throw new Usage(`--since is not a time: ${values.since}`);
  }
  return {
    ...values,
    command: positionals[0],
    operands: positionals.slice(1),
    since,
    claude: values.claude ?? path.join(os.homedir(), '.claude', 'projects'),
    codex: values.codex ?? path.join(os.homedir(), '.codex', 'sessions'),
    guardLog: values['guard-log'] ?? process.env.TMT_WAIT_GUARD_LOG_DIR ?? state,
    verdicts: values.verdicts ?? path.join(state, 'digest-polling-review.jsonl'),
  };
}

function dataRoot(o) {
  if (o.root) return o.root;
  const reply = execFileSync('tmt', ['api'], {
    input: '{"version":1,"operation":"storage.root","input":{}}',
    encoding: 'utf8',
    timeout: 10_000,
  });
  return JSON.parse(reply).dataRoot;
}

/** Stable across runs, and not the store's keyed row identifier. */
function reference(event) {
  return createHash('sha256')
    .update([event.rule, event.seat, event.driver, event.at].join('\0'))
    .digest('hex')
    .slice(0, 12);
}

function events(o) {
  const file = path.join(dataRoot(o), 'digest', 'history', 'history.sqlite');
  if (!existsSync(file)) return [];
  const db = new DatabaseSync(file, { readOnly: true });
  try {
    const present = db.prepare("SELECT 1 FROM sqlite_master WHERE name='polling_events'").get();
    if (!present) return [];
    return db
      .prepare(
        'SELECT rule,seat,driver,at_ms AS at FROM polling_events WHERE at_ms>=? ORDER BY at_ms'
      )
      .all(o.since)
      .map((row) => ({ ...row, ref: reference(row) }));
  } finally {
    db.close();
  }
}

/** Session records can outgrow the largest JavaScript string, so read by chunk. */
function* lines(file) {
  const fd = openSync(file, 'r');
  const chunk = Buffer.alloc(1 << 20);
  const decoder = new StringDecoder('utf8');
  let rest = '';
  try {
    for (let n; (n = readSync(fd, chunk)) > 0; ) {
      const parts = (rest + decoder.write(chunk.subarray(0, n))).split('\n');
      rest = parts.pop();
      yield* parts;
    }
    yield rest;
  } finally {
    closeSync(fd);
  }
}

function jsonLines(file, keep = () => true) {
  const out = [];
  for (const line of lines(file)) {
    if (!line || !keep(line)) continue;
    try {
      out.push(JSON.parse(line));
    } catch {
      // A record still being written.
    }
  }
  return out;
}

function records(dir, since) {
  if (!existsSync(dir)) return [];
  return readdirSync(dir, { recursive: true })
    .filter((name) => name.endsWith('.jsonl') && !name.split(path.sep).includes('subagents'))
    .map((name) => path.join(dir, name))
    .filter((file) => statSync(file).mtimeMs >= since);
}

function claudeSession(file) {
  const session = { driver: 'claude', id: path.basename(file, '.jsonl'), calls: [] };
  const wanted = (line) => line.includes('"tool_use"') || line.includes('TMT identity');
  for (const x of jsonLines(file, wanted)) {
    if (x.isSidechain) continue;
    if (x.attachment?.hookEvent === 'SessionStart') {
      const text = [x.attachment.content].flat().join('\n');
      session.seat ??= IDENTITY.exec(text)?.[1];
      session.name ??= NAME.exec(text)?.[1];
    }
    for (const block of x.type === 'assistant' ? (x.message?.content ?? []) : []) {
      if (block.type !== 'tool_use' || block.name !== 'Bash') continue;
      session.calls.push({
        at: Date.parse(x.timestamp),
        command: String(block.input?.command ?? ''),
      });
    }
  }
  return session;
}

/** A literal command when the call names one; otherwise the call as recorded. */
function codexCommand(payload) {
  const raw = String(payload.arguments ?? payload.input ?? '');
  try {
    const args = JSON.parse(raw);
    return String(args.cmd ?? [args.command].flat().join(' '));
  } catch {
    const literals = [...raw.matchAll(/\bcmd["']?\s*:\s*("(?:[^"\\]|\\.)*")/g)];
    try {
      if (literals.length > 0) return literals.map((m) => JSON.parse(m[1])).join('\n');
    } catch {
      // Not a JSON string literal.
    }
    return raw;
  }
}

function codexSession(file) {
  const session = { driver: 'codex', calls: [] };
  const wanted = (line) =>
    line.includes('session_meta') || line.includes('_call"') || line.includes('TMT identity');
  for (const x of jsonLines(file, wanted)) {
    const p = x.payload ?? {};
    if (x.type === 'session_meta') session.id = p.id ?? p.session_id;
    if (p.type === 'message' && p.role === 'developer') {
      const text = (p.content ?? []).map((part) => part.text ?? '').join('');
      session.seat ??= IDENTITY.exec(text)?.[1];
      session.name ??= NAME.exec(text)?.[1];
    }
    if (p.type !== 'function_call' && p.type !== 'custom_tool_call') continue;
    if (!['exec', 'exec_command', 'shell', 'shell_command'].includes(p.name)) continue;
    session.calls.push({ at: Date.parse(x.timestamp), command: codexCommand(p) });
  }
  return session;
}

const READERS = { claude: claudeSession, codex: codexSession };

function sessions(o, since, drivers = Object.keys(READERS)) {
  const from = since > 0 ? since - BEFORE_MS : 0;
  return drivers
    .flatMap((driver) => records(o[driver], from).map(READERS[driver]))
    .filter((session) => session.seat);
}

/** Calls recorded near the event, with their neighbors to judge repetition. */
function context(event, all) {
  const found = [];
  for (const session of all) {
    if (session.seat !== event.seat || session.driver !== event.driver) continue;
    session.calls.forEach((call, index) => {
      if (call.at < event.at - BEFORE_MS || call.at > event.at + AFTER_MS) return;
      found.push({
        name: session.name,
        call,
        near: session.calls.slice(Math.max(0, index - NEIGHBORS), index + NEIGHBORS + 1),
      });
    });
  }
  return found.sort((a, b) => Math.abs(event.at - a.call.at) - Math.abs(event.at - b.call.at));
}

function marks(o) {
  if (!existsSync(o.verdicts)) return new Map();
  return new Map(jsonLines(o.verdicts).map((mark) => [mark.ref, mark]));
}

const iso = (at) => new Date(at).toISOString();

/** Keep terminal control bytes in recorded commands from reaching the terminal. */
function shown(command) {
  const line = command.replaceAll('\n', ' ⏎ ').replace(/\p{Cc}/gu, '·');
  return line.length > SHOWN ? `${line.slice(0, SHOWN)}…` : line;
}

function list(o) {
  const judged = marks(o);
  const all = events(o);
  const pending = o.all ? all : all.filter((event) => !judged.has(event.ref));
  console.log(
    `${all.length} recorded, ${pending.length} listed. Private local records: do not paste.`
  );
  if (pending.length === 0) return;
  const transcripts = sessions(o, pending[0].at);
  for (const event of pending) {
    const [match, ...others] = context(event, transcripts);
    const mark = judged.get(event.ref);
    console.log(
      `\n${event.ref}  ${iso(event.at)}  ${match?.name ?? event.seat}  ${event.driver}  rule ${event.rule}` +
        (mark ? `  [marked ${mark.falsePositive ? 'false' : 'true'}]` : '')
    );
    if (!match) {
      console.log('  no matching call in the local session records: it cannot be judged');
      continue;
    }
    for (const call of match.near) {
      console.log(`  ${call === match.call ? '>' : ' '} ${iso(call.at)}  ${shown(call.command)}`);
    }
    if (others.length > 0) console.log(`  (${others.length} more calls in the same seconds)`);
  }
}

function mark(o) {
  const [ref, verdict] = o.operands;
  if (!['true', 'false'].includes(verdict)) throw new Usage('mark REF true|false [--note TEXT]');
  if (!events(o).some((event) => event.ref === ref)) throw new Usage(`no recorded event ${ref}`);
  mkdirSync(path.dirname(o.verdicts), { recursive: true, mode: 0o700 });
  const entry = { ref, falsePositive: verdict === 'false', at: iso(Date.now()), note: o.note };
  appendFileSync(o.verdicts, `${JSON.stringify(entry)}\n`, { mode: 0o600 });
}

/**
 * The guard denies what a model judges to be waiting; the rule matches literal
 * shapes. Compare them over the Codex calls since the window started.
 */
function compare(o, recorded, transcripts) {
  const files = existsSync(o.guardLog)
    ? readdirSync(o.guardLog).filter((name) => GUARD_LOG.test(name))
    : [];
  const calls = files
    .flatMap((name) => jsonLines(path.join(o.guardLog, name)))
    .filter((entry) => Date.parse(entry.at) >= o.since);
  const denies = calls.filter((entry) => entry.verdict === 'deny');
  const observed = recorded.filter((event) => event.driver === 'codex');
  const unused = new Set(observed);
  const bySession = new Map(transcripts.map((session) => [session.id, session]));
  const rows = denies.map((entry) => {
    const at = Date.parse(entry.at);
    const session = bySession.get(entry.session);
    const near = (time) => time >= at - BEFORE_MS && time <= at + BEFORE_MS;
    const event = [...unused].find((e) => e.seat === session?.seat && near(e.at));
    if (event) unused.delete(event);
    const call = session?.calls.findLast((c) => c.at >= at - BEFORE_MS && c.at <= at + AFTER_MS);
    const seat = entry.seat ?? session?.name;
    return { at, seat, tool: entry.tool, reason: entry.reason, call, event };
  });
  return {
    available: calls.length > 0,
    guardCalls: calls.length,
    guardDenies: denies.length,
    ruleEvents: observed.length,
    both: rows.filter((row) => row.event).length,
    guardOnly: rows.filter((row) => !row.event).length,
    ruleOnly: unused.size,
    rows,
  };
}

function codex(o) {
  if (!o.since) throw new Usage('codex needs --since');
  const result = compare(o, events(o), sessions(o, o.since, ['codex']));
  console.log(summary(result));
  console.log('Guard denies. Private local records: do not paste.');
  for (const row of result.rows) {
    const seat = row.seat ?? '?';
    const event = row.event ? row.event.ref : 'no event';
    const call = row.call ? shown(row.call.command) : 'not in the local session records';
    console.log(`\n${iso(row.at)}  ${seat}  ${row.tool ?? '?'}  rule ${event}`);
    console.log(`  guard: ${shown(String(row.reason ?? ''))}`);
    console.log(`  call: ${call}`);
  }
}

function summary(c) {
  if (!c.available) return 'Codex comparison: no wait-guard log in the window';
  return (
    `Codex comparison: guard ${c.guardDenies} denies in ${c.guardCalls} calls, rule ${c.ruleEvents} events; ` +
    `both ${c.both}, guard only ${c.guardOnly}, rule only ${c.ruleOnly}`
  );
}

function gate(o) {
  if (!o.since) throw new Usage('gate needs --since');
  const recorded = events(o);
  const judged = marks(o);
  const reviewed = recorded.filter((event) => judged.has(event.ref));
  const falsePositives = reviewed.filter((event) => judged.get(event.ref).falsePositive).length;
  const days = (Date.now() - o.since) / 86_400_000;
  const comparison = compare(o, recorded, sessions(o, o.since, ['codex']));
  const reasons = [];
  if (days < DAYS) reasons.push(`window too short (${days.toFixed(1)} of ${DAYS} days)`);
  if (reviewed.length < REVIEWED) {
    reasons.push(`too few events (${reviewed.length} of ${REVIEWED} reviewed)`);
  }
  if (recorded.length > reviewed.length) {
    reasons.push(`${recorded.length - reviewed.length} events not reviewed`);
  }
  if (falsePositives > 0) reasons.push(`${falsePositives} false positives`);
  if (!comparison.available) reasons.push('no Codex wait-guard log to compare with');
  const { rows: _, ...codexCounts } = comparison;
  const result = {
    result: reasons.length === 0 ? 'PASS' : 'FAIL',
    reasons,
    since: iso(o.since),
    days: Number(days.toFixed(1)),
    recorded: recorded.length,
    reviewed: reviewed.length,
    falsePositives,
    codex: codexCounts,
  };
  if (o.json) console.log(JSON.stringify(result));
  else {
    console.log(`${result.result}${reasons.length ? `: ${reasons.join('; ')}` : ''}`);
    console.log(
      `since ${result.since}: ${result.recorded} recorded, ${result.reviewed} reviewed, ${falsePositives} false positives`
    );
    console.log(summary(comparison));
  }
  process.exitCode = reasons.length === 0 ? 0 : 1;
}

try {
  const o = options();
  const run = { list, mark, codex, gate }[o.command];
  if (!run) throw new Usage('use list, mark, codex or gate');
  run(o);
} catch (error) {
  const usage = error instanceof Usage || error.code?.startsWith('ERR_PARSE_ARGS');
  console.error(`digest-polling-review: ${error.message}`);
  process.exitCode = usage ? 2 : 3;
}
