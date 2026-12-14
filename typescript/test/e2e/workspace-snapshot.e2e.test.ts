import fs from 'node:fs';
import path from 'node:path';
import { createHash } from 'node:crypto';
import { describe, expect, it } from 'vite-plus/test';
import { withE2EFixture, type E2EFixture } from './harness.js';
import { writeExecutable } from '../support/executable-fixture.mjs';
import { waitForFileContent } from './wait-for-file.js';
import { installTmuxTrace } from './tmux-trace.js';
import { StageBudget } from './stage-budget.js';
import { captureMeterScript } from './capture-meter.js';

type Snapshot = {
  version: number;
  capturedAtMs: number;
  server: { socket: string; process: { pid: number; start: string } };
  sessions: Array<{
    id: string;
    name: string;
    windows: Array<{ index: number; window: string; active: boolean }>;
  }>;
  windows: Array<{
    id: string;
    name: string;
    layout: string;
    visibleLayout: string;
    width: number;
    height: number;
    activePane: string;
  }>;
  panes: Array<{
    id: string;
    window: string;
    index: number;
    left: number;
    top: number;
    width: number;
    height: number;
    cwd: string;
    identity: null | {
      id: string;
      name: string;
      lifetime: string;
      binding: string;
      harness: string | null;
      session: string | null;
    };
    command: null | { argv: string[]; owner: { pid: number; start: string } };
  }>;
};
const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;

// The capture-cost probe owns its deadline: every wait inside it is carved out of the test's own
// timeout, so a stalled stage fails by name before the framework's "Test timed out" can hide it.
const CAPTURE_PROBE_TIMEOUT_MS = 15_000;
const CAPTURE_PROBE_CLEANUP_RESERVE_MS = 3_000;
const CAPTURE_UNCHANGED_STAGE_CAP_MS = 7_000;
const CAPTURE_PUBLICATION_STAGE_CAP_MS = 4_000;
const snapshotPath = (fixture: E2EFixture) =>
  path.join(
    fixture.globalDir,
    'workspace',
    createHash('sha256').update(fixture.socketPath).digest('hex'),
    'latest.json'
  );
const readSnapshot = (fixture: E2EFixture) =>
  JSON.parse(fs.readFileSync(snapshotPath(fixture), 'utf8')) as Snapshot;

// New workspace lifecycle/cost cases additionally fence every call by the exact
// fixture socket, and require a recorded created-server incarnation for cleanup.
function guardWorkspaceServer(fixture: E2EFixture) {
  const socket = fixture.socketPath;
  const invoke = fixture.tmux.bind(fixture);
  let incarnation = '';
  const assertPrivate = () => {
    const relative = path.relative(fixture.socketRoot, socket);
    expect(path.isAbsolute(socket)).toBe(true);
    expect(relative.length).toBeGreaterThan(0);
    expect(path.isAbsolute(relative) || relative.startsWith('..')).toBe(false);
    expect(path.basename(socket)).not.toBe('default');
    expect(socket).not.toBe(`/private/tmp/tmux-${process.getuid!()}/default`);
    expect(socket).not.toBe(
      path.join(process.env.TMUX_TMPDIR ?? '/tmp', `tmux-${process.getuid!()}`, 'default')
    );
  };
  const createdServer = () => {
    assertPrivate();
    incarnation = invoke(['-S', socket, 'display-message', '-p', '#{pid}|#{start_time}']).trim();
    expect(Number(incarnation.split('|')[0])).toBe(fixture.serverPid);
  };
  createdServer();
  fixture.tmux = (args) => {
    assertPrivate();
    if (args.includes('kill-server'))
      expect(invoke(['-S', socket, 'display-message', '-p', '#{pid}|#{start_time}']).trim()).toBe(
        incarnation
      );
    return invoke(['-S', socket, ...args]);
  };
  return { createdServer };
}

/** The meter pane's script, its result files and its stage evidence for one capture probe. */
interface CaptureProbe {
  meter: string;
  script: string;
  result: string;
  status: string;
  psLog: string;
  trace: ReturnType<typeof installTmuxTrace>;
  /** Waits for a meter file inside the stage allowance; a timeout carries the meter's evidence. */
  wait(file: string, allowanceMs: number, description: string): Promise<string>;
}

