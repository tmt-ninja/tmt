import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  realpathSync,
  rmSync,
  writeFileSync,
} from 'node:fs';
import { writeExecutable } from '../support/executable-fixture.mjs';
import { execFileSync, spawnSync } from 'node:child_process';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vite-plus/test';

const script = fileURLToPath(new URL('../../../scripts/dev-worktree-remove.sh', import.meta.url));

interface Scratch {
  root: string;
  repo: string;
  worktree: string;
  env: NodeJS.ProcessEnv;
  git: (cwd: string, ...args: string[]) => string;
  remove: (
    path?: string,
    ...pr: string[]
  ) => { status: number | null; stdout: string; stderr: string };
}

/** A bare origin, a clone, and a linked worktree whose branch is pushed with an upstream. */
async function withScratch(run: (scratch: Scratch) => void | Promise<void>) {
  const root = realpathSync(mkdtempSync(path.join(os.tmpdir(), 'dev-worktree-remove-')));
  try {
    const bin = path.join(root, 'bin');
    mkdirSync(bin);
    // Stub the REST response projection, retaining closed-unmerged versus merged.
    writeExecutable(
      path.join(bin, 'gh'),
      `#!${process.execPath}
const fs = require('node:fs');
fs.writeFileSync(process.env.FAKE_GH_LOG, JSON.stringify({ cwd: process.cwd(), args: process.argv.slice(2) }));
if (process.env.FAKE_GH === 'fail') process.exit(1);
const response = { state: process.env.FAKE_PR_STATE || 'open', merged_at: process.env.FAKE_PR_MERGED_AT || null };
process.stdout.write((response.merged_at ? 'MERGED' : response.state.toUpperCase()) + '\\n');
`,
      0o755
    );
    const env: NodeJS.ProcessEnv = {
      PATH: `${bin}${path.delimiter}${process.env.PATH ?? ''}`,
      HOME: root,
      FAKE_GH_LOG: path.join(root, 'gh-call.json'),
      GIT_AUTHOR_NAME: 't',
      GIT_AUTHOR_EMAIL: 't@example.com',
      GIT_COMMITTER_NAME: 't',
      GIT_COMMITTER_EMAIL: 't@example.com',
      GIT_CONFIG_GLOBAL: '/dev/null',
      GIT_CONFIG_SYSTEM: '/dev/null',
    };
    const git = (cwd: string, ...args: string[]) =>
      execFileSync('git', args, { cwd, env, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] });
    const origin = path.join(root, 'origin.git');
    const repo = path.join(root, 'repo');
    const worktree = path.join(root, 'wt');
    git(root, 'init', '--bare', '-q', '-b', 'main', origin);
    git(root, 'clone', '-q', origin, repo);
    writeFileSync(path.join(repo, 'a'), 'one\n');
    git(repo, 'add', 'a');
    git(repo, 'commit', '-q', '-m', 'one');
    git(repo, 'push', '-q', 'origin', 'HEAD:main');
    git(repo, 'worktree', 'add', '-q', '-b', 'feat', worktree, 'HEAD');
    writeFileSync(path.join(worktree, 'b'), 'two\n');
    git(worktree, 'add', 'b');
    git(worktree, 'commit', '-q', '-m', 'two');
    git(worktree, 'push', '-q', '-u', 'origin', 'feat');
    const remove = (target = worktree, ...pr: string[]) => {
      const result = spawnSync('/bin/sh', [script, target, ...pr], {
        cwd: root,
        env,
        encoding: 'utf8',
      });
      return { status: result.status, stdout: result.stdout, stderr: result.stderr };
    };
    await run({ root, repo, worktree, env, git, remove });
  } finally {
    rmSync(root, { recursive: true, force: true });
  }
}

function commit(scratch: Scratch, cwd: string, file: string, content: string) {
  writeFileSync(path.join(cwd, file), content);
  scratch.git(cwd, 'add', file);
  scratch.git(cwd, 'commit', '-q', '-m', `change ${file}`);
}

function mergedPr(scratch: Scratch) {
  scratch.env.FAKE_PR_STATE = 'closed';
  scratch.env.FAKE_PR_MERGED_AT = '2026-10-03T00:00:00Z';
}

