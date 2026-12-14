import fs from 'node:fs';
import path from 'node:path';
import Database from 'better-sqlite3';
import { describe, expect, it } from 'vite-plus/test';
import { withE2EFixture, type E2EFixture } from './harness.js';

// #519/#872: Stop records context usage and completed-request counters from
// its own provider's transcript. The transcript lines are the real,
// minimized fixtures the Rust tests use.
const fixtures = path.resolve('../rust/crates/tmt-adapters/src/runtime/fixtures');
const claudeRecords = fs
  .readFileSync(path.join(fixtures, 'claude-usage-sequence.jsonl'), 'utf8')
  .trimEnd()
  .split('\n');
const claudeLine = claudeRecords[0] + '\n';
const codexLine = fs.readFileSync(path.join(fixtures, 'codex-token-count.jsonl'), 'utf8');
const codexUpdated = JSON.parse(codexLine);
codexUpdated.payload.info.total_token_usage.output_tokens += 10;
codexUpdated.payload.info.total_token_usage.total_tokens += 10;
const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;

interface Provider {
  name: 'claude' | 'codex';
  runtime: string;
  /** The transcript directory under HOME that the driver trusts. */
  tree: string;
  line: string;
  usage: Record<string, number>;
  consumption: Record<string, number>;
  appended: string;
  updated: Record<string, number>;
}

const providers: Provider[] = [
  {
    name: 'claude',
    runtime: '/opt/tmt-tests/claude',
    tree: '.claude/projects/-workspace',
    line: claudeLine,
    usage: { tokens: 355113 },
    consumption: { inputTokens: 0, outputTokens: 0, cachedInputTokens: 0 },
    appended: claudeRecords.slice(1).join('\n') + '\n',
    updated: { inputTokens: 5415987, outputTokens: 5609, cachedInputTokens: 5405674 },
  },
  {
    name: 'codex',
    runtime: '/opt/tmt-tests/hook-runtime/codex',
    tree: '.codex/sessions/2026/09/29',
    line: codexLine,
    usage: { tokens: 146577, windowTokens: 258400 },
    consumption: { inputTokens: 2674657871, outputTokens: 6910968, cachedInputTokens: 2624251008 },
    appended: JSON.stringify(codexUpdated) + '\n',
    updated: { inputTokens: 2674657871, outputTokens: 6910978, cachedInputTokens: 2624251008 },
  },
];

const session = '55555555-5555-4555-8555-555555555555';
const other = '66666666-6666-4666-8666-666666666666';

// Usage is read only where the turn-end hook is installed (consent, #4914): the provider's
// settings file holds the owned Stop entry, as `tmt setup` leaves it.
function installTurnEndHook(fixture: E2EFixture, provider: Provider, home: string) {
  const settings = path.join(
    home,
    provider.name === 'claude' ? '.claude/settings.json' : '.codex/hooks.json'
  );
  fs.mkdirSync(path.dirname(settings), { recursive: true });
  fs.writeFileSync(
    settings,
    JSON.stringify({
      hooks: {
        Stop: [
          {
            hooks: [
              {
                type: 'command',
                command: `'${fixture.executables.cli.executable}' __hook ${provider.name}`,
                timeout: 3,
              },
            ],
          },
        ],
      },
    })
  );
}

