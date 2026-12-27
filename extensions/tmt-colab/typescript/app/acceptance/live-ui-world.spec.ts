import { chromium, expect, test, type Page } from '@playwright/test';
import { execFileSync, spawn, spawnSync, type ChildProcess } from 'node:child_process';
import * as fs from 'node:fs';
import path from 'node:path';
import { alive, until } from './harness/process.js';
import { AcceptanceWorld } from './harness/world.js';

// The command a member runs (#9597), started as they start it, twice at the same time.
const repository = path.resolve('../../../..');
const appPath = 'extensions/tmt-colab/typescript/app';
const script = path.join(repository, 'extensions/tmt-colab/scripts/live-ui.mjs');

const running = new Set<Command>();
/** A test that times out leaves no command: each one ends its own world. */
test.afterEach(async () => {
  for (const command of running) await command.end();
});

/** A checkout with a source of its own; everything else in it is linked. */
function checkout(root: string): string {
  let from = repository;
  let to = root;
  for (const part of appPath.split('/')) {
    fs.mkdirSync(to, { recursive: true });
    for (const entry of fs.readdirSync(from))
      if (entry !== part && entry !== '.git')
        fs.symlinkSync(path.join(from, entry), path.join(to, entry));
    from = path.join(from, part);
    to = path.join(to, part);
  }
  fs.mkdirSync(to);
  for (const entry of fs.readdirSync(from))
    if (entry === 'src')
      fs.cpSync(path.join(from, entry), path.join(to, entry), { recursive: true });
    else if (/\.(ts|json|html)$/.test(entry))
      fs.copyFileSync(path.join(from, entry), path.join(to, entry));
    else fs.symlinkSync(path.join(from, entry), path.join(to, entry));
  return root;
}

class Command {
  output = '';
  readonly exited: Promise<number | null>;
  private readonly child: ChildProcess;

  constructor(
    readonly root: string,
    env: NodeJS.ProcessEnv,
    readonly shots?: string,
    page?: string,
  ) {
    this.child = spawn(
      process.execPath,
      [
        script,
        '--world',
        ...(shots ? ['--shots', shots] : []),
        ...(page ? ['--page', page] : []),
        root,
      ],
      {
        env,
        stdio: ['ignore', 'pipe', 'pipe'],
      },
    );
    for (const stream of [this.child.stdout!, this.child.stderr!])
      stream.on('data', (chunk: Buffer) => (this.output += chunk));
    this.exited = new Promise((resolve) => this.child.once('close', resolve));
    running.add(this);
  }

  events(name: string): Array<Record<string, string>> {
    return [...this.output.matchAll(/live-ui (\{.*\})/g)]
      .map((match) => JSON.parse(match[1]!) as Record<string, string>)
      .filter(({ event }) => event === name);
  }

  async ready(): Promise<Record<string, string>> {
    await until(
      () => this.events('captured').length > 0 || this.child.exitCode !== null,
      'the live window',
      90_000,
    );
    const [event] = this.events('ready');
    if (!event) throw new Error(`The live window did not start:\n${this.output}`);
    return event;
  }

  /** What the command keeps for itself. */
  folder(): string {
    return this.events('ready')[0]!.folder!;
  }

  /** The command dies at once and cannot tidy up. Its output closes when its session has ended. */
  async kill(): Promise<void> {
    this.child.kill('SIGKILL');
    await this.exited;
    running.delete(this);
  }

  /** The root of its world, from the harness's own report. */
  world(): string {
    return /"root":"([^"]+)"/.exec(this.output)![1]!;
  }

  /** It ends by itself. Its browsers may keep the output open for a moment longer. */
  async gone(): Promise<number | null> {
    await until(() => this.child.exitCode !== null, 'the command to end', 20_000);
    return this.child.exitCode;
  }

  async end(): Promise<number | null> {
    this.child.kill('SIGTERM');
    const code = await this.exited;
    running.delete(this);
    return code;
  }

  edit(file: string, change: (text: string) => string): void {
    const target = path.join(this.root, appPath, 'src', file);
    const before = fs.readFileSync(target, 'utf8');
    const after = change(before);
    expect(after).not.toBe(before);
    fs.writeFileSync(target, after);
  }
}

const mark = (page: Page) =>
  page.evaluate(() =>
    getComputedStyle(document.documentElement).getPropertyValue('--live-example').trim(),
  );
const outline = (page: Page, name: string) => page.getByRole('navigation', { name, exact: true });

/** Stand-ins for the member's own home, store and tmux server. Nothing may touch the real ones. */
function standIn(folder: string) {
  const host = path.join(folder, 'host');
  fs.mkdirSync(host);
  const env = {
    ...process.env,
    TMT_ACCEPTANCE_KEEP: '1',
    HOME: host,
    TMT_HOME: path.join(host, 'store'),
    TMUX: `${path.join(host, 'tmux.sock')},1,0`,
    TMUX_PANE: '%0',
    PLAYWRIGHT_BROWSERS_PATH: chromium.executablePath().replace(/\/chromium[^/]*\/.*$/, ''),
  };
  return { host, env };
}

