import { writeExecutable } from '../../support/executable-fixture.mjs';
import { execFileSync, spawn } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { expect } from 'vite-plus/test';
import { TMUX_COMMAND_INSPECTION } from '../tmux-command-inspection.js';
import { resolveCliExecutables, type CliExecutables } from '../../support/cli-executable.mjs';
import {
  assertPrivateSocket,
  removeStoppedPrivateTmuxSocket,
  stopPrivateTmuxSocket,
} from '../../support/private-tmux.js';
import {
  groupLeader,
  paneOwnedGroups,
  registerFixture,
  stopOwnedGroups,
  type FixtureRegistration,
  type OwnedGroup,
} from './lifecycle.js';

import type {
  CliResult,
  MockEvent,
  MockPane,
  CliRunOptions,
  CliProcess,
  MetadataBarrierOptions,
  E2EFixtureOptions,
} from './types.js';
import {
  waitFor,
  mockReadinessSnapshot,
  processGroupSnapshot,
  waitForEvent,
  waitForProcessExit,
  waitForCapture,
  readMockEvents,
  readPaneTarget,
  waitForMetadataBarrier,
} from './readiness.js';
import {
  killAndWait,
  processState,
  requestObserverPids,
  replyWorkerPids,
  stopAttachedClients,
  serverIsRunning,
  waitForCliResults,
  activeReplyPids,
} from './cleanup.js';

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../../..');
const mockAgentPath = path.join(repoRoot, 'test', 'e2e', 'mock-agent.mjs');
// Generous for one tmux client call on loaded CI; synchronous calls must leave
// the event loop available for the scenario timeout instead of hanging forever.
const TMUX_COMMAND_TIMEOUT_MS = 5_000;

function shellQuote(value: string): string {
  return `'${value.replaceAll("'", "'\\''")}'`;
}

export class E2EFixture {
  private static readonly peers = new Set<E2EFixture>();
  private peerGroup = '';
  private readonly registration: FixtureRegistration;
  readonly executables: CliExecutables;
  readonly root: string;
  readonly socketRoot: string;
  readonly workspace: string;
  readonly globalDir: string;
  readonly logPath: string;
  readonly transportTracePath: string;
  readonly forbiddenTmuxLogPath: string;
  readonly metadataBarrierDirectory: string;
  readonly replyGateDirectory: string;
  readonly socket = `tmt-e2e-${process.pid}-${Math.random().toString(16).slice(2)}`;
  readonly wrapperDir: string;
  readonly tmuxPath: string;
  pane = '';
  panePid = 0;
  serverPid = 0;
  socketPath = '';
  private started = false;
  private env: NodeJS.ProcessEnv = {};
  private panePids: number[] = [];
  private attachedClients: ReturnType<typeof spawn>[] = [];
  private hookFailureWatches: Array<{ watcher: fs.FSWatcher; report: () => void }> = [];
  private cliProcessPids = new Set<number>();
  private cliProcessResults = new Map<number, Promise<CliResult<unknown>>>();

  constructor(options: Pick<E2EFixtureOptions, 'globalDir' | 'executableEnv'> = {}) {
    this.executables = resolveCliExecutables(options.executableEnv);
    this.root = fs.realpathSync(fs.mkdtempSync(path.join(os.tmpdir(), 'tmt-e2e-')));
    try {
      this.socketRoot = fs.realpathSync(
        fs.mkdtempSync(
          path.join(process.platform === 'darwin' ? '/private/tmp' : os.tmpdir(), 'te2e-')
        )
      );
    } catch (error) {
      fs.rmSync(this.root, { recursive: true, force: true });
      throw error;
    }
    this.workspace = path.join(this.root, 'workspace');
    this.logPath = path.join(this.root, 'mock-agent.jsonl');
    this.transportTracePath = path.join(this.root, 'transport-trace.log');
    this.forbiddenTmuxLogPath = path.join(this.root, 'forbidden-tmux.log');
    this.metadataBarrierDirectory = path.join(this.root, 'metadata-barrier');
    this.replyGateDirectory = path.join(this.root, 'reply-gate');
    this.wrapperDir = path.join(this.root, 'bin');
    this.globalDir = options.globalDir ?? path.join(this.root, 'global');
    try {
      this.tmuxPath = execFileSync('/bin/sh', ['-lc', 'command -v tmux'], {
        encoding: 'utf8',
      }).trim();
      if (!this.tmuxPath) throw new Error('tmux was not found on PATH.');
    } catch (error) {
      fs.rmSync(this.root, { recursive: true, force: true });
      fs.rmSync(this.socketRoot, { recursive: true, force: true });
      throw new Error(
        `E2E fixture requires tmux: ${error instanceof Error ? error.message : String(error)}`,
        { cause: error }
      );
    }
    // Prove the absolute socket is private before any server command.
    try {
      assertPrivateSocket(this.expectedSocketPath, this.socketRoot);
      this.registration = registerFixture({
        root: this.root,
        socketRoot: this.socketRoot,
        socketPath: this.expectedSocketPath,
        tmuxPath: this.tmuxPath,
        serverPid: 0,
        paneGroups: [],
        cliGroups: [],
      });
    } catch (error) {
      fs.rmSync(this.root, { recursive: true, force: true });
      fs.rmSync(this.socketRoot, { recursive: true, force: true });
      throw error;
    }
  }

  private get expectedSocketPath(): string {
    return path.join(this.socketRoot, `tmux-${process.getuid!()}`, this.socket);
  }

  private get peerSocketsPath(): string {
    return path.join(this.root, 'peer-tmux-sockets');
  }

