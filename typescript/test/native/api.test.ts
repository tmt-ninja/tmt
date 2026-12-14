import { existsSync, lstatSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import Database from 'better-sqlite3';
import { randomUUID } from 'node:crypto';
import path from 'node:path';
import { describe, expect, it } from 'vite-plus/test';
import { runCli, withSandbox, type Sandbox } from '../support/cli-process.js';

async function api(sandbox: Sandbox, operation: string, input: unknown, identity?: string) {
  const result = await runCli(sandbox, ['api'], {
    stdin: JSON.stringify({ version: 1, operation, input, ...(identity ? { identity } : {}) }),
  });
  expect(result.stderr).toBe('');
  return { ...result, body: JSON.parse(result.stdout) };
}

async function identity(sandbox: Sandbox, name: string): Promise<string> {
  const result = await runCli(sandbox, ['identity', 'create', name, '--json']);
  expect(result.status).toBe(0);
  return JSON.parse(result.stdout).identity.id;
}

function snapshot(sandbox: Sandbox) {
  const db = new Database(sandbox.database, { readonly: true });
  try {
    return db.prepare('SELECT * FROM request_attempts ORDER BY request_id').all();
  } finally {
    db.close();
  }
}

// Independent oracle: every user table's rows, read without the implementation.
function everyTable(sandbox: Sandbox) {
  const db = new Database(sandbox.database, { readonly: true });
  try {
    const tables = db
      .prepare("SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name")
      .all() as { name: string }[];
    return Object.fromEntries(
      tables.map(({ name }) => [name, db.prepare(`SELECT * FROM "${name}"`).all()])
    );
  } finally {
    db.close();
  }
}

describe('public local extension API', () => {
  it('serves ordered session requests through errors and observes writes before the next read', async () => {
    await withSandbox(async (sandbox) => {
      const id = await identity(sandbox, 'Session Ada');
      const request = (operation: string, input: unknown) =>
        JSON.stringify({ version: 1, operation, input });
      const result = await runCli(sandbox, ['api', '--session'], {
        stdin:
          [
            request('capabilities', {}),
            '{}',
            request('changes.cursor', {}),
            request('identity.rename', {
              identityId: id,
              expectedName: 'Session Ada',
              name: 'Session Grace',
            }),
            request('references.resolve', { identityIds: [id] }),
            request('changes.cursor', {}),
          ].join('\n') + '\n',
      });
      expect(result.status).toBe(0);
      expect(result.signal).toBeNull();
      expect(result.stderr).toBe('');
      const frames = result.stdout
        .trimEnd()
        .split('\n')
        .map((line) => JSON.parse(line));
      expect(frames).toHaveLength(6);
      expect(frames[0].session).toEqual({ framing: 'ndjson', terminalCommandOutput: true });
      expect(frames[1].error.code).toBe('API_INPUT_INVALID');
      expect(frames[3].outcome).toBe('applied');
      expect(frames[4].identities[0]).toMatchObject({ id, found: true, name: 'Session Grace' });
      expect(frames[5].cursor).not.toBe(frames[2].cursor);
      const oracle = new Database(sandbox.database, { readonly: true });
      try {
        expect(oracle.prepare('SELECT name FROM identities WHERE id=?').pluck().get(id)).toBe(
          'Session Grace'
        );
      } finally {
        oracle.close();
      }
    });
  });

  it('ends an incomplete session frame after publishing only the preceding complete response', async () => {
    await withSandbox(async (sandbox) => {
      const result = await runCli(sandbox, ['api', '--session'], {
        stdin: JSON.stringify({ version: 1, operation: 'capabilities', input: {} }) + '\n{',
      });
      expect(result.status).toBe(1);
      expect(result.signal).toBeNull();
      expect(result.stderr).toContain('Incomplete stdio frame');
      const frames = result.stdout
        .trimEnd()
        .split('\n')
        .map((line) => JSON.parse(line));
      expect(frames).toHaveLength(1);
      expect(frames[0].session.framing).toBe('ndjson');
      expect(existsSync(sandbox.database)).toBe(false);
    });
  });

  it('pages the committed conversation without sorting clocks or acknowledging bodies', async () => {
    await withSandbox(async (sandbox) => {
      const id = await identity(sandbox, 'Timeline');
      expect((await api(sandbox, 'capabilities', {})).body.operations).toContain(
        'responses.timeline'
      );
      const now = Date.now();
      const db = new Database(sandbox.database);
      try {
        for (const [text, time] of [
          ['first', now],
          ['second', now - 1],
        ] as const) {
          const inserted = db
            .prepare(
              'INSERT INTO recent_responses(identity_id,text,ended_ms,provider,truncated,session_id,expires_ms,original_bytes) VALUES(?,?,?, ?,0,NULL,?,?)'
            )
            .run(id, text, time, 'claude', now + 86400000, text.length);
          db.prepare(
            "INSERT INTO capture_entries(identity_id,kind,response_sequence,created_ms) VALUES(?,'final',?,?)"
          ).run(id, inserted.lastInsertRowid, time);
        }
      } finally {
        db.close();
      }
      const before = everyTable(sandbox);
      const newest = await api(sandbox, 'responses.timeline', { identityId: id, limit: 1 });
      expect(newest.status).toBe(0);
      expect(newest.body.responses.map((row: { text: string }) => row.text)).toEqual(['second']);
      expect(newest.body.entries[0]).toMatchObject({
        kind: 'final',
        availability: 'retained',
        acknowledgements: [],
        acknowledgementsTruncated: false,
      });
      const older = await api(sandbox, 'responses.timeline', {
        identityId: id,
        limit: 1,
        before: newest.body.nextBefore,
      });
      expect(older.body.responses.map((row: { text: string }) => row.text)).toEqual(['first']);
      expect(older.body.nextBefore).toBeUndefined();
      expect(everyTable(sandbox)).toEqual(before);
      for (const input of [
        { limit: 0 },
        { limit: 51 },
        { before: null },
        { before: 'ce_01' },
        { before: 1 },
        { after: 'ce_1' },
      ]) {
        const refused = await api(sandbox, 'responses.timeline', { identityId: id, ...input });
        expect(refused.status).toBe(1);
        expect(refused.body.error.code).toBe('API_INPUT_INVALID');
      }
      expect((await runCli(sandbox, ['rm', 'Timeline', '--force', '--json'])).status).toBe(0);
      expect((await api(sandbox, 'responses.timeline', { identityId: id })).body).toEqual({
        identityId: id,
        entries: [],
        responses: [],
        coverage: { olderDropped: false },
      });
    });
  });

  it('reads recent pane output by UUID without renewing or acknowledging anything', async () => {
    await withSandbox(async (sandbox) => {
      const id = await identity(sandbox, 'Recent');
      const capabilities = await api(sandbox, 'capabilities', {});
      expect(capabilities.body.operations).toContain('responses.recent');
      const now = Date.now();
      const database = new Database(sandbox.database);
      try {
        const insert = database.prepare(
          'INSERT INTO recent_responses(identity_id,text,ended_ms,provider,truncated,session_id,expires_ms,original_bytes) VALUES(?,?,?,?,?,?,?,?)'
        );
        insert.run(id, 'same text', now, 'claude', 0, 'session-one', now + 86400000, 9);
        insert.run(id, 'same text', now - 1, 'codex', 0, null, now + 86400000, 9);
        insert.run(id, 'expired', now - 1000, 'claude', 0, null, now - 1, 7);
      } finally {
        database.close();
      }
      const before = everyTable(sandbox);
      const response = await api(sandbox, 'responses.recent', { identityId: id });
      expect(response.status).toBe(0);
      expect(response.body).toEqual({
        identityId: id,
        items: [
          {
            responseId: 'rsp_2',
            text: 'same text',
            endedMs: now - 1,
            provider: 'codex',
            truncated: false,
            originalBytes: 9,
          },
          {
            responseId: 'rsp_1',
            text: 'same text',
            endedMs: now,
            provider: 'claude',
            truncated: false,
            originalBytes: 9,
            sessionId: 'session-one',
          },
        ],
        // The expired answer was dropped and is named, not hidden.
        coverage: { olderDropped: true, droppedThroughMs: now - 1000 },
      });
      const first = await api(sandbox, 'responses.recent', { identityId: id, limit: 1 });
      expect(first.body.items).toEqual([response.body.items[0]]);
      // One more answer is kept, so the page names where the next one starts.
      expect(typeof first.body.nextBefore).toBe('number');
      const second = await api(sandbox, 'responses.recent', {
        identityId: id,
        limit: 1,
        before: first.body.nextBefore,
      });
      expect(second.body.items).toEqual([response.body.items[1]]);
      expect(second.body.nextBefore).toBeUndefined();
      expect(everyTable(sandbox)).toEqual(before);
      for (const input of [
        { limit: 0 },
        { limit: 51 },
        { limit: null },
        { limit: 1.5 },
        { before: null },
        { before: -1 },
      ]) {
        const invalid = await api(sandbox, 'responses.recent', { identityId: id, ...input });
        expect(invalid.status).toBe(1);
        expect(invalid.body.error.code).toBe('API_INPUT_INVALID');
      }
      const unknown = randomUUID();
      expect((await api(sandbox, 'responses.recent', { identityId: unknown })).body).toEqual({
        identityId: unknown,
        items: [],
        coverage: { olderDropped: false },
      });
      const removed = await runCli(sandbox, ['rm', 'Recent', '--force', '--json']);
      expect(removed.status).toBe(0);
      expect((await api(sandbox, 'responses.recent', { identityId: id })).body).toEqual({
        identityId: id,
        items: [],
        coverage: { olderDropped: false },
      });
      const successor = await identity(sandbox, 'Recent');
      expect(successor).not.toBe(id);
      expect((await api(sandbox, 'responses.recent', { identityId: successor })).body).toEqual({
        identityId: successor,
        items: [],
        coverage: { olderDropped: false },
      });
      const retired = new Database(sandbox.database, { readonly: true });
      try {
        expect(
          retired.prepare('SELECT count(*) AS n FROM recent_responses WHERE identity_id=?').get(id)
        ).toEqual({ n: 0 });
      } finally {
        retired.close();
      }
    });
  });

  it('renames a previewed UUID atomically and shares the CLI rename owner', async () => {
    await withSandbox(async (sandbox) => {
      const id = await identity(sandbox, 'Alice');
      await identity(sandbox, 'Bob');
      const rename = (expectedName: string, name: string, identityId = id) =>
        api(sandbox, 'identity.rename', { identityId, expectedName, name });
      const applied = await rename('Alice', 'Ada');
      expect(applied.status).toBe(0);
      expect(applied.body).toEqual({
        outcome: 'applied',
        identityId: id,
        name: 'Ada',
        changed: true,
      });
      const before = everyTable(sandbox);
      const conflict = await rename('Alice', 'Eve');
      expect(conflict.status).toBe(0);
      expect(conflict.body).toEqual({ outcome: 'conflict', identityId: id, name: 'Ada' });
      expect(everyTable(sandbox)).toEqual(before);
      const noOp = await rename('Ada', 'Ada');
      expect(noOp.status).toBe(0);
      expect(noOp.body).toEqual({
        outcome: 'applied',
        identityId: id,
        name: 'Ada',
        changed: false,
      });
      expect(everyTable(sandbox)).toEqual(before);
      const taken = await rename('Ada', 'BOB');
      expect(taken.status).toBe(1);
      expect(taken.body.error.code).toBe('NAME_ALREADY_ACTIVE');
      expect(everyTable(sandbox)).toEqual(before);
      const moved = await runCli(sandbox, ['identity', 'mv', 'Ada', 'Eve', '--json']);
      expect(moved.status).toBe(0);
      expect(JSON.parse(moved.stdout)).toMatchObject({
        renamed: true,
        previousName: 'Ada',
        identity: { id, name: 'Eve' },
      });
      const stale = await rename('Ada', 'Other');
      expect(stale.body).toEqual({ outcome: 'conflict', identityId: id, name: 'Eve' });
      expect((await runCli(sandbox, ['rm', 'Eve', '--force', '--json'])).status).toBe(0);
      const successor = await identity(sandbox, id);
      const afterRetirement = everyTable(sandbox);
      const retired = await rename('Eve', 'Other');
      expect(retired.status).toBe(0);
      expect(retired.body).toEqual({ outcome: 'not-found', identityId: id });
      expect(everyTable(sandbox)).toEqual(afterRetirement);
      expect(successor).not.toBe(id);
      const invalid = await rename('Eve', 'Other', 'Alice');
      expect(invalid.status).toBe(1);
      expect(invalid.body.error.code).toBe('API_INPUT_INVALID');
      const capabilities = await api(sandbox, 'capabilities', {});
      expect(capabilities.body.operations).toContain('identity.rename');
    });
  });

  it('shares room resources and rejects stale or unattributed writes without mutation', async () => {
    await withSandbox(async (sandbox) => {
      const alice = await identity(sandbox, 'Alice');
      const roomId = randomUUID();
      const input = { roomId, room: { expectedRevision: 0, name: 'Team', memberIds: [alice] } };
      expect((await api(sandbox, 'rooms.write', input)).status).toBe(1);
      expect((await api(sandbox, 'rooms.write', input, 'missing')).body.error.code).toBe(
        'NAME_NOT_FOUND'
      );
      const created = await api(sandbox, 'rooms.write', input, 'Alice');
      expect(created.status).toBe(0);
      expect(created.body).toEqual({
        id: roomId,
        name: 'Team',
        revision: 1,
        retired: false,
        memberIds: [alice],
      });
      const stale = await api(
        sandbox,
        'rooms.write',
        { ...input, room: { ...input.room, name: 'Wrong' } },
        alice
      );
      expect(stale.status).toBe(1);
      const shown = await runCli(sandbox, ['room', 'show', roomId, '--json']);
      expect(shown.status).toBe(0);
      expect(JSON.parse(shown.stdout).room).toEqual(created.body);
    });
  });

  it('bounds incomplete and oversized input before opening storage', async () => {
    await withSandbox(async (sandbox) => {
      const discovery = await api(sandbox, 'capabilities', {});
      const oversized = await runCli(sandbox, ['api'], {
        stdin: ' '.repeat(discovery.body.limits.inputBytes + 1),
      });
      expect(oversized.status).toBe(1);
      expect(JSON.parse(oversized.stdout).error.code).toBe('API_INPUT_INVALID');
      const unfinished = await runCli(sandbox, ['api'], {
        stdin: '{',
        closeStdin: false,
        deadlineMs: 8_000,
      });
      expect(unfinished.status).toBe(1);
      expect(JSON.parse(unfinished.stdout).error.code).toBe('API_INPUT_TIMEOUT');
      expect(existsSync(sandbox.globalDir)).toBe(false);
    });
  });

  it('records who made a request: a person by default, automation only when an extension declares it', async () => {
    await withSandbox(async (sandbox) => {
      const sender = await identity(sandbox, 'Sender');
      const recipient = await identity(sandbox, 'Recipient');
      // A person's message that looks exactly like a scheduler notice stays a person's.
      const message = '▚ ⏱ product c1 · every 30m · added by Ben';
      const base = { recipientIds: [recipient], message };
      const typed = await api(
        sandbox,
        'dispatch.create',
        { ...base, operationId: randomUUID() },
        sender
      );
      const operationId = randomUUID();
      const scheduled = { ...base, operationId, origin: 'automation' };
      const automated = await api(sandbox, 'dispatch.create', scheduled, sender);
      expect([typed.status, automated.status]).toEqual([0, 0]);
      // The origin is part of the intent: the other value conflicts, the same value replays.
      expect((await api(sandbox, 'dispatch.create', { ...base, operationId }, sender)).status).toBe(
        1
      );
      const { wake: _wake, ...receipt } = automated.body;
      expect((await api(sandbox, 'dispatch.create', scheduled, sender)).body).toEqual(receipt);
      for (const origin of ['person', 'robot', '', true]) {
        const rejected = await api(
          sandbox,
          'dispatch.create',
          { ...base, operationId: randomUUID(), origin },
          sender
        );
        expect(rejected.status).toBe(1);
        expect(rejected.body.error.code).toBe('API_INPUT_INVALID');
      }
      const talked = await runCli(sandbox, [
        'talk',
        'Recipient',
        message,
        '--detach',
        '--identity',
        'Sender',
        '--json',
      ]);
      expect(talked.status).toBe(0);
      // Renaming the sender changes no request's origin.
      expect((await runCli(sandbox, ['rename', 'Sender', 'Renamed', '--json'])).status).toBe(0);
      const listed = await api(sandbox, 'requests.list', { recipientId: recipient, limit: 50 });
      expect(listed.status).toBe(0);
      const origins = new Map(
        listed.body.items.map((item: { requestId: string; origin: string }) => [
          item.requestId,
          item.origin,
        ])
      );
      expect(origins.get(typed.body.items[0].requestId)).toBe('person');
      expect(origins.get(automated.body.items[0].requestId)).toBe('automation');
      expect(origins.get(JSON.parse(talked.stdout).requestId)).toBe('person');
      expect(origins.size).toBe(3);
      const detail = await api(sandbox, 'requests.show', {
        requestId: automated.body.items[0].requestId,
      });
      expect(detail.body.origin).toBe('automation');
    });
  });

  it('recovers immutable dispatches and pages concurrent history without acknowledging work', async () => {
    await withSandbox(async (sandbox) => {
      const sender = await identity(sandbox, 'Sender');
      const recipient = await identity(sandbox, 'Recipient');
      const input = {
        operationId: randomUUID(),
        recipientIds: [recipient],
        message: 'Exact\nmessage',
      };
      const first = await api(sandbox, 'dispatch.create', input, sender);
      expect(first.status).toBe(0);
      expect(first.body.wake).toMatchObject({
        status: 'unavailable',
        paneAttempted: false,
        agentProcessed: null,
      });
      expect(first.body.items).toEqual([
        { recipientId: recipient, requestId: expect.any(String), acceptance: 'queued' },
      ]);
      const { wake: _wake, ...receipt } = first.body;
      const acceptedRows = snapshot(sandbox);
      const replay = await api(sandbox, 'dispatch.create', input, sender);
      expect(replay.status).toBe(0);
      expect(replay.body).toEqual(receipt);
      expect(snapshot(sandbox)).toEqual(acceptedRows);
      expect(
        (await api(sandbox, 'dispatch.create', { ...input, message: 'Changed' }, sender)).status
      ).toBe(1);
      expect(
        (await api(sandbox, 'dispatch.show', { operationId: input.operationId })).body
      ).toEqual(receipt);
      await api(
        sandbox,
        'dispatch.create',
        { ...input, operationId: randomUUID(), message: 'Second' },
        sender
      );
      const page = await api(sandbox, 'requests.list', { recipientId: recipient, limit: 1 });
      expect(page.status).toBe(0);
      expect(page.body.items).toHaveLength(1);
      expect(page.body.nextBefore).not.toBeNull();
      await api(
        sandbox,
        'dispatch.create',
        { ...input, operationId: randomUUID(), message: 'Newer' },
        sender
      );
      const incoming = await runCli(sandbox, [
        'x',
        'show',
        receipt.items[0].requestId,
        '--incoming',
        '--identity',
        recipient,
        '--json',
      ]);
      expect(incoming.status).toBe(0);
      const replied = await runCli(sandbox, [
        'reply',
        receipt.items[0].requestId,
        '--receipt',
        JSON.parse(incoming.stdout).exchange.reply.receipt,
        '--message',
        'Final after first page',
        '--json',
      ]);
      expect(replied.status).toBe(0);
      const before = snapshot(sandbox);
      const next = await api(sandbox, 'requests.list', {
        recipientId: recipient,
        limit: 1,
        before: page.body.nextBefore,
      });
      expect(next.body.items[0].requestId).toBe(receipt.items[0].requestId);
      const detail = await api(sandbox, 'requests.show', { requestId: receipt.items[0].requestId });
      expect(detail.status).toBe(0);
      expect(detail.body.prompt).toMatchObject({ status: 'retained', message: input.message });
      expect(detail.body.sender).toMatchObject({ identityId: sender });
      expect(detail.body.final).toMatchObject({
        status: 'retained',
        response: 'Final after first page',
      });
      expect(snapshot(sandbox)).toEqual(before);
    });
  });

  it('reads bounded originator results across recipients without mutating durable state', async () => {
    await withSandbox(async (sandbox) => {
      const sender = await identity(sandbox, 'Results Sender');
      const outsider = await identity(sandbox, 'Other Sender');
      const recipients = [await identity(sandbox, 'One'), await identity(sandbox, 'Two')];
      // Direction controls must be neutralized without altering RTL/script/emoji data.
      const controls = '\u061c\u200e\u200f\u202a\u202b\u202c\u202d\u202e\u2066\u2067\u2068\u2069';
      const language = 'עברית العربية می\u200cروم 👩\u200d💻 ✈\ufe0f';
      const hostileBody = `Reply 0${controls}${language}\r\nSecond line`;
      const ids: string[] = [];
      for (let i = 0; i < 10; i++) {
        const recipient = recipients[i % 2]!;
        const sent = await api(
          sandbox,
          'dispatch.create',
          {
            operationId: randomUUID(),
            recipientIds: [recipient],
            message: `Prompt ${i}`,
          },
          sender
        );
        expect(sent.status).toBe(0);
        const requestId = sent.body.items[0].requestId;
        ids.push(requestId);
        const shown = await runCli(sandbox, [
          'x',
          'show',
          requestId,
          '--incoming',
          '--identity',
          recipient,
          '--json',
        ]);
        expect(shown.status).toBe(0);
        const submitted = await runCli(sandbox, [
          'reply',
          requestId,
          '--receipt',
          JSON.parse(shown.stdout).exchange.reply.receipt,
          '--message',
          i === 0 ? hostileBody : `Reply ${i}\tdata\r\nSecond line`,
          '--json',
        ]);
        expect(submitted.status).toBe(0);
      }
      const unanswered = await api(
        sandbox,
        'dispatch.create',
        {
          operationId: randomUUID(),
          recipientIds: [recipients[0]],
          message: 'Not a result',
        },
        sender
      );
      expect(unanswered.status).toBe(0);
      const foreign = await api(
        sandbox,
        'dispatch.create',
        {
          operationId: randomUUID(),
          recipientIds: [recipients[0]],
          message: 'Other originator',
        },
        outsider
      );
      expect(foreign.status).toBe(0);
      const foreignId = foreign.body.items[0].requestId;
      const shown = await runCli(sandbox, [
        'x',
        'show',
        foreignId,
        '--incoming',
        '--identity',
        recipients[0]!,
        '--json',
      ]);
      expect(shown.status).toBe(0);
      expect(
        (
          await runCli(sandbox, [
            'reply',
            foreignId,
            '--receipt',
            JSON.parse(shown.stdout).exchange.reply.receipt,
            '--message',
            'Foreign final',
            '--json',
          ])
        ).status
      ).toBe(0);
      // Independent oracle makes submission order deterministic, including a late final on the oldest request.
      const now = Date.now();
      const database = new Database(sandbox.database);
      try {
        for (let i = 0; i < ids.length; i++) {
          const time = now - 1000 + (i === 0 ? 11 : i);
          database
            .prepare('UPDATE request_attempts SET response_submitted_at_ms=? WHERE request_id=?')
            .run(time, ids[i]);
          database
            .prepare('UPDATE request_responses SET submitted_at_ms=? WHERE request_id=?')
            .run(time, ids[i]);
        }
      } finally {
        database.close();
      }
      expect((await runCli(sandbox, ['x', 'ackall', '--identity', sender, '--json'])).status).toBe(
        0
      );
      const before = everyTable(sandbox);
      const input = { originatorId: sender, view: 'results' };
      const first = await api(sandbox, 'requests.list', input);
      expect(first.status).toBe(0);
      expect(first.body.items.map((row: { requestId: string }) => row.requestId)).toEqual([
        ids[0],
        ...ids.slice(3).reverse(),
      ]);
      expect(first.body.items[0]).toMatchObject({
        recipientId: recipients[0],
        kind: 'request',
        preview: 'Prompt 0',
        responsePreview: `Reply 0            ${language}`,
        previewTruncated: true,
        final: { status: 'retained', submittedAtMs: now - 989 },
      });
      expect(first.body.items[0].final.response).toBeUndefined();
      expect(first.body.nextBefore).toEqual({ submittedAtMs: now - 997, requestId: ids[3] });
      const next = await api(sandbox, 'requests.list', { ...input, before: first.body.nextBefore });
      expect(next.status).toBe(0);
      expect(next.body.items.map((row: { requestId: string }) => row.requestId)).toEqual([
        ids[2],
        ids[1],
      ]);
      expect(next.body.nextBefore).toBeNull();
      const all = await api(sandbox, 'requests.list', { ...input, limit: 50 });
      expect(all.body.items).toHaveLength(10);
      // The answers view lists the same finals as metadata only, under its own cursor.
      const answers = { originatorId: sender, view: 'answers' };
      const answered = await api(sandbox, 'requests.list', { ...answers, limit: 50 });
      expect(answered.status).toBe(0);
      expect(answered.body.items.map((row: { requestId: string }) => row.requestId)).toEqual(
        all.body.items.map((row: { requestId: string }) => row.requestId)
      );
      expect(answered.body.items[0]).toEqual({
        requestId: ids[0],
        kind: 'request',
        sender: { kind: 'explicit', identityId: sender },
        recipientId: recipients[0],
        answeredAtMs: now - 989,
        answer: 'final',
        revision: expect.any(Number),
        // The ackall above read every final; a new answer would raise the revision again.
        acknowledged: true,
      });
      expect(answered.body.nextBefore).toBeNull();
      const answerFirst = await api(sandbox, 'requests.list', { ...answers, limit: 3 });
      expect(answerFirst.body.nextBefore).toEqual({ answeredAtMs: now - 992, requestId: ids[8] });
      const answerNext = await api(sandbox, 'requests.list', {
        ...answers,
        limit: 50,
        before: answerFirst.body.nextBefore,
      });
      expect(
        [...answerFirst.body.items, ...answerNext.body.items].map(
          (row: { requestId: string }) => row.requestId
        )
      ).toEqual(answered.body.items.map((row: { requestId: string }) => row.requestId));
      for (const invalid of [
        { ...answers, recipientId: recipients[0] },
        { ...answers, roomId: randomUUID() },
        { ...answers, limit: 51 },
        { ...answers, before: { submittedAtMs: now, requestId: ids[0] } },
      ]) {
        const rejected = await api(sandbox, 'requests.list', invalid);
        expect(rejected.status).toBe(1);
        expect(rejected.body.error.code).toBe('API_INPUT_INVALID');
      }
      // One recipient's finals, paged by the same submission cursor.
      const one = { ...input, recipientId: recipients[1] };
      const forOne = await api(sandbox, 'requests.list', { ...one, limit: 50 });
      expect(forOne.status).toBe(0);
      const ordered = forOne.body.items.map((row: { requestId: string }) => row.requestId);
      expect(ordered).toHaveLength(5);
      expect(
        forOne.body.items.every((row: { recipientId: string }) => row.recipientId === recipients[1])
      ).toBe(true);
      const paged: string[] = [];
      let cursor: unknown = null;
      do {
        const page = await api(sandbox, 'requests.list', {
          ...one,
          limit: 2,
          ...(cursor ? { before: cursor } : {}),
        });
        expect(page.status).toBe(0);
        paged.push(...page.body.items.map((row: { requestId: string }) => row.requestId));
        cursor = page.body.nextBefore;
      } while (cursor);
      expect(paged).toEqual(ordered);
      for (const invalid of [
        { ...input, roomId: randomUUID() },
        { ...input, recipientId: 'not-a-uuid' },
        { ...input, recipientId: recipients[0], roomId: randomUUID() },
        { ...input, recipientId: recipients[0], before: { preparedAtMs: now, requestId: ids[0] } },
        { ...input, limit: 51 },
        { ...input, before: { preparedAtMs: now, requestId: ids[0] } },
      ]) {
        const rejected = await api(sandbox, 'requests.list', invalid);
        expect(rejected.status).toBe(1);
        expect(rejected.body.error.code).toBe('API_INPUT_INVALID');
      }
      const detail = await api(sandbox, 'requests.show', { requestId: ids[0] });
      expect(detail.status).toBe(0);
      expect(detail.body.final).toMatchObject({ status: 'retained', response: hostileBody });
      expect(everyTable(sandbox)).toEqual(before);
      // Expired/missing bodies still have truthful headers and are not cleaned by this read.
      const oracle = new Database(sandbox.database);
      try {
        oracle
          .prepare(
            'UPDATE request_responses SET submitted_at_ms=?,response_expires_at_ms=? WHERE request_id=?'
          )
          .run(now - 86_400_000, now - 1, ids[1]);
        oracle
          .prepare('UPDATE request_attempts SET response_submitted_at_ms=? WHERE request_id=?')
          .run(now - 86_400_000, ids[1]);
        oracle.prepare('DELETE FROM request_responses WHERE request_id=?').run(ids[2]);
      } finally {
        oracle.close();
      }
      const expiredBefore = everyTable(sandbox);
      const expired = await api(sandbox, 'requests.list', { ...input, limit: 50 });
      expect(expired.status).toBe(0);
      expect(
        expired.body.items.find((row: { requestId: string }) => row.requestId === ids[1])
      ).toMatchObject({
        final: { status: 'expired' },
        responsePreview: null,
        previewTruncated: false,
      });
      expect(
        expired.body.items.find((row: { requestId: string }) => row.requestId === ids[2])
      ).toMatchObject({
        final: { status: 'unavailable' },
        responsePreview: null,
        previewTruncated: false,
      });
      expect(everyTable(sandbox)).toEqual(expiredBefore);
    });
  });

  it('acknowledges an answered request at its revision through requests.ack and the answers view', async () => {
    await withSandbox(async (sandbox) => {
      const sender = await identity(sandbox, 'Ack Sender');
      const recipient = await identity(sandbox, 'Ack Recipient');
      const sent = await api(
        sandbox,
        'dispatch.create',
        { operationId: randomUUID(), recipientIds: [recipient], message: 'Question' },
        sender
      );
      expect(sent.status).toBe(0);
      const requestId = sent.body.items[0].requestId;
      const shown = await runCli(sandbox, [
        'x',
        'show',
        requestId,
        '--incoming',
        '--identity',
        recipient,
        '--json',
      ]);
      expect(
        (
          await runCli(sandbox, [
            'reply',
            requestId,
            '--receipt',
            JSON.parse(shown.stdout).exchange.reply.receipt,
            '--message',
            'Answer',
            '--json',
          ])
        ).status
      ).toBe(0);
      const answers = () =>
        api(sandbox, 'requests.list', { originatorId: sender, view: 'answers' });
      const unread = (await answers()).body.items[0];
      expect(unread).toMatchObject({ requestId, answer: 'final', acknowledged: false });
      const ack = (revision: number, caller: string = sender) =>
        api(sandbox, 'requests.ack', { items: [{ requestId, revision }] }, caller);

      // A stale revision leaves it unread and names the current one.
      const stale = await ack(unread.revision - 1);
      expect(stale.status).toBe(0);
      expect(stale.body.items[0]).toMatchObject({ status: 'conflict', current: unread.revision });
      expect((await answers()).body.items[0].acknowledged).toBe(false);
      // Only the originator's own request is found.
      expect((await ack(unread.revision, recipient)).body.items[0].status).toBe('notFound');
      // The exact revision reads it, once, and `x` agrees: nothing is left to acknowledge.
      expect((await ack(unread.revision)).body.items[0].status).toBe('acknowledged');
      expect((await ack(unread.revision)).body.items[0].status).toBe('already');
      expect((await answers()).body.items[0].acknowledged).toBe(true);
      const left = await runCli(sandbox, ['x', '--identity', sender, '--json']);
      expect(JSON.parse(left.stdout).items).toEqual([]);
    });
  });

  it('scopes identity-retirement hooks to their consumer through the public API', async () => {
    await withSandbox(async (sandbox) => {
      const ada = await identity(sandbox, 'Ada');
      const hook = (consumer: string) => ({ consumer, identityId: ada, reference: 'scope-a' });
      expect((await api(sandbox, 'identityHooks.register', hook('tmt-office'))).body).toEqual({
        state: 'registered',
      });
      expect(
        (await api(sandbox, 'identityHooks.pending', { consumer: 'tmt-office', limit: 16 })).body
      ).toEqual({ hooks: [], pending: 0 });
      const early = await api(sandbox, 'identityHooks.attempt', hook('tmt-office'));
      expect(early.status).toBe(1);
      expect(early.body.error.code).toBe('HOOK_NOT_PENDING');

      const retire = await runCli(sandbox, ['rm', 'Ada', '--force', '--json']);
      expect(retire.status, retire.stdout + retire.stderr).toBe(0);
      // Registration after retirement is pending at once.
      expect((await api(sandbox, 'identityHooks.register', hook('other'))).body).toEqual({
        state: 'pending',
      });
      const page = await api(sandbox, 'identityHooks.pending', {
        consumer: 'tmt-office',
        limit: 16,
      });
      expect(page.body).toEqual({
        hooks: [{ identityId: ada, reference: 'scope-a', attemptCount: 0 }],
        pending: 1,
      });
      const foreign = await api(sandbox, 'identityHooks.ack', hook('third'));
      expect(foreign.body.error.code).toBe('HOOK_NOT_FOUND');
      expect((await api(sandbox, 'identityHooks.attempt', hook('tmt-office'))).body).toEqual({
        recorded: true,
      });
      expect((await api(sandbox, 'identityHooks.ack', hook('tmt-office'))).body).toEqual({
        acknowledged: true,
      });
      expect((await api(sandbox, 'identityHooks.ack', hook('tmt-office'))).body).toEqual({
        acknowledged: false,
      });
      expect(
        (await api(sandbox, 'identityHooks.pending', { consumer: 'other', limit: 16 })).body.pending
      ).toBe(1);
    });
  });

  it('publishes extension-owned skills only with consent and keeps owners apart', async () => {
    await withSandbox(async (sandbox) => {
      const skill = (name: string, body: string) => ({
        name,
        files: [
          { path: 'SKILL.md', content: body },
          { path: 'references/usage.md', content: 'reference' },
        ],
      });
      const refused = await api(sandbox, 'skills.install', {
        owner: 'squad',
        consent: false,
        skills: [skill('tmt-ops', 'lead playbook')],
      });
      expect(refused.status).toBe(1);
      expect(refused.body.error.code).toBe('API_CONSENT_REQUIRED');

      const installed = await api(sandbox, 'skills.install', {
        owner: 'squad',
        consent: true,
        skills: [skill('tmt-ops', 'lead playbook')],
      });
      expect(installed.status).toBe(0);
      expect(installed.body.owner).toBe('squad');
      const targets: string[] = installed.body.published.map(
        (item: { target: string }) => item.target
      );
      expect(targets.length).toBeGreaterThan(0);
      for (const target of targets) {
        expect(lstatSync(target).isSymbolicLink()).toBe(true);
        expect(readFileSync(path.join(target, 'SKILL.md'), 'utf8')).toBe('lead playbook');
        expect(target.startsWith(sandbox.home)).toBe(true);
      }

      const core = await api(sandbox, 'skills.install', {
        owner: 'squad',
        consent: true,
        skills: [skill('tmt', 'x')],
      });
      expect(core.body.error.code).toBe('SKILL_OWNED_ELSEWHERE');
      const taken = await api(sandbox, 'skills.install', {
        owner: 'other',
        consent: true,
        skills: [skill('tmt-ops', 'theirs')],
      });
      expect(taken.body.error.code).toBe('SKILL_OWNED_ELSEWHERE');
      expect(taken.body.error.message).toContain('belongs to squad');
      const invalid = await api(sandbox, 'skills.install', {
        owner: 'squad',
        consent: true,
        skills: [{ name: 'tmt-ops', files: [{ path: '../escape', content: 'x' }] }],
      });
      expect(invalid.body.error.code).toBe('SKILL_INVALID');
      for (const target of targets) {
        expect(readFileSync(path.join(target, 'SKILL.md'), 'utf8')).toBe('lead playbook');
      }

      const removed = await api(sandbox, 'skills.remove', { owner: 'squad', consent: true });
      expect(removed.body).toEqual({ owner: 'squad', removed: targets, kept: [] });
      for (const target of targets) expect(existsSync(target)).toBe(false);
      // Skill ownership never opens identity storage.
      expect(existsSync(sandbox.database)).toBe(false);
    });
  });

  it('refuses API skill replacement at user names unless force keeps a backup', async () => {
    await withSandbox(async (sandbox) => {
      // Even an official-looking name/owner cannot substitute for a verified release.
      for (const name of ['personal', 'tmt-colab']) {
        const target = path.join(sandbox.home, '.agents/skills', name);
        mkdirSync(target, { recursive: true });
        writeFileSync(path.join(target, 'SKILL.md'), 'user content');
        const input = {
          owner: 'colab',
          consent: true,
          skills: [{ name, files: [{ path: 'SKILL.md', content: 'API content' }] }],
        };
        const refused = await api(sandbox, 'skills.install', input);
        expect(refused.status).toBe(1);
        expect(refused.body.error.code).toBe('SKILL_CONFLICT');
        expect(refused.body.error.message).toContain(target);
        expect(lstatSync(target).isDirectory()).toBe(true);
        expect(readFileSync(path.join(target, 'SKILL.md'), 'utf8')).toBe('user content');
        const forced = await api(sandbox, 'skills.install', { ...input, force: true });
        expect(forced.status).toBe(0);
        const published = forced.body.published.find(
          (item: { target: string }) => item.target === target
        );
        expect(published.backup).toBeTruthy();
        expect(readFileSync(path.join(published.backup, 'SKILL.md'), 'utf8')).toBe('user content');
        expect(lstatSync(target).isSymbolicLink()).toBe(true);
        expect(readFileSync(path.join(target, 'SKILL.md'), 'utf8')).toBe('API content');
      }
      expect(existsSync(sandbox.database)).toBe(false);
    });
  });

  it('removes only the selected skills of an owner when skills.remove names them', async () => {
    await withSandbox(async (sandbox) => {
      const skill = (name: string, body: string) => ({
        name,
        files: [{ path: 'SKILL.md', content: body }],
      });
      const installed = await api(sandbox, 'skills.install', {
        owner: 'squad',
        consent: true,
        skills: [skill('tmt-ops', 'lead'), skill('tmux-squad', 'playbook')],
      });
      expect(installed.status).toBe(0);
      const targets = (name: string): string[] =>
        installed.body.published
          .filter((item: { name: string }) => item.name === name)
          .map((item: { target: string }) => item.target);
      expect(targets('tmux-squad').length).toBeGreaterThan(0);

      for (const bad of [[], ['Tmux-Squad'], ['tmux-squad', 'tmux-squad']]) {
        const refused = await api(sandbox, 'skills.remove', {
          owner: 'squad',
          consent: true,
          skills: bad,
        });
        expect(refused.status).toBe(1);
        expect(refused.body.error.code).toBe('SKILL_INVALID');
      }
      const mistyped = await api(sandbox, 'skills.remove', {
        owner: 'squad',
        consent: true,
        skills: 'tmux-squad',
      });
      expect(mistyped.body.error.code).toBe('API_INPUT_INVALID');
      for (const target of [...targets('tmt-ops'), ...targets('tmux-squad')]) {
        expect(existsSync(target)).toBe(true);
      }

      const removed = await api(sandbox, 'skills.remove', {
        owner: 'squad',
        consent: true,
        skills: ['tmux-squad'],
      });
      expect(removed.body).toEqual({ owner: 'squad', removed: targets('tmux-squad'), kept: [] });
      for (const target of targets('tmux-squad')) expect(existsSync(target)).toBe(false);
      for (const target of targets('tmt-ops')) {
        expect(readFileSync(path.join(target, 'SKILL.md'), 'utf8')).toBe('lead');
      }
      const rest = await api(sandbox, 'skills.remove', { owner: 'squad', consent: true });
      expect(rest.body.removed).toEqual(targets('tmt-ops'));
      expect(existsSync(sandbox.database)).toBe(false);
    });
  });
});
