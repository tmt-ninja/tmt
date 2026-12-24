import { AsyncLocalStorage } from 'node:async_hooks';
import { execFile, spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import assert from 'node:assert/strict';
import {
  closeSync,
  mkdirSync,
  openSync,
  readSync,
  mkdtempSync,
  readFileSync,
  readdirSync,
  readlinkSync,
  realpathSync,
  rmSync,
  statSync,
} from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { createServer, Server, type Socket } from 'node:net';
import type { Readable } from 'node:stream';
import { fileURLToPath } from 'node:url';
import { resolveCliExecutables, type CliExecutable } from './cli-executable.mjs';

// The container's test-owned Secret Service is reached through its explicit session bus.
const runtimeConnectionEnvironmentKeys = ['DBUS_SESSION_BUS_ADDRESS'] as const;
const neutralParent = fileURLToPath(
  new URL('../../../go/bin/fixtures/runtime-caller-fixture', import.meta.url)
);

// Diagnostic state is bounded and never supplies process ownership or changes cleanup.
type DiagnosticArgument = { bytes: number; sha256: string; literal?: string };
type CliDiagnostic = {
  callId: number;
  sandboxRoot: string;
  executable: string;
  executableSha256: string;
  fixtureArgv: DiagnosticArgument[];
  fixtureArgc: number;
  argv: DiagnosticArgument[];
  argc: number;
  deadlineMs: number;
  events: {
    phase: string;
    atMs: number;
    pid?: number;
    status?: number | null;
    signal?: string | null;
  }[];
  omittedEvents: number;
  preTermination?: object;
  traceback?: object;
  cleanup?: { closeObserved: boolean; remainingGroups: number[]; failed: boolean };
  partialOutput?: { stdout: DiagnosticArgument; stderr: DiagnosticArgument; observedBytes: number };
};
const diagnosticTokens = new Set([
  '--version',
  'upgrade',
  'update',
  '--json',
  '--channel',
  'stable',
  'alpha',
  '__native-install',
  '--archive',
  '--manifest',
  '--prefix',
  '--pin',
  '--unpin',
]);
function diagnosticArgument(value: string): DiagnosticArgument {
  return {
    bytes: Buffer.byteLength(value),
    sha256: createHash('sha256').update(value).digest('hex'),
    ...(diagnosticTokens.has(value) ? { literal: value } : {}),
  };
}
function diagnosticPath(value: string): string {
  return Buffer.byteLength(value) <= 256
    ? value
    : `[path exceeds 256 bytes; sha256=${createHash('sha256').update(value).digest('hex')}]`;
}
function reportDiagnostic(scope: 'call' | 'sandbox' | 'test timeout', diagnostic: object): void {
  try {
    const text = JSON.stringify(diagnostic);
    // Never emit raw output, stdin, environment or unrelated process facts. The one /proc
    // cmdline use is residentCommand's `command` of a leaked sandbox process: a bounded,
    // redacted summary of its argv. It differs from diagnosticArgument/diagnosticTokens, which
    // show only listed tokens plus a hash: a leaked process's argv is how it is named, so any
    // plain word is shown, and everything else only by its byte length.
    console.error(
      `CLI ${scope} diagnostics:`,
      Buffer.byteLength(text) <= 16_384
        ? text
        : JSON.stringify({
            omitted: 'diagnostic representation exceeds 16384 bytes',
            bytes: Buffer.byteLength(text),
            sha256: createHash('sha256').update(text).digest('hex'),
          })
    );
  } catch {
    // Observation/reporting failure cannot replace an original error or interrupt disposal.
  }
}
const caseCalls = new AsyncLocalStorage<CliDiagnostic[]>();

export function captureCliCase(
  run: () => Promise<void>,
  registerTimeoutReport: (report: () => void) => void
): Promise<void> {
  const calls: CliDiagnostic[] = [];
  registerTimeoutReport(() => {
    if (!calls.length) return;
    const recentCalls = calls.map(
      ({ callId, argv, deadlineMs, events, omittedEvents, cleanup }) => ({
        callId,
        argv,
        deadlineMs,
        events,
        omittedEvents,
        cleanup,
      })
    );
    reportDiagnostic('test timeout', { recentCalls });
  });
  return caseCalls.run(calls, run);
}

const lifecycleKey = Symbol('sandbox process lifetime');
interface ActiveRun {
  result: Promise<CliResult>;
  cleanup: Promise<void>;
  stop: () => void;
}

export interface Sandbox {
  readonly [lifecycleKey]: {
    readonly coreExecutable: string;
    closing: boolean;
    runs: Set<ActiveRun>;
    nextCallId: number;
    diagnostics: CliDiagnostic[];
  };
  readonly cli: CliExecutable;
  readonly root: string;
  readonly cwd: string;
  readonly home: string;
  readonly xdgConfigHome: string;
  readonly globalDir: string;
  readonly globalConfig: string;
  readonly database: string;
  readonly localConfig: string;
  readonly env: NodeJS.ProcessEnv;
}

export interface CliResult {
  readonly status: number | null;
  readonly signal: NodeJS.Signals | null;
  readonly stdout: string;
  readonly stderr: string;
}

export interface CliRunOptions {
  /** Bytes to write to stdin before closing it; omitted means stdin is ignored. */
  readonly stdin?: string | Uint8Array;
  /** Keep stdin open after writing, for deadline and cleanup scenarios. */
  readonly closeStdin?: boolean;
  /** Combined stdout/stderr bound. Reply JSON can exceed the legacy 1 MiB bound. */
  readonly outputLimitBytes?: number;
  /** Execution deadline; termination has a separate bounded cleanup phase. */
  readonly deadlineMs?: number;
  /**
   * Take the deadline's path, stack trace included, as soon as a native storage
   * trace line names this phase. `deadlineMs` still bounds a run that never does.
   */
  readonly deadlineAtPhase?: RegExp;
}

export type JsonDocument = Record<string, unknown>;

export function createSandbox(executableEnv: NodeJS.ProcessEnv = process.env): Sandbox {
  const { cli } = resolveCliExecutables(executableEnv);
  const root = mkdtempSync(path.join(os.tmpdir(), 'tmux-team-cli-contract-'));
  try {
    const cwd = path.join(root, 'cwd');
    const home = path.join(root, 'home');
    const xdgConfigHome = path.join(root, 'xdg');
    const tmuxTmpdir = path.join(root, 'tmux');
    const tmpdir = path.join(root, 'tmp');
    mkdirSync(cwd);
    mkdirSync(home);
    mkdirSync(tmuxTmpdir);
    mkdirSync(tmpdir);

    const globalDir = path.join(xdgConfigHome, 'tmt');
    const env: NodeJS.ProcessEnv = {
      TMT_TEST_ROOT: root,
      TMT_AGENT: '1',
      BROWSER: '/usr/bin/true',
      HOME: home,
      XDG_CONFIG_HOME: xdgConfigHome,
      XDG_DATA_HOME: path.join(root, 'xdg-data'),
      XDG_STATE_HOME: path.join(root, 'xdg-state'),
      XDG_CACHE_HOME: path.join(root, 'xdg-cache'),
      CODEX_HOME: path.join(home, '.codex'),
      TMPDIR: tmpdir,
      // No test reaches the network by omission: Digest's anonymous price fetch is off.
      TMT_DIGEST_PRICING_URL: 'off',
      // Ancestor discovery must not reach the host's default tmux server.
      // Native tests never start one; Docker owns real tmux scenarios.
      TMUX_TMPDIR: tmuxTmpdir,
      PATH: [path.dirname(process.execPath), '/usr/bin', '/bin', '/usr/sbin', '/sbin'].join(
        path.delimiter
      ),
      LANG: 'en_US.UTF-8',
      LC_ALL: 'en_US.UTF-8',
    };
    for (const key of runtimeConnectionEnvironmentKeys) {
      const value = process.env[key];
      if (value !== undefined) env[key] = value;
    }
    return {
      [lifecycleKey]: {
        coreExecutable: cli.executable,
        closing: false,
        runs: new Set<ActiveRun>(),
        nextCallId: 0,
        diagnostics: [],
      },
      cli,
      root,
      cwd,
      home,
      xdgConfigHome,
      globalDir,
      globalConfig: path.join(globalDir, 'config.json'),
      database: path.join(globalDir, 'tmt.db'),
      localConfig: path.join(cwd, 'tmt.json'),
      env,
    };
  } catch (error) {
    rmSync(root, { recursive: true, force: true });
    throw error;
  }
}

/** The same sandbox as the user's own terminal: a sandbox is otherwise marked as an agent. */
export function asUser(sandbox: Sandbox): Sandbox {
  const { TMT_AGENT: _agent, ...env } = sandbox.env;
  return { ...sandbox, env };
}

export function runCli(
  sandbox: Sandbox,
  args: readonly string[],
  options: CliRunOptions = {}
): Promise<CliResult> {
  const lifetime = sandbox[lifecycleKey];
  if (lifetime.closing) return Promise.reject(new Error('CLI sandbox is closing.'));
  const run = startRun(sandbox, args, options);
  lifetime.runs.add(run);
  // Keep failed cleanup registered so sandbox disposal cannot delete its files.
  void run.cleanup.then(
    () => lifetime.runs.delete(run),
    () => {}
  );
  // A callback can fail before it awaits the run; disposal still owns cleanup.
  void run.result.catch(() => {});
  return run.result;
}

const traceLimit = 128 * 1024;

// Keep symbols and goroutine numbers only. Arguments, registers, source paths
// and arbitrary stderr must never reach the diagnostic report.
export function goFrames(text: string, limit: number): string[] {
  const frames: string[] = [];
  const runtime: string[] = [];
  let goroutine = '';
  const start = text.indexOf('SIGQUIT:');
  if (start < 0) return [];
  for (const line of text.slice(start).split('\n')) {
    const header = /^goroutine (\d{1,10})\b/.exec(line);
    if (header) goroutine = header[1];
    if (!goroutine) continue;
    const frame =
      /^(?:github\.com\/tmt-ninja\/tmt\/go\/internal\/)?((?:adapters\/storage|cli|invoke|modernc\.org\/(?:sqlite(?:\/lib)?|libc)|database\/sql|syscall|golang\.org\/x\/sys\/unix|internal\/poll|os|runtime)\.(?:\(\*?\w+\)\.)?[\w.]{1,80})\(/.exec(
        line
      );
    if (frame && frame[1].length <= 88) {
      // The signal can land on an idle runtime thread before the worker.
      const target = frame[1].startsWith('runtime.') ? runtime : frames;
      target.push(`g${goroutine} ${frame[1]}`);
    }
  }
  // A deep stack is cut in the libraries, never in TMT's own frames: they say
  // where the program stood, and SQLite alone can fill the whole budget (#8915).
  const own = /^g\d+ (?:adapters\/storage|cli|invoke)\./;
  let room = Math.max(limit - frames.filter((frame) => own.test(frame)).length, 0);
  return frames
    .filter((frame) => own.test(frame) || room-- > 0)
    .concat(runtime)
    .slice(0, limit);
}

// Separate from launcher control and CLI output. A nested Core's stderr may
// belong to Ops. Its runtime duplicates the dump on this per-process stream.
function storageTrace(socketPath: string, onPhase: (phase: string) => void) {
  const streams = new Map<Socket, string>();
  let dumping = false;
  const server = new Server((socket) => {
    socket.on('error', () => socket.destroy());
    if (streams.size >= 8) return socket.destroy();
    streams.set(socket, '');
    socket.setEncoding('utf8');
    socket.on('data', (chunk: string) => {
      const previous = streams.get(socket) ?? '';
      if (previous.length >= traceLimit) return;
      const text = previous + chunk.slice(0, traceLimit - previous.length);
      streams.set(socket, text);
      // Whole lines only, each once: from the one the last chunk left open.
      const lines = text.slice(previous.lastIndexOf('\n') + 1).split('\n');
      for (const line of lines.slice(0, -1)) onPhase(line.slice(line.indexOf(' ') + 1));
    });
    socket.on('close', () => {
      if (!dumping) streams.delete(socket);
    });
  });
  server.on('error', () => {}); // Optional diagnostics never gate launch or cleanup.
  server.listen(socketPath);
  return {
    deadline() {
      dumping = true;
    },
    finish(stderr: string) {
      if (server.listening) server.close();
      for (const socket of streams.keys()) socket.destroy();
      if (!dumping) return;
      // Share one frame budget so several nested dumps cannot crowd out the
      // existing process observations and cleanup proof in the 16 KiB report.
      const limit = Math.floor(64 / (streams.size + 1));
      const processes = [...streams.values()].map((text) => {
        const last = [
          ...text.matchAll(
            /^(\d{1,10}) (open|wal|history|migrate \d{1,4}\/\d{1,4}|migration-commit|hook-queue|hook-dir-sync|hook-validate|secure|write|commit|write-end|checkpoint|close|closed)$/gm
          ),
        ].at(-1);
        return { pid: last?.[1], phase: last?.[2], frames: goFrames(text, limit) };
      });
      return { processes, stderr: goFrames(stderr, limit) };
    },
  };
}

function startRun(sandbox: Sandbox, args: readonly string[], options: CliRunOptions): ActiveRun {
  const outputLimitBytes = options.outputLimitBytes ?? 1024 * 1024;
  const deadlineMs = options.deadlineMs ?? 5_000;
  const hasStdin = options.stdin !== undefined;
  const lifetime = sandbox[lifecycleKey];
  const diagnostic: CliDiagnostic = {
    callId: ++lifetime.nextCallId,
    sandboxRoot: diagnosticPath(sandbox.root),
    executable: diagnosticPath(sandbox.cli.executable),
    executableSha256: createHash('sha256').update(sandbox.cli.executable).digest('hex'),
    fixtureArgv: sandbox.cli.args.slice(0, 8).map(diagnosticArgument),
    fixtureArgc: sandbox.cli.args.length,
    argv: args.slice(0, 8).map(diagnosticArgument),
    argc: args.length,
    deadlineMs,
    events: [],
    omittedEvents: 0,
  };
  // Clones share one sequence. Two recent calls provide context without retaining output bodies.
  lifetime.diagnostics.push(diagnostic);
  if (lifetime.diagnostics.length > 2) lifetime.diagnostics.shift();
  const recent = caseCalls.getStore();
  if (recent) {
    recent.push(diagnostic);
    if (recent.length > 2) recent.shift();
  }
  const record = (
    phase: string,
    detail: { pid?: number; status?: number | null; signal?: string | null } = {}
  ): void => {
    if (diagnostic.events.length === 32) {
      diagnostic.events.splice(16, 1);
      diagnostic.omittedEvents++;
    }
    diagnostic.events.push({ phase, atMs: performance.now(), ...detail });
  };
  record('call-start');
  let cleaned: () => void = () => {};
  let cleanupFailed: (error: Error) => void = () => {};
  const cleanup = new Promise<void>((resolve, reject) => {
    cleaned = resolve;
    cleanupFailed = reject;
  });
  let stop = () => {};
  const result = new Promise<CliResult>((resolve, reject) => {
    let socketRoot: string;
    try {
      // A nested sandbox's TMPDIR can exceed macOS's Unix socket path bound.
      // This private per-run directory has the same explicit cleanup owner.
      socketRoot = mkdtempSync(`/tmp/tmt-cli-parent-${process.pid}-`);
    } catch (error) {
      cleaned();
      record('control-root-failed');
      reportDiagnostic('call', diagnostic);
      reject(error);
      return;
    }
    const socketPath = path.join(socketRoot, 'control');
    const tracePath = path.join(socketRoot, 'storage');
    const trace = /^(?:tmt|tmt-go|tmt-ops)$/.test(path.basename(sandbox.cli.executable))
      ? storageTrace(tracePath, (phase) => {
          if (!options.deadlineAtPhase?.test(phase)) return;
          reached ??= phase;
          expireAtPhase();
        })
      : undefined;
    let reached: string | undefined;
    // Replaced once the run can be stopped; no trace line arrives before that.
    let expireAtPhase = () => {};
    let stderrAtDeadline = 0;
    let child: ReturnType<typeof spawn> | undefined;
    // Decode at the stream boundary so a multibyte UTF-8 character split
    // across OS chunks cannot be corrupted by per-buffer toString() calls.
    // Both output descriptors are configured as pipes when setup starts.
    let stdoutStream: Readable | undefined;
    let stderrStream: Readable | undefined;
    let stdout = '';
    let stderr = '';
    let outputBytes = 0;
    let failure: Error | undefined;
    let controlBytes = 0;
    let completion: { status: number | null; signal: NodeJS.Signals | null } | undefined;
    let cliGroup: number | undefined;
    const groups = new Set<number>();
    const connections = new Set<Socket>();
    let input: Socket | undefined;
    const server = createServer((socket) => {
      if (settled) {
        socket.destroy();
        return;
      }
      connections.add(socket);
      record('control-connected');
      socket.setEncoding('utf8');
      socket.on('error', () => undefined);
      let control = '';
      socket.on('data', (chunk: string) => {
        control += chunk;
        controlBytes += Buffer.byteLength(chunk);
        if (controlBytes > 16384) {
          failure ??= new Error('Neutral-parent control exceeded its bound.');
          beginCleanup();
        }
        let newline: number;
        while ((newline = control.indexOf('\n')) !== -1) {
          const line = control.slice(0, newline);
          control = control.slice(newline + 1);
          try {
            const report: unknown = JSON.parse(line);
            if (typeof report === 'object' && report !== null && 'group' in report) {
              if (
                cliGroup !== undefined ||
                typeof report.group !== 'number' ||
                !Number.isSafeInteger(report.group) ||
                report.group <= 1 ||
                report.group === child?.pid
              )
                throw new Error('Invalid CLI process-group ownership.');
              cliGroup = report.group;
              groups.add(cliGroup);
              record('cli-group-adopted', { pid: cliGroup });
              input = socket;
              if (finishing) {
                stopGroup(cliGroup);
                socket.destroy();
              } else {
                // The bootstrap consumes exactly this acknowledgement, then maps
                // its socket to stdin. Input outlives the setup child's exit.
                socket.write('ready\n');
                record('ready-acknowledged');
                if (options.stdin !== undefined) {
                  if (options.closeStdin === false) socket.write(options.stdin);
                  else socket.end(options.stdin);
                } else socket.end();
                expireAtPhase();
              }
            } else if (typeof report === 'object' && report !== null && 'error' in report) {
              const error = report.error;
              if (
                typeof error !== 'object' ||
                error === null ||
                !('message' in error) ||
                typeof error.message !== 'string' ||
                !('code' in error) ||
                typeof error.code !== 'string'
              )
                throw new Error('Invalid launcher error.');
              failure ??= Object.assign(new Error(error.message), { code: error.code });
              record('launcher-error');
              beginCleanup();
            } else {
              if (completion !== undefined) throw new Error('Duplicate launcher completion.');
              if (
                cliGroup === undefined ||
                typeof report !== 'object' ||
                report === null ||
                !('status' in report) ||
                !('signal' in report)
              )
                throw new Error('Missing selected CLI completion.');
              const { status, signal } = report;
              if (
                !(
                  status === null ||
                  (typeof status === 'number' &&
                    Number.isInteger(status) &&
                    status >= 0 &&
                    status <= 255)
                ) ||
                !(
                  signal === null ||
                  (typeof signal === 'string' && signal in os.constants.signals)
                ) ||
                (status === null) !== (signal !== null)
              )
                throw new Error('Invalid selected CLI completion.');
              completion = { status, signal: signal as NodeJS.Signals | null };
              record('cli-completion', completion);
              beginCleanup();
            }
          } catch (error) {
            failure ??= new Error('Invalid neutral-parent control.', { cause: error });
            beginCleanup();
          }
        }
      });
      socket.once('close', () => {
        connections.delete(socket);
        record('control-closed');
        if (control !== '') {
          failure ??= new Error('Incomplete neutral-parent control.');
          beginCleanup();
        }
        checkCompletion();
      });
    });
    let cleanupError: Error | undefined;
    let cleanupPermissionDenied = false;
    let cleanupOtherFailure = false;
    let inspectionError: unknown;
    let closed: { status: number | null; signal: NodeJS.Signals | null } | undefined;
    let finishing = false;
    let settled = false;
    let cleanupDeadline = 0;
    let nestedCleanupPending = false;
    let nestedInspected = false;
    let nestedCleanupError: Error | undefined;
    const groupExists = (group: number): boolean => {
      if (!groups.has(group)) return false;
      try {
        process.kill(-group, 0);
        return true;
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code === 'ESRCH') {
          groups.delete(group);
          return false;
        }
        throw error;
      }
    };
    const finish = (error?: Error): void => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      diagnostic.traceback = trace?.finish(
        stderr.slice(stderrAtDeadline, stderrAtDeadline + traceLimit)
      );
      if (error) {
        child?.unref();
        stdoutStream?.destroy();
        stderrStream?.destroy();
      }
      for (const socket of connections) socket.destroy();
      const complete = (transportError?: Error): void => {
        try {
          rmSync(socketRoot, { recursive: true, force: true });
        } catch (cause) {
          transportError ??= new Error('Could not remove CLI control socket.', { cause });
        }
        const cleanupFailure = error ?? transportError;
        record('cleanup-settled');
        diagnostic.cleanup = {
          closeObserved: closed !== undefined,
          remainingGroups: [...groups],
          failed: cleanupFailure !== undefined,
        };
        diagnostic.partialOutput = {
          stdout: {
            bytes: Buffer.byteLength(stdout),
            sha256: createHash('sha256').update(stdout).digest('hex'),
          },
          stderr: {
            bytes: Buffer.byteLength(stderr),
            sha256: createHash('sha256').update(stderr).digest('hex'),
          },
          observedBytes: outputBytes,
        };
        if (failure || cleanupFailure) reportDiagnostic('call', diagnostic);
        if (cleanupFailure) {
          cleanupFailed(cleanupFailure);
          reject(
            failure
              ? new AggregateError(
                  [failure, cleanupFailure],
                  `${failure.message} ${cleanupFailure.message}`
                )
              : cleanupFailure
          );
        } else {
          cleaned();
          if (failure) reject(failure);
          else resolve({ ...completion!, stdout, stderr });
        }
      };
      if (server.listening) server.close(complete);
      else complete();
    };
    const signalNested = (dump: boolean): boolean => {
      if (!failure || process.platform !== 'linux' || child?.pid === undefined) return true;
      if (nestedCleanupError || nestedCleanupPending) return false;
      const root = realpathSync(sandbox.root);
      const session = child.pid;
      const residents = sessionResidents(root, session).filter(({ group }) => !groups.has(group));
      if (!residents.length) return true;
      const remaining = Math.min(
        dump ? 100 : 1000,
        Math.floor(cleanupDeadline - performance.now())
      );
      if (remaining <= 0) return false;
      // The native fixture pins each PID before validating and signalling it.
      // A process from another launch can share this sandbox but not this session.
      nestedCleanupPending = true;
      execFile(
        neutralParent,
        [
          ...(dump
            ? ['neutral-dump-residents', lifetime.coreExecutable]
            : ['neutral-stop-residents']),
          root,
          String(session),
          String(remaining),
          ...residents.slice(0, dump ? 8 : 64).map(({ pid, start }) => `${pid}:${start}`),
        ],
        { timeout: remaining, killSignal: 'SIGKILL', maxBuffer: 4096 },
        (error) => {
          nestedCleanupPending = false;
          if (dump) {
            if (error) record('nested-quit-unavailable');
            return;
          }
          if (error)
            nestedCleanupError = new Error('Could not stop nested CLI processes.', {
              cause: error,
            });
        }
      );
      return false;
    };
    const pollCleanup = (): void => {
      if (settled) return;
      let nestedAbsent = false;
      try {
        for (const group of groups) groupExists(group);
        if (groups.size === 0 || !nestedInspected) {
          nestedInspected = true;
          nestedAbsent = signalNested(false);
        }
      } catch (error) {
        // A transient probe failure is not proof of exit. Keep polling until
        // absence is confirmed or the cleanup deadline expires.
        inspectionError = error;
      }
      if (closed && groups.size === 0 && nestedAbsent) {
        // A denied signal or initial probe can race with group exit. Require
        // direct-child close and a subsequent ESRCH probe before excusing it.
        finish(cleanupPermissionDenied && !cleanupOtherFailure ? undefined : cleanupError);
        return;
      }
      if (performance.now() >= cleanupDeadline) {
        finish(
          new Error('CLI process cleanup did not confirm close and group exit within 1000ms.', {
            cause: cleanupError ?? nestedCleanupError ?? inspectionError,
          })
        );
        return;
      }
      setTimeout(pollCleanup, 10);
    };
    const stopGroup = (group: number): void => {
      try {
        // Signal once while still owned; never signal a PID after observing absence.
        if (groupExists(group)) {
          process.kill(-group, 'SIGKILL');
        }
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code === 'ESRCH') groups.delete(group);
        else {
          if ((error as NodeJS.ErrnoException).code === 'EPERM') cleanupPermissionDenied = true;
          else cleanupOtherFailure = true;
          cleanupError = new Error('Could not stop CLI process group.', { cause: error });
        }
      }
    };
    const beginCleanup = (deadline = false): void => {
      if (finishing || settled) return;
      finishing = true;
      clearTimeout(timer);
      cleanupDeadline = performance.now() + 1000;
      record('cleanup-start');
      const terminate = () => {
        input?.destroy();
        if (!child) closed = { status: null, signal: null };
        for (const group of groups) stopGroup(group);
        pollCleanup();
      };
      if (deadline && trace && cliGroup !== undefined && groups.has(cliGroup)) {
        trace.deadline();
        stderrAtDeadline = stderr.length;
        try {
          process.kill(-cliGroup, 'SIGQUIT');
          record('quit-sent', { pid: cliGroup });
        } catch (error) {
          if ((error as NodeJS.ErrnoException).code === 'ESRCH') groups.delete(cliGroup);
          record('quit-unavailable');
        }
        // Keep reading stderr inside the existing cleanup budget. Nested Core
        // commands may lead their own groups in this launch session on Linux.
        try {
          signalNested(true);
        } catch {
          nestedCleanupPending = false;
          record('nested-quit-unavailable');
        }
        setTimeout(terminate, Math.min(150, cleanupDeadline - performance.now()));
        return;
      }
      terminate();
    };
    const expire = (): void => {
      record('deadline');
      diagnostic.preTermination = preTerminationObservation(cliGroup, sandbox.root);
      const stall = !reached && outputBytes === 0 ? ownedDiskStall(child?.pid, sandbox.root) : null;
      // test/support/disk-stall.ts reads this slot to rerun the test once (#6393).
      if (stall)
        (globalThis as Record<symbol, unknown>)[Symbol.for('tmt.test.cliDiskStall')] = stall;
      failure ??= new Error(
        reached
          ? `CLI subprocess was stopped as it reached ${reached}.`
          : `CLI subprocess exceeded the ${deadlineMs} millisecond test bound.${
              stall ? ` CLI disk stall, inconclusive (${stall}).` : ''
            }`
      );
      beginCleanup(true);
    };
    const timer = setTimeout(expire, deadlineMs);
    // The trace and the launcher's group report are separate sockets; the stack
    // trace needs the group, so wait for whichever comes second.
    expireAtPhase = () => {
      if (reached && cliGroup !== undefined && !finishing && !settled) expire();
    };
    record('deadline-armed');
    stop = () => {
      failure ??= new Error('CLI run cancelled during sandbox disposal.');
      beginCleanup();
    };
    const readOutput =
      (stream: 'stdout' | 'stderr') =>
      (chunk: Buffer | string): void => {
        const text = chunk.toString();
        outputBytes += Buffer.byteLength(text);
        if (outputBytes > outputLimitBytes) {
          failure ??= new Error(
            `CLI subprocess exceeded the ${outputLimitBytes}-byte output bound.`
          );
          beginCleanup();
          return;
        }
        if (stream === 'stdout') stdout += text;
        else stderr += text;
      };
    const checkCompletion = (): void => {
      if (!closed || finishing || settled) return;
      // Socket records and stdio close are independent event streams. Wait for
      // both to drain before treating a missing completion as failure.
      if (completion === undefined && connections.size !== 0) return;
      if (completion === undefined)
        failure ??= new Error('Could not establish neutral-parent CLI completion.');
      beginCleanup();
    };
    server.once('error', (error) => {
      failure ??= error;
      beginCleanup();
    });
    server.once('listening', () => {
      record('socket-listening');
      if (finishing || settled) return;
      try {
        record('setup-spawn-requested');
        child = spawn(
          neutralParent,
          [
            'neutral-setup',
            socketPath,
            hasStdin ? 'input' : 'ignore',
            sandbox.cli.executable,
            ...sandbox.cli.args,
            ...args,
          ],
          {
            cwd: sandbox.cwd,
            env: trace
              ? { ...sandbox.env, GOTRACEBACK: 'all', TMT_TEST_STORAGE_TRACE: tracePath }
              : sandbox.env,
            detached: true,
            stdio: ['ignore', 'pipe', 'pipe'],
            windowsHide: true,
          }
        );
      } catch (error) {
        failure = error as Error;
        beginCleanup();
        return;
      }
      if (child.pid !== undefined) groups.add(child.pid);
      record('setup-spawn-returned', { pid: child.pid });
      stdoutStream = child.stdout!;
      stderrStream = child.stderr!;
      stdoutStream.setEncoding('utf8');
      stderrStream.setEncoding('utf8');
      stdoutStream.on('data', readOutput('stdout'));
      stderrStream.on('data', readOutput('stderr'));
      stdoutStream.once('close', () => record('stdout-closed'));
      stderrStream.once('close', () => record('stderr-closed'));
      child.once('spawn', () => record('setup-spawn-observed', { pid: child?.pid }));
      child.on('error', (error) => {
        failure ??= error;
        beginCleanup();
      });
      // Successful setup exits to orphan the supervisor. Its completion record,
      // not setup exit, starts cleanup of the selected CLI and descendants.
      child.once('exit', (status, signal) => {
        record('setup-exit', { status, signal });
        if (status !== 0 || signal !== null) {
          failure ??= new Error('Neutral-parent setup did not exit successfully.');
          beginCleanup();
        }
      });
      child.once('close', (status, signal) => {
        closed = { status, signal };
        record('setup-pipes-closed', { status, signal });
        checkCompletion();
      });
    });
    record('socket-listen-requested');
    server.listen(socketPath);
  });
  return { result, cleanup, stop: () => stop() };
}

