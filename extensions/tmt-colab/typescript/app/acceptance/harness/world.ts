import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import net from 'node:net';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  assertPrivateSocket,
  privateTmux,
  PrivateTmuxRefused,
  type PrivateTmux,
} from '../../../../../../typescript/test/support/private-tmux.js';
import { readJsonLines } from './jsonl.js';
import { alive, OwnedProcess, paneLeader, until } from './process.js';
import { serveLockOwners, signalServeLockOwner } from './serve-lock.js';
import { recordWorld } from './world-registry.js';

const harness = path.dirname(fileURLToPath(import.meta.url));
const repository = path.resolve(harness, '../../../../../..');
/** True when a Unix socket path still accepts a connection. */
function listening(socket: string): Promise<boolean> {
  return new Promise((resolve) => {
    const client = net.connect(socket);
    client.once('connect', () => {
      client.destroy();
      resolve(true);
    });
    client.once('error', () => resolve(false));
  });
}
/** `work`, or a rejection when it has not finished within `ms`; the work itself is not cancelled. */
function bounded<T>(work: Promise<T> | T, ms: number, where = () => ''): Promise<T> {
  return new Promise<T>((resolve, reject) => {
    const timer = setTimeout(
      () => reject(new Error(`did not finish within ${ms} ms${where()}`)),
      ms,
    );
    Promise.resolve(work).then(
      (value) => {
        clearTimeout(timer);
        resolve(value);
      },
      (error) => {
        clearTimeout(timer);
        reject(error);
      },
    );
  });
}
/** Cleanup that may name the stage it is in, so an overrun says where it stopped. */
export type Closer = (stage: (name: string) => void) => Promise<void>;
const quote = (value: string) => `'${value.replaceAll("'", "'\\''")}'`;

/** The longest one registered closer (a browser, a page) may take during dispose(). */
const CLOSER_BOUND_MS = 10_000;

export interface Binaries {
  tmt: string;
  remote: string;
  colab: string;
}

/** Built binaries only; a missing one fails with the build command, never a skip. */
export function resolveBinaries(env = process.env): Binaries {
  const directory = env.TMT_ACCEPTANCE_BIN_DIR ?? path.join(repository, 'go/bin');
  const binaries = {
    tmt: path.join(directory, 'tmt'),
    remote: path.join(directory, 'tmt-remote'),
    colab: path.join(directory, 'tmt-colab'),
  };
  for (const file of Object.values(binaries)) {
    if (!path.isAbsolute(file) || !fs.existsSync(file))
      throw new Error(
        `Missing ${file}. Build the Go CLI, Remote, and Colab binaries using the Colab acceptance guide or set TMT_ACCEPTANCE_BIN_DIR to an absolute directory.`,
      );
  }
  return binaries;
}

/** Colab with its page store on, which is in no package (#8101). A missing one fails with the
 * build command, never a skip. */
export function resolvePageStoreColab(env = process.env): string {
  const directory = env.TMT_ACCEPTANCE_BIN_DIR ?? path.join(repository, 'go/bin');
  const file = path.join(directory, 'tmt-colab-unpackaged-page-store-on');
  if (!path.isAbsolute(file) || !fs.existsSync(file))
    throw new Error(
      `Missing ${file}. Build with: sh go/scripts/build-colab.sh --unpackaged-page-store-on extensions/tmt-colab/typescript/app/dist go/bin/tmt-colab-unpackaged-page-store-on`,
    );
  return file;
}

/** Remote whose network entry opens Colab for the owner, and the `tailscale serve` stand-in in
 * front of it (#8762). Neither is in a package. A missing one fails with the build command. */
export function resolveNetworkColab(env = process.env): { remote: string; proxy: string } {
  const directory = env.TMT_ACCEPTANCE_BIN_DIR ?? path.join(repository, 'go/bin');
  const remote = path.join(directory, 'tmt-remote-unpackaged-network-colab');
  const proxy = path.join(directory, 'examples', 'serve-proxy-fixture');
  for (const [file, command] of [
    [
      remote,
      'go build -trimpath -tags nativecompat,networkcolab -o bin/tmt-remote-unpackaged-network-colab ./cmd/tmt-remote',
    ],
    [
      proxy,
      'go build -trimpath -o bin/examples/serve-proxy-fixture ./test/fixtures/serve-proxy-fixture',
    ],
  ] as const)
    if (!path.isAbsolute(file) || !fs.existsSync(file))
      throw new Error(`Missing ${file}. Build with: cd go && CGO_ENABLED=0 ${command}`);
  return { remote, proxy };
}

