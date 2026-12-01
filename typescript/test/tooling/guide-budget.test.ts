import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vite-plus/test';

// The shared guides hold only cross-cutting material. Per-area procedures belong in
// .agents/skills/<area>/ (AGENTS.md's path table) and per-module architecture in
// .agents/skills/tmt-core-runtime and the other area skills (ARCHITECTURE.md's owner
// maps). Raise a budget only with an issue that explains what moved into the guide.
const { lines: BUDGETS, bytes: BYTE_BUDGETS } = JSON.parse(
  readFileSync(new URL('../../scripts/guide-budgets.json', import.meta.url), 'utf8')
) as { lines: Record<string, number>; bytes: Record<string, number> };

export function lineCount(text: string): number {
  return text.endsWith('\n') ? text.split('\n').length - 1 : text.split('\n').length;
}

export function withinBudget(text: string, budget: number): boolean {
  return lineCount(text) <= budget;
}

export function withinByteBudget(text: string, budget: number): boolean {
  return Buffer.byteLength(text, 'utf8') <= budget;
}

const SHA = /^[0-9a-f]{40}$/;
const QUEUE_COMMITS = 40;
const repository = fileURLToPath(new URL('../../../', import.meta.url));
type Git = (args: string[]) => string;
type ReviewEvent = {
  pull_request?: { base?: { sha?: string }; head?: { sha?: string } };
  merge_group?: { head_sha?: string };
};

function verifiedSha(value: string | undefined, description: string): string {
  if (!value || !SHA.test(value)) throw new Error(`Missing or invalid ${description}.`);
  return value;
}

function guideBytes(git: Git, revision: string): number {
  const entry = git(['ls-tree', '--long', revision, '--', 'AGENTS.md']);
  const match = /^100(?:644|755) blob [a-f0-9]{40} +([0-9]+)\tAGENTS\.md$/.exec(entry);
  if (!match) throw new Error(`Missing regular AGENTS.md blob at ${revision}.`);
  return Number(match[1]);
}

function checkAgentsByteNeutrality(
  eventName: string,
  event: ReviewEvent,
  checked: string,
  git: Git
) {
  const head = verifiedSha(checked, 'tested commit');
  if (git(['rev-parse', 'HEAD']) !== head)
    throw new Error('AGENTS.md check found a stale checkout.');

  let base: string;
  let revisions: string[];
  if (eventName === 'pull_request') {
    const author = verifiedSha(event.pull_request?.head?.sha, 'PR head');
    // A rerun can merge against a newer base than the one in the original PR event.
    const parents = git(['rev-list', '--parents', '-n', '1', head]).split(' ');
    if (parents.length !== 3 || parents[0] !== head || parents[2] !== author)
      throw new Error('AGENTS.md check could not verify the tested PR merge parents.');
    base = verifiedSha(parents[1], 'tested PR first parent');
    revisions = [head];
  } else if (eventName === 'merge_group') {
    if (event.merge_group?.head_sha !== head) throw new Error('Missing verified merge-group head.');
    base = verifiedSha(
      git(['merge-base', '--all', 'refs/remotes/origin/main', head]),
      'cumulative merge-group base'
    );
    // Compare each pending squash with its first parent. A shrink in a different PR cannot
    // pay for growth in this one. Read exactly one bounded queue range as the title gate does.
    revisions = git([
      'rev-list',
      '--reverse',
      '--first-parent',
      `--max-count=${QUEUE_COMMITS + 1}`,
      `${base}..${head}`,
    ]).split('\n');
    if (
      revisions.length > QUEUE_COMMITS ||
      !revisions.every((revision) => SHA.test(revision)) ||
      revisions.at(-1) !== head ||
      git(['rev-parse', `${revisions[0]}^1`]) !== base
    )
      throw new Error('Missing or oversized pending queue range for AGENTS.md.');
  } else {
    throw new Error('The AGENTS.md byte-neutral check needs a pull request or merge group.');
  }

  let previousBytes = guideBytes(git, base);
  for (const revision of revisions) {
    const bytes = guideBytes(git, revision);
    if (bytes > previousBytes) {
      throw new Error(
        `AGENTS.md grew by ${bytes - previousBytes} B (${previousBytes} → ${bytes} B) at ${revision}. Remove at least as many bytes as the PR adds.`
      );
    }
    previousBytes = bytes;
  }
}