export function parseWholeStdout(result: CliResult): JsonDocument {
  assert.equal(result.signal, null);
  assert.equal(result.stderr, '');
  assert.notEqual(result.stdout.trim(), '');
  // Parse the complete stream. Parsing only the final line would allow human
  // output or a second JSON document to leak into JSON mode unnoticed.
  const document = JSON.parse(result.stdout) as unknown;
  assert.equal(typeof document, 'object');
  assert.notEqual(document, null);
  return document as JsonDocument;
}

export function expectError(result: CliResult, code: string, message?: string): JsonDocument {
  const document = parseWholeStdout(result);
  const error = document.error as { code?: unknown; message?: unknown } | undefined;
  assert.ok(error);
  assert.equal(error.code, code);
  assert.ok(typeof error.message === 'string');
  assert.ok(error.message.length > 0);
  if (message !== undefined) assert.equal(error.message, message);
  return document;
}

export function expectJsonSuccess(result: CliResult, value: JsonDocument): void {
  assert.equal(result.status, 0);
  assert.deepEqual(parseWholeStdout(result), value);
}

export function fileSnapshot(root: string): Record<string, string> {
  const snapshot: Record<string, string> = {};
  const visit = (current: string): void => {
    for (const entry of readdirSync(current, { withFileTypes: true })) {
      const entryPath = path.join(current, entry.name);
      if (entry.isDirectory()) visit(entryPath);
      else snapshot[path.relative(root, entryPath)] = readFileSync(entryPath, 'utf8');
    }
  };
  visit(root);
  return snapshot;
}