async function runScenario(fixture: E2EFixture, provider: Provider, historyBaseline = false) {
  const home = path.join(fixture.root, `${provider.name} home`);
  const tree = path.join(home, provider.tree);
  fs.mkdirSync(tree, { recursive: true });
  installTurnEndHook(fixture, provider, home);
  const transcript = path.join(tree, `${session}.jsonl`);
  fs.writeFileSync(transcript, `{"type":"user"}\n${provider.line}`);
  const outside = path.join(fixture.root, 'outside.jsonl');
  fs.writeFileSync(outside, provider.line);
  const hook = (input: Record<string, unknown>) => ({
    args: ['__hook', provider.name],
    input: { session_id: session, ...input },
  });
  const stop = (transcriptPath: string | null, id = session) => ({
    ...hook({ hook_event_name: 'Stop', session_id: id, transcript_path: transcriptPath }),
    waitForFlush: {
      node: process.execPath,
      script: path.resolve('test/support/wait-hook-flush.mjs'),
      directory: fixture.globalDir,
    },
  });
  const list = { args: ['ls', '--json'] };
  const scenario = path.join(fixture.root, `${provider.name}-usage.json`);
  const report = path.join(fixture.root, `${provider.name}-usage-report.json`);
  const checkpoint = path.join(fixture.root, `${provider.name}-append-ready`);
  const historyCheckpoint = path.join(fixture.root, `${provider.name}-history-baseline`);
  fs.writeFileSync(
    scenario,
    JSON.stringify([
      { args: ['name', 'Usage Reader', '-s', '--json'] },
      hook({ hook_event_name: 'SessionStart', source: 'startup', model: 'model-a' }),
      stop(transcript),
      list,
      // A late turn end from another conversation, a path outside the
      // driver's tree and a missing file change nothing, silently.
      stop(transcript, other),
      stop(outside),
      stop(path.join(tree, 'missing.jsonl')),
      stop(null),
      list,
      // Missing transcript evidence clears history continuity. The C1 history
      // cases need a new valid seed before measuring the following increment.
      ...(historyBaseline ? [{ ...stop(transcript), checkpoint: historyCheckpoint }] : []),
      // Append after the admitted baseline, then replay the unchanged Stop.
      { ...stop(transcript), checkpoint },
      list,
      stop(transcript),
      list,
      // A compacted context drops usage; the model stays, and so does consumption:
      // the provider goes on appending to the same transcript (#5122).
      hook({ hook_event_name: 'SessionStart', source: 'compact', model: 'model-a' }),
      list,
    ])
  );
  const command = [
    'env',
    `HOME=${home}`,
    `TMT_HOME=${fixture.globalDir}`,
    provider.runtime,
    fixture.executables.cli.executable,
    scenario,
    report,
  ]
    .map(quote)
    .join(' ');
  const pane = fixture.createShellPane(`${provider.name}-usage`).pane;
  fixture.watchHookFailures(pane);
  fixture.tmux(['send-keys', '-t', pane, '-l', command]);
  fixture.tmux(['send-keys', '-t', pane, 'Enter']);
  const historySeed = () => {
    const db = new Database(path.join(fixture.globalDir, 'tmt.db'), { readonly: true });
    try {
      return db
        .prepare('SELECT latest FROM consumption_sources WHERE driver=? AND session=?')
        .get(provider.name, session) as { latest: string | null };
    } finally {
      db.close();
    }
  };
  if (historyBaseline) {
    await fixture.waitFor(
      () => fs.existsSync(historyCheckpoint),
      15000,
      `${provider.name} unknown history checkpoint`
    );
    expect(historySeed().latest, 'missing evidence invalidates the prior history seed').toBeNull();
    fs.writeFileSync(historyCheckpoint, 'continue');
  }
  await fixture.waitFor(
    () => fs.existsSync(checkpoint),
    15000,
    `${provider.name} append checkpoint`
  );
  if (historyBaseline) {
    // The seed read is caught up after the earlier gap, so it is a complete zero
    // observation of the same counter (#5122).
    expect(JSON.parse(historySeed().latest!).consumption).toMatchObject({
      ...provider.consumption,
      sequence: 2,
      complete: true,
      gap: false,
    });
  }
  fs.appendFileSync(transcript, provider.appended);
  fs.writeFileSync(checkpoint, 'continue');
  await fixture.waitFor(() => fs.existsSync(report), 15000, `${provider.name} usage report`);
  return JSON.parse(fs.readFileSync(report, 'utf8')) as Array<{
    code: number;
    stdout: string;
    stderr: string;
  }>;
}

const resumeOf = (stdout: string) =>
  (JSON.parse(stdout).identities as Array<{ name: string; resume?: Record<string, unknown> }>).find(
    (identity) => identity.name === 'Usage Reader'
  )?.resume;

// "records <provider> usage only for the remembered conversation" moved to Go:
// TestUsageHooksProcessRememberedConversation in go/internal/cli runs this image's
// provider runtime in a private pane on both arms (#7706, rule 3).

// #1492: the real foreground owner samples model-free providers while Stop is
// deliberately held. SQLite is only an independent readiness/cleanup oracle;
// feature assertions use the ordinary public ls and bounded API projection.
// "samples <provider> before Stop ..." moved to Go: TestUsageHooksProcessSamplesBeforeStop
// in go/internal/cli holds the provider runtime's Stop at a checkpoint (#7706, rule 3).