  private registerPeerSocket(register: boolean): void {
    if (register) {
      this.peerGroup = fs.realpathSync(this.globalDir);
      E2EFixture.peers.add(this);
    } else if (!E2EFixture.peers.delete(this)) {
      return;
    }
    const peers = [...E2EFixture.peers].filter((peer) => peer.peerGroup === this.peerGroup);
    const sockets = peers.map((peer) => peer.expectedSocketPath).join('\n') + '\n';
    for (const peer of peers) {
      const stage = `${peer.peerSocketsPath}.next`;
      fs.writeFileSync(stage, sockets);
      fs.renameSync(stage, peer.peerSocketsPath);
    }
  }

  async start(options: E2EFixtureOptions = {}): Promise<void> {
    try {
      fs.mkdirSync(this.workspace, { recursive: true });
      fs.mkdirSync(this.globalDir, { recursive: true });
      fs.mkdirSync(this.wrapperDir, { recursive: true });
      fs.mkdirSync(path.dirname(this.expectedSocketPath), { recursive: true, mode: 0o700 });
      if (options.metadataBarrier) fs.mkdirSync(this.metadataBarrierDirectory);
      fs.writeFileSync(this.peerSocketsPath, '');
      writeExecutable(
        path.join(this.wrapperDir, 'tmux'),
        `#!/bin/sh
unset TMUX TMUX_PANE
export TMUX_TMPDIR=${shellQuote(this.socketRoot)}
TMT_E2E_SOCKET_PATH=${shellQuote(this.expectedSocketPath)}
# Explicit -S may reach an exact peer socket registered by another live fixture
# sharing this storage. Socket names (-L) are refused; all calls use -S.
allowed_socket() {
  [ "${'$'}1" = ${shellQuote(this.expectedSocketPath)} ] && return 0
  while IFS= read -r peer; do
    [ "${'$'}1" = "${'$'}peer" ] && return 0
  done < ${shellQuote(this.peerSocketsPath)}
  return 1
}
refuse_socket() {
  echo "E2E fixture refuses a foreign tmux socket" >&2
  exit 97
}
socket_option=""
for arg in "${'$'}@"; do
  if [ -n "${'$'}socket_option" ]; then
    case "${'$'}socket_option" in
      -S) allowed_socket "${'$'}arg" || refuse_socket ;;
      -L) refuse_socket ;;
      -c|-f|-T) socket_option=""; continue ;;
    esac
    socket_option=""
    continue
  fi
  case "${'$'}arg" in
    -c|-f|-L|-S|-T) socket_option="${'$'}arg" ;;
    -S*)
      allowed_socket "${'$'}{arg#-S}" || refuse_socket
      ;;
    -L*) refuse_socket ;;
    -c*|-f*|-T*) ;;
    -*[cfSLT]*) echo "E2E fixture refuses combined tmux socket options" >&2; exit 97 ;;
    -*) ;;
    *) break ;;
  esac
done
if [ -n "${'$'}socket_option" ]; then
  echo "E2E fixture requires a tmux option value" >&2
  exit 97
fi
if [ "${'$'}{TMT_E2E_FORBID_TMUX:-}" = "1" ]; then
  echo "unexpected tmux invocation" >> "${'$'}TMT_E2E_FORBIDDEN_TMUX_LOG"
  exit 97
fi
if [ -n "${'$'}{TMT_E2E_PROGRESS_FILE:-}" ]; then
  : > "${'$'}TMT_E2E_PROGRESS_FILE"
fi
metadata_write=0
metadata_clear=0
# Keep explicit-socket native calls visible to the same barriers and fault injection.
# Inspect the command without changing argv passed to the real tmux binary.
${TMUX_COMMAND_INSPECTION}
if [ "${'$'}tmux_command" = "capture-pane" ]; then
  case "${'$'}{TMT_E2E_CAPTURE_FAULT:-}" in
    exit) exit 97 ;;
    overflow) exec head -c 4194305 /dev/zero ;;
    timeout) exec sleep 5 ;;
  esac
fi
if [ "${'$'}tmux_command" = "set-option" ]; then
  unset_metadata=0
  pane_metadata=0
  command_seen=0
  for arg in "${'$'}@"; do
    # A global -u selects client UTF-8; only set-option's -u clears metadata.
    if [ "${'$'}command_seen" = "0" ]; then
      if [ "${'$'}arg" = "set-option" ]; then command_seen=1; fi
      continue
    fi
    if [ "${'$'}arg" = "-u" ]; then unset_metadata=1; fi
    if [ "${'$'}arg" = "-p" ]; then pane_metadata=1; fi
    if [ "${'$'}arg" = "@tmt.agent" ]; then metadata_write=1; fi
  done
  if [ "${'$'}unset_metadata" = "1" ] && [ "${'$'}pane_metadata" = "1" ] && [ "${'$'}metadata_write" = "1" ]; then
    metadata_clear=1
  fi
  if [ "${'$'}unset_metadata" = "1" ] || [ "${'$'}pane_metadata" = "0" ]; then
    metadata_write=0
  fi
elif [ "${'$'}tmux_command" = "if-shell" ]; then
  # Binding publication uses a conditional tmux command. Match only its
  # concrete set-option branch, not the comparison or unrelated if-shells.
  for arg in "${'$'}@"; do
    case "${'$'}arg" in
      "set-option -p -t "*" @tmt.agent "*) metadata_write=1 ;;
      "set-option -pu -t "*" @tmt.agent") metadata_clear=1 ;;
    esac
  done
fi
if [ -z "${'$'}{TMT_E2E_PROGRESS_FILE:-}" ] && [ -z "${'$'}{TMT_E2E_METADATA_BARRIER_DIR:-}" ] && [ -z "${'$'}{TMT_E2E_TRANSPORT_TRACE_FILE:-}" ]; then
  exec ${shellQuote(this.tmuxPath)} -f /dev/null -S "${'$'}TMT_E2E_SOCKET_PATH" "${'$'}@"
fi
metadata_target=0
if [ "${'$'}{TMT_E2E_METADATA_BARRIER_OPERATION:-publish}" = "clear" ]; then
  metadata_target=${'$'}metadata_clear
else
  metadata_target=${'$'}metadata_write
fi
if [ "${'$'}metadata_target" = "1" ] && [ -n "${'$'}{TMT_E2E_METADATA_BARRIER_DIR:-}" ]; then
  : > "${'$'}TMT_E2E_METADATA_BARRIER_DIR/entered"
  if [ "${'$'}{TMT_E2E_METADATA_BARRIER_PHASE:-}" = "before" ]; then
    barrier_wait=0
    while [ ! -e "${'$'}TMT_E2E_METADATA_BARRIER_DIR/release" ] && [ "${'$'}barrier_wait" -lt 200 ]; do
      sleep 0.01
      barrier_wait=${'$'}((barrier_wait + 1))
    done
    [ -e "${'$'}TMT_E2E_METADATA_BARRIER_DIR/release" ] || exit 124
  fi
fi
trace_transport() {
  if [ -z "${'$'}{TMT_E2E_TRANSPORT_TRACE_FILE:-}" ]; then return; fi
  trace_stage="${'$'}1"
  shift
  trace_argv=""
  for trace_arg in "${'$'}@"; do
    trace_arg=$(printf '%s' "${'$'}trace_arg" | tr '\n' ' ')
    trace_argv="${'$'}trace_argv [${'$'}trace_arg]"
  done
  printf '%s|%s\n' "${'$'}trace_stage" "${'$'}trace_argv" >> "${'$'}TMT_E2E_TRANSPORT_TRACE_FILE"
}
transport_stage=""
case "${'$'}tmux_command" in
  set-buffer) transport_stage="set-buffer" ;;
  paste-buffer) transport_stage="paste-buffer" ;;
  send-keys)
    if [ "${'$'}tmux_command_arg_count" -eq 3 ] && [ "${'$'}tmux_last_arg" = "Enter" ]; then
      transport_stage="submit"
    else
      transport_stage="literal-input"
    fi
    ;;
esac
if [ "${'$'}transport_stage" = "set-buffer" ] && [ "${'$'}{TMT_E2E_TRANSPORT_FAULT_STAGE:-}" = "set-buffer" ]; then
  trace_transport "set-buffer.fault-before" "${'$'}@"
  exit 97
fi
if [ -n "${'$'}transport_stage" ]; then
  trace_transport "${'$'}transport_stage.before" "${'$'}@"
fi
${shellQuote(this.tmuxPath)} -f /dev/null -S "${'$'}TMT_E2E_SOCKET_PATH" "${'$'}@"
status=${'$'}?
if [ -n "${'$'}transport_stage" ]; then
  trace_transport "${'$'}transport_stage.after.${'$'}status" "${'$'}@"
fi
fault_after=0
if [ "${'$'}status" -eq 0 ]; then
  if [ "${'$'}transport_stage" = "paste-buffer" ] && [ "${'$'}{TMT_E2E_TRANSPORT_FAULT_STAGE:-}" = "paste" ]; then
    fault_after=1
  fi
  if [ "${'$'}transport_stage" = "submit" ] && [ "${'$'}{TMT_E2E_TRANSPORT_FAULT_STAGE:-}" = "submit" ]; then
    fault_after=1
  fi
fi
if [ "${'$'}fault_after" -eq 1 ]; then
  trace_transport "${'$'}transport_stage.fault-after" "${'$'}@"
  exit 98
fi
if [ "${'$'}metadata_target" = "1" ] && [ -n "${'$'}{TMT_E2E_METADATA_BARRIER_DIR:-}" ] && [ "${'$'}{TMT_E2E_METADATA_BARRIER_PHASE:-}" = "after" ]; then
  : > "${'$'}TMT_E2E_METADATA_BARRIER_DIR/applied"
  barrier_wait=0
  while [ ! -e "${'$'}TMT_E2E_METADATA_BARRIER_DIR/release" ] && [ "${'$'}barrier_wait" -lt 200 ]; do
    sleep 0.01
    barrier_wait=${'$'}((barrier_wait + 1))
  done
  [ -e "${'$'}TMT_E2E_METADATA_BARRIER_DIR/release" ] || exit 124
fi
exit ${'$'}status
`,
        0o755
      );

      const ambient = { ...process.env };
      // Provider markers: rust/crates/tmt-adapters/src/drivers/{agy,claude,codex,pi}.rs
      // (session_env) and rust/crates/tmt-adapters/src/drivers/codex/channel_context.rs.
      // Herdr and Rex markers: go/internal/adapters/{herdr,rex}/driver.go (CallerEnv).
      for (const name of [
        'TMUX',
        'TMUX_PANE',
        'HERDR_PANE_ID',
        'HERDR_SOCKET_PATH',
        'REX_SERVER',
        'REX_BLOCK',
        'TMT_LAUNCH_OBSERVATION',
        // tmt run's agent marker: whoami's callerKind reads it (#7421).
        'TMT_AGENT',
        'ANTIGRAVITY_AGENT',
        'ANTIGRAVITY_CONVERSATION_ID',
        'CLAUDECODE',
        'CLAUDE_CODE_SESSION_ID',
        'CLAUDE_PID',
        'CODEX_THREAD_ID',
        'CODEX_SANDBOX',
        'TMT_CODEX_CHANNEL_BINDING',
        'TMT_CODEX_CHANNEL_GENERATION',
        'PI_CODING_AGENT',
        'PI_SESSION_ID',
      ]) {
        delete ambient[name];
      }
      this.env = {
        ...ambient,
        PATH: `${this.wrapperDir}${path.delimiter}${process.env.PATH ?? ''}`,
        TMT_E2E_SOCKET: this.socket,
        TMUX_TMPDIR: this.socketRoot,
        // No scenario reaches the network by omission: Digest's price fetch is off.
        TMT_DIGEST_PRICING_URL: 'off',
        TMT_HOME: this.globalDir,
        // The user's approvals. A pane with another HOME belongs to the same user.
        XDG_STATE_HOME: path.join(this.root, 'xdg-state'),
        TMT_MOCK_MODE: options.mode ?? 'respond',
        TMT_MOCK_DELAY_MS: String(options.delayMs ?? 0),
        TMT_MOCK_LOG: this.logPath,
        TMT_TEST_CLI: JSON.stringify(this.executables.cli),
        TMT_TEST_PEER_CLI: JSON.stringify(this.executables.peer),
      };
      if (options.responseBodyBase64 !== undefined)
        this.env.TMT_MOCK_RESPONSE_BODY_BASE64 = options.responseBodyBase64;
      if (options.responseBytes !== undefined)
        this.env.TMT_MOCK_RESPONSE_BYTES = String(options.responseBytes);
      if (options.responseMultibyte) this.env.TMT_MOCK_RESPONSE_MULTIBYTE = '1';
      if (options.replyInput !== undefined) this.env.TMT_MOCK_REPLY_INPUT = options.replyInput;
      if (options.replyDelayMs !== undefined)
        this.env.TMT_MOCK_REPLY_DELAY_MS = String(options.replyDelayMs);
      if (options.replyGate) {
        fs.mkdirSync(this.replyGateDirectory);
        this.env.TMT_MOCK_REPLY_GATE = this.replyGateDirectory;
      }
      if (options.replyFailure) this.env.TMT_MOCK_REPLY_FAILURE = '1';
      if (options.holdReplyEof) this.env.TMT_MOCK_HOLD_REPLY_EOF = '1';
      if (options.replyRetry) this.env.TMT_MOCK_REPLY_RETRY = '1';
      if (options.replyConflict) this.env.TMT_MOCK_REPLY_CONFLICT = '1';
      if (options.replyAckLoss) this.env.TMT_MOCK_REPLY_ACK_LOSS = '1';
      if (options.summaryFailure) this.env.TMT_MOCK_SUMMARY_FAILURE = '1';
      if (options.recordGuidance) this.env.TMT_MOCK_RECORD_GUIDANCE = '1';
      if (options.metadataBarrier) {
        this.enableMetadataBarrier(options.metadataBarrier);
      }
      this.tmux(['-V']);
      await this.launchPrivateServer();
      this.started = true;
      this.registerPeerSocket(true);
    } catch (error) {
      try {
        await this.stop();
      } catch (cleanup) {
        console.error('E2E fixture startup cleanup failed:', cleanup);
      }
      throw new Error(
        `E2E fixture failed to start its private tmux server: ${error instanceof Error ? error.message : String(error)}`,
        { cause: error }
      );
    }
  }