function processCwds(pid?: number): { pid: number; cwd: string }[] {
  const pids =
    pid === undefined ? readdirSync('/proc').filter((name) => /^\d+$/.test(name)) : [String(pid)];
  return pids.flatMap((name) => {
    try {
      if (statSync(`/proc/${name}`).uid !== process.getuid!()) return [];
      return [
        {
          pid: Number(name),
          cwd: readlinkSync(`/proc/${name}/cwd`).replace(/ \(deleted\)$/, ''),
        },
      ];
    } catch (error) {
      const code = (error as NodeJS.ErrnoException).code;
      if (code === 'ENOENT' || code === 'ESRCH') return [];
      // Same-user system processes can deny cwd access. Only discovery may skip them;
      // an already verified resident must remain a cleanup failure if inspection fails.
      if (pid === undefined && (code === 'EACCES' || code === 'EPERM')) return [];
      throw error;
    }
  });
}

function sandboxProcesses(root: string, pid?: number): number[] {
  return processCwds(pid)
    .filter(({ cwd }) => cwd === root || cwd.startsWith(`${root}${path.sep}`))
    .map(({ pid }) => pid);
}

function sessionResidents(root: string, session: number) {
  return sandboxProcesses(root).flatMap((pid) => {
    try {
      const stat = readFileSync(`/proc/${pid}/stat`, 'utf8');
      const end = stat.lastIndexOf(')');
      const fields = stat
        .slice(end + 2)
        .trim()
        .split(/\s+/);
      if (
        !stat.startsWith(`${pid} (`) ||
        end < 0 ||
        fields[3] !== String(session) ||
        !/^\d{1,20}$/.test(fields[19] ?? '')
      )
        return [];
      return [
        {
          pid,
          group: Number(fields[2]),
          start: fields[19],
          state: fields[0],
          user: fields[11],
          system: fields[12],
        },
      ];
    } catch (error) {
      const code = (error as NodeJS.ErrnoException).code;
      if (code === 'ENOENT' || code === 'ESRCH') return [];
      throw error;
    }
  });
}

