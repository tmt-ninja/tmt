import { spawnSync } from 'node:child_process';
import { mkdtempSync, mkdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { describe, expect, it, vi } from 'vite-plus/test';
import { fileURLToPath } from 'node:url';
import { readCargoWorkspace } from '../../scripts/cargo-workspace.mjs';
import { parseComponentMap } from '../../scripts/ci-scope.mjs';
import {
  affectedProducts,
  applyUpdates,
  githubApi,
  gitEvidence,
  LIMITS,
  planUpdates,
  readClosingPrs,
  readProject,
  reconcile,
  releaseIdentity,
  renderSummary,
  renderFailure,
  type Api,
  type ClosingPr,
  type Project,
  type ProjectItem,
  type Release,
} from '../../scripts/project-release.mjs';

const repository = 'pj-tmt/tmt';
const actualMap = parseComponentMap(
  readFileSync(new URL('../../../.github/components.json', import.meta.url), 'utf8')
);
// Most cases model an explicitly activated, published Ops line in isolated fixtures.
const map = {
  ...actualMap,
  components: actualMap.components.map((component) =>
    component.name === 'ops' ? { ...component, release: true } : component
  ),
};
const repositoryRoot = fileURLToPath(new URL('../../../', import.meta.url));
// The release workspace readReleaseSourceAtRef builds: Cargo plus the CLI's Go tmt closure,
// synthetic so this suite needs no host Go toolchain (ci-scope.test.ts pins the real read).
const workspace = {
  ...readCargoWorkspace(repositoryRoot),
  goSources: {
    cli: { packages: ['go/cmd/tmt'], embedded: [] },
    'tmt-remote': {
      packages: ['go/cmd/tmt-remote', 'go/internal/extobjects', 'go/internal/adapters/extserve'],
      embedded: [],
    },
    digest: { packages: ['go/cmd/tmt-digest'], embedded: [] },
    ops: { packages: ['go/cmd/tmt-ops'], embedded: [] },
  },
};
// Synthetic files live only in temporary repositories; derive the product root from the map.
const opsRoot = map.components.find((component) => component.name === 'ops')!.owns[0];
const connection = (nodes: unknown[], cursor: string | null = null) => ({
  nodes,
  pageInfo: { hasNextPage: !!cursor, endCursor: cursor },
});
const item = (number: number, status = 'Merged', text = ''): ProjectItem => ({
  id: `item-${number}`,
  content: {
    __typename: 'Issue',
    id: `issue-${number}`,
    number,
    url: `https://github.com/${repository}/issues/${number}`,
    state: 'CLOSED',
    repository: { nameWithOwner: repository },
    labels: { nodes: [], pageInfo: { hasNextPage: false, endCursor: null } },
  },
  status: { name: status },
  released: { text },
});
const project = (items = [item(1)]): Project => ({
  projectId: 'project',
  statusId: 'status',
  releasedId: 'released',
  options: Object.fromEntries(
    ['Todo', 'In Progress', 'In Review', 'Merged', 'Released', 'Done'].map((name) => [name, name])
  ),
  pages: 1,
  totalItems: items.length,
  items: new Map(items.map((row) => [row.content.id, row])),
});
const release = (tag_name: string, minute = 0): Release => ({
  tag_name,
  draft: false,
  published_at: `2026-10-01T00:${String(minute).padStart(2, '0')}:00Z`,
  body: 'No PR links in these notes.',
});
function fakeApi(graphql: Api['graphql'] = () => ({})): Api {
  const counts = { graphql: 0 };
  const points = { cost: 0, remaining: null as number | null };
  return {
    counts,
    points,
    graphql: vi.fn((query) => {
      counts.graphql++;
      if (query.startsWith('query')) {
        points.cost++;
        points.remaining = 5000 - points.cost;
      }
      return graphql(query);
    }),
    reserve: vi.fn(),
  };
}
function projectResponse(p: Project, cursor: string | null = null, totalCount = p.items.size) {
  return {
    node: {
      fields: connection([
        {
          id: p.statusId,
          name: 'Status',
          options: Object.entries(p.options).map(([name, id]) => ({ id, name })),
        },
        { id: p.releasedId, name: 'Released in', dataType: 'TEXT' },
      ]),
      items: { ...connection([...p.items.values()], cursor), totalCount },
    },
  };
}
function pagedProjectApi(size: number): Api {
  const rows = Array.from({ length: size }, (_, index) => item(index + 1));
  return fakeApi((query) => {
    if (query.includes('closedByPullRequestsReferences'))
      return Object.fromEntries(
        [...query.matchAll(/(i\d+):node\(id:"([^"]+)"\)/g)].map(([, alias, id]) => [
          alias,
          { id, state: 'CLOSED', closedByPullRequestsReferences: connection([]) },
        ])
      );
    const match = /items\(first:100,after:(null|"[^"]+")\)/.exec(query)!;
    const start = Number(JSON.parse(match[1]) || 0);
    const end = Math.min(start + 100, size);
    return projectResponse(project(rows.slice(start, end)), end < size ? String(end) : null, size);
  });
}
function stateApi(
  p: Project,
  releases: Release[],
  prs: Map<string, ClosingPr[]>,
  onProjectRead?: (project: Project, read: number) => void
): Api {
  let reads = 0;
  return fakeApi((query) => {
    if (query.includes(':release(tagName:')) {
      return {
        repository: Object.fromEntries(
          [...query.matchAll(/(r\d+):release\(tagName:"([^"]+)"\)/g)].map(([, alias, tag]) => {
            const row = releases.find((candidate) => candidate.tag_name === tag);
            return [
              alias,
              row ? { tagName: tag, isDraft: row.draft, publishedAt: row.published_at } : null,
            ];
          })
        ),
      };
    }
    if (query.startsWith('mutation')) {
      const result: Record<string, unknown> = {};
      for (const match of query.matchAll(
        /(u\d+):(update|clear)ProjectV2ItemFieldValue\(input:\{projectId:"[^"]+",itemId:"([^"]+)",fieldId:"([^"]+)"(?:,value:\{(?:text|singleSelectOptionId):("(?:[^"\\]|\\.)*")\})?\}\)/g
      )) {
        const [, alias, method, id, field, value] = match;
        const row = [...p.items.values()].find((entry) => entry.id === id)!;
        if (field === 'status') row.status = { name: JSON.parse(value) };
        else row.released = { text: method === 'clear' ? '' : JSON.parse(value) };
        result[alias] = { projectV2Item: { id } };
      }
      return result;
    }
    if (query.includes('closedByPullRequestsReferences')) {
      return Object.fromEntries(
        [...query.matchAll(/(i\d+):node\(id:"([^"]+)"\)/g)].map(([, alias, id]) => [
          alias,
          { id, state: 'CLOSED', closedByPullRequestsReferences: connection(prs.get(id) || []) },
        ])
      );
    }
    onProjectRead?.(p, ++reads);
    return structuredClone(projectResponse(p));
  });
}
function history(
  run: (input: {
    directory: string;
    git: (args: string[]) => string;
    commit: (files: string[]) => string;
  }) => void
) {
  const directory = mkdtempSync(path.join(tmpdir(), 'tmt-project-release-'));
  const env = { ...process.env, GIT_CONFIG_GLOBAL: '/dev/null', GIT_CONFIG_SYSTEM: '/dev/null' };
  const git = (args: string[]) => {
    const result = spawnSync('git', args, {
      cwd: directory,
      env,
      encoding: 'utf8',
      timeout: 10_000,
    });
    if (result.status !== 0) throw new Error(result.stderr);
    return result.stdout.trim();
  };
  let sequence = 0;
  const commit = (files: string[]) => {
    for (const file of files) {
      mkdirSync(path.dirname(path.join(directory, file)), { recursive: true });
      writeFileSync(path.join(directory, file), `revision ${++sequence}`);
    }
    git(['add', '.']);
    git([
      '-c',
      'user.name=TMT Test',
      '-c',
      'user.email=test@example.invalid',
      '-c',
      'commit.gpgsign=false',
      'commit',
      '--quiet',
      '-m',
      'fixture\n\nCo-authored-by: Codex <codex@openai.com>',
    ]);
    return git(['rev-parse', 'HEAD']);
  };
  try {
    git(['init', '--quiet']);
    commit(['initial']);
    run({ directory, git, commit });
  } finally {
    rmSync(directory, { recursive: true, force: true });
  }
}
const closingPr = (number: number, oid: string): ClosingPr => ({
  id: `pr-${number}`,
  number,
  merged: true,
  mergeCommit: { oid },
  repository: { nameWithOwner: repository },
});
const writes = (api: Api) =>
  vi.mocked(api.graphql).mock.calls.filter(([query]) => query.startsWith('mutation'));

