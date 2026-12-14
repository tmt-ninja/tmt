import fs from 'node:fs';
import path from 'node:path';
import Database from 'better-sqlite3';
import { expect, it } from 'vite-plus/test';
import { processState, withE2EFixture } from './harness.js';

// "<provider> projects prompt activity and queued Stop transitions" moved to Go:
// TestActivityHooksProcessTransitions in go/internal/cli runs this image's
// provider runtime in a private pane on both arms (#7706, rule 3).

it('a Stop returns while Core is locked and its queued activity commits after release', async () => {
  await withE2EFixture(
    async (fixture) => {
      const checkpoint = path.join(fixture.root, 'before-stop');
      const scenario = path.join(fixture.root, 'locked-activity.json');
      const report = path.join(fixture.root, 'locked-report.json');
      const hook = (event: string) => ({
        args: ['__hook', 'claude'],
        input: {
          hook_event_name: event,
          session_id: 'locked-session',
          source: 'startup',
        },
      });
      fs.writeFileSync(
        scenario,
        JSON.stringify([
          { args: ['name', 'Locked Activity', '-s'] },
          hook('SessionStart'),
          hook('UserPromptSubmit'),
          { ...hook('Stop'), checkpoint },
        ])
      );
      const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
      const command = [
        'env',
        `TMT_HOME=${fixture.globalDir}`,
        '/opt/tmt-tests/claude',
        fixture.executables.cli.executable,
        scenario,
        report,
      ]
        .map(quote)
        .join(' ');
      const pane = fixture.createShellPane('locked-activity').pane;
      fixture.tmux(['send-keys', '-t', pane, '-l', command]);
      fixture.tmux(['send-keys', '-t', pane, 'Enter']);
      await fixture.waitFor(() => fs.existsSync(checkpoint), 15000, 'before stop checkpoint');
      const db = new Database(path.join(fixture.globalDir, 'tmt.db'));
      const queue = new Database(path.join(fixture.globalDir, 'hook-writes.db'), {
        readonly: true,
      });
      let workerPid: number | undefined;
      try {
        const read = () =>
          db.prepare('SELECT driver_state FROM identity_session_preferences').all();
        const pending = () =>
          (queue.prepare('SELECT count(*) AS count FROM hook_writes').get() as { count: number })
            .count;
        const before = read();
        expect(JSON.stringify(before)).toContain('working');
        db.exec('BEGIN IMMEDIATE');
        fs.writeFileSync(checkpoint, 'continue');
        await fixture.waitFor(() => fs.existsSync(report), 5000, 'Stop returned under writer lock');
        const results = JSON.parse(fs.readFileSync(report, 'utf8'));
        expect(results[3].code).toBe(0);
        expect(results[3].stdout).toBe('');
        expect(results[3].stderr).toBe('');
        expect(read()).toEqual(before);
        expect(pending()).toBe(1);
        const logs = fs
          .readdirSync(fixture.globalDir)
          .filter((name) => /^hook-flush-[0-9a-f-]+\.log$/.test(name));
        expect(logs).toHaveLength(1);
        const match = fs
          .readFileSync(path.join(fixture.globalDir, logs[0]), 'utf8')
          .match(/^flusher_pid=(\d+)$/m);
        expect(match).not.toBeNull();
        workerPid = Number(match![1]);
        expect(processState(workerPid, { group: true })).toBe('running');
        db.exec('ROLLBACK');
        await fixture.waitFor(
          () => pending() === 0 && processState(workerPid!, { group: true }) === 'absent',
          5000,
          'queued Stop committed and its owned worker exited'
        );
        expect(JSON.stringify(read())).toContain('idle');
      } finally {
        if (db.inTransaction) db.exec('ROLLBACK');
        db.close();
        queue.close();
        if (workerPid !== undefined) {
          await fixture.waitFor(
            () => processState(workerPid!, { group: true }) === 'absent',
            5000,
            'owned Stop worker exited before fixture cleanup'
          );
        }
      }
    },
    { mode: 'input-log' }
  );
});