/** Core's Go interpreted-provider fixture, packaged under examples/ alongside the CLI.
 * A missing one fails with the build command, never a skip. */
export function resolveProviderFixture(env = process.env): string {
  const directory = env.TMT_ACCEPTANCE_BIN_DIR ?? path.join(repository, 'go/bin');
  const file = path.join(directory, 'examples', 'provider-script-fixture');
  if (!path.isAbsolute(file) || !fs.existsSync(file))
    throw new Error(
      `Missing ${file}. Build with: cd go && CGO_ENABLED=0 go build -trimpath -tags nativecompat -o bin/examples/provider-script-fixture ./test/fixtures/provider-script-fixture (it is read from examples/ of the binaries directory).`,
    );
  return file;
}

export interface CliResult {
  code: number | null;
  stdout: string;
  stderr: string;
  json?: Record<string, unknown>;
}
export interface Agent {
  name: string;
  id: string;
  pane: string;
  /** Rows of the recipient's durable received-operation counter. */
  rows(): Array<Record<string, unknown>>;
  received(requestId?: string): Array<Record<string, unknown>>;
  gate: string;
}

/**
 * One isolated Colab acceptance world: a short root under /tmp (Unix socket paths are
 * limited to about 100 bytes), private HOME/XDG roots, a private tmux server
 * reached only through an asserted `-S` socket, and the real tmt, tmt-remote and
 * tmt-colab binaries. Every child lives in its own process group and dispose()
 * proves each of them, the tmux server and the sockets are gone.
 */
export class AcceptanceWorld {
  readonly root = fs.mkdtempSync(path.join(fs.realpathSync('/tmp'), 'tmt-acc-'));
  readonly home = path.join(this.root, 'home');
  readonly dataRoot = path.join(this.root, 'state');
  readonly workspace = path.join(this.root, 'workspace');
  readonly barrierDirectory = path.join(this.root, 'barrier');
  readonly socketPath: string;
  readonly binaries: Binaries;
  private readonly wrapperDirectory = path.join(this.root, 'wrap');
  /** One line per call of a host browser opener; a world must never write here. */
  readonly openerLog = path.join(this.root, 'opener.log');
  private readonly processes = new Set<OwnedProcess>();
  private readonly servePids = new Set<number>();
  private readonly agentPanes = new Set<string>();
  private readonly closers: Closer[] = [];
  private readonly failureObservers: Array<() => Promise<void>> = [];
  private failureObservation?: Promise<void>;
  private readonly server: PrivateTmux;
  private readonly ambient = {
    TMUX: process.env.TMUX,
    TMUX_TMPDIR: process.env.TMUX_TMPDIR,
  };
  private serverPid = 0;
  private sessionId = '';
  private hostPane = '';
  private disposed = false;
  private disposal?: Promise<string[]>;
  private readonly caseIdentity: { case: string; worker: number };
  private readonly closerBoundMs: number;
  /** The world runs the built binaries, not a harness test's stand-ins. */
  private readonly built: boolean;

  constructor(
    binaries?: Binaries,
    options: {
      closerBoundMs?: number;
      caseIdentity?: { case: string; worker: number };
      tmuxExecutable?: string;
      pageStore?: boolean;
      networkColab?: boolean;
      /** Another build of Colab, or of Remote. */
      colab?: string;
      remote?: string;
    } = {},
  ) {
    this.built = binaries === undefined;
    this.binaries = binaries ?? {
      ...resolveBinaries(),
      ...(options.pageStore ? { colab: resolvePageStoreColab() } : {}),
      ...(options.networkColab ? { remote: resolveNetworkColab().remote } : {}),
      ...(options.colab ? { colab: options.colab } : {}),
      ...(options.remote ? { remote: options.remote } : {}),
    };
    this.caseIdentity = options.caseIdentity ?? { case: 'direct world', worker: -1 };
    this.closerBoundMs = options.closerBoundMs ?? CLOSER_BOUND_MS;
    for (const directory of [
      this.home,
      this.dataRoot,
      this.workspace,
      this.barrierDirectory,
      this.wrapperDirectory,
    ])
      fs.mkdirSync(directory, { recursive: true, mode: 0o700 });
    for (const name of ['config', 'data', 'state', 'cache'])
      fs.mkdirSync(path.join(this.home, name), { mode: 0o700 });
    try {
      this.server = privateTmux({
        root: this.root,
        name: 'tmux',
        env: this.env(),
        executable: options.tmuxExecutable,
        ambient: this.ambient,
      });
      this.socketPath = this.server.socket;
      recordWorld({ root: this.root, socket: this.socketPath });
    } catch (error) {
      fs.rmSync(this.root, { recursive: true, force: true });
      throw error;
    }
  }