describe('full repository-state release sweep', () => {
  it('reconciles the exact #1813 paths without publication and retains mixed containing-tag waits', () =>
    history(({ directory, git, commit }) => {
      const paths = [
        `${map.components.find((c) => c.name === 'cli')!.neverShippedPaths[0].root}/development.md`,
        `${map.components.find((c) => c.name === 'tmt-colab')!.neverShippedPaths[0].root}/cli.rs`,
      ];
      const never = commit(paths);
      const mixed = commit([
        ...paths,
        'extensions/tmt-colab/rust/tmt-colab/src/main.rs',
        'rust/crates/tmt-cli/src/main.rs',
      ]);
      const p = project([item(1812, 'Merged', 'stale release'), item(2)]);
      const prs = new Map([
        ['issue-1812', [closingPr(1813, never)]],
        ['issue-2', [closingPr(2, mixed)]],
      ]);
      const releases: Release[] = [];
      const api = stateApi(p, releases, prs);
      const input = {
        api,
        repository,
        git: gitEvidence({ cwd: directory }),
        map,
        workspace,
        dryRun: true,
      };
      expect(affectedProducts(paths, map, workspace)).toEqual({ products: [], unpublished: [] });
      expect(
        affectedProducts(['.agents/skills/tmt-colab/references-other/guide.md'], map, workspace)
          .products
      ).toEqual(['cli']);
      expect(() =>
        affectedProducts(
          ['unknown'],
          parseComponentMap(JSON.stringify({ components: { cli: { owns: ['rust'] } } }))
        )
      ).toThrow('No component owns');
      const preview = reconcile(input);
      expect(preview.changed).toMatchObject([
        { issue: `https://github.com/${repository}/issues/1812`, status: 'Done', text: '' },
      ]);
      expect(writes(api)).toHaveLength(0);
      reconcile({ ...input, dryRun: false });
      expect(p.items.get('issue-1812')!.status!.name).toBe('Done');
      expect(p.items.get('issue-1812')!.released!.text).toBe('');
      expect(reconcile(input).changed).toEqual([]);
      git(['tag', 'tmt-colab-v0.1.0-alpha.1']);
      releases.push(release('tmt-colab-v0.1.0-alpha.1'));
      reconcile({ ...input, dryRun: false });
      expect(p.items.get('issue-2')!.status!.name).toBe('Merged');
      git(['tag', 'v5.0.0-alpha.1']);
      releases.push(release('v5.0.0-alpha.1', 1));
      reconcile({ ...input, dryRun: false });
      expect(p.items.get('issue-2')!.status!.name).toBe('Released');
      expect(reconcile(input).changed).toEqual([]);
    }));

  it('repairs old/not-in-notes issues, waits for every product, repairs built-in drift, and reruns without writes', () =>
    history(({ directory, git, commit }) => {
      const docs = commit(['docs/fixture.md']);
      git(['tag', 'v5.0.0-alpha.1']);
      const ops = commit([`${opsRoot}/input`]);
      git(['tag', 'tmt-ops-v0.1.0-alpha.1']);
      const mixed = commit(['rust/input', `${opsRoot}/input`]);
      git(['tag', 'tmt-ops-v0.1.0-alpha.2']);
      const releases = [release('v5.0.0-alpha.1'), release('tmt-ops-v0.1.0-alpha.1', 1)];
      for (let i = 2; i <= 15; i++) {
        git(['tag', `v5.0.0-alpha.${i}`]);
        releases.push(release(`v5.0.0-alpha.${i}`, i));
      }
      const pending = commit(['rust/input']);
      git(['tag', 'v5.0.0-alpha.99']);
      releases.push({ ...release('v5.0.0-alpha.99', 30), draft: true });
      const p = project([
        item(1),
        item(2),
        item(3, 'Released', 'incorrect release'),
        item(4),
        item(5),
        item(6, 'In Progress'),
      ]);
      p.items.get('issue-6')!.content.state = 'OPEN';
      const prs = new Map([
        ['issue-1', [closingPr(101, docs)]],
        ['issue-2', [closingPr(102, ops)]],
        ['issue-3', [closingPr(103, mixed)]],
        ['issue-5', [closingPr(105, pending)]],
      ]);
      const api = stateApi(p, releases, prs);
      const input = { api, repository, git: gitEvidence({ cwd: directory }), map, dryRun: true };
      const preview = reconcile(input);
      expect(writes(api)).toHaveLength(0);
      expect(
        preview.changed.map(({ issue, status, text }) => [issue.split('/').pop(), status, text])
      ).toEqual([
        ['1', 'Released', 'tmt-cli 5.0.0-alpha.1'],
        ['2', 'Released', 'tmt-ops 0.1.0-alpha.1'],
        ['3', 'Merged', 'tmt-cli 5.0.0-alpha.2'],
        ['4', 'Done', ''],
      ]);
      expect(preview.requests).toEqual({ graphql: 3 });
      expect(renderSummary(preview)).toContain('Released → Merged');
      expect(renderSummary(preview)).toContain('incorrect release → tmt-cli 5.0.0-alpha.2');
      expect(renderSummary(preview)).toContain('GraphQL 3/200');
      const first = reconcile({ ...input, dryRun: false });
      expect(first.changed).toEqual(preview.changed);
      expect(p.items.get('issue-6')!.status!.name).toBe('In Progress');
      const writeCount = writes(api).length;
      expect(reconcile({ ...input, dryRun: false }).changed).toEqual([]);
      expect(writes(api)).toHaveLength(writeCount);
      // Model a late built-in close/merge event. Full sweeps do not trust existing status.
      p.items.get('issue-1')!.status = { name: 'Merged' };
      p.items.get('issue-4')!.status = { name: 'Merged' };
      expect(reconcile({ ...input, dryRun: false }).changed.map((row) => row.status)).toEqual([
        'Released',
        'Done',
      ]);
      releases.push(release('tmt-ops-v0.1.0-alpha.2', 31));
      expect(reconcile({ ...input, dryRun: false }).changed).toMatchObject([
        { status: 'Released', text: 'tmt-cli 5.0.0-alpha.2\ntmt-ops 0.1.0-alpha.2' },
      ]);
      expect(p.items.get('issue-5')!.status!.name).toBe('Merged');
    }));

  it('skips a closed epic without a PR and an epic with merged delivery, while reconciling its child', () =>
    history(({ directory, git, commit }) => {
      const sha = commit(['rust/input']);
      git(['tag', 'v5.0.0-alpha.1']);
      const noPr = item(7, 'Released', 'owner acceptance evidence');
      const withDelivery = item(8, 'In Progress', 'dogfood pending');
      for (const epic of [noPr, withDelivery]) epic.content.labels.nodes.push({ name: 'epic' });
      const child = item(9);
      Object.assign(child.content, { parent: { id: withDelivery.content.id } });
      const p = project([noPr, withDelivery, child]);
      const api = stateApi(
        p,
        [release('v5.0.0-alpha.1')],
        new Map([
          ['issue-8', [closingPr(80, sha)]],
          ['issue-9', [closingPr(90, sha)]],
        ])
      );
      const before = structuredClone([noPr, withDelivery]);
      const result = reconcile({
        api,
        repository,
        dryRun: false,
        git: gitEvidence({ cwd: directory }),
        map,
      });
      expect([noPr, withDelivery]).toEqual(before);
      expect(result.changed.map((row) => row.itemId)).toEqual(['item-9']);
      expect(
        result.rows
          .filter((row) => row.waiting.includes('skipped: epic tracker'))
          .map((row) => row.itemId)
      ).toEqual(['item-7', 'item-8']);
      expect(renderSummary(result)).toContain('skipped: epic tracker');
      for (const [query] of vi.mocked(api.graphql).mock.calls) {
        if (query.includes('closedByPullRequestsReferences'))
          expect(query).not.toMatch(/issue-[78]/);
        if (query.startsWith('mutation')) expect(query).not.toMatch(/item-[78]/);
      }
    }));

  it('does not count another product or an unpublished tag; multiple closing PRs must all be contained', () =>
    history(({ directory, git, commit }) => {
      const a = commit([`${opsRoot}/input`]);
      git(['tag', 'v5.0.0-alpha.1']);
      git(['tag', 'tmt-ops-v0.1.0-alpha.1']);
      const b = commit([`${opsRoot}/input`]);
      git(['tag', 'tmt-ops-v0.1.0-alpha.2']);
      const p = project();
      const releases = [release('v5.0.0-alpha.1')];
      const api = stateApi(p, releases, new Map([['issue-1', [closingPr(1, a), closingPr(2, b)]]]));
      const input = { api, repository, dryRun: true, git: gitEvidence({ cwd: directory }), map };
      expect(reconcile(input).rows[0]).toMatchObject({
        status: 'Merged',
        text: '',
        waiting: ['Awaiting ops'],
      });
      releases.push(release('tmt-ops-v0.1.0-alpha.1'));
      expect(reconcile(input).rows[0].status).toBe('Merged');
      releases.push(release('tmt-ops-v0.1.0-alpha.2', 1));
      expect(reconcile(input).rows[0]).toMatchObject({
        status: 'Released',
        text: 'tmt-ops 0.1.0-alpha.2',
      });
    }));

  it('waits for the driver publication and attributes a driver-only commit without a CLI release', () =>
    history(({ directory, git, commit }) => {
      const driverRoot = map.components.find((component) => component.name === 'driver-herdr')!
        .owns[0];
      const sha = commit([`${driverRoot}/src/main.rs`]);
      git(['tag', 'v5.0.0-alpha.1']);
      git(['tag', 'tmt-driver-herdr-v0.1.0-alpha.1']);
      const releases = [release('v5.0.0-alpha.1')];
      const api = stateApi(project(), releases, new Map([['issue-1', [closingPr(1, sha)]]]));
      const input = { api, repository, dryRun: true, git: gitEvidence({ cwd: directory }), map };
      expect(reconcile(input).rows[0]).toMatchObject({
        status: 'Merged',
        text: '',
        waiting: ['Awaiting driver-herdr'],
      });
      releases.push(release('tmt-driver-herdr-v0.1.0-alpha.1', 1));
      expect(reconcile(input).rows[0]).toMatchObject({
        status: 'Released',
        text: 'tmt-driver-herdr 0.1.0-alpha.1',
        waiting: [],
      });
      expect(writes(api)).toHaveLength(0);
    }));

  it('uses ancestry across branches and includes deletion and both rename owners', () =>
    history(({ directory, git, commit }) => {
      const ancestor = git(['rev-parse', 'HEAD']);
      const unrelated = commit(['unrelated']);
      git(['tag', 'v5.0.0-alpha.1']);
      git(['checkout', '--detach', ancestor]);
      const merged = commit(['docs/fixture.md']);
      const evidence = gitEvidence({ cwd: directory });
      expect(evidence.containingTags(merged).has('v5.0.0-alpha.1')).toBe(false);
      expect(evidence.containingTags(unrelated).has('v5.0.0-alpha.1')).toBe(true);
      mkdirSync(path.join(directory, opsRoot), { recursive: true });
      git(['mv', 'docs/fixture.md', `${opsRoot}/renamed.md`]);
      git(['rm', 'initial']);
      const rename = commit(['additional']);
      expect(evidence.paths(rename)).toEqual(
        expect.arrayContaining(['docs/fixture.md', `${opsRoot}/renamed.md`, 'initial'])
      );
      expect(affectedProducts(evidence.paths(rename), map).products).toEqual(['cli', 'ops']);
    }));

  it.each(['tmt-cli-style', 'tmt-invoke'])(
    'adds released extension consumers for %s; the Go CLI no longer reads it',
    (leaf) => {
      const file = `rust/crates/${leaf}/src/lib.rs`;
      const before = {
        ...map,
        components: map.components.filter((component) => component.name !== leaf),
      };
      expect(affectedProducts([file], before)).toEqual({ products: ['cli'], unpublished: [] });
      expect(affectedProducts([file], map, workspace)).toEqual({
        products:
          // rust/crates counts for the Go CLI only through its Go commands (#6938, #7485).
          leaf === 'tmt-invoke' ? ['colab', 'driver-herdr'] : ['colab'],
        unpublished: [],
      });
      expect(affectedProducts([`rust/crates/${leaf}-other/src/lib.rs`], map)).toEqual({
        products: ['cli'],
        unpublished: [],
      });
    }
  );

  it.each([
    'go/cmd/tmt-remote/main.go',
    'go/internal/extobjects/frame.go',
    'go/internal/adapters/extserve/serve.go',
  ])('attributes %s only to Remote', (path) => {
    expect(affectedProducts([path], actualMap, workspace)).toEqual({
      products: ['remote'],
      unpublished: [],
    });
  });

  it('excludes Rust leaves from Go extensions and attributes each Go executable to its owner', () => {
    expect(affectedProducts(['go/cmd/tmt-digest/main.go'], actualMap, workspace)).toEqual({
      products: ['digest'],
      unpublished: [],
    });
    expect(affectedProducts(['rust/crates/tmt-invoke/src/lib.rs'], actualMap, workspace)).toEqual({
      products: ['colab', 'driver-herdr'],
      unpublished: [],
    });
    expect(
      affectedProducts(['rust/crates/tmt-test-support/src/lib.rs'], actualMap, workspace)
    ).toEqual({
      products: [],
      unpublished: [],
    });
    expect(affectedProducts(['go/cmd/tmt-ops/main.go'], actualMap, workspace)).toEqual({
      products: ['ops'],
      unpublished: [],
    });
  });

  it.each(['tmt-cli-style', 'tmt-invoke'])(
    'requires every published consuming product for a %s change',
    (leaf) =>
      history(({ directory, git, commit }) => {
        const sha = commit([`rust/crates/${leaf}/src/lib.rs`]);
        git(['tag', 'v5.0.0-alpha.2']);
        git(['tag', 'tmt-ops-v0.1.0-alpha.1']);
        const releases = [release('tmt-ops-v0.1.0-alpha.1')];
        const api = stateApi(project(), releases, new Map([['issue-1', [closingPr(1, sha)]]]));
        const input = {
          api,
          repository,
          dryRun: true,
          git: gitEvidence({ cwd: directory }),
          map,
          workspace,
        };
        expect(reconcile(input).rows[0]).toMatchObject({
          status: 'Merged',
          text: '',
          waiting:
            leaf === 'tmt-invoke'
              ? ['Awaiting colab', 'Awaiting driver-herdr']
              : ['Awaiting colab'],
        });
        releases.push(release('v5.0.0-alpha.2', 1));
        expect(reconcile(input).rows[0]).toMatchObject({
          status: 'Merged',
          waiting:
            leaf === 'tmt-invoke'
              ? ['Awaiting colab', 'Awaiting driver-herdr']
              : ['Awaiting colab'],
        });
        for (const product of ['colab']) {
          const tag = `tmt-${product}-v0.1.0-alpha.1`;
          git(['tag', tag]);
          releases.push(release(tag, 2));
        }
        if (leaf === 'tmt-invoke') {
          expect(reconcile(input).rows[0]).toMatchObject({
            status: 'Merged',
            waiting: ['Awaiting driver-herdr'],
          });
          const tag = 'tmt-driver-herdr-v0.1.0-alpha.1';
          git(['tag', tag]);
          releases.push(release(tag, 3));
        }
        const row = reconcile(input).rows[0];
        expect(row.status).toBe('Released');
        if (leaf === 'tmt-invoke') expect(row.text).toContain('tmt-driver-herdr 0.1.0-alpha.1');
        expect(row.text).not.toContain('tmt-cli');
        expect(row.text).not.toContain('tmt-ops');
        expect(row.text).not.toContain('tmt-digest');
        expect(row.waiting).toEqual([]);
        expect(writes(api)).toHaveLength(0);
      })
  );

  it('waits for both native products and maps embedded app/client merges to containing product tags', () =>
    history(({ directory, git, commit }) => {
      const sha = commit([
        'extensions/tmt-remote/typescript/remote-client/src/fixture.ts',
        'extensions/tmt-colab/typescript/app/src/fixture.ts',
        'extensions/tmt-colab/typescript/colab-client/src/fixture.ts',
      ]);
      expect(
        affectedProducts(
          ['extensions/tmt-remote/typescript/remote-client/src/fixture.ts'],
          map,
          workspace
        )
      ).toEqual({ products: ['colab', 'remote'], unpublished: [] });
      const releases: Release[] = [];
      const api = stateApi(project(), releases, new Map([['issue-1', [closingPr(1, sha)]]]));
      const input = {
        api,
        repository,
        dryRun: true,
        git: gitEvidence({ cwd: directory }),
        map,
        workspace,
      };
      expect(reconcile(input).rows[0]).toMatchObject({
        status: 'Merged',
        waiting: ['Awaiting colab', 'Awaiting remote'],
      });
      git(['tag', 'tmt-remote-v0.1.0-alpha.1']);
      releases.push(release('tmt-remote-v0.1.0-alpha.1'));
      expect(reconcile(input).rows[0]).toMatchObject({
        status: 'Merged',
        waiting: ['Awaiting colab'],
      });
      git(['tag', 'tmt-colab-v0.1.0-alpha.1']);
      releases.push(release('tmt-colab-v0.1.0-alpha.1', 1));
      expect(reconcile(input).rows[0]).toMatchObject({
        status: 'Released',
        waiting: [],
        text: 'tmt-colab 0.1.0-alpha.1\ntmt-remote 0.1.0-alpha.1',
      });
      expect(writes(api)).toHaveLength(0);
    }));
  it('uses the owner map, selected paths and private consumers without silently releasing private components', () => {
    // Exercise a private component awaiting a publication policy without relying on
    // a live product being in that transient state.
    const pending = {
      ...map,
      components: map.components.map((component) =>
        component.name === 'tmt-test-support'
          ? { ...component, releaseStatus: undefined }
          : component
      ),
    };
    expect(
      affectedProducts(
        [
          'docs/fixture.md',
          'typescript/test/native/ops.test.ts',
          'rust/crates/tmt-test-support/a.rs',
        ],
        pending,
        workspace
      )
    ).toEqual({ products: ['cli', 'ops'], unpublished: ['tmt-test-support'] });
    expect(affectedProducts(['extensions/tmt-remote/rust/a.rs'], map).products).toEqual(['remote']);
    expect(affectedProducts(['extensions/tmt-colab/rust/a.rs'], map)).toEqual({
      products: ['colab'],
      unpublished: [],
    });
    expect(releaseIdentity('tmt-ops-v0.1.0-alpha.9')?.product).toBe('ops');
    expect(affectedProducts(['drivers/herdr/rust/tmt-driver-herdr/src/main.rs'], map)).toEqual({
      products: ['driver-herdr'],
      unpublished: [],
    });
    expect(releaseIdentity('tmt-driver-herdr-v0.1.0-alpha.1')?.label).toBe(
      'tmt-driver-herdr 0.1.0-alpha.1'
    );
    for (const tag of ['v4.2.1', 'v5.bad', 'unknown-v1.0.0'])
      expect(releaseIdentity(tag)).toBeUndefined();
  });
});

