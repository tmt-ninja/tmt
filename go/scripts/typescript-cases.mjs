// Run via stdin in the image's TypeScript workspace so collection and execution
// use the same Vitest. Expand it.each at runtime, without executing any tests.
import assert from 'node:assert/strict';
import { globSync } from 'node:fs';
import { createVitest } from 'vite-plus/test/node';

const suite = process.argv.at(-1);
assert.ok(['native', 'e2e'].includes(suite));
const pattern = suite === 'native' ? 'test/native/**/*.test.ts' : 'test/e2e/**/*.e2e.test.ts';
const vitest = await createVitest('test', { config: 'test/' + suite + '/vitest.config.ts', watch: false });
try {
  const { testModules, unhandledErrors } = await vitest.collect([], { staticParse: false });
  if (unhandledErrors.length) throw unhandledErrors[0];
  assert.deepEqual(testModules.map((file) => file.relativeModuleId).sort(), globSync(pattern).sort());
  const cases = [];
  const skips = [];
  for (const file of testModules) {
    if (file.errors().length) throw file.errors()[0];
    const tests = [...file.children.allTests()];
    assert.ok(tests.length, 'No tests collected in ' + file.relativeModuleId);
    for (const test of tests) {
      const row = [file.relativeModuleId, test.name];
      assert.ok(!test.options.todo, 'Unexpected todo: ' + row);
      if (test.options.skip || test.result().state === 'skipped') skips.push(row);
      else cases.push(row);
    }
  }
  // Only the real Herdr prerequisites, disabled Ops preview and opt-in probes
  // are absent in this container. A newly skipped case must fail discovery.
  const excluded = suite === 'native' ? [
    ['test/native/herdr.test.ts', 'binds, lists, renames, unbinds and removes identities, and loses them with the server'],
    ['test/native/herdr.test.ts', 'waits for the driver, then carries over with its server ID'],
    ['test/native/ops.test.ts', 'uses Herdr’s prefix+G on a live board and opens a zoomed split when none is open'],
    ['test/native/ops.test.ts', 'opens w and previews distinct automatic generations beside named saves'],
    ['test/native/ops.test.ts', 'records public operations and API spawns for two idle real TUIs'],
    ['test/native/ops.test.ts', 'measures selection to committed reply with and without a held background read'],
  ] : [];
  assert.deepEqual(skips.sort(), excluded.sort(), 'Unexpected skipped tests');
  // Keep multiplicity, including both [ 'api' ] storage-denial rows.
  process.stdout.write(JSON.stringify(cases.sort()) + '\n');
} finally {
  await vitest.close();
}