  /** Emergency cleanup uses only the recorded world's fixed, asserted socket. */
  static stopServer(root: string, socket: string): void {
    const checked = assertPrivateSocket(socket, root);
    if (checked !== path.join(root, 'tmux.sock'))
      throw new Error('The recorded socket is not the acceptance world socket');
    privateTmux({ root, name: 'tmux', env: process.env }).stop();
  }

  /** Environment for every real child; a pane is added only for tmux callers. */
  env(pane?: string): NodeJS.ProcessEnv {
    return {
      PATH: [this.wrapperDirectory, path.dirname(process.execPath), '/usr/bin', '/bin'].join(
        path.delimiter,
      ),
      HOME: this.home,
      XDG_CONFIG_HOME: path.join(this.home, 'config'),
      XDG_DATA_HOME: path.join(this.home, 'data'),
      XDG_STATE_HOME: path.join(this.home, 'state'),
      XDG_CACHE_HOME: path.join(this.home, 'cache'),
      TMPDIR: this.root,
      LANG: 'C.UTF-8',
      TMT_HOME: this.dataRoot,
      // A world is an agent run: no command may hand a link to the host browser. The opener
      // stand-ins in `start()` and BROWSER are the second line if a command ignores this.
      TMT_AGENT: '1',
      BROWSER: path.join(this.wrapperDirectory, 'open'),
      TMUX_TMPDIR: this.root,
      TMT_EXECUTABLE: path.join(this.root, 'core'),
      TMT_ACCEPTANCE_REAL_TMT: this.binaries.tmt,
      TMT_ACCEPTANCE_BARRIER_DIR: this.barrierDirectory,
      ...(pane === undefined
        ? {}
        : {
            TMUX: `${this.socketPath},${this.serverPid},${this.sessionId}`,
            TMUX_PANE: pane,
          }),
    };
  }