/**
 * The leaked process's argv for a diagnostic: a word of up to 32 bytes made only of letters,
 * digits and `._-` is shown (a one-word message too), anything else (a path, a payload, longer
 * text) only by its byte length. At most eight words from the first 4096 bytes, and an
 * unreadable argv is reported as such, never as empty.
 */
function residentCommand(pid: number): (string | { bytes: number })[] | string {
  try {
    const fd = openSync(`/proc/${pid}/cmdline`, 'r');
    let text: string;
    try {
      const buffer = Buffer.alloc(4096);
      text = buffer.subarray(0, readSync(fd, buffer)).toString('utf8');
    } finally {
      closeSync(fd);
    }
    const words = text
      .split('\0')
      .filter((word, index, all) => word !== '' || index < all.length - 1);
    return words
      .slice(0, 8)
      .map((word) =>
        /^[A-Za-z0-9._-]{1,32}$/.test(word) ? word : { bytes: Buffer.byteLength(word) }
      );
  } catch {
    return 'argv unavailable';
  }
}

function residentIdentity(
  pid: number,
  root: string,
  preTermination = false,
  expected?: { session: number; start: string }
): object {
  try {
    // Fixed proc facts only; one read bounds both allocation and observation work.
    const readFact = (name: 'stat' | 'wchan', limit: number): string => {
      const fd = openSync(`/proc/${pid}/${name}`, 'r');
      try {
        const buffer = Buffer.alloc(limit + 1);
        const bytes = readSync(fd, buffer);
        if (bytes > limit) throw new Error('process fact exceeds diagnostic bound');
        return buffer.subarray(0, bytes).toString('utf8');
      } finally {
        closeSync(fd);
      }
    };
    const identity = (): string[] => {
      const text = preTermination
        ? readFact('stat', 8192)
        : readFileSync(`/proc/${pid}/stat`, 'utf8');
      if (!text.startsWith(`${pid} (`)) throw new Error('stat PID differs');
      if (Buffer.byteLength(text) > 8192) throw new Error('stat exceeds diagnostic bound');
      const end = text.lastIndexOf(')');
      const fields = text
        .slice(end + 2)
        .trim()
        .split(/\s+/);
      if (
        end < 0 ||
        fields.length < 20 ||
        !/^[A-Za-z]$/.test(fields[0]) ||
        ![1, 2, 3, 19, ...(preTermination ? [11, 12] : [])].every((index) =>
          /^\d{1,20}$/.test(fields[index])
        )
      )
        throw new Error('invalid stat');
      return fields;
    };
    const before = identity();
    const cwd = readlinkSync(`/proc/${pid}/cwd`).replace(/ \(deleted\)$/, '');
    if (cwd !== root && !cwd.startsWith(`${root}${path.sep}`))
      return { pid, observation: 'no longer a sandbox resident' };
    const executable = readlinkSync(`/proc/${pid}/exe`);
    const wchan = preTermination ? readFact('wchan', 64).trim() : undefined;
    if (preTermination && (Buffer.byteLength(executable) > 256 || !/^[A-Za-z0-9_]*$/.test(wchan!)))
      return { pid, observation: 'endpoint facts unavailable' };
    const after = identity();
    if (
      before[19] !== after[19] ||
      (expected &&
        (before[19] !== expected.start ||
          before[3] !== String(expected.session) ||
          after[3] !== String(expected.session)))
    )
      return { pid, observation: 'identity changed' };
    if (preTermination)
      return {
        pid,
        observation: 'endpoint identity observed',
        ppid: after[1],
        pgid: after[2],
        executable,
        state: after[0],
        cpuTicks: { user: after[11], system: after[12] },
        wchan,
      };
    return {
      pid,
      observation: 'endpoint identity observed',
      startTicks: after[19],
      state: after[0],
      ppid: after[1],
      pgid: after[2],
      session: after[3],
      cwd: diagnosticPath(cwd),
      executable: diagnosticPath(executable),
      command: residentCommand(pid),
    };
  } catch {
    return { pid, observation: 'identity unavailable' };
  }
}