/** GitHub keeps a PR's head at refs/pull/N/head after its branch is gone. */
function setPrHead(scratch: Scratch, revision: string) {
  const origin = path.join(scratch.root, 'origin.git');
  scratch.git(origin, 'update-ref', 'refs/pull/7/head', revision);
}

/** A squash merge: the branch is deleted, and only the PR head holds its commits. */
function mergeAndDeleteBranch(scratch: Scratch) {
  setPrHead(scratch, 'refs/heads/feat');
  scratch.git(path.join(scratch.root, 'origin.git'), 'update-ref', '-d', 'refs/heads/feat');
  mergedPr(scratch);
}

/** The server rebases the PR branch onto a newer main, then merges and deletes it. */
function rebaseOnServerAndMerge(scratch: Scratch) {
  const other = path.join(scratch.root, 'other');
  scratch.git(scratch.root, 'clone', '-q', path.join(scratch.root, 'origin.git'), other);
  commit(scratch, other, 'm', 'main moved\n');
  scratch.git(other, 'push', '-q', 'origin', 'HEAD:main');
  scratch.git(other, 'checkout', '-q', 'feat');
  scratch.git(other, 'rebase', '-q', 'main');
  scratch.git(other, 'push', '-q', '--force', 'origin', 'feat');
  mergeAndDeleteBranch(scratch);
}

function expectRefused(scratch: Scratch, reason: string, ...pr: string[]) {
  const result = scratch.remove(scratch.worktree, ...pr);
  expect(result.status, result.stdout).toBe(1);
  expect(result.stderr).toContain(reason);
  expect(result.stderr).toContain('Stop and ask the maintainer');
  expect(existsSync(scratch.worktree)).toBe(true);
}

function expectRemoved(scratch: Scratch, ...pr: string[]) {
  const listed = () => scratch.git(scratch.repo, 'worktree', 'list', '--porcelain').split('\n');
  // Exact entry: the random temp parent may itself contain any short substring.
  const entry = `worktree ${scratch.worktree}`;
  expect(listed()).toContain(entry);
  const result = scratch.remove(scratch.worktree, ...pr);
  expect(result.status, result.stderr).toBe(0);
  expect(existsSync(scratch.worktree)).toBe(false);
  expect(listed()).not.toContain(entry);
}

const notProven = 'neither origin/main nor its pushed upstream';
const notInPr = 'PR 7 does not contain all of its commits';