test('two members edit their UI at once, each in a world of its own', async () => {
  const folder = fs.mkdtempSync(path.join(fs.realpathSync('/tmp'), 'tmt-live-test-'));
  const { host, env } = standIn(folder);
  try {
    const members = ['first', 'second'].map(
      (name) =>
        new Command(checkout(path.join(folder, name)), env, path.join(folder, `${name}-shots`)),
    );
    const pages: Page[] = [];
    const browsers = [];
    for (const member of members) {
      const { url, drive } = await member.ready();
      const browser = await chromium.connectOverCDP(drive!);
      browsers.push(browser);
      const page = browser
        .contexts()[0]!
        .pages()
        .find((open) => open.url().startsWith(`${new URL(url!).origin}/page/`));
      if (!page) throw new Error('The live page is not open');
      pages.push(page);
      await expect(outline(page, 'Page outline')).toBeAttached();
    }
    const started = await Promise.all(
      pages.map((page) => page.evaluate(() => performance.timeOrigin)),
    );

    for (const [index, member] of members.entries()) {
      const page = pages[index]!;
      const captured = member.events('captured').length;
      const others = members.map((other) => other.events('updated').length);
      member.edit('style.css', (text) => `${text}\n:root { --live-example: ${index + 1}; }\n`);
      await expect.poll(() => mark(page)).toBe(String(index + 1));
      member.edit('page-outline.tsx', (text) =>
        text.replaceAll('aria-label={text.pageOutline}', `aria-label="Outline ${index + 1}"`),
      );
      await expect(outline(page, `Outline ${index + 1}`)).toBeAttached();
      await expect.poll(() => member.events('captured').length).toBeGreaterThan(captured);
      // The other window neither shows the edit nor took any update.
      const other = 1 - index;
      expect(members[other]!.events('updated')).toHaveLength(others[other]!);
      expect(await mark(pages[other]!)).toBe(other < index ? String(other + 1) : '');
      await expect(outline(pages[other]!, `Outline ${index + 1}`)).toHaveCount(0);
    }
    expect(
      await Promise.all(pages.map((page) => page.evaluate(() => performance.timeOrigin))),
    ).toEqual(started);
    for (const member of members) {
      expect(
        fs
          .readdirSync(member.shots!)
          .filter((name) => !name.startsWith('.'))
          .sort(),
      ).toEqual(['1440-dark.png', '1440-light.png', '390-dark.png', '390-light.png']);
      const picture = (name: string) => fs.readFileSync(path.join(member.shots!, `${name}.png`));
      expect(picture('1440-dark').equals(picture('1440-light'))).toBe(false);
    }

    // One ends and takes only itself along.
    await browsers[0]!.close();
    expect(await members[0]!.end(), members[0]!.output).toBe(0);
    expect(fs.existsSync(members[0]!.world())).toBe(false);
    expect(await mark(pages[1]!)).toBe('2');
    await browsers[1]!.close();
    expect(await members[1]!.end(), members[1]!.output).toBe(0);
    expect(fs.existsSync(members[1]!.world())).toBe(false);
    for (const member of members) {
      const { url, drive } = member.events('ready')[0]!;
      for (const address of [url!, drive!]) await expect(fetch(address)).rejects.toThrow();
    }
    // Everything below the home, so that a failure names what was left.
    expect(fs.readdirSync(host, { recursive: true })).toEqual(['.tmt-live-ui']);
  } finally {
    for (const command of running) await command.end();
    fs.rmSync(folder, { recursive: true, force: true });
  }
});

test('a killed command leaves nothing, and a start clears only what is abandoned', async () => {
  const folder = fs.mkdtempSync(path.join(fs.realpathSync('/tmp'), 'tmt-live-test-'));
  const { host, env } = standIn(folder);
  const home = path.join(host, '.tmt-live-ui');
  fs.mkdirSync(home, { mode: 0o700 });
  const make = (name: string, files: Record<string, unknown>) => {
    const at = path.join(home, name);
    fs.mkdirSync(at, { mode: 0o700 });
    for (const [file, content] of Object.entries(files))
      fs.writeFileSync(path.join(at, file), JSON.stringify(content));
    return at;
  };
  const born = execFileSync('/bin/ps', ['-o', 'lstart=', '-p', String(process.pid)], {
    encoding: 'utf8',
    env: { LC_ALL: 'C' },
  }).trim();
  // This pid runs, but it started at another time than the one that made the folder.
  const gone = { 'users.json': [{ pid: process.pid, born: 'Thu Jan  1 00:00:00 1970' }] };
  const abandoned = make('member-aaaaaa', gone);
  const kept = [
    make('member-bbbbbb', {}),
    make('member-cccccc', { 'users.json': [{ pid: process.pid, born }] }),
    make('member-dddddd', { ...gone, 'tmt-acceptance-worlds-0.jsonl': {} }),
    make('browser', gone),
  ];
  try {
    // One shows a list of block operations, the other a page of an export.
    const blocks = path.join(folder, 'blocks.json');
    fs.writeFileSync(blocks, JSON.stringify([{ op: 'insert', type: 'paragraph', text: 'Mine' }]));
    const exported = path.join(folder, 'page.html');
    fs.writeFileSync(exported, '<h1>Exported</h1>');
    const killed = new Command(repository, env, undefined, blocks);
    await killed.ready();
    expect(fs.existsSync(abandoned)).toBe(false);
    for (const at of kept) expect(fs.existsSync(at), at).toBe(true);
    const shots = killed.events('captured')[0]!.shots!;
    expect(fs.readdirSync(shots)).toHaveLength(4);
    const other = new Command(repository, env, undefined, exported);
    await other.ready();
    expect(fs.existsSync(killed.folder())).toBe(true);

    await killed.kill();
    for (const at of [shots, killed.world(), killed.folder()])
      expect(fs.existsSync(at), at).toBe(false);
    expect(fs.existsSync(other.folder())).toBe(true);
    expect(await other.end(), other.output).toBe(0);
    expect(fs.readdirSync(home).sort()).toEqual(kept.map((at) => path.basename(at)).sort());
  } finally {
    for (const command of running) await command.end();
    fs.rmSync(folder, { recursive: true, force: true });
  }
});