function prepareCaptureProbe(fixture: E2EFixture, directory: string, meter: string): CaptureProbe {
  const trace = installTmuxTrace(fixture);
  const script = path.join(fixture.root, 'capture-cost.py');
  const result = path.join(fixture.root, 'capture-cost.json');
  const psLog = path.join(fixture.root, 'capture-ps.log');
  const ps = path.join(fixture.wrapperDir, 'ps');
  expect(fs.existsSync(ps)).toBe(false);
  writeExecutable(ps, `#!/bin/sh\nprintf '%s\\n' "$*" >> ${quote(psLog)}\nexec /usr/bin/ps "$@"\n`);
  fs.writeFileSync(
    script,
    captureMeterScript({
      directory,
      result,
      trace: trace.path,
      globalDir: fixture.globalDir,
      command: [fixture.executables.cli.executable, ...fixture.executables.cli.args, 'api'],
    })
  );
  trace.clear();
  const evidence = () => {
    const read = (file: string) => (fs.existsSync(file) ? fs.readFileSync(file, 'utf8') : 'none');
    let pane = 'unavailable';
    try {
      pane = fixture
        .tmux(['capture-pane', '-p', '-t', meter])
        .trimEnd()
        .split('\n')
        .slice(-6)
        .join(' | ');
    } catch {
      // The pane may already be gone; the files above still say where the meter was.
    }
    return `Meter progress: ${read(`${result}.progress`)}; failure: ${read(`${result}.failure`)}; pane tail: ${pane}`;
  };
  return {
    meter,
    script,
    result,
    status: path.join(fixture.root, 'capture-cost.status'),
    psLog,
    trace,
    async wait(file, allowanceMs, description) {
      try {
        return await waitForFileContent(file, { timeoutMs: allowanceMs, description });
      } catch (error) {
        throw new Error(`${(error as Error).message} ${evidence()}`, { cause: error });
      }
    },
  };
}

// The meter ends its own run a little before the stage allowance does, so it reports its own
// failure instead of leaving the test to time out on a file that never appears.
const meterBudgetSeconds = (allowanceMs: number) =>
  String(Math.max(allowanceMs - 500, allowanceMs / 2) / 1000);

function sendToMeter(fixture: E2EFixture, probe: CaptureProbe, command: string[], tail = '') {
  fixture.tmux(['send-keys', '-t', probe.meter, '-l', `${command.map(quote).join(' ')}${tail}`]);
  fixture.tmux(['send-keys', '-t', probe.meter, 'Enter']);
}

async function captureUnchanged(
  fixture: E2EFixture,
  probe: CaptureProbe,
  allowanceMs: number
): Promise<{
  attempted: number;
  published: number;
  skipped: number;
  reasons: Record<string, number>;
}> {
  sendToMeter(
    fixture,
    probe,
    [
      'env',
      `TMT_HOME=${fixture.globalDir}`,
      'python3',
      probe.script,
      'unchanged',
      meterBudgetSeconds(allowanceMs),
    ],
    `; printf '%s' "$?" > ${quote(probe.status)}`
  );
  const status = await probe.wait(probe.status, allowanceMs, 'unchanged capture');
  if (status !== '0') {
    const failure = fs.existsSync(`${probe.result}.failure`)
      ? fs.readFileSync(`${probe.result}.failure`, 'utf8')
      : 'no failure recorded';
    throw new Error(`The capture meter exited ${status}: ${failure}`);
  }
  return JSON.parse(fs.readFileSync(probe.result, 'utf8'));
}

function resetCaptureInterval(directory: string) {
  const stamp = path.join(directory, 'capture-attempt.json');
  const attempt = JSON.parse(fs.readFileSync(stamp, 'utf8'));
  fs.writeFileSync(stamp, JSON.stringify({ ...attempt, attemptedAtMs: 0 }));
}