// C1: launch selection and completed-turn billing models are distinct. Each
// provider changes model twice inside one accepted Stop read, without replay.
describe('consumption cache-write and turn model attribution', { concurrent: false }, () => {
  for (const base of providers) {
    it(`persists ${base.name} model changes and cache-write separately through the CLI`, async () => {
      const context = (model: string) =>
        JSON.stringify({ type: 'turn_context', payload: { model, turn_id: model } }) +
        '\n' +
        JSON.stringify({ type: 'event_msg', payload: { type: 'task_started', turn_id: model } }) +
        '\n';
      const claude = (id: string, model: string, write: number) => {
        const entry = JSON.parse(claudeRecords[0]);
        entry.message.id = id;
        entry.message.model = model;
        entry.message.usage = {
          input_tokens: 2,
          cache_read_input_tokens: 5,
          cache_creation_input_tokens: write,
          output_tokens: 7,
        };
        return JSON.stringify(entry) + '\n';
      };
      const codex = (input: number, output: number, cached: number, write: number) => {
        const entry = JSON.parse(codexLine);
        Object.assign(entry.payload.info.total_token_usage, {
          input_tokens: input,
          output_tokens: output,
          cached_input_tokens: cached,
          cache_write_input_tokens: write,
          total_tokens: input + output,
        });
        return JSON.stringify(entry) + '\n';
      };
      const rows =
        base.name === 'claude'
          ? [
              {
                modelId: 'billing-b',
                inputTokens: 10,
                outputTokens: 7,
                cachedInputTokens: 5,
                cacheWriteTokens: 3,
              },
              {
                modelId: 'billing-c',
                inputTokens: 13,
                outputTokens: 7,
                cachedInputTokens: 5,
                cacheWriteTokens: 6,
              },
            ]
          : [
              {
                modelId: 'billing-b',
                inputTokens: 100,
                outputTokens: 10,
                cachedInputTokens: 50,
                cacheWriteTokens: 20,
              },
              {
                modelId: 'billing-c',
                inputTokens: 100,
                outputTokens: 10,
                cachedInputTokens: 30,
                cacheWriteTokens: 10,
              },
            ];
      const provider: Provider = {
        ...base,
        line: base.name === 'claude' ? base.line : context('billing-a') + base.line,
        appended:
          base.name === 'claude'
            ? claude('c1-b', 'billing-b', 3) + claude('c1-c', 'billing-c', 6)
            : context('billing-b') +
              codex(2674657971, 6910978, 2624251058, 20) +
              context('billing-c') +
              codex(2674658071, 6910988, 2624251088, 30),
        updated:
          base.name === 'claude'
            ? { inputTokens: 23, outputTokens: 14, cachedInputTokens: 10 }
            : { inputTokens: 2674658071, outputTokens: 6910988, cachedInputTokens: 2624251088 },
      };
      await withE2EFixture(
        async (fixture) => {
          const results = await runScenario(fixture, provider, true);
          expect(results).toHaveLength(16);
          for (const result of results) {
            expect(result.code).toBe(0);
            expect(result.stderr).toBe('');
          }
          const updated = resumeOf(results[11].stdout);
          expect(updated).toMatchObject({
            model: 'model-a',
            consumption: {
              ...provider.updated,
              cacheWriteTokens: base.name === 'claude' ? 9 : 30,
              modelId: 'billing-c',
              deltaByModel: rows,
              sequence: 3,
            },
          });
          expect(resumeOf(results[13].stdout)?.consumption).toEqual(updated?.consumption);
          const db = new Database(path.join(fixture.globalDir, 'tmt.db'), { readonly: true });
          try {
            const persisted = db
              .prepare('SELECT details FROM consumption_buckets WHERE input_tokens > 0')
              .all() as { details: string }[];
            expect(persisted).toHaveLength(1);
            const total = (key: 'inputTokens' | 'outputTokens' | 'cachedInputTokens') =>
              rows.reduce((sum, row) => sum + row[key], 0);
            expect(JSON.parse(persisted[0].details)).toEqual({
              cacheWriteTokens: base.name === 'claude' ? 9 : 30,
              byModel: rows,
              byDriver: [
                {
                  driver: base.name,
                  inputTokens: total('inputTokens'),
                  outputTokens: total('outputTokens'),
                  cachedInputTokens: total('cachedInputTokens'),
                },
              ],
            });
          } finally {
            db.close();
          }
        },
        { mode: 'input-log' }
      );
    }, 45000);
  }
});
