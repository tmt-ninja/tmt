import { copyFileSync, chmodSync, existsSync, readdirSync, statSync, symlinkSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { run } from '../acceptance/harness/ask.js';
import { until } from '../acceptance/harness/process.js';
/** The stand-in provider of scripts/qa: it reports its turns through TMT's real hooks. */
export async function worker(world: any, name: string) {
  const wrap = world.wrapperDirectory, claude = join(wrap, 'claude');
  if (!existsSync(claude)) {
    const folder = join(tmpdir(), `tmt-qa-fake-${process.getuid!()}`);
    const newest = readdirSync(folder).map((f) => join(folder, f)).sort((a, b) => statSync(b).mtimeMs - statSync(a).mtimeMs)[0]!;
    copyFileSync(newest, claude); chmodSync(claude, 0o700);
    if (!existsSync(join(wrap, 'tmt'))) symlinkSync(world.binaries.tmt, join(wrap, 'tmt'));
  }
  const pane = world.tmux(['new-window', '-d', '-P', '-F', '#{pane_id}', '-t', 'acceptance:', '-n', name, '-c', world.workspace, `PATH='${wrap}':"$PATH" exec '${world.binaries.tmt}' run --save ${name} claude`]).trim();
  world.agentPanes.add(pane);
  world.tmux(['set-option', '-w', '-t', pane, 'remain-on-exit', 'on']);
  const row = () => (JSON.parse(run(world, world.binaries.tmt, ['ls', '--json'])) as any);
  const mine = () => { let hit: any; const walk = (x: any) => { if (x && typeof x === 'object') { if (x.name === name && x.session) hit = x; Object.values(x).forEach(walk); } }; walk(row()); return hit; };
  await until(() => world.tmux(['capture-pane', '-p', '-t', pane]).includes('READY'), `${name} is ready`);
  const state = () => mine()?.session?.activity?.state ?? mine()?.session?.activity?.phase ?? JSON.stringify(mine()?.session?.activity ?? null);
  const say = (line: string) => { world.tmux(['send-keys', '-t', pane, '-l', line]); world.tmux(['send-keys', '-t', pane, 'Enter']); };
  return { name, pane, state, say };
}