describe('shared guide budgets', () => {
  it('declares positive line and byte limits for all shared guide owners', () => {
    const guides = [
      '.agents/skills/tmt-dev/references/development.md',
      'AGENTS.md',
      'ARCHITECTURE.md',
    ];
    expect(Object.keys(BUDGETS).sort()).toEqual(guides);
    expect(Object.keys(BYTE_BUDGETS).sort()).toEqual(guides);
    expect(
      [...Object.values(BUDGETS), ...Object.values(BYTE_BUDGETS)].every(
        (value) => Number.isSafeInteger(value) && value > 0
      )
    ).toBe(true);
  });
  it('counts lines without the final newline', () => {
    expect(lineCount('a\nb\n')).toBe(2);
    expect(lineCount('a\nb')).toBe(2);
    expect(lineCount('')).toBe(1);
  });

  for (const [guide, budget] of Object.entries(BUDGETS)) {
    it(`keeps ${guide} within its ${budget}-line budget`, () => {
      const text = readFileSync(new URL(`../../../${guide}`, import.meta.url), 'utf8');
      const lines = lineCount(text);
      expect(
        lines,
        `${guide}: ${lines} lines vs cap ${budget} lines; move area detail to its owning skill reference (AGENTS.md path table; ARCHITECTURE.md#maintenance-contract)`
      ).toBeLessThanOrEqual(budget);
    });
  }

  for (const [guide, budget] of Object.entries(BYTE_BUDGETS)) {
    it(`keeps ${guide} within its ${budget}-byte budget`, () => {
      const text = readFileSync(new URL(`../../../${guide}`, import.meta.url), 'utf8');
      const bytes = Buffer.byteLength(text, 'utf8');
      expect(
        bytes,
        `${guide}: ${bytes} B vs cap ${budget} B; move area detail to its owning skill reference (AGENTS.md path table; ARCHITECTURE.md#maintenance-contract)`
      ).toBeLessThanOrEqual(budget);
    });
  }

  it('rejects a guide one line over its budget and accepts one at it', () => {
    for (const budget of Object.values(BUDGETS)) {
      expect(withinBudget(`${'line\n'.repeat(budget)}`, budget)).toBe(true);
      expect(withinBudget(`${'line\n'.repeat(budget + 1)}`, budget)).toBe(false);
    }
  });

  it('counts UTF-8 bytes including the final newline', () => {
    expect(withinByteBudget('é😀\n', 7)).toBe(true);
    expect(withinByteBudget('é😀\n', 6)).toBe(false);
    expect(withinByteBudget('', 0)).toBe(true);
  });

  it('rejects a guide one byte over its budget and accepts one at it', () => {
    for (const budget of Object.values(BYTE_BUDGETS)) {
      const text = 'é'.repeat(Math.floor(budget / 2)) + 'a'.repeat(budget % 2);
      expect(withinByteBudget(text, budget)).toBe(true);
      expect(withinByteBudget(`${text}a`, budget)).toBe(false);
    }
  });

  const base = 'a'.repeat(40);
  const author = 'b'.repeat(40);
  const head = 'c'.repeat(40);
  const first = 'd'.repeat(40);
  const eventBase = 'e'.repeat(40);
  const tree = (text: string) => `100644 blob ${author} ${Buffer.byteLength(text)}\tAGENTS.md`;
  const fixtureGit = (extra: Record<string, string>): Git => {
    const values: Record<string, string> = {
      'rev-parse HEAD': head,
      [`ls-tree --long ${base} -- AGENTS.md`]: tree('abc\n'),
      ...extra,
    };
    return (args) => {
      const command = args.join(' ');
      if (!Object.hasOwn(values, command)) throw new Error(`Unexpected Git call: ${command}`);
      return values[command];
    };
  };

  it.each([
    ['éx\n', false],
    ['éé\n', true],
  ] as const)('checks bytes against the rerun’s newer first parent (%j)', (text, grows) => {
    const check = () =>
      checkAgentsByteNeutrality(
        'pull_request',
        { pull_request: { base: { sha: eventBase }, head: { sha: author } } },
        head,
        fixtureGit({
          [`rev-list --parents -n 1 ${head}`]: `${head} ${base} ${author}`,
          [`ls-tree --long ${head} -- AGENTS.md`]: tree(text),
        })
      );
    if (grows) expect(check).toThrow('AGENTS.md grew by 1 B');
    else expect(check).not.toThrow();
  });

  it('rejects growth in one queued PR even when another shrinks AGENTS.md', () => {
    expect(() =>
      checkAgentsByteNeutrality(
        'merge_group',
        { merge_group: { head_sha: head } },
        head,
        fixtureGit({
          [`merge-base --all refs/remotes/origin/main ${head}`]: base,
          [`rev-list --reverse --first-parent --max-count=41 ${base}..${head}`]: `${first}\n${head}`,
          [`rev-parse ${first}^1`]: base,
          [`ls-tree --long ${first} -- AGENTS.md`]: tree('abcd\n'),
          [`ls-tree --long ${head} -- AGENTS.md`]: tree('a\n'),
        })
      )
    ).toThrow(`AGENTS.md grew by 1 B (4 → 5 B) at ${first}`);
  });

  it.each([
    ['a wrong second parent', `${head} ${base} ${first}`],
    ['a single parent', `${head} ${base}`],
    ['three parents', `${head} ${base} ${author} ${first}`],
  ])('fails closed when the tested PR has %s', (_label, parents) => {
    expect(() =>
      checkAgentsByteNeutrality(
        'pull_request',
        { pull_request: { base: { sha: base }, head: { sha: author } } },
        head,
        fixtureGit({ [`rev-list --parents -n 1 ${head}`]: parents })
      )
    ).toThrow('could not verify the tested PR merge parents');
  });

  if (process.env.TMT_CHECK_GUIDE_BYTE_NEUTRALITY === 'true') {
    it('keeps each tested PR byte-neutral in AGENTS.md', () => {
      const event = JSON.parse(readFileSync(process.env.GITHUB_EVENT_PATH ?? '', 'utf8'));
      checkAgentsByteNeutrality(
        process.env.GITHUB_EVENT_NAME ?? '',
        event,
        process.env.GITHUB_SHA ?? '',
        (args) =>
          execFileSync('git', args, { cwd: repository, encoding: 'utf8', timeout: 2000 }).trim()
      );
    });
  }
});
