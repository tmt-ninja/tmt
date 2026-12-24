#!/usr/bin/env node
// Deterministic public-core peer. Remote remains the real signed/admission runtime.
import assert from 'node:assert/strict';
import { randomUUID } from 'node:crypto';
import { appendFileSync, existsSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const root = process.env.TMT_FIXTURE_ROOT;
assert.ok(root);
const receiptPath = join(root, 'receipt.json');
const agentId = '00000000-0000-0000-0000-000000000001';
function output(value) {
  process.stdout.write(JSON.stringify(value));
}
/** `tmt config` over a catalog that the test wrote: a write changes its value and is recorded. */
function config([command, ...rest]) {
  const path = join(root, 'settings-catalog.json');
  const catalog = JSON.parse(readFileSync(path, 'utf8'));
  if (command === 'ls') {
    assert.deepEqual(rest, ['--json']);
    return output(catalog);
  }
  appendFileSync(join(root, 'core-config-writes.jsonl'), `${JSON.stringify([command, ...rest])}\n`);
  assert.deepEqual(rest.slice(0, 3), ['--json', '--global', '--']);
  const [key, text] = rest.slice(3);
  const setting = catalog.groups
    .flatMap(({ settings }) => settings)
    .find((each) => each.key === key);
  assert.ok(setting);
  assert.equal(command, text === undefined ? 'rm' : 'set');
  setting.value =
    text === undefined
      ? setting.default
      : typeof setting.default === 'string'
        ? text
        : JSON.parse(text);
  setting.valueLabel = setting.choices.find(({ value }) => value === setting.value).label;
  setting.changed = setting.value !== setting.default;
  writeFileSync(path, JSON.stringify(catalog));
  output({ ok: true });
}
if (process.argv[2] === 'list') {
  assert.deepEqual(process.argv.slice(2), ['list', '--json']);
  appendFileSync(join(root, 'core-list-calls.jsonl'), `${JSON.stringify(process.argv.slice(2))}\n`);
  const inventory = join(root, 'agents.json');
  output(
    existsSync(inventory)
      ? JSON.parse(readFileSync(inventory, 'utf8'))
      : {
          identities: [
            {
              id: agentId,
              name: 'Browser agent',
              presence: 'active',
              pane: '%private',
              cwd: '/private',
            },
          ],
        },
  );
} else if (process.argv[2] === 'config' && existsSync(join(root, 'settings-catalog.json'))) {
  config(process.argv.slice(3));
} else {
  assert.deepEqual(process.argv.slice(2), ['api']);
  const request = JSON.parse(readFileSync(0, 'utf8'));
  appendFileSync(join(root, 'core-calls.jsonl'), `${JSON.stringify(request)}\n`);
  assert.equal(request.version, 1);
  switch (request.operation) {
    case 'capabilities':
      output({ version: 1, limits: { inputBytes: 1024, outputBytes: 4096 } });
      break;
    case 'storage.root':
      output({ dataRoot: join(root, 'state') });
      break;
    case 'dispatch.show':
      if (existsSync(receiptPath)) {
        const receipt = JSON.parse(readFileSync(receiptPath, 'utf8'));
        assert.equal(receipt.operationId, request.input.operationId);
        output(receipt);
      } else {
        output({ error: { code: 'DISPATCH_NOT_FOUND', message: 'No dispatch.' } });
        process.exitCode = 3;
      }
      break;
    case 'dispatch.create': {
      assert.equal(existsSync(receiptPath), false, 'Only one core dispatch may be created.');
      assert.equal(request.originator, 'anonymous');
      assert.equal(request.input.kind, 'request');
      assert.deepEqual(request.input.recipientIds, [agentId]);
      const receipt = {
        operationId: request.input.operationId,
        items: [{ recipientId: agentId, requestId: `req_${randomUUID()}`, acceptance: 'queued' }],
      };
      writeFileSync(receiptPath, JSON.stringify(receipt));
      writeFileSync(join(root, 'dispatched-message.txt'), request.input.message);
      output(receipt);
      break;
    }
    case 'requests.show': {
      const receipt = JSON.parse(readFileSync(receiptPath, 'utf8'));
      assert.equal(request.input.requestId, receipt.items[0].requestId);
      output({
        requestId: request.input.requestId,
        final: { status: 'retained', response: 'Browser retained final 🎯' },
      });
      break;
    }
    default:
      throw new Error(`Unsupported fixture operation ${request.operation}`);
  }
}