  /** Start the private tmux server and the executables every child resolves. */
  async start(): Promise<void> {
    fs.writeFileSync(
      path.join(this.wrapperDirectory, 'tmux'),
      // Preserve the host socket exclusions, not the caller pane's private TMUX value.
      // Put the real executable ahead of this wrapper to avoid recursion in the shell guard.
      // Core names its selected socket explicitly; accept only this world, then let the guard
      // supply -S itself. All other global options remain subject to the shared guard.
      `#!/bin/sh\nflags=\nwhile [ "$#" -gt 0 ]; do\n` +
        `  case "$1" in\n` +
        `    -u|-2) flags="$flags $1"; shift ;;\n` +
        `    -S) [ "$#" -ge 2 ] && [ "$2" = ${quote(this.socketPath)} ] || { echo 'Refusing a different acceptance socket' >&2; exit 2; }; shift 2 ;;\n` +
        `    *) break ;;\n  esac\ndone\n` +
        `export PATH=${quote(path.dirname(this.server.executable))}:"$PATH"\n` +
        `export TMUX=${quote(this.ambient.TMUX ?? '')} TMUX_TMPDIR=${quote(this.ambient.TMUX_TMPDIR ?? '')}\n` +
        `exec ${quote(path.join(repository, 'scripts/private-tmux.sh'))} ${quote(this.root)} $flags "$@"\n`,
      { mode: 0o700 },
    );
    // Stand-ins for every host opener the policy can find on PATH. They record the call and do
    // nothing, so a command that reaches for a browser fails dispose() instead of opening one.
    for (const opener of ['open', 'xdg-open', 'wslview'])
      fs.writeFileSync(
        path.join(this.wrapperDirectory, opener),
        `#!/bin/sh\necho "${opener} $*" >> ${quote(this.openerLog)}\nexit 0\n`,
        { mode: 0o700 },
      );
    fs.writeFileSync(
      path.join(this.root, 'core'),
      `#!/bin/sh\nexec ${quote(process.execPath)} ${quote(path.join(harness, 'core-barrier.mjs'))} "$@"\n`,
      { mode: 0o700 },
    );
    // The host pane only keeps the private server alive and anchors callers.
    this.tmux([
      'new-session',
      '-d',
      '-s',
      'acceptance',
      '-x',
      '160',
      '-y',
      '50',
      '-c',
      this.workspace,
      `${quote(process.execPath)} -e ${quote('setInterval(() => {}, 1e6)')}`,
    ]);
    this.serverPid = Number(this.tmux(['display-message', '-p', '#{pid}']).trim());
    if (this.tmux(['display-message', '-p', '#{socket_path}']).trim() !== this.socketPath)
      throw new Error('tmux reported a different acceptance socket');
    this.lifecycle('started');
    // TMUX carries the session number without the `$` prefix of #{session_id}.
    this.sessionId = this.tmux(['display-message', '-p', '-t', 'acceptance', '#{session_id}'])
      .trim()
      .replace(/^\$/, '');
    this.hostPane = this.tmux([
      'display-message',
      '-p',
      '-t',
      'acceptance:0.0',
      '#{pane_id}',
    ]).trim();
    if (!this.socketPath || !this.serverPid || !this.hostPane)
      throw new Error('Could not identify the private tmux server');
    // Agent pages (#7522) are made only where a spec turns them on: a world's saved recipients
    // are its fixtures, never pages the other specs count. Stand-in binaries have no Colab.
    if (this.built)
      execFileSync(this.binaries.colab, ['settings', 'agent-pages', 'off', '--json'], {
        cwd: this.workspace,
        env: this.env(this.hostPane),
        stdio: ['ignore', 'pipe', 'pipe'],
        timeout: 30_000,
      });
  }

  /**
   * Put the built `tmt-remote` and `tmt-colab` on the world's PATH, which is how the real core
   * resolves `tmt remote ...` (the public CLI Colab uses to attach to or start the door).
   */
  linkExtensions(): void {
    for (const [name, target] of [
      ['tmt-remote', this.binaries.remote],
      ['tmt-colab', this.binaries.colab],
    ] as const) {
      const link = path.join(this.wrapperDirectory, name);
      if (!fs.existsSync(link)) fs.symlinkSync(target, link);
    }
  }

  /** The next start of Remote is another build of it, as after an upgrade. */
  replaceRemote(file: string): void {
    this.live('replace Remote');
    this.binaries.remote = file;
    fs.rmSync(path.join(this.wrapperDirectory, 'tmt-remote'), { force: true });
    this.linkExtensions();
  }

  /**
   * A test that times out is abandoned, not cancelled: its scenario keeps running while the
   * world is torn down. Once dispose() has begun, nothing may add a child or a closer that no
   * one will stop, so the abandoned scenario fails on its own instead of leaking.
   */
  private live(what: string): void {
    if (this.disposed) throw new Error(`The acceptance world is disposed; cannot ${what}.`);
  }

  tmux(args: string[]): string {
    this.live('run tmux');
    return this.runTmux(args);
  }

  private runTmux(args: string[]): string {
    const result = this.server.run(args, { timeout: 10_000 });
    if (result.error) throw result.error;
    if (result.status !== 0) throw new Error(`Private tmux failed: ${result.stderr}`);
    return result.stdout;
  }

  /** Run the real tmt as a caller in `pane` (default: the host pane). */
  tmt(args: string[], options: { pane?: string; stdin?: string; timeoutMs?: number } = {}) {
    return new Promise<CliResult>((resolve, reject) => {
      this.live('run tmt');
      const child = spawn(this.binaries.tmt, args, {
        cwd: this.workspace,
        env: this.env(options.pane ?? this.hostPane),
        detached: true,
        stdio: ['pipe', 'pipe', 'pipe'],
      });
      let stdout = '';
      let stderr = '';
      const timer = setTimeout(() => {
        try {
          process.kill(-(child.pid ?? 0), 'SIGKILL');
        } catch {
          // Already gone.
        }
        reject(new Error(`tmt ${args.join(' ')} timed out`));
      }, options.timeoutMs ?? 30_000);
      child.stdout.on('data', (chunk: Buffer) => (stdout += chunk));
      child.stderr.on('data', (chunk: Buffer) => (stderr += chunk));
      child.stdin.on('error', () => {});
      child.stdin.end(options.stdin ?? '');
      child.once('error', (error) => {
        clearTimeout(timer);
        reject(error);
      });
      child.once('close', (code) => {
        clearTimeout(timer);
        let json: Record<string, unknown> | undefined;
        try {
          json = JSON.parse(stdout) as Record<string, unknown>;
        } catch {
          // Human output: the caller asserts on stdout/stderr.
        }
        resolve({ code, stdout, stderr, json });
      });
    });
  }