// Keep the original D-state and zero-tick predicate. The invocation's private
// session covers the CLI and nested groups without using the bounded log sample.
function ownedDiskStall(session: number | undefined, root: string): string | null {
  if (session === undefined || process.platform !== 'linux') return null;
  try {
    const privateRoot = realpathSync(root);
    for (const child of sessionResidents(privateRoot, session)) {
      if (child.state !== 'D' || child.user !== '0' || child.system !== '0') continue;
      const facts = residentIdentity(child.pid, privateRoot, true, {
        session,
        start: child.start,
      }) as { state?: string; cpuTicks?: { user: string; system: string }; wchan?: string };
      if (facts.state === 'D' && facts.cpuTicks?.user === '0' && facts.cpuTicks.system === '0') {
        return `pid ${child.pid} in D state at ${facts.wchan || 'unknown'}, 0 CPU ticks, no output`;
      }
    }
  } catch {
    // A failed observation cannot make the attempt eligible for a rerun.
  }
  return null;
}

// Optional observation never supplies process ownership, signalling or cleanup evidence.
function preTerminationObservation(cliPid: number | undefined, root: string): object {
  if (process.platform !== 'linux') return { observation: 'unavailable on this platform' };
  const observed: object[] = [];
  try {
    const processRoot = realpathSync(root);
    const candidates = sandboxProcesses(processRoot)
      .filter((pid) => pid !== cliPid)
      .slice(0, 8);
    const pids = [...(cliPid === undefined ? [] : [cliPid]), ...candidates];
    for (const pid of pids) {
      try {
        // Same-user cwd admission is rechecked before reading any endpoint facts.
        if (sandboxProcesses(processRoot, pid).length === 0) {
          observed.push({ pid, observation: 'no longer a sandbox resident' });
          continue;
        }
        observed.push(residentIdentity(pid, processRoot, true));
      } catch {
        observed.push({ pid, observation: 'admission recheck unavailable' });
      }
    }
    return { observation: 'snapshot', cliPid: cliPid ?? null, processes: observed };
  } catch {
    return { observation: 'discovery unavailable', processes: observed };
  }
}

