import { existsSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { describe, expect, it } from 'vite-plus/test';
import { EXPECTED_GO_SCHEMA_VERSION } from '../support/go-migrations.js';
import { initializeHistoricalDatabase } from './storage-fixture.js';
import {
  expectError,
  expectJsonSuccess,
  parseWholeStdout,
  runCli,
  type Sandbox,
  withSandbox,
} from '../support/cli-process.js';
import {
  responseSnapshot,
  seedResponse,
  schemaVersion,
  v1Receipt,
  type SeededResponse,
} from './response-fixture.js';

async function initializeSchema(sandbox: Sandbox): Promise<void> {
  expectJsonSuccess(await runCli(sandbox, ['identity', 'list', '--json']), { identities: [] });
  expect(existsSync(sandbox.database)).toBe(true);
}

function temporaryFile(sandbox: Sandbox, name: string, bytes: string | Uint8Array): string {
  const file = path.join(sandbox.root, name);
  writeFileSync(file, bytes);
  return file;
}

function assertSubmitted(
  result: Awaited<ReturnType<typeof runCli>>,
  seeded: SeededResponse,
  expectedBodyBytes?: number
): {
  readonly submittedAtMs: number;
} {
  expect(result.status).toBe(0);
  expect(result.stderr).toBe('');
  const document = parseWholeStdout(result) as Record<string, unknown>;
  expect(document).toMatchObject({
    status: 'submitted',
    requestId: seeded.requestId,
    bodyBytes: expect.any(Number),
    submittedAtMs: expect.any(Number),
  });
  expect(Object.keys(document).sort()).toEqual([
    'bodyBytes',
    'requestId',
    'status',
    'submittedAtMs',
  ]);
  if (expectedBodyBytes !== undefined) expect(document.bodyBytes).toBe(expectedBodyBytes);
  return { submittedAtMs: document.submittedAtMs as number };
}

function assertCompleted(
  result: Awaited<ReturnType<typeof runCli>>,
  seeded: SeededResponse,
  body: string,
  submittedAtMs?: number
): void {
  expect(result.status).toBe(0);
  expect(result.stderr).toBe('');
  const document = parseWholeStdout(result) as Record<string, unknown>;
  expect(document).toMatchObject({
    status: 'completed',
    requestId: seeded.requestId,
    response: body,
    bodyBytes: Buffer.byteLength(body),
    submittedAtMs: submittedAtMs ?? expect.any(Number),
  });
  expect(Object.keys(document).sort()).toEqual([
    'bodyBytes',
    'requestId',
    'response',
    'status',
    'submittedAtMs',
  ]);
}

// Reply and result cases run on both arms in
// go/internal/cli/response_command_process_test.go. These stay: one needs the
// historical schema-8 store fixture, and two hold stdin open past the input
// deadline, which the Go process harness cannot do.
describe('native reply/result process contract', () => {
  it('opens a stopped schema8 database through the native public reply path', async () =>
    withSandbox(async (sandbox) => {
      initializeHistoricalDatabase(sandbox.database);
      expect(schemaVersion(sandbox.database)).toBe(8);
      const seeded = seedResponse(sandbox.database, 'native-schema8-reply');
      const body = 'schema8 migration exact body';
      const submitted = await runCli(sandbox, [
        'reply',
        seeded.requestId,
        '--receipt',
        seeded.v1Receipt,
        '--message',
        body,
        '--json',
      ]);
      const submission = assertSubmitted(submitted, seeded, Buffer.byteLength(body));
      assertCompleted(
        await runCli(sandbox, ['result', seeded.requestId, '--json']),
        seeded,
        body,
        submission.submittedAtMs
      );
      expect(schemaVersion(sandbox.database)).toBe(EXPECTED_GO_SCHEMA_VERSION);
    }));

  it(
    'maps an open stdin past the five-second input deadline without finalizing',
    { timeout: 15_000 },
    async () =>
      withSandbox(async (sandbox) => {
        await initializeSchema(sandbox);
        const seeded = seedResponse(sandbox.database, 'native-stdin-timeout');
        const before = responseSnapshot(sandbox.database, seeded.requestId);
        const result = await runCli(
          sandbox,
          ['reply', seeded.requestId, '--receipt', seeded.v1Receipt, '--stdin', '--json'],
          { stdin: Buffer.from('partial'), closeStdin: false, deadlineMs: 8_000 }
        );
        expect(result.status).toBe(4);
        expectError(result, 'RESPONSE_INPUT_TIMEOUT');
        expect(responseSnapshot(sandbox.database, seeded.requestId)).toEqual(before);
      })
  );

  it(
    'rejects input before creating storage and validates receipts before reading stdin',
    { timeout: 15_000 },
    async () =>
      withSandbox(async (sandbox) => {
        const requestId = 'not-yet-open';
        const receipt = v1Receipt(requestId, 'attempt');
        const malformed = temporaryFile(sandbox, 'bad-body', Buffer.from([0xff]));
        for (const [input, code] of [
          [['--file', malformed], 'RESPONSE_INPUT_INVALID'],
          [['--file', path.join(sandbox.root, 'missing')], 'RESPONSE_FILE_ERROR'],
        ] as const) {
          const result = await runCli(sandbox, [
            'reply',
            requestId,
            '--receipt',
            receipt,
            ...input,
            '--json',
          ]);
          expect(result.status).toBe(1);
          expectError(result, code);
          expect(existsSync(sandbox.database)).toBe(false);
        }
        const rejected = await runCli(
          sandbox,
          ['reply', requestId, '--receipt', 'malformed', '--stdin', '--json'],
          { stdin: 'partial', closeStdin: false }
        );
        expect(rejected.status).toBe(1);
        expectError(rejected, 'RESPONSE_RECEIPT_INVALID');
        expect(existsSync(sandbox.database)).toBe(false);
        const timeout = await runCli(
          sandbox,
          ['reply', requestId, '--receipt', receipt, '--stdin', '--json'],
          { stdin: 'partial', closeStdin: false, deadlineMs: 8_000 }
        );
        expect(timeout.status).toBe(4);
        expectError(timeout, 'RESPONSE_INPUT_TIMEOUT');
        expect(existsSync(sandbox.database)).toBe(false);
      })
  );
});