  /** A recipient agent in its own pane, bound as a saved identity. */
  async startAgent(
    name: string,
    options: { gated?: boolean; driver?: 'claude' | 'codex'; stopGated?: boolean } = {},
  ): Promise<Agent> {
    this.live('start an agent');
    const log = path.join(this.root, `${name}.received.jsonl`);
    const gate = path.join(this.root, `${name}.gate`);
    fs.mkdirSync(gate, { mode: 0o700 });
    const pane = this.tmux([
      'new-window',
      '-d',
      '-P',
      '-F',
      '#{pane_id}',
      '-t',
      'acceptance:',
      '-n',
      name,
      '-c',
      this.workspace,
      options.driver
        ? `${quote(process.execPath)} -e ${quote('setInterval(() => {}, 1e6)')}`
        : [
            quote(process.execPath),
            quote(path.join(harness, 'recipient.mjs')),
            quote(this.binaries.tmt),
            quote(log),
            ...(options.gated ? [quote(gate)] : []),
          ].join(' '),
    ]).trim();
    this.agentPanes.add(pane);
    this.tmux(['set-option', '-w', '-t', pane, 'remain-on-exit', 'on']);
    const rows = () => readJsonLines<Record<string, unknown>>(log);
    if (!options.driver)
      await until(() => rows().some((row) => row.event === 'ready'), `${name} readiness`);
    const namingStarted = performance.now();
    const named = await this.tmt(['name', name, '--save', '--json'], { pane });
    if (named.code !== 0 || typeof named.json?.id !== 'string') {
      const namingMs = performance.now() - namingStarted;
      // Caller observation is optional in Core, so its failure can lose the underlying reason.
      // Retain read-only evidence before teardown; neither probe retries the binding.
      assertPrivateSocket(this.socketPath, this.root, this.ambient);
      const probe = (observe: () => string) => {
        const started = performance.now();
        try {
          const output = observe().trim();
          return { elapsedMs: performance.now() - started, output };
        } catch (error) {
          if (error instanceof PrivateTmuxRefused) throw error;
          return { elapsedMs: performance.now() - started, error: String(error) };
        }
      };
      const args = ['display-message', '-p', '-t', pane, '#{pane_id}|#{socket_path}|#{pid}'];
      const evidence = {
        namingMs,
        expected: { pane, socket: this.socketPath, serverPid: this.serverPid },
        direct: probe(() => this.tmux(args)),
        nativeWrapper: probe(() =>
          execFileSync(path.join(this.wrapperDirectory, 'tmux'), ['-u', ...args], {
            env: this.env(pane),
            encoding: 'utf8',
            timeout: 10_000,
          }),
        ),
      };
      throw new Error(
        `Could not name ${name}: ${named.stdout}${named.stderr}\nPrivate caller evidence: ${JSON.stringify(evidence)}`,
      );
    }
    if (options.driver) {
      // A deterministic provider process executes the hook generated by public setup.
      // Core still owns launch/session admission; no store or Remote response is patched.
      const launcher = path.join(this.wrapperDirectory, 'tmt');
      if (!fs.existsSync(launcher)) fs.symlinkSync(this.binaries.tmt, launcher);
      const setup = await this.tmt(['setup', options.driver, '--yes', '--no-usage']);
      if (setup.code !== 0)
        throw new Error(`Provider setup failed: ${setup.stdout}${setup.stderr}`);
      const executable = path.join(this.root, options.driver);
      // Explicit exec makes the pane leader the owned tmt run wrapper on every shell.
      // Native ancestry uses the executable basename, so the provider process stays a native
      // executable named claude/codex rather than a shell wrapper. Core's fixture accepts the
      // managed launch options, then runs the recipient script under the absolute Node named
      // by TMT_TEST_PROVIDER_INTERPRETER; the remaining argv is literal. The parent forwards
      // TERM/INT/HUP and reaps its child; this world still owns the process-group and tmux
      // cleanup after an uncatchable parent death, and the no-leftovers assertion.
      fs.copyFileSync(resolveProviderFixture(), executable, fs.constants.COPYFILE_FICLONE);
      fs.chmodSync(executable, 0o700);
      this.tmux([
        'respawn-pane',
        '-k',
        '-t',
        pane,
        `TMT_TEST_PROVIDER_INTERPRETER=${quote(process.execPath)} exec ${[this.binaries.tmt, 'run', name, executable, path.join(harness, 'recipient.mjs'), this.binaries.tmt, log, options.gated ? gate : '-', options.driver, options.stopGated ? gate : '-'].map(quote).join(' ')} >${quote(path.join(this.root, `${name}.launch.log`))} 2>&1`,
      ]);
      try {
        await until(
          () => rows().some((row) => row.event === 'ready'),
          `${name} provider readiness`,
        );
      } catch (cause) {
        throw new Error(
          `Provider did not start: ${fs.readFileSync(path.join(this.root, `${name}.launch.log`), 'utf8')}\n${this.tmux(['capture-pane', '-p', '-t', pane])}`,
          { cause },
        );
      }
    }
    return {
      name,
      id: named.json.id,
      pane,
      gate,
      rows,
      received: (requestId) =>
        rows().filter(
          (row) => row.event === 'received' && (!requestId || row.requestId === requestId),
        ),
    };
  }

