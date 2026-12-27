import { existsSync } from 'node:fs';
import { mkdtemp, readFile, rm, writeFile } from 'node:fs/promises';
import { expect, it, onTestFinished, vi } from 'vite-plus/test';
import { alive, until } from '../acceptance/harness/process.js';

// Real child processes with no browser, tmux, network or user configuration.
async function launch(colab: string) {
  const dir = await mkdtemp('/tmp/colab-door-test-');
  onTestFinished(async () => {
    vi.unstubAllEnvs();
    vi.resetModules();
    await rm(dir, { recursive: true, force: true });
  });
  const record = `${dir}/started`;
  async function executable(name: string, body: string) {
    const path = `${dir}/${name}.mjs`;
    await writeFile(
      path,
      `#!/usr/bin/env node
import { appendFileSync } from 'node:fs';
process.stdin.resume();
appendFileSync(${JSON.stringify(record)}, JSON.stringify({pid: process.pid, root: process.cwd()}) + '\\n');
${body}
`,
      { mode: 0o700 },
    );
    return path;
  }
  vi.stubEnv(
    'TMT_REMOTE_BINARY',
    await executable(
      'remote',
      `console.log('{"state":"ready","address":"http://127.0.0.1:9999/r/test"}');`,
    ),
  );
  vi.stubEnv('TMT_COLAB_BINARY', await executable('colab', colab));
  const { startIsolatedDoor } = await import('../e2e/isolated-door.js');
  const started = async (): Promise<{ pid: number; root: string }[]> =>
    existsSync(record)
      ? (await readFile(record, 'utf8'))
          .trim()
          .split('\n')
          .filter(Boolean)
          .map((line) => JSON.parse(line))
      : [];
  return { ...startIsolatedDoor(), started };
}

async function expectGone(door: Awaited<ReturnType<typeof launch>>, count: number) {
  const started = await door.started();
  expect(started).toHaveLength(count);
  for (const { pid, root } of started) {
    expect(alive(pid)).toBe(false);
    expect(alive(-pid)).toBe(false);
    expect(existsSync(root)).toBe(false);
  }
}

it('stops Remote and removes the private root if Colab exits during setup', async () => {
  const door = await launch('process.exit(1);');
  await expect(door.ready).rejects.toThrow('colab exited');
  await door.stop();
  await expectGone(door, 2);
});

it('can tear down a timed-out setup before Colab emits its descriptor', async () => {
  const door = await launch('// No descriptor.');
  const opening = expect(door.ready).rejects.toThrow('colab exited');
  try {
    await until(async () => (await door.started()).length === 2, 'Colab startup', 3000);
  } finally {
    await door.stop();
  }
  await opening;
  await expectGone(door, 2);
});

it('stops the restarted door after a failed page command', async () => {
  const door = await launch(`
if (process.argv[2] !== 'serve') process.exit(process.argv[2] === 'create' ? 1 : 2);
console.log('{"state":"mounted"}');
`);
  try {
    const app = await door.ready;
    await app.restartRemote();
    await expect(app.createPage('Example', '<p>Page</p>')).rejects.toThrow(
      'page create failed (exit 1)',
    );
  } finally {
    await Promise.all([door.stop(), door.stop()]);
  }
  await expectGone(door, 4);
});

it('fails teardown and still reaps both groups when a serve ignores SIGTERM', async () => {
  const door = await launch(`
process.on('SIGTERM', () => {});
console.log('{"state":"mounted"}');
`);
  await door.ready;
  // Advance the grace deadline, leaving child I/O and exit events real.
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] });
  const stopped = door.stop();
  try {
    vi.advanceTimersByTime(5000);
  } finally {
    vi.useRealTimers();
  }
  await expect(stopped).rejects.toThrow('Isolated door shutdown failed');
  await expectGone(door, 2);
});