export async function withSandbox<T>(
  callback: (sandbox: Sandbox) => T | Promise<T>,
  executableEnv: NodeJS.ProcessEnv = process.env
): Promise<T> {
  const sandbox = createSandbox(executableEnv);
  const processRoot = realpathSync(sandbox.root);
  let value: T | undefined;
  let failure: { error: unknown } | undefined;
  try {
    value = await callback(sandbox);
  } catch (error) {
    failure = { error };
  }
  const lifetime = sandbox[lifecycleKey];
  lifetime.closing = true;
  const runs = [...lifetime.runs];
  for (const run of runs) run.stop();
  const results = await Promise.allSettled(runs.map((run) => run.cleanup));
  const errors = results.flatMap((result) => (result.status === 'rejected' ? [result.reason] : []));
  let leak: Error | undefined;
  let residents: object[] = [];
  let residentCount = 0;
  let residentCleanup = 'not required';
  try {
    const leaked = process.platform === 'linux' ? sandboxProcesses(processRoot) : [];
    if (leaked.length) {
      leak = new Error(`Sandbox callback left live processes: ${leaked.join(', ')}.`);
      residentCount = leaked.length;
      residents = leaked.slice(0, 8).map((pid) => ({ pid, observation: 'identity unavailable' }));
      residentCleanup = 'not confirmed';
      for (const pid of leaked) {
        // Recheck cwd immediately before signalling; a recycled or moved PID is not ours.
        if (sandboxProcesses(processRoot, pid).length === 0) {
          const index = leaked.indexOf(pid);
          if (index < residents.length)
            residents[index] = { pid, observation: 'no longer a sandbox resident' };
          continue;
        }
        if (pid === process.pid) throw new Error('The test runner is still inside the sandbox.');
        // Optional endpoint facts are read after the admission recheck and before the signal:
        // SIGKILL ends the process, and a dying process shows nothing a moment later. They
        // never authorize cleanup, and a denied or changed read leaves only pid/unavailable.
        const index = leaked.indexOf(pid);
        const observed = index < residents.length ? residentIdentity(pid, processRoot) : undefined;
        if (observed) residents[index] = observed;
        try {
          process.kill(pid, 'SIGKILL');
        } catch (error) {
          if ((error as NodeJS.ErrnoException).code !== 'ESRCH') throw error;
        }
      }
      const deadline = performance.now() + 1000;
      while (
        sandboxProcesses(processRoot).length ||
        leaked.some((pid) => {
          try {
            process.kill(pid, 0);
            return true;
          } catch (error) {
            if ((error as NodeJS.ErrnoException).code === 'ESRCH') return false;
            throw error;
          }
        })
      ) {
        if (performance.now() >= deadline)
          throw new Error('Sandbox process cleanup did not confirm exit within 1000ms.');
        await new Promise((resolve) => setTimeout(resolve, 10));
      }
      residentCleanup = 'absence confirmed by existing cleanup checks';
    }
  } catch (error) {
    errors.push(error);
  }
  if (errors.length || leak)
    reportDiagnostic('sandbox', {
      sandboxRoot: diagnosticPath(processRoot),
      residents,
      residentCount,
      residentCleanup,
      cleanupFailed: errors.length !== 0,
      recentCalls: lifetime.diagnostics.map(
        ({
          callId,
          executable,
          executableSha256,
          fixtureArgv,
          fixtureArgc,
          argv,
          argc,
          deadlineMs,
          cleanup,
          events,
          omittedEvents,
        }) => ({
          callId,
          executable,
          executableSha256,
          fixtureArgv,
          fixtureArgc,
          argv,
          argc,
          deadlineMs,
          cleanup,
          omittedEvents,
          events: events.filter(({ phase }) =>
            [
              'socket-listening',
              'setup-spawn-observed',
              'cli-group-adopted',
              'ready-acknowledged',
              'setup-exit',
              'cli-completion',
              'setup-pipes-closed',
              'deadline',
              'cleanup-start',
              'cleanup-settled',
            ].includes(phase)
          ),
        })
      ),
    });
  if (errors.length) {
    throw new AggregateError(
      [...(failure ? [failure.error] : []), ...(leak ? [leak] : []), ...errors],
      `CLI sandbox cleanup failed; retained fixture at ${sandbox.root}.`
    );
  }
  try {
    await removeSandboxRoot(sandbox.root);
  } catch (error) {
    throw new AggregateError(
      [...(failure ? [failure.error] : []), ...(leak ? [leak] : []), error],
      (error as Error).message
    );
  }
  if (leak) throw new AggregateError(failure ? [failure.error, leak] : [leak], leak.message);
  if (failure) throw failure.error;
  return value as T;
}