  /** Spawn a long-lived real child (serve, pair) tracked for dispose(). */
  spawn(label: string, executable: string, args: string[], pane?: string): OwnedProcess {
    this.live(`spawn ${label}`);
    const owned = new OwnedProcess(label, executable, args, {
      cwd: this.workspace,
      env: this.env(pane),
      stderrPath: path.join(this.root, `${label}.stderr`),
    });
    this.processes.add(owned);
    this.lifecycle('spawned');
    return owned;
  }

  /** The private root's open serve lock attests ownership even across a new process group. */
  async recordColabServe(): Promise<void> {
    this.live('record Colab serve ownership');
    const lock = path.join(this.dataRoot, 'colab', 'serve.lock');
    let found = new Set<number>();
    let lastMismatch = '';
    await until(
      () => {
        const rows: string[] = [];
        found = serveLockOwners(lock, (row) => rows.push(row));
        if (found.size === 1) return true;
        const mismatch = `Private Colab serve lock has ${found.size} holders: ${rows.join('\n') || '(no rows)'}`;
        if (lastMismatch !== mismatch) console.warn(mismatch);
        lastMismatch = mismatch;
        return false;
      },
      'private Colab serve lock owner',
      3000,
    ).catch((cause: unknown) => {
      throw new Error(lastMismatch || 'Could not inspect private Colab serve lock', { cause });
    });
    for (const pid of found) this.servePids.add(pid);
    this.lifecycle('serve-owned');
  }

  /** Register cleanup that must run before the process checks (browsers, pages). */
  onDispose(close: Closer): void {
    this.live('register a closer');
    this.closers.push(close);
  }

  /** Read bounded diagnostics before cleanup closes the browsers. Never replace the failure. */
  onFailure(observe: () => Promise<void>): void {
    this.live('register failure diagnostics');
    this.failureObservers.push(observe);
  }
  observeFailure(): Promise<void> {
    return (this.failureObservation ??= bounded(
      Promise.allSettled(this.failureObservers.map((observe) => Promise.resolve().then(observe))),
      2_000,
    ).then(
      () => {},
      () => {},
    ));
  }