describe('scripts/dev-worktree-remove.sh', () => {
  it('removes a pushed worktree without a PR and without asking GitHub', async () => {
    await withScratch((scratch) => {
      expectRemoved(scratch);
      expect(existsSync(path.join(scratch.root, 'gh-call.json'))).toBe(false);
    });
  });

  it('removes a detached worktree on main without a PR', async () => {
    await withScratch((scratch) => {
      scratch.git(scratch.worktree, 'checkout', '-q', '--detach', 'origin/main');
      expectRemoved(scratch);
    });
  });

  it('removes through the merged PR that holds HEAD', async () => {
    await withScratch((scratch) => {
      mergeAndDeleteBranch(scratch);
      // The stale remote-tracking ref is no proof.
      expect(scratch.git(scratch.worktree, 'log', '--oneline', '@{u}..')).toBe('');
      expectRefused(scratch, notProven);
      expectRemoved(scratch, '7');
      expect(JSON.parse(readFileSync(path.join(scratch.root, 'gh-call.json'), 'utf8'))).toEqual({
        cwd: scratch.worktree,
        args: [
          'api',
          'repos/{owner}/{repo}/pulls/7',
          '--jq',
          'if .merged_at then "MERGED" else (.state | ascii_upcase) end',
        ],
      });
    });
  });

  it('removes after a server-side rebase of the merged PR', async () => {
    await withScratch((scratch) => {
      rebaseOnServerAndMerge(scratch);
      expectRemoved(scratch, '7');
    });
  });

  it('refuses an unrelated merged PR', async () => {
    await withScratch((scratch) => {
      commit(scratch, scratch.worktree, 'c', 'local only\n');
      setPrHead(scratch, 'refs/heads/main');
      mergedPr(scratch);
      expectRefused(scratch, notInPr, '7');
    });
  });

  it.each(['open', 'closed', 'unreadable'])(
    'refuses when only the PR could prove it and its lookup is %s',
    async (state) => {
      await withScratch((scratch) => {
        mergeAndDeleteBranch(scratch);
        delete scratch.env.FAKE_PR_MERGED_AT;
        scratch.env.FAKE_PR_STATE = state;
        if (state === 'unreadable') scratch.env.FAKE_GH = 'fail';
        const shown = state === 'unreadable' ? 'unknown' : state.toUpperCase();
        expectRefused(scratch, `state: ${shown}`, '7');
      });
    }
  );

  it('refuses when the merged PR head cannot be fetched', async () => {
    await withScratch((scratch) => {
      commit(scratch, scratch.worktree, 'c', 'local only\n');
      mergedPr(scratch);
      expectRefused(scratch, 'cannot be fetched', '7');
    });
  });

  it.each([
    ['a new file', (s: Scratch) => commit(s, s.worktree, 'c', 'local only\n')],
    ['a whitespace change', (s: Scratch) => commit(s, s.worktree, 'b', 'two  \n')],
    [
      'a revert of pushed work',
      (s: Scratch) => void s.git(s.worktree, 'revert', '--no-edit', 'HEAD'),
    ],
    [
      'a merge commit',
      (s: Scratch) => {
        s.git(s.worktree, 'checkout', '-q', '-b', 'side', 'HEAD~1');
        commit(s, s.worktree, 's', 'side\n');
        s.git(s.worktree, 'checkout', '-q', 'feat');
        s.git(s.worktree, 'merge', '-q', '--no-edit', 'side');
      },
    ],
  ])('refuses local-only commits in every form: %s', async (_, add) => {
    await withScratch((scratch) => {
      add(scratch);
      expectRefused(scratch, notProven);
      expectRefused(scratch, 'state: OPEN', '7');
      rebaseOnServerAndMerge(scratch);
      expectRefused(scratch, notInPr, '7');
    });
  });

  it('refuses local-only commits on a detached HEAD and behind a local upstream', async () => {
    await withScratch((scratch) => {
      commit(scratch, scratch.worktree, 'c', 'local only\n');
      scratch.git(scratch.repo, 'branch', 'holder', 'feat');
      scratch.git(scratch.worktree, 'branch', '--set-upstream-to=holder');
      expectRefused(scratch, notProven);
      scratch.git(scratch.worktree, 'checkout', '-q', '--detach');
      expectRefused(scratch, notProven);
    });
  });

  it('refuses a stopped rebase whose HEAD is on main', async () => {
    await withScratch((scratch) => {
      scratch.git(scratch.worktree, 'checkout', '-q', '--detach');
      commit(scratch, scratch.worktree, 'c', 'local only\n');
      scratch.env.GIT_SEQUENCE_EDITOR = 'printf "break\\n" >';
      scratch.git(scratch.worktree, 'rebase', '-q', '-i', 'origin/main');
      expect(scratch.git(scratch.worktree, 'status', '--short')).toBe('');
      expectRefused(scratch, 'a rebase is in progress');
    });
  });

  it('refuses a dirty worktree even when untracked files are hidden', async () => {
    await withScratch((scratch) => {
      mergedPr(scratch);
      scratch.git(scratch.repo, 'config', 'status.showUntrackedFiles', 'no');
      writeFileSync(path.join(scratch.worktree, 'scratch.txt'), 'untracked\n');
      expectRefused(scratch, 'uncommitted or untracked', '7');
    });
  });

  it('resolves a relative path from the caller directory', async () => {
    await withScratch((scratch) => {
      const result = scratch.remove('wt');
      expect(result.status, result.stderr).toBe(0);
      expect(existsSync(scratch.worktree)).toBe(false);
    });
  });

  it('refuses the main checkout, a non-worktree and a malformed PR number', async () => {
    await withScratch((scratch) => {
      const main = scratch.remove(scratch.repo);
      expect(main.status).toBe(1);
      expect(main.stderr).toContain('main checkout');
      expect(existsSync(scratch.repo)).toBe(true);
      const plain = path.join(scratch.root, 'plain');
      mkdirSync(plain);
      expect(scratch.remove(plain).stderr).toContain('not a git worktree');
      expect(scratch.remove(scratch.worktree, '7; rm').status).toBe(2);
      expect(scratch.remove(scratch.worktree, '').status).toBe(2);
      expect(existsSync(scratch.worktree)).toBe(true);
    });
  });
});
