import { appendFileSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { afterEach, beforeEach, describe, expect, it } from 'vite-plus/test';
import { readJsonLines } from '../acceptance/harness/jsonl.js';

describe('acceptance JSON Lines logs', () => {
  let directory: string;
  let file: string;
  beforeEach(() => {
    directory = mkdtempSync(path.join(tmpdir(), 'acceptance-jsonl-'));
    file = path.join(directory, 'log.jsonl');
  });
  afterEach(() => rmSync(directory, { recursive: true, force: true }));

  it('leaves a partly written last line for the read after its newline (#7402)', () => {
    expect(readJsonLines(file)).toEqual([]);
    writeFileSync(file, '{"event":"ready"}\n{"event":"recei');
    expect(readJsonLines(file)).toEqual([{ event: 'ready' }]);
    appendFileSync(file, 'ved"}');
    expect(readJsonLines(file)).toEqual([{ event: 'ready' }]);
    appendFileSync(file, '\n');
    expect(readJsonLines(file)).toEqual([{ event: 'ready' }, { event: 'received' }]);
  });

  it('throws on a complete line that is not JSON', () => {
    writeFileSync(file, '{"event":"ready"}\n{"event":"recei\n{"event":"replied"}\n');
    expect(() => readJsonLines(file)).toThrow(SyntaxError);
  });
});