  runCli<T = Record<string, unknown>>(
    args: string[],
    options: CliRunOptions = {}
  ): Promise<CliResult<T>> {
    return this.runCliProcess<T>(args, options).result;
  }

  runCliProcess<T = Record<string, unknown>>(
    args: string[],
    options: CliRunOptions = {}
  ): CliProcess<T> {
    if (!this.started) throw new Error('E2E fixture must be started before invoking the CLI.');
    const env: NodeJS.ProcessEnv = { ...this.env };
    if (options.locale) env.LC_ALL = options.locale;
    if (!options.outsideTmux && !options.withoutTmux) {
      const callerPane = options.pane ?? this.pane;
      env.TMUX = `${this.socketPath},${this.serverPid},${this.paneSessionId(callerPane)}`;
      env.TMUX_PANE = callerPane;
      if (options.caller) {
        if (options.caller.tmux === null) delete env.TMUX;
        else if (options.caller.tmux !== undefined) env.TMUX = options.caller.tmux;
        if (options.caller.pane === null) delete env.TMUX_PANE;
        else if (options.caller.pane !== undefined) env.TMUX_PANE = options.caller.pane;
      }
    } else {
      delete env.TMUX;
      delete env.TMUX_PANE;
    }
    if (options.withoutTmux) {
      delete env.TMUX;
      delete env.TMUX_PANE;
      env.TMT_E2E_FORBID_TMUX = '1';
      env.TMT_E2E_FORBIDDEN_TMUX_LOG = this.forbiddenTmuxLogPath;
    }
    if (options.progressFile) env.TMT_E2E_PROGRESS_FILE = options.progressFile;
    if (options.captureFault) env.TMT_E2E_CAPTURE_FAULT = options.captureFault;
    if (options.transportFault) {
      env.TMT_E2E_TRANSPORT_FAULT_STAGE = options.transportFault.stage;
    }
    if (options.transportTrace || options.transportFault) {
      env.TMT_E2E_TRANSPORT_TRACE_FILE = this.transportTracePath;
    }
    const child = this.registration.allocate(
      () =>
        spawn(this.executables.cli.executable, [...this.executables.cli.args, ...args], {
          cwd: options.cwd ?? this.workspace,
          env,
          detached: true,
          stdio: ['ignore', 'pipe', 'pipe'],
        }),
      (process) => {
        if (!process.pid) return;
        this.cliProcessPids.add(process.pid);
        const recorded = { pid: process.pid, started: '' };
        this.registration.fixture.cliGroups.push(recorded);
        recorded.started = groupLeader(process.pid)?.started ?? '';
      }
    );
    child.stdout.setEncoding('utf8');
    child.stderr.setEncoding('utf8');
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (chunk: string) => (stdout += chunk));
    child.stderr.on('data', (chunk: string) => (stderr += chunk));
    const result = new Promise<CliResult<T>>((resolve) => {
      let settled = false;
      child.once('error', (error) => {
        if (settled) return;
        settled = true;
        stderr += `${error.message}\n`;
        resolve({ code: 1, stdout, stderr });
      });
      child.on('close', (code) => {
        if (settled) return;
        settled = true;
        let json: T | undefined;
        try {
          json = JSON.parse(stdout) as T;
        } catch {
          // The caller receives stdout/stderr for a useful assertion failure.
        }
        resolve({ code: code ?? 1, stdout, stderr, json });
      });
    });
    if (child.pid) this.cliProcessResults.set(child.pid, result as Promise<CliResult<unknown>>);
    const settle = (): void => {
      if (!child.pid) return;
      // Only a group proven absent is untracked; an unknown one stays for fixture cleanup to report.
      if (processState(child.pid, { group: true }) === 'absent')
        this.cliProcessPids.delete(child.pid);
      this.cliProcessResults.delete(child.pid);
    };
    void result.then(settle, settle);
    return {
      pid: child.pid ?? 0,
      result,
      kill(signal = 'SIGTERM') {
        if (!child.pid) return;
        try {
          process.kill(-child.pid, signal);
        } catch (error) {
          if (!(error instanceof Error) || !('code' in error) || error.code !== 'ESRCH') {
            throw error;
          }
        }
      },
    };
  }

  runJsonCli<T = Record<string, unknown>>(
    args: string[],
    options: CliRunOptions = {}
  ): Promise<CliResult<T>> {
    return this.runCli<T>(['--json', ...args], options);
  }

  createWorkspace(name: string): string {
    const workspace = path.join(this.root, name);
    fs.mkdirSync(workspace, { recursive: true });
    return workspace;
  }

  async createMockPane(name: string, workspace = this.workspace): Promise<MockPane> {
    const created = this.createPane(
      name,
      `${shellQuote(process.execPath)} ${shellQuote(mockAgentPath)}`,
      workspace
    );
    await this.waitForMockReady(created.pane, created.pid);
    return created;
  }

  /** A real interactive shell for foreground job-control scenarios. */
  createShellPane(name: string, workspace = this.workspace): MockPane {
    return this.createPane(name, '/bin/bash --noprofile --norc -i', workspace);
  }

  private createPane(name: string, command: string, workspace: string): MockPane {
    if (!this.started) throw new Error('E2E fixture must be started before creating panes.');
    fs.mkdirSync(workspace, { recursive: true });
    return this.registration.allocate(
      () => {
        const pane = this.tmux([
          'new-window',
          '-d',
          '-P',
          '-F',
          '#{pane_id}',
          '-t',
          'e2e',
          '-n',
          name,
          '-c',
          workspace,
          command,
        ]).trim();
        const pid = Number(this.tmux(['display-message', '-p', '-t', pane, '#{pane_pid}']).trim());
        if (!pane || !Number.isInteger(pid) || pid <= 0) {
          throw new Error(`E2E fixture could not create pane '${name}'.`);
        }
        return { pane, pid, workspace };
      },
      (created) => {
        this.panePids.push(created.pid);
        const recorded = { pid: created.pid, started: '' };
        this.registration.fixture.paneGroups.push(recorded);
        recorded.started = groupLeader(created.pid)?.started ?? '';
      }
    );
  }

  /** Attach a real control-mode tmux client to the disposable fixture server. */
  async attachSessionClient(session: string): Promise<void> {
    if (!this.started) throw new Error('E2E fixture must be started before attaching a client.');
    const client = this.registration.allocate(
      () =>
        spawn(
          this.tmuxPath,
          ['-f', '/dev/null', '-S', this.expectedSocketPath, '-C', 'attach-session', '-t', session],
          { env: this.env, detached: true, stdio: ['pipe', 'pipe', 'pipe'] }
        ),
      (process) => {
        this.attachedClients.push(process);
        if (!process.pid) return;
        const recorded = { pid: process.pid, started: '' };
        this.registration.fixture.cliGroups.push(recorded);
        recorded.started = groupLeader(process.pid)?.started ?? '';
      }
    );
    let spawnError: Error | undefined;
    client.once('error', (error) => {
      spawnError = error;
    });
    client.stdout?.resume();
    client.stderr?.resume();
    await this.waitFor(
      () => {
        if (spawnError) {
          throw new Error(`Could not start tmux client for '${session}'.`, { cause: spawnError });
        }
        return (
          client.exitCode === null &&
          client.signalCode === null &&
          client.pid !== undefined &&
          this.tmux(['list-clients', '-t', session, '-F', '#{client_pid}'])
            .trim()
            .split('\n')
            .includes(String(client.pid))
        );
      },
      2_000,
      `tmux client attached to '${session}'`
    );
  }

  /**
   * Restart the fixture's private tmux server while retaining the fixture
   * environment and global directory. Pane user-options belong to a server,
   * so a fresh session is the authoritative persistence boundary for global
   * identities.
   */
  async restartServer(): Promise<MockPane> {
    if (!this.started) throw new Error('E2E fixture must be started before restarting its server.');

    const previousServerPid = this.serverPid;
    try {
      this.tmux(['kill-server']);
    } catch {
      // The server may have exited between the test operation and restart.
    }

    await this.waitFor(
      () => !this.processRuns(previousServerPid),
      2_000,
      'private tmux server to exit before restart'
    );

    return this.launchPrivateServer();
  }

  private async launchPrivateServer(): Promise<MockPane> {
    this.registration.allocate(
      () => {
        this.tmux([
          'new-session',
          '-d',
          '-s',
          'e2e',
          '-x',
          '160',
          '-y',
          '50',
          '-c',
          this.workspace,
          `${shellQuote(process.execPath)} ${shellQuote(mockAgentPath)}`,
        ]);
        this.tmux(['set-option', '-gw', 'pane-border-status', 'top']);
        this.socketPath = this.tmux(['display-message', '-p', '#{socket_path}']).trim();
        this.serverPid = Number(this.tmux(['display-message', '-p', '#{pid}']).trim());
        this.pane = this.tmux(['display-message', '-p', '-t', 'e2e:0.0', '#{pane_id}']).trim();
        this.panePid = Number(
          this.tmux(['display-message', '-p', '-t', this.pane, '#{pane_pid}']).trim()
        );
        if (!this.socketPath || !this.pane) {
          throw new Error('E2E fixture could not determine private server socket and pane ID.');
        }
        if (this.socketPath !== this.expectedSocketPath) {
          throw new Error('E2E fixture selected a socket outside its private server.');
        }
        if (!Number.isInteger(this.panePid) || this.panePid <= 0) {
          throw new Error('E2E fixture could not determine mock-agent pane process ID.');
        }
        if (!Number.isInteger(this.serverPid) || this.serverPid <= 0) {
          throw new Error('E2E fixture could not determine private tmux server process ID.');
        }
        return { pid: this.serverPid, panePid: this.panePid };
      },
      (started) => {
        this.registration.fixture.serverPid = started.pid;
        const recorded = { pid: started.panePid, started: '' };
        this.registration.fixture.paneGroups.push(recorded);
        recorded.started = groupLeader(started.panePid)?.started ?? '';
      }
    );
    await this.waitForMockReady(this.pane, this.panePid);
    this.panePids.push(this.panePid);
    return { pane: this.pane, pid: this.panePid, workspace: this.workspace };
  }

  private async waitForMockReady(pane: string, pid: number): Promise<void> {
    try {
      await this.waitForEvent((event) => event.event === 'ready' && event.pid === pid);
    } catch (error) {
      console.error(
        'E2E mock readiness snapshot:',
        JSON.stringify({
          ...mockReadinessSnapshot(pid, Object.keys(this.env), () =>
            this.tmux(['capture-pane', '-p', '-S', '-100', '-t', pane])
          ),
          processGroup: processGroupSnapshot(pid),
        })
      );
      throw error;
    }
  }

  tmux(args: string[]): string {
    return execFileSync(path.join(this.wrapperDir, 'tmux'), args, {
      env: this.env,
      encoding: 'utf8',
      stdio: ['ignore', 'pipe', 'pipe'],
      timeout: TMUX_COMMAND_TIMEOUT_MS,
      killSignal: 'SIGKILL',
    });
  }

  paneTarget(pane = this.pane): string {
    return readPaneTarget((args) => this.tmux(args), pane);
  }

  paneSessionId(pane = this.pane): string {
    return this.tmux(['display-message', '-p', '-t', pane, '#{session_id}'])
      .trim()
      .replace(/^\$/, '');
  }

  paneMetadata(pane = this.pane): string {
    try {
      return this.tmux(['show-options', '-p', '-t', pane, '-v', '@tmt.agent']).trim();
    } catch {
      return '';
    }
  }

  paneTitle(pane = this.pane): string {
    return this.tmux(['display-message', '-p', '-t', pane, '#{pane_title}']).trim();
  }

  transportTrace(): string[] {
    if (!fs.existsSync(this.transportTracePath)) return [];
    return fs.readFileSync(this.transportTracePath, 'utf8').split('\n').filter(Boolean);
  }

  events(): MockEvent[] {
    return readMockEvents(this.logPath);
  }

  async waitForEvent(
    predicate: (event: MockEvent) => boolean,
    timeoutMs = 2_000
  ): Promise<MockEvent> {
    return waitForEvent(() => this.events(), predicate, timeoutMs);
  }

  async waitFor(
    predicate: () => boolean,
    timeoutMs = 2_000,
    description = 'condition'
  ): Promise<void> {
    return waitFor(predicate, timeoutMs, description);
  }

  async waitForMetadataBarrier(
    signal: 'entered' | 'applied' = 'entered',
    options: { child?: CliProcess<unknown>; timeoutMs?: number } = {}
  ): Promise<void> {
    return waitForMetadataBarrier(this.metadataBarrierDirectory, signal, options);
  }

  releaseMetadataBarrier(): void {
    if (!fs.existsSync(this.metadataBarrierDirectory)) {
      throw new Error('Metadata barrier is not enabled for this fixture.');
    }
    fs.writeFileSync(path.join(this.metadataBarrierDirectory, 'release'), 'release');
  }

  releaseReplyGate(requestId?: string): void {
    if (!fs.existsSync(this.replyGateDirectory)) {
      throw new Error('Reply gate is not enabled for this fixture.');
    }
    if (requestId !== undefined && !/^req_[0-9a-f-]+$/.test(requestId)) {
      throw new Error(`Invalid request ID for reply gate: ${requestId}`);
    }
    const filename = requestId ? `${requestId}.release` : 'release';
    fs.writeFileSync(path.join(this.replyGateDirectory, filename), 'release');
  }

  enableMetadataBarrier(options: MetadataBarrierOptions): void {
    fs.mkdirSync(this.metadataBarrierDirectory, { recursive: true });
    for (const signal of ['entered', 'applied', 'release']) {
      fs.rmSync(path.join(this.metadataBarrierDirectory, signal), { force: true });
    }
    this.env.TMT_E2E_METADATA_BARRIER_DIR = this.metadataBarrierDirectory;
    this.env.TMT_E2E_METADATA_BARRIER_PHASE = options.phase;
    this.env.TMT_E2E_METADATA_BARRIER_OPERATION = options.operation ?? 'publish';
  }

  /** Print owned pane and waiter evidence as soon as a hook readiness failure is published. */
  watchHookFailures(pane: string): void {
    const evidence = path.join(this.globalDir, 'hook-fixture-failure.json');
    let printed = false;
    const report = () => {
      if (printed || !fs.existsSync(evidence)) return;
      printed = true;
      try {
        console.error(`Hook readiness evidence: ${fs.readFileSync(evidence, 'utf8')}`);
        console.error(`Fixture pane:\n${this.capture(100, pane)}`);
      } catch (error) {
        console.error('Could not read hook readiness evidence or fixture pane:', error);
      }
    };
    const watcher = fs.watch(this.globalDir, (_event, name) => {
      if (!name || name.toString() === 'hook-fixture-failure.json') report();
    });
    watcher.on('error', (error) => console.error('Hook readiness evidence watcher failed:', error));
    this.hookFailureWatches.push({ watcher, report });
    report();
  }

  /**
   * Remove everything this fixture owns, then throw one error that aggregates every
   * cleanup failure (a survivor, a timeout or an unknown process state). Retain
   * the owned roots on failure for the suite-end check. Callers with a primary
   * failure must not let this error replace it (see `withE2EFixture`).
   */
  async stop(): Promise<void> {
    for (const { watcher, report } of this.hookFailureWatches) {
      report();
      watcher.close();
    }
    this.hookFailureWatches = [];
    const cliPids = [...this.cliProcessPids];
    const failures: Error[] = [];
    const recordCleanupError = (error: Error): void => {
      failures.push(error);
    };
    const survivors = await killAndWait(cliPids, 'CLI', recordCleanupError);
    if (survivors.length > 0) {
      recordCleanupError(
        new Error(`E2E CLI process groups survived cleanup: ${survivors.join(', ')}`)
      );
    }
    this.cliProcessPids.clear();
    await waitForCliResults(this.cliProcessResults.values());
    if (this.cliProcessResults.size > 0) {
      recordCleanupError(
        new Error(
          `E2E CLI processes did not report termination: ${[...this.cliProcessResults.keys()].join(', ')}`
        )
      );
    }
    this.cliProcessResults.clear();
    // Detached request observers intentionally outlive talk. Only this fixture's
    // recorded request IDs and matching live argv may be stopped here.
    const observers = path.join(this.globalDir, 'request-observers');
    if (fs.existsSync(observers)) {
      const owned = requestObserverPids(observers);
      const survivors = await killAndWait(owned, 'request observer', recordCleanupError);
      if (survivors.length > 0)
        recordCleanupError(
          new Error(`Request observers survived cleanup: ${survivors.join(', ')}`)
        );
    }
    const replyWorkers = path.join(this.globalDir, 'reply-notice-workers');
    if (fs.existsSync(replyWorkers)) {
      const owned = replyWorkerPids(replyWorkers);
      const survivors = await killAndWait(owned, 'reply notice worker', recordCleanupError);
      if (survivors.length > 0)
        recordCleanupError(
          new Error(`Reply notice workers survived cleanup: ${survivors.join(', ')}`)
        );
    }
    const attachedClients = this.attachedClients.splice(0);
    await stopAttachedClients(attachedClients, recordCleanupError);
    const paneGroups: OwnedGroup[] = [...this.registration.fixture.paneGroups];
    if (
      this.serverPid > 0 &&
      processState(this.serverPid) === 'absent' &&
      fs.existsSync(this.expectedSocketPath)
    ) {
      assertPrivateSocket(this.expectedSocketPath, this.socketRoot);
      if (!fs.lstatSync(this.expectedSocketPath).isSocket())
        throw new Error(`E2E socket changed type: ${this.expectedSocketPath}`);
      fs.unlinkSync(this.expectedSocketPath);
    }
    if (fs.existsSync(this.expectedSocketPath)) {
      try {
        for (const line of this.tmux(['list-panes', '-a', '-F', '#{pane_pid}'])
          .split('\n')
          .filter(Boolean)) {
          const pid = Number(line);
          if (!Number.isSafeInteger(pid) || pid <= 1)
            throw new Error(`Invalid E2E pane PID: ${line}`);
          for (const group of paneOwnedGroups(pid)) {
            if (!paneGroups.some((item) => item.pid === group.pid)) paneGroups.push(group);
          }
        }
      } catch (error) {
        if (!removeStoppedPrivateTmuxSocket(this.expectedSocketPath, this.socketRoot, error)) {
          recordCleanupError(
            new Error(
              `Could not record E2E pane groups at ${this.expectedSocketPath}: ${String(error)}`,
              { cause: error }
            )
          );
        }
      }
    }
    if (
      fs.existsSync(this.expectedSocketPath) &&
      (this.serverPid === 0 || processState(this.serverPid) !== 'absent')
    ) {
      try {
        const stopped = stopPrivateTmuxSocket(
          this.expectedSocketPath,
          this.socketRoot,
          this.tmuxPath,
          this.env
        );
        if (
          (stopped.error || stopped.status !== 0) &&
          !removeStoppedPrivateTmuxSocket(this.expectedSocketPath, this.socketRoot, stopped)
        ) {
          throw new Error(String(stopped.error ?? stopped.stderr));
        }
      } catch (error) {
        recordCleanupError(
          new Error(`Could not stop E2E server at ${this.expectedSocketPath}: ${String(error)}`, {
            cause: error,
          })
        );
      }
    }
    this.started = false;
    try {
      stopOwnedGroups(paneGroups);
    } catch (error) {
      recordCleanupError(
        new Error(`E2E pane group cleanup failed: ${String(error)}`, { cause: error })
      );
    }
    if (this.serverPid > 0) {
      const serverExit = await waitForProcessExit([this.serverPid], processState);
      if (serverExit.outcome !== 'exited') {
        recordCleanupError(
          new Error(`E2E server ${this.serverPid} did not exit: ${this.expectedSocketPath}.`)
        );
      }
    }
    if (
      fs.existsSync(this.expectedSocketPath) &&
      this.serverPid > 0 &&
      processState(this.serverPid) === 'absent'
    ) {
      assertPrivateSocket(this.expectedSocketPath, this.socketRoot);
      if (!fs.lstatSync(this.expectedSocketPath).isSocket())
        throw new Error(`E2E socket changed type: ${this.expectedSocketPath}`);
      fs.unlinkSync(this.expectedSocketPath);
    }
    if (fs.existsSync(this.expectedSocketPath)) {
      recordCleanupError(new Error(`E2E socket survived cleanup: ${this.expectedSocketPath}.`));
    }
    const paneExit = await waitForProcessExit(this.panePids, processState);
    if (paneExit.outcome === 'timed-out') {
      recordCleanupError(
        new Error(`E2E mock pane processes did not exit: ${paneExit.running.join(', ')}`)
      );
    }
    if (paneExit.outcome !== 'exited' && paneExit.unknown.length > 0) {
      recordCleanupError(
        new Error(`E2E mock pane process state is unknown: ${paneExit.unknown.join(', ')}`)
      );
    }

    const replyPids = activeReplyPids(this.events());
    const replySurvivors = await killAndWait(replyPids, 'reply', recordCleanupError);
    if (replySurvivors.length > 0) {
      recordCleanupError(
        new Error(`E2E reply process groups survived cleanup: ${replySurvivors.join(', ')}`)
      );
    }
    this.registerPeerSocket(false);
    if (failures.length > 0) {
      throw new AggregateError(
        failures,
        `E2E fixture cleanup failed; retained ${this.root} and ${this.socketRoot}: ${failures.map((failure) => failure.message).join(' ')}`
      );
    }
    this.registration.finish(() => {
      fs.rmSync(this.root, { recursive: true, force: true });
      fs.rmSync(this.socketRoot, { recursive: true, force: true });
    });
  }

  serverIsRunning(): boolean {
    return serverIsRunning(this.socketPath, this.tmuxPath, () => this.serverProcessIsRunning());
  }

  serverProcessIsRunning(): boolean {
    return this.processRuns(this.serverPid);
  }

  mockProcessIsRunning(pid = this.panePid): boolean {
    return this.processRuns(pid);
  }

  /**
   * Whether a recorded process runs. Pid 0 is the fixture's value before a process was
   * recorded, so there is nothing to probe; any other unknown state throws instead of
   * reading as absent.
   */
  private processRuns(pid: number): boolean {
    if (pid === 0) return false;
    const state = processState(pid);
    if (state === 'unknown') throw new Error(`The state of E2E process ${pid} is unknown.`);
    return state === 'running';
  }

  sendMockInput(lines: string[], pane = this.pane): void {
    for (const line of lines) {
      execFileSync(
        path.join(this.wrapperDir, 'tmux'),
        ['send-keys', '-t', pane, '--', line, 'Enter'],
        {
          env: this.env,
          stdio: 'ignore',
        }
      );
    }
  }

  capture(lines = 100, pane = this.pane): string {
    return this.tmux(['capture-pane', '-p', '-t', pane, '-S', `-${lines}`]);
  }

  async waitForCapture(
    predicate: (output: string) => boolean,
    pane = this.pane,
    timeoutMs?: number
  ): Promise<string> {
    return waitForCapture(() => this.capture(100, pane), predicate, timeoutMs);
  }
}