const sandboxRemovalBoundMs = 1000;

/**
 * Removes the sandbox. A process the resident check cannot see (it finds residents by a
 * working directory inside the sandbox) may still be writing while the tree is removed, and
 * the removal then fails with ENOTEMPTY: a shell hung up by its terminal server writes its
 * history into the sandbox HOME as it exits (#7425). Only that error is retried, within the
 * bound the resident check uses; a sandbox that still cannot be removed is a failure that
 * names what was left.
 */
async function removeSandboxRoot(root: string): Promise<void> {
  const deadline = performance.now() + sandboxRemovalBoundMs;
  for (;;) {
    try {
      rmSync(root, { recursive: true, force: true });
      return;
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code !== 'ENOTEMPTY') throw error;
      if (performance.now() >= deadline) {
        let remaining: string;
        try {
          const entries = readdirSync(root, { recursive: true, encoding: 'utf8' }).sort();
          remaining =
            entries.length === 0
              ? 'nothing at the time of this listing'
              : entries.slice(0, 20).join(', ') +
                (entries.length > 20 ? `, and ${entries.length - 20} more` : '');
        } catch (listing) {
          remaining = `unavailable (${(listing as NodeJS.ErrnoException).code ?? 'error'})`;
        }
        throw new Error(
          `CLI sandbox cleanup failed; retained fixture at ${root}. ` +
            `It was still written to after ${sandboxRemovalBoundMs}ms; remaining: ${remaining}`,
          { cause: error }
        );
      }
      await new Promise((resolve) => setTimeout(resolve, 10));
    }
  }
}

/** The account name Core falls back to for `user.name`, read the way Core reads it. */
export function loginName(): string | null {
  try {
    return os.userInfo().username || null;
  } catch {
    return null;
  }
}