it('Claude form hooks record forms that close with waiting and refuse every answer (#6424)', async () => {
  await withE2EFixture(async (fixture) => {
    const session = '33333333-3333-4333-8333-333333333333';
    const hook = (event: string, extra: Record<string, unknown> = {}) => ({
      args: ['__hook', 'claude'],
      waitForFlush:
        event === 'Stop'
          ? {
              node: process.execPath,
              script: path.resolve('test/support/wait-hook-flush.mjs'),
              directory: fixture.globalDir,
            }
          : undefined,
      input: { hook_event_name: event, session_id: session, source: 'startup', ...extra },
    });
    const api = (operation: string, input: Record<string, unknown>) => ({
      args: ['api'],
      input: { version: 1, operation, input },
    });
    const question = hook('PreToolUse', {
      tool_name: 'AskUserQuestion',
      tool_use_id: 'toolu_q',
      tool_input: {
        questions: [
          {
            question: 'Which file?',
            header: 'File',
            multiSelect: false,
            options: [{ label: 'a.txt', description: 'first' }, { label: 'b.txt' }],
          },
        ],
      },
    });
    const steps = [
      { args: ['name', 'Form Reader', '-s', '--json'] },
      hook('SessionStart'),
      hook('UserPromptSubmit'),
      question,
      api('forms.list', {}),
      // 4: the open question
      {
        ...api('forms.answer', {
          formId: '00000000-0000-4000-8000-000000000000',
          answer: { choices: [[0]] },
        }),
      },
      // 5: unknown form
      hook('PostToolUse', { tool_name: 'AskUserQuestion', tool_use_id: 'toolu_q' }),
      api('forms.list', {}),
      // 7: answered in the pane, so closed
      hook('PermissionRequest', { tool_name: 'Bash', tool_input: { command: 'ls' } }),
      api('forms.list', {}),
      // 9: the permission form
      hook('Stop'),
      api('forms.list', {}),
      // 11: the turn ended
      hook('UserPromptSubmit'),
      hook('PreToolUse', {
        tool_name: 'ExitPlanMode',
        tool_use_id: 'toolu_p',
        tool_input: { plan: '1. write hello.txt' },
      }),
      api('forms.list', {}),
      // 14: the plan approval
    ];
    const scenario = path.join(fixture.root, 'forms-scenario.json');
    const report = path.join(fixture.root, 'forms-report.json');
    fs.writeFileSync(scenario, JSON.stringify(steps));
    const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;
    const command = [
      'env',
      `TMT_HOME=${fixture.globalDir}`,
      '/opt/tmt-tests/claude',
      fixture.executables.cli.executable,
      scenario,
      report,
    ]
      .map(quote)
      .join(' ');
    const pane = fixture.createShellPane('forms').pane;
    fixture.watchHookFailures(pane);
    fixture.tmux(['send-keys', '-t', pane, '-l', command]);
    fixture.tmux(['send-keys', '-t', pane, 'Enter']);
    await fixture.waitFor(() => fs.existsSync(report), 15000, 'forms report');
    const results = JSON.parse(fs.readFileSync(report, 'utf8')) as Array<{
      code: number;
      stdout: string;
      stderr: string;
    }>;
    expect(results).toHaveLength(steps.length);
    // Hooks decide nothing: each prints nothing and succeeds.
    for (const index of [3, 6, 8, 10, 13])
      expect([results[index].code, results[index].stdout, results[index].stderr]).toEqual([
        0,
        '',
        '',
      ]);
    const forms = (index: number) =>
      JSON.parse(results[index].stdout).forms as Array<Record<string, unknown>>;
    const opened = forms(4);
    expect(opened).toEqual([
      {
        formId: expect.any(String),
        identityId: expect.any(String),
        openedMs: expect.any(Number),
        kind: 'question',
        questions: [
          {
            text: 'Which file?',
            header: 'File',
            choice: 'single',
            options: [{ label: 'a.txt', description: 'first' }, { label: 'b.txt' }],
            freeText: true,
          },
        ],
        truncated: false,
        answerable: false,
        answerIn: 'terminal',
      },
    ]);
    expect(JSON.parse(results[5].stdout).error.code).toBe('FORM_NOT_FOUND');
    expect(forms(7)).toEqual([]);
    expect(forms(9)).toEqual([
      expect.objectContaining({
        kind: 'permission',
        tool: { name: 'Bash', summary: '{"command":"ls"}' },
        answerable: false,
      }),
    ]);
    expect(forms(11)).toEqual([]);
    expect(forms(14)).toEqual([
      expect.objectContaining({ kind: 'planApproval', plan: '1. write hello.txt' }),
    ]);

    // Agy row (#6424): PreToolUse ask_question opens a question form and PostToolUse / PreInvocation close it.
    // Provenance: agy-customizations/docs/hooks.md (PreToolUse/PostToolUse/PreInvocation invocationNum) and Antigravity CLI's ask_question tool schema.
    const agyBin = path.join(fixture.wrapperDir, 'agy');
    fs.copyFileSync('/opt/tmt-tests/claude', agyBin);
    const agySession = '44444444-4444-4444-8444-444444444444';
    const agyHook = (input: Record<string, unknown>) => ({
      args: ['__hook', 'agy'],
      input: { conversationId: agySession, ...input },
    });
    const agyAsk = (id: string) =>
      agyHook({
        hookEventName: 'PreToolUse',
        toolCall: {
          id,
          name: 'ask_question',
          args: {
            questions: [
              { question: 'Which file?', is_multi_select: false, options: ['a.txt', 'b.txt'] },
            ],
          },
        },
      });
    const agyPane = fixture.createShellPane('agy-forms').pane;
    const namedAgy = await fixture.runJsonCli<{ id: string }>(['name', 'Agy Form Reader', '-s'], {
      pane: agyPane,
    });
    expect(namedAgy.code).toBe(0);
    const agyIdentityId = namedAgy.json!.id;
    const agySteps = [
      agyHook({}),
      agyHook({ invocationNum: 1 }),
      agyAsk('call_q1'),
      api('forms.list', { identityId: agyIdentityId }),
      agyHook({
        hookEventName: 'PostToolUse',
        toolCall: { id: 'call_q1', name: 'ask_question', args: {} },
      }),
      api('forms.list', { identityId: agyIdentityId }),
      agyAsk('call_q2'),
      api('forms.list', { identityId: agyIdentityId }),
      agyHook({ invocationNum: 2 }),
      api('forms.list', { identityId: agyIdentityId }),
    ];
    const agyScenario = path.join(fixture.root, 'agy-forms-scenario.json');
    const agyReport = path.join(fixture.root, 'agy-forms-report.json');
    fs.writeFileSync(agyScenario, JSON.stringify(agySteps));
    const agyCommand = [
      'env',
      `TMT_HOME=${fixture.globalDir}`,
      agyBin,
      fixture.executables.cli.executable,
      agyScenario,
      agyReport,
    ]
      .map(quote)
      .join(' ');
    fixture.watchHookFailures(agyPane);
    fixture.tmux(['send-keys', '-t', agyPane, '-l', agyCommand]);
    fixture.tmux(['send-keys', '-t', agyPane, 'Enter']);
    await fixture.waitFor(() => fs.existsSync(agyReport), 15000, 'agy forms report');
    const agyResults = JSON.parse(fs.readFileSync(agyReport, 'utf8')) as Array<{
      code: number;
      stdout: string;
      stderr: string;
    }>;
    expect(agyResults).toHaveLength(agySteps.length);
    for (const index of [2, 4, 6, 8]) {
      expect([
        agyResults[index].code,
        agyResults[index].stdout.trim(),
        agyResults[index].stderr,
      ]).toEqual([0, '{}', '']);
    }
    const agyForms = (index: number) => JSON.parse(agyResults[index].stdout).forms;
    expect(agyForms(3)).toEqual([
      {
        formId: expect.any(String),
        identityId: agyIdentityId,
        openedMs: expect.any(Number),
        kind: 'question',
        questions: [
          {
            text: 'Which file?',
            choice: 'single',
            options: [{ label: 'a.txt' }, { label: 'b.txt' }],
            freeText: true,
          },
        ],
        truncated: false,
        answerable: false,
        answerIn: 'terminal',
      },
    ]);
    expect(agyForms(5)).toEqual([]);
    expect(agyForms(7)).toHaveLength(1);
    expect(agyForms(9)).toEqual([]);
  });
});