/** Opt-in phase timing (#7091): with `TMT_E2E_TIMING=1`, one `[e2e-timing]` JSON line
 * per fixture gives its start, scenario and stop milliseconds. It only reads the clock. */
const TIMING = process.env.TMT_E2E_TIMING === '1';

export async function withE2EFixture<T>(
  callback: (fixture: E2EFixture) => Promise<T> | T,
  options: E2EFixtureOptions = {}
): Promise<T> {
  const fixture = new E2EFixture(options);
  const phases: Record<string, number> = {};
  let since = performance.now();
  const mark = (phase: 'start' | 'scenario' | 'stop'): void => {
    const now = performance.now();
    phases[phase] = Math.round(now - since);
    since = now;
  };
  const report = (outcome: 'passed' | 'failed'): void => {
    if (!TIMING) return;
    const test = expect.getState().currentTestName ?? 'unknown';
    console.error(`[e2e-timing] ${JSON.stringify({ test, outcome, ...phases })}`);
  };
  let result: T;
  try {
    await fixture.start(options);
    mark('start');
    result = await callback(fixture);
    mark('scenario');
  } catch (primary) {
    mark('start' in phases ? 'scenario' : 'start');
    // The scenario's own failure is the diagnosis; a cleanup failure is reported
    // beside it and never replaces it.
    try {
      await fixture.stop();
    } catch (cleanup) {
      console.error(cleanup);
    }
    mark('stop');
    report('failed');
    throw primary;
  }
  await fixture.stop();
  mark('stop');
  report('passed');
  return result;
}
