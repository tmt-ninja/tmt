import { createHash } from 'node:crypto';
import fs from 'node:fs';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

/**
 * Every acceptance world this checkout starts, one line each (#5892). A world removes its own
 * private tmux server and root on every exit path it gets to run; a worker that is killed or
 * interrupted runs none, so the run's global setup and teardown sweep what the registry still
 * names. Only a recorded world's own asserted socket is ever stopped, never a PID or a host server.
 */
const checkout = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..');
const directory = fs.realpathSync(os.tmpdir());
const prefix = `tmt-acceptance-worlds-${createHash('sha256').update(checkout).digest('hex').slice(0, 16)}`;
// A worker's sweep test must never stop another worker's active server or erase its records.
// PIDs distinguish nested Playwright runs too. Only the coordinator sweeps across processes.
const registryPath = path.join(directory, `${prefix}-${process.pid}.jsonl`);

export interface RecordedWorld {
  root: string;
  socket: string;
}

/** Record a world as soon as its private server's socket is known. */
export function recordWorld(world: RecordedWorld): void {
  fs.appendFileSync(registryPath, `${JSON.stringify(world)}\n`, { mode: 0o600 });
}

function recorded(registryPath: string): RecordedWorld[] {
  if (!fs.existsSync(registryPath)) return [];
  return fs
    .readFileSync(registryPath, 'utf8')
    .split('\n')
    .flatMap((line) => {
      try {
        const value = JSON.parse(line) as RecordedWorld;
        return typeof value.root === 'string' && typeof value.socket === 'string' ? [value] : [];
      } catch {
        return [];
      }
    });
}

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

/**
 * Stop every recorded world whose private tmux server still accepts on its socket, remove its
 * root (unless TMT_ACCEPTANCE_KEEP=1), forget them all, and say which ones were still running.
 * `stop` is the world's own asserted stopper.
 */
export async function sweepWorlds(
  stop: (root: string, socket: string) => void,
  scope: 'process' | 'checkout',
): Promise<string[]> {
  if (scope === 'process') return sweepRegistry(registryPath, stop);
  // Include the original unsuffixed registry left by interrupted runs before parallelism.
  const filename = new RegExp(`^${prefix}(?:-[0-9]+)?[.]jsonl$`);
  const leaked: string[] = [];
  for (const name of fs.readdirSync(directory)) {
    if (filename.test(name))
      leaked.push(...(await sweepRegistry(path.join(directory, name), stop)));
  }
  return leaked;
}

async function sweepRegistry(
  registryPath: string,
  stop: (root: string, socket: string) => void,
): Promise<string[]> {
  const leaked: string[] = [];
  for (const world of recorded(registryPath)) {
    if (!fs.existsSync(world.socket) || !(await listening(world.socket))) continue;
    leaked.push(world.root);
    stop(world.root, world.socket);
    for (let wait = 0; wait < 50 && (await listening(world.socket)); wait++)
      await new Promise((resolve) => setTimeout(resolve, 100));
    if (await listening(world.socket)) throw new Error(`${world.socket} still accepts after stop`);
    if (process.env.TMT_ACCEPTANCE_KEEP !== '1')
      fs.rmSync(world.root, { recursive: true, force: true });
  }
  fs.rmSync(registryPath, { force: true });
  return leaked;
}