test('a session that crashes leaves the list of what it started', async () => {
  const folder = fs.mkdtempSync(path.join(fs.realpathSync('/tmp'), 'tmt-live-test-'));
  const { env } = standIn(folder);
  const command = new Command(repository, env);
  try {
    await command.ready();
    const at = command.folder();
    const [, session] = JSON.parse(fs.readFileSync(path.join(at, 'users.json'), 'utf8')) as {
      pid: number;
    }[];
    const list = fs.readdirSync(at).find((name) => name.startsWith('tmt-acceptance-worlds-'))!;
    const listed = fs.readFileSync(path.join(at, list), 'utf8');
    process.kill(session!.pid, 'SIGKILL');
    expect(await command.gone(), command.output).toBe(1);
    expect(listed).toContain(command.world());
    expect(fs.readFileSync(path.join(at, list), 'utf8')).toBe(listed);
    expect(command.output).toContain(at);
  } finally {
    await command.end();
    // What the crash left: each in a process group of its own, named by the harness's report.
    const reports = [...command.output.matchAll(/colab-world (\{.*\})/g)];
    const last = JSON.parse(reports.at(-1)![1]!) as {
      root: string;
      pids: number[];
      servePids: number[];
      tmuxSocket: string;
    };
    const left = [...new Set([...last.pids, ...last.servePids])].filter(alive);
    for (const pid of left) process.kill(pid, 'SIGTERM');
    AcceptanceWorld.stopServer(last.root, last.tmuxSocket);
    await until(() => !left.some(alive), 'the crashed world to end');
    fs.rmSync(last.root, { recursive: true, force: true });
    fs.rmSync(folder, { recursive: true, force: true });
  }
});

test('a session takes no folder but the one its command made', () => {
  const folder = fs.mkdtempSync(path.join(fs.realpathSync('/tmp'), 'tmt-live-test-'));
  try {
    const { host, env } = standIn(folder);
    const home = path.join(host, '.tmt-live-ui');
    fs.mkdirSync(home, { mode: 0o700 });
    const born = execFileSync('/bin/ps', ['-o', 'lstart=', '-p', String(process.pid)], {
      encoding: 'utf8',
      env: { LC_ALL: 'C' },
    }).trim();
    const mine = [{ pid: process.pid, born }];
    const make = (at: string, mark: unknown, mode = 0o700) => {
      fs.mkdirSync(at, { mode });
      fs.writeFileSync(path.join(at, 'users.json'), JSON.stringify(mark));
      return at;
    };
    const outside = make(path.join(folder, 'member-aaaaaa'), mine);
    fs.symlinkSync(outside, path.join(home, 'member-bbbbbb'));
    make(path.join(home, 'member-cccccc'), [{ pid: process.pid, born: 'another time' }]);
    make(path.join(home, 'member-dddddd'), []);
    make(path.join(home, 'member-eeeeee'), mine, 0o755);
    make(path.join(home, 'browser'), mine);
    const before = fs.readdirSync(home);
    const names = [...before, outside, '../../member-aaaaaa', 'member-ffffff', '.', '', undefined];
    for (const name of names) {
      const { status, stderr } = spawnSync(
        process.execPath,
        [
          script,
          '--session',
          JSON.stringify({ name, control: outside, owner: 1, root: repository }),
        ],
        { env, encoding: 'utf8', timeout: 20_000 },
      );
      expect(status, `${name}: ${stderr}`).toBe(1);
      expect(stderr, String(name)).toMatch(/live window folder|ENOENT/);
    }
    expect(fs.readdirSync(home)).toEqual(before);
    for (const at of [outside, ...before.map((name) => path.join(home, name))])
      expect(fs.readdirSync(at), at).toEqual(['users.json']);
  } finally {
    fs.rmSync(folder, { recursive: true, force: true });
  }
});