  // Deterministic barrier on one dispatch.create (see core-barrier.mjs).
  /** Direct sends generate IDs on Enter, so a test may park the next dispatch instead. */
  armNextBarrier(phase: 'before' | 'after'): void {
    this.armBarrier(null, phase);
  }
  armBarrier(operationId: string | null, phase: 'before' | 'after'): void {
    for (const file of ['entered.json', 'release'])
      fs.rmSync(path.join(this.barrierDirectory, file), { force: true });
    fs.writeFileSync(
      path.join(this.barrierDirectory, 'barrier.json'),
      JSON.stringify({ operationId, phase }),
    );
  }
  async barrierEntered(): Promise<Record<string, unknown>> {
    const file = path.join(this.barrierDirectory, 'entered.json');
    await until(
      () => fs.existsSync(file) && fs.statSync(file).size > 0,
      'core barrier entry',
      20_000,
    );
    return JSON.parse(fs.readFileSync(file, 'utf8')) as Record<string, unknown>;
  }
  releaseBarrier(): void {
    fs.writeFileSync(path.join(this.barrierDirectory, 'release'), '');
    fs.rmSync(path.join(this.barrierDirectory, 'barrier.json'), { force: true });
  }
  /** Every real core launch by Remote/Colab children, in order. */
  coreCalls(): Array<{
    operation: string | null;
    operationId: string | null;
    /** A launch other than `api`, by its arguments (`list --json` is Remote's agent list). */
    command?: string | null;
    atMs?: number;
  }> {
    return readJsonLines(path.join(this.barrierDirectory, 'calls.jsonl'));
  }

  /**
   * Stop everything, then prove the world left nothing behind. Cleanup always
   * runs fully; the leak report is thrown afterwards so an injected assertion
   * failure in the scenario still exercises the same checks.
   */
  dispose(): Promise<string[]> {
    if (!this.disposal) {
      this.disposed = true;
      this.disposal = this.teardown();
    }
    return this.disposal;
  }

  /** Only allowlisted identity fields: never child argv, browser URLs or error text. */
  private lifecycle(stage: string, leaks = 0): void {
    console.log(
      `colab-world ${JSON.stringify({
        ...this.caseIdentity,
        root: this.root,
        stage,
        leaks,
        pids: [...this.processes].map((owned) => owned.pid),
        servePids: [...this.servePids],
        tmuxPid: this.serverPid,
        tmuxSocket: this.socketPath,
      })}`,
    );
  }

  /** Close case-owned profiles before the worker admits another page journey. */
  async finishPageJourney(): Promise<void> {
    this.live('finish a page journey');
    const failures = await this.closeResources();
    if (failures.length) throw new Error(failures.join('\n'));
    this.failureObservers.length = 0;
  }

  private async closeResources(): Promise<string[]> {
    const failures: string[] = [];
    for (const close of this.closers.splice(0).reverse()) {
      let stage = '';
      try {
        await bounded(
          close((name) => (stage = name)),
          this.closerBoundMs,
          () => (stage ? ` (in ${stage})` : ''),
        );
      } catch (error) {
        failures.push(`closer: ${error instanceof Error ? error.message : String(error)}`);
      }
    }
    return failures;
  }