async function publishChangedLayout(
  fixture: E2EFixture,
  probe: CaptureProbe,
  allowanceMs: number,
  runner = ['python3', probe.script, 'changed', meterBudgetSeconds(allowanceMs)]
) {
  fixture.tmux(['rename-window', '-t', probe.meter, 'capture-publish-control']);
  sendToMeter(fixture, probe, ['env', `TMT_HOME=${fixture.globalDir}`, ...runner]);
  const outcome = JSON.parse(
    await probe.wait(
      `${probe.result}.positive`,
      allowanceMs,
      'changed capture publishes through the real API'
    )
  ) as { error?: string };
  if (outcome.error !== undefined)
    throw new Error(`The changed-layout capture failed in the meter: ${outcome.error}`);
  return outcome;
}

function processIsRunning(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch (error) {
    if ((error as NodeJS.ErrnoException).code === 'ESRCH') return false;
    throw error;
  }
}

describe('event-driven workspace recovery snapshots', () => {
  it(
    'captures an unchanged 32-pane workspace with one topology read and no recovery rewrite',
    { timeout: CAPTURE_PROBE_TIMEOUT_MS },
    async ({ onTestFailed }) => {
      const budget = new StageBudget({
        totalMs: CAPTURE_PROBE_TIMEOUT_MS,
        cleanupReserveMs: CAPTURE_PROBE_CLEANUP_RESERVE_MS,
      });
      // The framework's timeout rejects the test without running any more of it, so the stage
      // that was still running is reported from here.
      onTestFailed(() => console.error(`workspace capture probe: ${budget.evidence()}`));
      await withRestoreFixture(async (fixture) => {
        guardWorkspaceServer(fixture);
        const { directory, recovery, before, probe } = await budget.stage(
          'fixture setup',
          async () => {
            const bound = [fixture.pane];
            for (let index = 1; index < 8; index++)
              bound.push((await fixture.createMockPane(`meter-agent-${index}`)).pane);
            for (let index = 8; index < 31; index++)
              fixture.createShellPane(`meter-shell-${index}`);
            const meter = fixture.createShellPane('capture-meter').pane;
            for (const [index, pane] of bound.entries())
              expect(
                (await fixture.runJsonCli(['name', `Meter ${index}`, '-s'], { pane })).code
              ).toBe(0);
            expect(readSnapshot(fixture).panes).toHaveLength(32);
            const directory = path.dirname(snapshotPath(fixture));
            const recovery = () =>
              fs
                .readdirSync(directory)
                .filter((name) => name !== 'capture-attempt.json')
                .sort()
                .map((name) => {
                  const filename = path.join(directory, name);
                  const metadata = fs.statSync(filename);
                  return {
                    name,
                    bytes: fs.readFileSync(filename).toString('base64'),
                    inode: metadata.ino,
                    mtimeMs: metadata.mtimeMs,
                  };
                });
            const before = recovery();
            return {
              directory,
              recovery,
              before,
              probe: prepareCaptureProbe(fixture, directory, meter),
            };
          }
        );
        const measured = await budget.stage(
          'unchanged acquisition',
          (allowanceMs) => captureUnchanged(fixture, probe, allowanceMs),
          { capMs: CAPTURE_UNCHANGED_STAGE_CAP_MS }
        );
        await budget.stage('unchanged-state checks', () => {
          expect(measured).toEqual({
            attempted: 1,
            published: 0,
            skipped: 0,
            reasons: { unchanged: 1 },
          });
          expect(probe.trace.commands().filter((command) => command === 'list-panes')).toHaveLength(
            1
          );
          expect(fs.existsSync(probe.psLog) ? fs.readFileSync(probe.psLog, 'utf8') : '').toBe('');
          expect(recovery()).toEqual(before);
        });
        // An attempted callback can fail silently. A changed-layout positive
        // control proves this same real API path can acquire and publish content.
        const published = await budget.stage(
          'changed-layout publication',
          (allowanceMs) => {
            resetCaptureInterval(directory);
            return publishChangedLayout(fixture, probe, allowanceMs);
          },
          { capMs: CAPTURE_PUBLICATION_STAGE_CAP_MS }
        );
        await budget.stage('changed-layout checks', () => {
          expect(published).toEqual({ attempted: 1, published: 1, skipped: 0 });
          const changedBytes = fs.readFileSync(snapshotPath(fixture));
          expect(changedBytes).not.toEqual(
            Buffer.from(before.find((entry) => entry.name === 'latest.json')!.bytes, 'base64')
          );
          expect(
            readSnapshot(fixture).windows.some(
              (window) => window.name === 'capture-publish-control'
            )
          ).toBe(true);
          const changedDigest = createHash('sha256').update(changedBytes).digest('hex');
          expect(fs.readFileSync(path.join(directory, `auto-${changedDigest}.json`))).toEqual(
            changedBytes
          );
          const catalogue = JSON.parse(
            fs.readFileSync(path.join(directory, 'generations.json'), 'utf8')
          );
          expect(catalogue.entries.at(-1).id).toBe(`g:${changedDigest}`);
          expect(probe.trace.commands().filter((command) => command === 'list-panes')).toHaveLength(
            2
          );
        });
        console.log('workspace capture probe stages', budget.evidence());
      });
    }
  );

  it('names the changed-layout publication stage when it stalls, and tears the stalled child down', async () => {
    const started = Date.now();
    let stalledPid = 0;
    await withRestoreFixture(async (fixture) => {
      guardWorkspaceServer(fixture);
      const meter = fixture.createShellPane('capture-meter').pane;
      const probe = prepareCaptureProbe(fixture, path.dirname(snapshotPath(fixture)), meter);
      const pidFile = path.join(fixture.root, 'stalled.pid');
      const budget = new StageBudget({ totalMs: 8_000, cleanupReserveMs: 3_000 });
      const failure = await budget
        .stage(
          'changed-layout publication',
          (allowanceMs) =>
            publishChangedLayout(fixture, probe, allowanceMs, [
              'sh',
              '-c',
              `echo $$ > ${quote(pidFile)}; exec sleep 30`,
            ]),
          { capMs: 1_500 }
        )
        .then(
          () => undefined,
          (error: Error) => error
        );
      expect(failure?.message).toContain('Stage "changed-layout publication" failed after');
      expect(failure?.message).toContain('changed capture publishes through the real API');
      expect(failure?.message).toContain('Meter progress: none; failure: none; pane tail:');
      // The stalled stage fails inside its own cap, long before the test's framework timeout.
      expect(Date.now() - started).toBeLessThan(5_000);
      stalledPid = Number(await waitForFileContent(pidFile, { timeoutMs: 1_000 }));
      expect(processIsRunning(stalledPid)).toBe(true);
    });
    const gone = Date.now() + 2_000;
    while (processIsRunning(stalledPid) && Date.now() < gone)
      await new Promise((resolve) => setTimeout(resolve, 25));
    expect(processIsRunning(stalledPid), 'the stalled child outlived the fixture').toBe(false);
  });
});

async function withRestoreFixture(callback: (fixture: E2EFixture) => Promise<void>) {
  let observed: E2EFixture | undefined;
  let ownedPids: number[] = [];
  try {
    await withE2EFixture(async (fixture) => {
      observed = fixture;
      try {
        await callback(fixture);
      } finally {
        if (fixture.serverIsRunning()) {
          ownedPids = fixture
            .tmux(['-u', 'list-panes', '-a', '-F', '#{pane_pid}'])
            .trim()
            .split('\n')
            .map(Number);
          ownedPids.push(Number(fixture.tmux(['-u', 'display-message', '-p', '#{pid}']).trim()));
        }
      }
    });
  } finally {
    if (observed) {
      const fixture = observed;
      await fixture.waitFor(
        () => ownedPids.every((pid) => !fixture.mockProcessIsRunning(pid)),
        2000,
        'restored server and pane processes cleaned up'
      );
      expect(fs.existsSync(fixture.socketPath)).toBe(false);
      expect(fs.existsSync(fixture.root)).toBe(false);
    }
  }
}