describe('bounded discovery and mutation safety', () => {
  it('reads no publication or closing PR history for 2,100 completed records', () => {
    const p = project(
      Array.from({ length: 2100 }, (_, i) =>
        item(i + 1, 'Released', `tmt-cli 5.0.0-alpha.${i + 1}`)
      )
    );
    const api = stateApi(p, [], new Map());
    const result = reconcile({
      api,
      repository,
      dryRun: true,
      map,
      git: { paths: vi.fn(), containingTags: vi.fn() },
    });
    expect(result.issues).toBe(2100);
    expect(result.changed).toEqual([]);
    expect(api.graphql).toHaveBeenCalledTimes(1);
    expect(result.rows.every((row) => row.waiting[0] === 'kept: recorded publication')).toBe(true);
  });

  it('reports an exhausted exact lookup budget before applying Project updates', () => {
    const sha = 'a'.repeat(40);
    const tags = Array.from(
      { length: LIMITS.releaseBatches * LIMITS.batch + 1 },
      (_, index) => `v5.0.0-alpha.${index + 1}`
    );
    const api = stateApi(project(), [], new Map([['issue-1', [closingPr(1, sha)]]]));
    expect(() =>
      reconcile({
        api,
        repository,
        dryRun: false,
        map,
        git: { paths: () => ['rust/input'], containingTags: () => new Set(tags) },
      })
    ).toThrow('Exact release lookup cap reached (30 batches)');
    const queries = vi
      .mocked(api.graphql)
      .mock.calls.filter(([query]) => query.includes(':release(tagName:'));
    expect(queries).toHaveLength(LIMITS.releaseBatches);
    expect(
      queries.every(([query]) => [...query.matchAll(/:release\(tagName:/g)].length <= LIMITS.batch)
    ).toBe(true);
    expect(writes(api)).toHaveLength(0);
  });

  it('walks beyond missing tags and drafts, without refreshing a recorded partial release', () => {
    const prefix = 'v5.0.0-alpha.';
    const p = project([item(1), item(2, 'Merged', 'tmt-cli 5.0.0-alpha.2')]);
    const tag = (index: number) => `${prefix}${index}`;
    const api = stateApi(
      p,
      [{ ...release(tag(2)), draft: true }, release(tag(3))],
      new Map([
        ['issue-1', [closingPr(1, 'a'.repeat(40))]],
        ['issue-2', [closingPr(2, 'b'.repeat(40))]],
      ])
    );
    const result = reconcile({
      api,
      repository,
      dryRun: true,
      map,
      git: {
        paths: () => ['rust/input'],
        containingTags: () => new Set([tag(4), tag(3), tag(2), tag(1)]),
      },
    });
    expect(result.rows.map(({ status, text }) => [status, text])).toEqual([
      ['Released', 'tmt-cli 5.0.0-alpha.3'],
      ['Released', 'tmt-cli 5.0.0-alpha.2'],
    ]);
    const queries = vi
      .mocked(api.graphql)
      .mock.calls.filter(([query]) => query.includes(':release(tagName:'));
    expect(queries).toHaveLength(2);
    expect(queries[0][0]).toContain(`tagName:"${tag(1)}"`);
    expect(queries[0][0]).not.toContain(`tagName:"${tag(2)}"`);
  });

  it.each(['ordering violation', 'omitted alias'])('fails before writes on an %s', (failure) => {
    const p = project([item(1), item(2)]);
    const one = 'a'.repeat(40);
    const two = 'b'.repeat(40);
    const tags = ['v5.0.0-alpha.1', 'v5.0.0-alpha.2'];
    const api = stateApi(
      p,
      [release(tags[0], 2), release(tags[1], 1)],
      new Map([
        ['issue-1', [closingPr(1, one)]],
        ['issue-2', [closingPr(2, two)]],
      ])
    );
    if (failure === 'omitted alias') {
      const original = vi.mocked(api.graphql).getMockImplementation()!;
      vi.mocked(api.graphql).mockImplementation((query) =>
        query.includes(':release(tagName:') ? { repository: {} } : original(query)
      );
    }
    expect(() =>
      reconcile({
        api,
        repository,
        dryRun: false,
        map,
        git: {
          paths: () => ['rust/input'],
          containingTags: (sha) => new Set(sha === one ? tags : [tags[1]]),
        },
      })
    ).toThrow(
      failure === 'omitted alias'
        ? 'Incomplete exact release response'
        : 'contradicts version order'
    );
    expect(writes(api)).toHaveLength(0);
  });

  const transportCases = ['timeout', '5xx'];
  const transportFailure = (failure: string) => ({
    status: failure === 'timeout' ? null : 1,
    signal: failure === 'timeout' ? 'SIGTERM' : null,
    error:
      failure === 'timeout'
        ? Object.assign(new Error('spawnSync gh ETIMEDOUT'), { code: 'ETIMEDOUT' })
        : undefined,
    stdout: '',
    stderr: failure === 'timeout' ? 'request stalled' : 'gh: Service Unavailable (HTTP 503)',
  });

  it.each(transportCases)('retries a transient %s and records every attempt', (failure) => {
    const spawn = vi.fn().mockReturnValueOnce(transportFailure(failure)).mockReturnValue({
      status: 0,
      stdout: '{"data":{"rateLimit":{"cost":2,"remaining":4998},"answer":42}}',
    });
    const sleep = vi.fn();
    const api = githubApi({
      repository,
      appToken: 'synthetic-token',
      spawn: spawn as unknown as typeof spawnSync,
      sleep,
    });
    expect(api.graphql('query{}')).toEqual({ rateLimit: { cost: 2, remaining: 4998 }, answer: 42 });
    expect(api.counts.graphql).toBe(2);
    expect(spawn).toHaveBeenCalledTimes(2);
    expect(sleep.mock.calls).toEqual([[1000]]);
  });

  it.each(transportCases)('bounds persistent %s and names its cause', (failure) => {
    const failed = transportFailure(failure);
    const spawn = vi.fn(() => ({
      ...failed,
      stderr: `discard-this-prefix${' old diagnostic'.repeat(300)}${failed.stderr}`,
    }));
    const sleep = vi.fn();
    const api = githubApi({
      repository,
      appToken: 'synthetic-token',
      spawn: spawn as unknown as typeof spawnSync,
      sleep,
    });
    let message = '';
    try {
      api.graphql('query{}');
    } catch (error) {
      message = (error as Error).message;
    }
    expect(message).toMatch(
      failure === 'timeout'
        ? /code=ETIMEDOUT.*signal=SIGTERM.*request stalled/s
        : /status=1.*code=none.*signal=none.*HTTP 503/s
    );
    expect(message).not.toContain('discard-this-prefix');
    expect(message.length).toBeLessThan(2500);
    expect(spawn).toHaveBeenCalledTimes(3);
    expect(api.counts.graphql).toBe(3);
    expect(sleep.mock.calls).toEqual([[1000], [2000]]);
  });

  it.each(['timeout', '5xx'])(
    'never retries a mutation after %s, even with uncertain completion',
    (failure) => {
      const spawn = vi.fn(() => transportFailure(failure));
      const sleep = vi.fn();
      const api = githubApi({
        repository,
        appToken: 'synthetic-token',
        spawn: spawn as unknown as typeof spawnSync,
        sleep,
      });
      expect(() =>
        api.graphql('mutation{updateProjectV2ItemFieldValue{clientMutationId}}')
      ).toThrow(
        failure === 'timeout' ? /code=ETIMEDOUT.*signal=SIGTERM.*request stalled/s : /HTTP 503/
      );
      expect(spawn).toHaveBeenCalledTimes(1);
      expect(api.counts.graphql).toBe(1);
      expect(sleep).not.toHaveBeenCalled();
    }
  );

  it('charges retry attempts to the original budget and refuses before an extra call', () => {
    const spawn = vi.fn(() => transportFailure('5xx'));
    const sleep = vi.fn();
    const api = githubApi({
      repository,
      appToken: 'synthetic-token',
      spawn: spawn as unknown as typeof spawnSync,
      sleep,
    });
    api.counts.graphql = LIMITS.graphql - 1;
    expect(() => api.graphql('query{}')).toThrow('budget exceeded');
    expect(api.counts.graphql).toBe(LIMITS.graphql);
    expect(spawn).toHaveBeenCalledTimes(1);
    expect(sleep.mock.calls).toEqual([[1000]]);
  });

  it.each([
    { status: 1, stdout: '', stderr: 'gh: Forbidden (HTTP 403)' },
    {
      status: null,
      error: Object.assign(new Error('reset'), { code: 'ECONNRESET' }),
      stdout: '',
      stderr: '',
    },
    { status: 0, stdout: 'invalid JSON', stderr: '' },
    {
      status: 0,
      stdout:
        '{"data":{"rateLimit":{"cost":1,"remaining":4999}},"errors":[{"message":"invalid query"}]}',
      stderr: 'warning referring to HTTP 503',
    },
  ])('never retries validation or other transport failures %#', (failed) => {
    const spawn = vi.fn(() => failed);
    const sleep = vi.fn();
    const api = githubApi({
      repository,
      appToken: 'synthetic-token',
      spawn: spawn as unknown as typeof spawnSync,
      sleep,
    });
    expect(() => api.graphql('query{}')).toThrow();
    expect(spawn).toHaveBeenCalledTimes(1);
    expect(sleep).not.toHaveBeenCalled();
  });

  it('paginates closing relationships, including closed PRs', () => {
    const pr = closingPr(1, 'a'.repeat(40));
    const paged = fakeApi((query) => ({
      i0: {
        id: 'issue-1',
        state: 'CLOSED',
        closedByPullRequestsReferences: connection(
          [pr],
          query.includes('after:"next"') ? null : 'next'
        ),
      },
    }));
    expect(readClosingPrs(paged, [item(1)], repository).prs.size).toBe(1);
    expect(paged.graphql).toHaveBeenCalledTimes(2);
    for (const [query] of vi.mocked(paged.graphql).mock.calls) {
      expect(query).toContain('includeClosedPrs:true');
      expect(query).toContain('closedByPullRequestsReferences(first:10,');
      expect(query).not.toContain('closedByPullRequestsReferences(first:100,');
      expect(query).toContain('rateLimit{cost remaining}');
    }
  });
  it('batches issue reads and follows Project pages, excluding foreign/open items from reconciliation', () => {
    const p = project([item(1)]);
    const api = fakeApi((query) =>
      query.includes('after:"next"')
        ? projectResponse(project([item(2)]), null, 2)
        : projectResponse(p, 'next', 2)
    );
    expect(readProject(api).pages).toBe(2);
    for (const [query] of vi.mocked(api.graphql).mock.calls) {
      expect(query).toContain('items(first:100,');
      expect(query).toContain('labels(first:20)');
      expect(query).not.toContain('labels(first:100)');
      expect(query).toContain('rateLimit{cost remaining}');
    }
    const rows = Array.from({ length: 26 }, (_, i) => item(i));
    const reads = stateApi(project(rows), [], new Map());
    readClosingPrs(reads, rows, repository);
    expect(reads.graphql).toHaveBeenCalledTimes(2);
    p.items.get('issue-1')!.content.repository.nameWithOwner = 'other/repository';
    const skipped = reconcile({
      api: stateApi(p, [], new Map()),
      repository,
      dryRun: false,
      git: { paths: () => [], containingTags: () => new Set() },
      map,
    });
    expect(skipped.issues).toBe(0);
  });
  it.each([2999, 3000, 3001, 4000])('reads all %i Project items using the live count', (size) => {
    const api = pagedProjectApi(size);
    const result = readProject(api);
    const pages = Math.ceil(size / 100);
    expect(result.items.size).toBe(size);
    expect(result.totalItems).toBe(size);
    expect(result.pages).toBe(pages);
    expect(api.counts.graphql).toBe(pages);
    expect(vi.mocked(api.graphql).mock.calls[0][0]).toContain('{totalCount nodes');
    expect(writes(api)).toHaveLength(0);
  });

  it('names an oversize Project after its first page, before any further read or write', () => {
    const api = pagedProjectApi(4001);
    expect(() => readProject(api)).toThrow(
      'Project has 4001 items (41 pages); ceiling is 4000 items (40 pages)'
    );
    expect(api.counts.graphql).toBe(1);
    expect(writes(api)).toHaveLength(0);
  });

  it('checks budget for the live Project count and its headroom before fetching page two', () => {
    const api = pagedProjectApi(3001);
    api.counts.graphql = 169;
    expect(() => readProject(api)).toThrow(
      'Project has 3001 items (31 pages), allowing 33 pages with headroom needs 32 more GraphQL requests, only 30 remain'
    );
    expect(api.graphql).toHaveBeenCalledTimes(1);
  });

  it('admits a Project that grows into the first page of reserved headroom', () => {
    const api = fakeApi((query) =>
      query.includes('after:"next"')
        ? projectResponse(project([item(2)]), null, 2)
        : projectResponse(project([item(1)]), 'next', 1)
    );
    expect(readProject(api).totalItems).toBe(2);
    expect(api.graphql).toHaveBeenCalledTimes(2);
  });

  it('keeps full Project and closing-PR discovery within 150 of 200 GraphQL calls', () => {
    const fixture = pagedProjectApi(3000);
    const spawn = vi.fn((_program: unknown, _args: unknown, options: { input: string }) => {
      const data = fixture.graphql(JSON.parse(options.input).query);
      if (!data || typeof data !== 'object') throw new Error('Invalid fixture response');
      return {
        status: 0,
        stdout: JSON.stringify({
          data: {
            ...data,
            rateLimit: { cost: 1, remaining: 5000 - fixture.counts.graphql },
          },
        }),
      };
    });
    const api = githubApi({
      repository,
      appToken: 'synthetic-project-token',
      spawn: spawn as unknown as typeof spawnSync,
    });
    const p = readProject(api);
    const closing = readClosingPrs(api, [...p.items.values()], repository);
    expect(closing.issues.size).toBe(3000);
    expect(LIMITS).toEqual({
      graphql: 200,
      projectItems: 4000,
      closingPages: 30,
      prs: 2000,
      batch: 25,
      releaseBatches: 30,
    });
    expect(api.counts.graphql).toBe(30 + Math.ceil(3000 / 25));
    expect(api.counts.graphql).toBe(150);
    expect(() => api.reserve(50)).not.toThrow();
    expect(() => api.reserve(51)).toThrow('Insufficient GraphQL budget before writes');
    expect(
      spawn.mock.calls.every(([, , options]) => JSON.parse(options.input).query.startsWith('query'))
    ).toBe(true);
  });

  it('fails incomplete pagination, schema, merge and changed issue evidence before writes', () => {
    const p = project();
    delete p.options.Done;
    expect(() => readProject(stateApi(p, [], new Map()))).toThrow('Project requires');
    const uncertainLabels = project();
    uncertainLabels.items.get('issue-1')!.content.labels.pageInfo = {
      hasNextPage: true,
      endCursor: 'more-labels',
    };
    expect(() => readProject(stateApi(uncertainLabels, [], new Map()))).toThrow(
      'Incomplete issue labels'
    );
    const cases = [
      { id: 'issue-1', state: 'OPEN' },
      {
        id: 'issue-1',
        state: 'CLOSED',
        closedByPullRequestsReferences: connection([closingPr(1, 'bad')]),
      },
      {
        id: 'issue-1',
        state: 'CLOSED',
        closedByPullRequestsReferences: connection([
          { ...closingPr(1, 'a'.repeat(40)), repository: { nameWithOwner: 'other/repo' } },
        ]),
      },
      {
        id: 'issue-1',
        state: 'CLOSED',
        closedByPullRequestsReferences: {
          nodes: [],
          pageInfo: { hasNextPage: true, endCursor: null },
        },
      },
    ];
    for (const value of cases) {
      const api = fakeApi(() => ({ i0: value }));
      expect(() => readClosingPrs(api, [item(1)], repository)).toThrow();
      expect(writes(api)).toHaveLength(0);
    }
  });
  it('clears false text, corrects false terminal states first, and retries partial evidence writes', () => {
    const p = project([item(1, 'Released', 'wrong'), item(2)]);
    const evidence = new Map([
      ['issue-1', { status: 'Done', text: '', prs: [], waiting: [] }],
      ['issue-2', { status: 'Released', text: 'tmt-cli 5.0.0-alpha.1', prs: [2], waiting: [] }],
    ]);
    const api = stateApi(p, [], new Map());
    applyUpdates(api, p, planUpdates(evidence, p), false);
    expect(writes(api)[0][0]).toContain('singleSelectOptionId:"Done"');
    expect(writes(api)[1][0]).toContain('clearProjectV2ItemFieldValue');
    expect(writes(api)[2][0]).toContain('singleSelectOptionId:"Released"');
    expect(planUpdates(evidence, p).changes).toEqual([]);
    p.items.get('issue-2')!.status = { name: 'Merged' };
    expect(planUpdates(evidence, p).changes).toMatchObject([
      { writeText: false, writeStatus: true },
    ]);
    const failure = fakeApi(() => {
      throw new Error('write failure');
    });
    expect(() => applyUpdates(failure, p, planUpdates(evidence, p), false)).toThrow(
      'write failure'
    );
    expect(failure.graphql).toHaveBeenCalledTimes(1);
  });
  it('reserves all mutation and readback requests before writes and rejects incomplete mutation responses', () => {
    const p = project(Array.from({ length: 26 }, (_, i) => item(i)));
    const evidence = new Map(
      [...p.items.keys()].map((id) => [id, { status: 'Done', text: '', prs: [], waiting: [] }])
    );
    const plan = planUpdates(evidence, p);
    const api = stateApi(p, [], new Map());
    applyUpdates(api, p, plan, true);
    expect(api.reserve).toHaveBeenCalledWith(2 + Math.ceil(LIMITS.projectItems / 100));
    expect(writes(api)).toHaveLength(0);
    api.reserve = () => {
      throw new Error('budget');
    };
    expect(() => applyUpdates(api, p, plan, false)).toThrow('budget');
    expect(writes(api)).toHaveLength(0);
    expect(() => applyUpdates(fakeApi(), p, plan, false)).toThrow('Incomplete Project mutation');
  });
  it('detects a readback mismatch instead of reporting an ignored write as success', () => {
    const p = project();
    const api = fakeApi((query) => {
      if (query.startsWith('mutation')) return { u0: { projectV2Item: { id: 'item-1' } } };
      if (query.includes('closedByPullRequestsReferences'))
        return {
          i0: { id: 'issue-1', state: 'CLOSED', closedByPullRequestsReferences: connection([]) },
        };
      return projectResponse(p);
    });
    expect(() =>
      reconcile({
        api,
        repository,
        dryRun: false,
        map,
        git: { paths: () => [], containingTags: () => new Set() },
      })
    ).toThrow('readback did not match');
    expect(writes(api)).toHaveLength(2);
  });

  it('reports every persistent mismatching issue and both fields, then stops after one correction', () => {
    const p = project([item(1), item(2, 'Released', 'stale\nevidence')]);
    const reportReadbackMismatch = vi.fn();
    let reads = 0;
    const api = fakeApi((query) => {
      if (query.startsWith('mutation'))
        return Object.fromEntries(
          [...query.matchAll(/(u\d+):[^\n]+?itemId:"([^"]+)"/g)].map(([, alias, id]) => [
            alias,
            { projectV2Item: { id } },
          ])
        );
      if (query.includes('closedByPullRequestsReferences'))
        return Object.fromEntries(
          [...p.items.keys()].map((id, i) => [
            `i${i}`,
            { id, state: 'CLOSED', closedByPullRequestsReferences: connection([]) },
          ])
        );
      reads++;
      return projectResponse(p);
    });
    let failure: Error | undefined;
    try {
      reconcile({
        api,
        repository,
        dryRun: false,
        map,
        reportReadbackMismatch,
        git: { paths: () => [], containingTags: () => new Set() },
      });
    } catch (error) {
      failure = error as Error;
    }
    expect(failure?.message).toContain('after one correction');
    const rendered = renderFailure(failure!, api);
    expect(rendered).toContain('attempt 2/2');
    expect(rendered).toContain('https://github.com/pj-tmt/tmt/issues/1 (item-1)');
    expect(rendered).toContain('https://github.com/pj-tmt/tmt/issues/2 (item-2)');
    expect(rendered).toContain('expected {"Status":"Done","Released in":""}');
    expect(rendered).toContain('observed {"Status":"Merged","Released in":""}');
    expect(rendered).toContain('observed {"Status":"Released","Released in":"stale\\nevidence"}');
    expect(reportReadbackMismatch).toHaveBeenCalledTimes(2);
    expect(reportReadbackMismatch.mock.calls[0][0]).toContain('attempt 1/2');
    expect(reads).toBe(3);
    expect(writes(api)).toHaveLength(4);
    expect(p.items.get('issue-2')!.released!.text).toBe('stale\nevidence');
  });

  it('repairs close-to-Done drift using fresh item IDs and only fields still wrong', () => {
    const sha = 'a'.repeat(40);
    const p = project([item(1, 'Released', 'stale'), item(2), item(3, 'Released', 'owner gate')]);
    p.items.get('issue-3')!.content.labels.nodes.push({ name: 'epic' });
    const reportReadbackMismatch = vi.fn();
    const api = stateApi(
      p,
      [],
      new Map([
        ['issue-1', [closingPr(1, sha)]],
        ['issue-2', [closingPr(2, sha)]],
      ]),
      (fresh, read) => {
        if (read !== 2) return;
        fresh.items.get('issue-1')!.id = 'replacement-item';
        fresh.items.get('issue-1')!.status = { name: 'Done' };
        fresh.items.get('issue-2')!.status = { name: 'Done' };
      }
    );
    const result = reconcile({
      api,
      repository,
      dryRun: false,
      map,
      workspace,
      reportReadbackMismatch,
      git: { paths: () => ['rust/input'], containingTags: () => new Set() },
    });
    expect(reportReadbackMismatch).toHaveBeenCalledTimes(1);
    expect(reportReadbackMismatch.mock.calls[0][0]).toContain('replacement-item');
    expect(reportReadbackMismatch.mock.calls[0][0]).toContain('/issues/2');
    expect(writes(api)).toHaveLength(3);
    const correction = writes(api)[2][0];
    expect(correction).toContain('itemId:"replacement-item"');
    expect(correction).toContain('itemId:"item-2"');
    expect(correction).not.toContain('fieldId:"released"');
    expect(correction).not.toContain('item-3');
    expect([...p.items.values()].map((row) => [row.status!.name, row.released!.text])).toEqual([
      ['Merged', ''],
      ['Merged', ''],
      ['Released', 'owner gate'],
    ]);
    expect(result.requests).toEqual({ graphql: 7 });
    expect(renderSummary(result)).toContain('GraphQL 7/200');
  });

  it('corrects text-only drift without rewriting a settled status', () => {
    const p = project();
    const api = stateApi(p, [], new Map(), (fresh, read) => {
      if (read === 2) fresh.items.get('issue-1')!.released = { text: 'late evidence' };
    });
    reconcile({
      api,
      repository,
      dryRun: false,
      map,
      git: { paths: () => [], containingTags: () => new Set() },
    });
    expect(writes(api)).toHaveLength(2);
    expect(writes(api)[1][0]).toContain('clearProjectV2ItemFieldValue');
    expect(writes(api)[1][0]).not.toContain('fieldId:"status"');
    expect(p.items.get('issue-1')!.released!.text).toBe('');
  });

  it.each(['reopened', 'missing', 'epic'])(
    'refuses a %s issue before correction writes',
    (change) => {
      const p = project();
      const api = stateApi(p, [], new Map(), (fresh, read) => {
        if (read !== 2) return;
        const row = fresh.items.get('issue-1')!;
        if (change === 'reopened') row.content.state = 'OPEN';
        else if (change === 'missing') fresh.items.delete('issue-1');
        else row.content.labels.nodes.push({ name: 'EPIC' });
      });
      expect(() =>
        reconcile({
          api,
          repository,
          dryRun: false,
          map,
          git: { paths: () => [], containingTags: () => new Set() },
        })
      ).toThrow(/during reconciliation: https:\/\/github.com\/pj-tmt\/tmt\/issues\/1/);
      expect(writes(api)).toHaveLength(1);
    }
  );

  it('refuses an issue reopened on the second readback without a third write attempt', () => {
    const p = project();
    const api = stateApi(p, [], new Map(), (fresh, read) => {
      if (read === 2) fresh.items.get('issue-1')!.status = { name: 'Merged' };
      if (read === 3) fresh.items.get('issue-1')!.content.state = 'OPEN';
    });
    expect(() =>
      reconcile({
        api,
        repository,
        dryRun: false,
        map,
        git: { paths: () => [], containingTags: () => new Set() },
      })
    ).toThrow('Issue reopened');
    expect(writes(api)).toHaveLength(2);
  });

  it('reserves the correction and second readback before retry writes', () => {
    const p = project();
    const budget = githubApi({ repository, appToken: 'test-token' });
    const reportReadbackMismatch = vi.fn();
    const api = stateApi(p, [], new Map(), (fresh, read) => {
      if (read !== 2) return;
      fresh.items.get('issue-1')!.status = { name: 'Merged' };
      budget.counts.graphql = LIMITS.graphql - Math.ceil(LIMITS.projectItems / 100);
    });
    api.reserve = vi.fn(budget.reserve);
    expect(() =>
      reconcile({
        api,
        repository,
        dryRun: false,
        map,
        reportReadbackMismatch,
        git: { paths: () => [], containingTags: () => new Set() },
      })
    ).toThrow('Insufficient GraphQL budget before writes');
    expect(api.reserve).toHaveBeenCalledTimes(2);
    expect(reportReadbackMismatch).toHaveBeenCalledTimes(1);
    expect(writes(api)).toHaveLength(1);
    expect(p.items.get('issue-1')!.status!.name).toBe('Merged');
  });

  it('does not read back or correct drift during a dry run', () => {
    const p = project();
    const onRead = vi.fn();
    const reportReadbackMismatch = vi.fn();
    const api = stateApi(p, [], new Map(), onRead);
    reconcile({
      api,
      repository,
      dryRun: true,
      map,
      reportReadbackMismatch,
      git: { paths: () => [], containingTags: () => new Set() },
    });
    expect(onRead).toHaveBeenCalledTimes(1);
    expect(reportReadbackMismatch).not.toHaveBeenCalled();
    expect(writes(api)).toHaveLength(0);
    expect(p.items.get('issue-1')!.status!.name).toBe('Merged');
  });

  it('counts real transport attempts, scopes credentials and stops at the cap', () => {
    const spawn = vi.fn(() => ({
      status: 0,
      stdout: '{"data":{"rateLimit":{"cost":1,"remaining":4999}}}',
    })) as unknown as typeof spawnSync;
    const api = githubApi({
      repository,
      appToken: 'project-token',
      spawn,
    });
    for (let i = 0; i < LIMITS.graphql; i++) api.graphql('query{}');
    expect(() => api.reserve(1)).toThrow('before writes');
    expect(() => api.graphql('query{}')).toThrow('budget exceeded');
    expect(spawn).toHaveBeenCalledTimes(LIMITS.graphql);
    expect(api.counts.graphql).toBe(LIMITS.graphql);
    expect(api.points).toEqual({ cost: LIMITS.graphql, remaining: 4999 });
    expect(() => githubApi({ repository })).toThrow('RELEASE_APP_TOKEN');
    const denied = githubApi({
      repository,
      appToken: 'token',
      spawn: vi.fn(() => ({
        status: 1,
        stdout: '{"errors":[{"message":"denied"}]}',
      })) as unknown as typeof spawnSync,
    });
    expect(() => denied.graphql('query{}')).toThrow('denied');
    expect(denied.counts.graphql).toBe(1);
  });
  it('sums reported read costs, retains partial-error telemetry and reports it on failure', () => {
    const spawn = vi
      .fn()
      .mockReturnValueOnce({
        status: 0,
        stdout: JSON.stringify({ data: { rateLimit: { cost: 21, remaining: 4979 } } }),
      })
      .mockReturnValueOnce({
        status: 1,
        stdout: JSON.stringify({
          data: { rateLimit: { cost: 3, remaining: 4976 } },
          errors: [{ message: 'partial read failed' }],
        }),
      });
    const api = githubApi({
      repository,
      appToken: 'token',
      spawn: spawn as unknown as typeof spawnSync,
    });
    api.graphql('query{rateLimit{cost remaining}}');
    expect(() => api.graphql('query{rateLimit{cost remaining}}')).toThrow('partial read failed');
    expect(api.points).toEqual({ cost: 24, remaining: 4976 });
    expect(renderFailure(new Error('partial read failed'), api)).toContain(
      'GraphQL points: 24 (reported reads); last remaining: 4976.'
    );
    expect(renderFailure(new Error('before reads'), fakeApi())).toContain(
      'last remaining: unavailable'
    );
    const missing = githubApi({
      repository,
      appToken: 'token',
      spawn: vi.fn(() => ({ status: 0, stdout: '{"data":{}}' })) as unknown as typeof spawnSync,
    });
    expect(() => missing.graphql('query{}')).toThrow('omitted valid rate-limit');
  });

  it('escapes table cells and keeps full daily/main-only dispatch wiring', () => {
    const p = project([item(1, 'Merged', '<script>|x\ny')]);
    const row = planUpdates(
      new Map([['issue-1', { status: 'Done', text: '', prs: [], waiting: [] }]]),
      p
    );
    const summary = renderSummary({
      dryRun: true,
      issues: 1,
      projectItems: 1,
      recordedIssues: 0,
      rows: row.rows,
      changed: row.changes,
      requests: { graphql: 2 },
      points: { cost: 7, remaining: 4993 },
    });
    expect(summary).toContain('&lt;script&gt;&#124;x<br>y');
    expect(summary).toContain('GraphQL points: 7 (reported reads); last remaining: 4993.');
    expect(summary).not.toContain('<script>');
    const workflow = readFileSync(
      new URL('../../../.github/workflows/project-release.yml', import.meta.url),
      'utf8'
    );
    expect(workflow).toContain("- cron: '23 4 * * *'");
    expect(workflow).not.toContain('workflow_run:');
    expect(workflow).toContain('default: true');
    expect(workflow).toContain('fetch-depth: 0');
    expect(workflow).toContain("if: github.ref == 'refs/heads/main'");
    expect(workflow).toContain('ref: main');
    expect(workflow).toContain('group: project-release-tracking');
    expect(workflow).not.toContain('contents: write');
    expect(workflow).toContain('permission-organization-projects: write');
  });
});