  private async teardown(): Promise<string[]> {
    this.lifecycle('begin');
    const leaks: string[] = [];
    const attempt = async (what: string, action: () => Promise<void> | void) => {
      try {
        await action();
        return true;
      } catch (error) {
        leaks.push(`${what}: ${error instanceof Error ? error.message : String(error)}`);
        return false;
      }
    };
    leaks.push(...(await this.closeResources()));
    // Keep tmux alive until its pane children finish: server exit is not proof that
    // tmt run has reaped the provider and recorded session completion.
    for (const pane of this.agentPanes) {
      // Set while a live pane's leader has been asked to stop and has not finished.
      let unfinished = 0;
      await attempt(`agent pane ${pane}`, async () => {
        const state = () =>
          this.runTmux(['list-panes', '-a', '-F', '#{pane_id} #{pane_dead} #{pane_pid}'])
            .split('\n')
            .find((line) => line.startsWith(`${pane} `))
            ?.split(' ');
        const current = state();
        // A scenario may already have removed an offline pane. The final survivor
        // check still refuses any process that outlived that explicit removal.
        if (!current) return;
        const [, dead, pid] = current;
        if (dead !== '1') {
          const leader = paneLeader(String(pid));
          unfinished = leader;
          try {
            process.kill(leader, 'SIGTERM');
          } catch (error) {
            if ((error as NodeJS.ErrnoException).code !== 'ESRCH') throw error;
          }
        }
        await until(
          () => {
            const current = state();
            return !current || current[1] === '1';
          },
          `agent pane ${pane} completion`,
          5_000,
        );
        unfinished = 0;
      });
      if (unfinished) {
        const leader = unfinished;
        await attempt(`agent pane ${pane}`, () => this.hangUp(pane, leader));
      }
    }
    this.lifecycle('processes');
    for (const owned of this.processes) await attempt(owned.label, () => owned.stop());
    const serveStopped = await attempt(
      `Private serve cleanup failed, retained ${this.root}`,
      async () => {
        const lock = path.join(this.dataRoot, 'colab', 'serve.lock');
        for (const pid of this.servePids) {
          if (signalServeLockOwner(lock, pid, 'SIGTERM'))
            await until(() => !alive(pid), 'private Colab serve exit', 5_000);
        }
      },
    );
    // A start that failed after tmux began, before its PID was read, still leaves a server: stop
    // whatever accepts on the world's socket (#5892).
    if (this.serverPid || (await listening(this.socketPath))) {
      await attempt('tmux server', async () => {
        this.server.stop();
        if (this.serverPid)
          await until(() => !alive(this.serverPid), 'private tmux server exit', 5_000);
        // tmux leaves its socket file behind; what matters is that nothing listens on it.
        if (await listening(this.socketPath)) throw new Error('private tmux socket still accepts');
      });
    }
    if (fs.existsSync(this.openerLog))
      leaks.push(`host browser opener called:\n${fs.readFileSync(this.openerLog, 'utf8').trim()}`);
    for (const survivor of this.survivors()) leaks.push(`process remains: ${survivor}`);
    for (const socket of this.sockets()) leaks.push(`socket remains: ${socket}`);
    // TMT_ACCEPTANCE_KEEP=1 keeps the root (logs, stderr, counters) for diagnosis.
    if (serveStopped && process.env.TMT_ACCEPTANCE_KEEP !== '1')
      fs.rmSync(this.root, { recursive: true, force: true });
    this.lifecycle('complete', leaks.length);
    return leaks;
  }

  /**
   * End a pane that did not finish the way a closing terminal does, while the server still runs.
   * The pane stays reported as unfinished. Left to the server's exit, its leader would still be
   * in its own exit path, calling tmux through the world's wrapper (which recreates the root),
   * when the survivors are read. The leader's process group holds the tmt run wrapper and the
   * provider it started; a group that outlives the hangup is killed and reported.
   */
  private async hangUp(pane: string, leader: number): Promise<void> {
    this.runTmux(['kill-pane', '-t', pane]);
    try {
      await until(() => !alive(-leader), `agent pane ${pane} hangup`, 5_000);
    } catch {
      try {
        process.kill(-leader, 'SIGKILL');
      } catch (error) {
        if ((error as NodeJS.ErrnoException).code !== 'ESRCH') throw error;
      }
      await until(() => !alive(-leader), `agent pane ${pane} forced exit`, 5_000);
      throw new Error('process group outlived its hangup');
    }
  }

  /**
   * Processes whose command line still names this world's root or tmux socket, each with who owns
   * it: its parent, process group and age, and the parent's command while that is still running.
   * The detail is for the report only; what counts as a survivor is the command line alone.
   */
  survivors(): string[] {
    const listing = execFileSync('/bin/ps', ['-axo', 'pid=,ppid=,pgid=,etime=,command='], {
      encoding: 'utf8',
    });
    const rows = listing
      .split('\n')
      .map((line) => /^\s*(\d+)\s+(\d+)\s+(\d+)\s+(\S+)\s+(.*)$/.exec(line))
      .filter((row): row is RegExpExecArray => row !== null)
      .map(([, pid, ppid, pgid, age, command]) => ({ pid, ppid, pgid, age, command: command! }));
    return rows
      .filter((row) => row.command.includes(this.root) && !row.command.includes('/bin/ps -axo'))
      .map((row) => {
        const parent = rows.find((candidate) => candidate.pid === row.ppid)?.command ?? 'gone';
        return `${row.pid} ${row.command} (ppid ${row.ppid}, pgid ${row.pgid}, age ${row.age}, parent ${parent})`;
      });
  }

  /** Unix sockets left under the root. */
  sockets(): string[] {
    const found: string[] = [];
    const walk = (directory: string) => {
      if (!fs.existsSync(directory)) return;
      for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
        const file = path.join(directory, entry.name);
        if (entry.isSocket() && file !== this.socketPath) found.push(file);
        else if (entry.isDirectory()) walk(file);
      }
    };
    walk(this.root);
    return found;
  }
}
