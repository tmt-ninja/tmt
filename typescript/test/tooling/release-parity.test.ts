import { readFileSync } from 'node:fs';
import { describe, expect, it } from 'vite-plus/test';
import {
  checkReleaseParity,
  inventoryWorkflow,
  releaseInventory,
} from '../../scripts/release-parity.mjs';
import { GATES } from '../../scripts/publication-gates.mjs';

const read = (file: string) => readFileSync(new URL(`../../../${file}`, import.meta.url), 'utf8');
const manifest = () => JSON.parse(read('.github/release-parity.json'));
const changed = (file: string, transform: (source: string) => string) => (relative: string) =>
  relative === file ? transform(read(relative)) : read(relative);
const bundle = '.github/workflows/native-release-bundle.yml';
const prepare = '.github/workflows/native-release-prepare.yml';

describe('release gate parity inventory', () => {
  it('covers all four release entry points and every local reusable workflow with current evidence', () => {
    expect(checkReleaseParity(manifest(), { read })).toEqual({
      workflows: 9,
      jobs: 29,
      publicationGates: 8,
    });
    expect(Object.keys(releaseInventory(read))).toContain('release-index-bootstrap.yml');
    expect(Object.keys(releaseInventory(read))).toContain('release-signature-backfill.yml');
    expect(Object.keys(releaseInventory(read))).toContain('native-release-upgrade.yml');
    expect(Object.keys(releaseInventory(read))).toContain('native-release-smoke.yml');
  });

  it.each([
    '--maxWorkers=4',
    '--project=tooling --maxWorkers=4',
    '--maxWorkers=2 --reporter=default --reporter=json --outputFile="$RUNNER_TEMP/unit-two-workers.json"',
  ])('accepts full-suite operational options: %s', (options) => {
    const readChanged = changed('.github/workflows/ci.yml', (source) =>
      source.replace(/^ {10}pnpm test:run.*$/m, `          pnpm test:run ${options}`)
    );
    expect(() => checkReleaseParity(manifest(), { read: readChanged })).not.toThrow();
  });

  it.each([
    '--exclude=test/tooling/release-cut-live.test.ts',
    'test/tooling/ci-scope.test.ts',
    '--testNamePattern=happy',
    '--passWithNoTests',
    '--maxWorkers=4 || true',
  ])('rejects an incomplete or suppressed policy suite: %s', (options) => {
    const readChanged = changed('.github/workflows/ci.yml', (source) =>
      source.replace(/^ {10}pnpm test:run.*$/m, `          pnpm test:run ${options}`)
    );
    expect(() => checkReleaseParity(manifest(), { read: readChanged })).toThrow(
      'policy job does not run the tooling suite'
    );
  });

  it('refuses policy coverage assigned to the wrong disjoint project', () => {
    const readChanged = changed('.github/workflows/ci.yml', (source) =>
      source.replace('--project=tooling --maxWorkers=3', '--project=shell --maxWorkers=3')
    );
    expect(() => checkReleaseParity(manifest(), { read: readChanged })).toThrow(
      'policy test outside selected tooling project'
    );
  });

  it('refuses moving the release subprocess command back to the retained project', () => {
    const readChanged = changed('.github/workflows/ci.yml', (source) =>
      source.replace('--project=release --maxWorkers=2', '--project=tooling --maxWorkers=2')
    );
    expect(() => checkReleaseParity(manifest(), { read: readChanged })).toThrow(
      'policy test outside selected tooling project'
    );
  });

  it('rejects a release gate added as a new job', () => {
    const readChanged = changed(
      bundle,
      (source) =>
        `${source}\n  new-gate:\n    runs-on: ubuntu-latest\n    steps:\n      - name: Verify new contract\n        run: node scripts/new-gate.mjs\n`
    );
    expect(() => checkReleaseParity(manifest(), { read: readChanged })).toThrow(
      'unmapped new-gate'
    );
  });

  it('cannot hide a gate behind a JavaScript prototype property name', () => {
    const readChanged = changed(
      bundle,
      (source) =>
        `${source}\n  __proto__:\n    steps:\n      - name: Verify new contract\n        run: node scripts/new-gate.mjs\n`
    );
    expect(() => checkReleaseParity(manifest(), { read: readChanged })).toThrow(
      'unmapped __proto__'
    );
  });

  it('rejects a new gate in an existing job without relying on its exit status', () => {
    // Insert after the verify job, before the rehearsal's upgrade jobs.
    const readChanged = changed(prepare, (source) =>
      source.replace(
        "\n  # The rehearsal's upgrade proof.",
        "\n      - name: Verify new contract\n        run: node scripts/new-gate.mjs\n\n  # The rehearsal's upgrade proof."
      )
    );
    expect(() => checkReleaseParity(manifest(), { read: readChanged })).toThrow(
      'verify: executable step inventory changed'
    );
  });

  it('rejects a gate command inserted into an existing named step', () => {
    const readChanged = changed(prepare, (source) =>
      source.replace(
        '          node typescript/scripts/release-policy.mjs --product "$PRODUCT" | cmp',
        '          node scripts/new-gate.mjs\n          node typescript/scripts/release-policy.mjs --product "$PRODUCT" | cmp'
      )
    );
    expect(() => checkReleaseParity(manifest(), { read: readChanged })).toThrow(
      'verify: executable definition changed'
    );
  });

  it('discovers a newly called reusable workflow instead of checking only the fixed files', () => {
    const readChanged = (file: string) =>
      file === '.github/workflows/new-release-gate.yml'
        ? 'jobs:\n  prove:\n    steps:\n      - name: Verify new contract\n        run: node scripts/new-gate.mjs\n'
        : file === bundle
          ? `${read(file)}\n  delegated-gate:\n    uses: ./.github/workflows/new-release-gate.yml\n`
          : read(file);
    expect(() => checkReleaseParity(manifest(), { read: readChanged })).toThrow(
      'unmapped new-release-gate.yml'
    );
  });

  it('rejects a new policy gate hidden inside the existing publication job', () => {
    expect(() =>
      checkReleaseParity(manifest(), { read, publicationGates: [...GATES, 'new-policy'] })
    ).toThrow('unmapped new-policy');
  });

  it('rejects missing and stale workflows, jobs, steps, policies and incident references', () => {
    const cases = [
      (value: ReturnType<typeof manifest>) => {
        delete value.workflows['release.yml'];
      },
      (value: ReturnType<typeof manifest>) => {
        value.workflows['unused.yml'] = {};
      },
      (value: ReturnType<typeof manifest>) => {
        delete value.workflows['native-release-prepare.yml'].verify;
      },
      (value: ReturnType<typeof manifest>) => {
        value.workflows['release.yml'].obsolete = {};
      },
      (value: ReturnType<typeof manifest>) => {
        value.workflows['release.yml'].cut.steps.push('name:Obsolete gate');
      },
      (value: ReturnType<typeof manifest>) => {
        value.publicationGates.obsolete = { releaseOnly: 'Obsolete' };
      },
      (value: ReturnType<typeof manifest>) => {
        value.incidents['1550'].release.step = 'name:Obsolete gate';
      },
    ];
    for (const mutate of cases) {
      const value = manifest();
      mutate(value);
      expect(() => checkReleaseParity(value, { read })).toThrow();
    }
  });

  it('requires an explicit reason or real job and path selector, never both or neither', () => {
    for (const coverage of [
      {},
      { releaseOnly: '' },
      { releaseOnly: ' ' },
      { preMerge: [] },
      { releaseOnly: 'Live tag state', preMerge: [] },
    ]) {
      const value = manifest();
      delete value.workflows['release.yml'].cut.releaseOnly;
      Object.assign(value.workflows['release.yml'].cut, coverage);
      expect(() => checkReleaseParity(value, { read })).toThrow();
    }
  });

  it('does not accept a selector mentioned only in a comment or shell text', () => {
    const source = read('.github/workflows/ci.yml');
    const job = inventoryWorkflow(source, 'ci.yml', 'native-notices')['native-notices'].body;
    const changedJob = job.replace(
      "    if: needs.changes.outputs.verify == 'true' && needs.changes.outputs.native_notices == 'true'",
      "    # if: needs.changes.outputs.native_notices == 'true'\n    if: false"
    );
    const readChanged = changed('.github/workflows/ci.yml', (text) =>
      text.replace(job, changedJob)
    );
    expect(() => checkReleaseParity(manifest(), { read: readChanged })).toThrow(
      'preMerge job does not use'
    );
  });

  it('rejects absent counterpart jobs, unconnected selectors and missing policy tests', () => {
    for (const mutate of [
      (value: ReturnType<typeof manifest>) => {
        value.publicationGates.commit.preMerge[0].job = 'missing';
      },
      (value: ReturnType<typeof manifest>) => {
        value.publicationGates.commit.preMerge[0].selection.output = 'missing';
      },
      (value: ReturnType<typeof manifest>) => {
        value.publicationGates.commit.preMerge[0].selection.kind = 'unknown';
      },
      (value: ReturnType<typeof manifest>) => {
        value.publicationGates.commit.preMerge[0].tests = [];
      },
      (value: ReturnType<typeof manifest>) => {
        value.publicationGates.commit.preMerge[0].tests = [
          'typescript/test/tooling/missing.test.ts',
        ];
      },
    ]) {
      const value = manifest();
      mutate(value);
      expect(() => checkReleaseParity(value, { read })).toThrow();
    }
  });

  it('maps the rehearsed prepare stages and incidents to the main-push rehearsal job', () => {
    const value = manifest();
    const rehearsal = {
      workflow: 'release-rehearsal.yml',
      job: 'prepare',
      selection: {
        kind: 'ci-scope',
        output: 'release_rehearsal',
        value: 'true',
        source: 'typescript/scripts/release-rehearsal.mjs',
      },
      coverage: 'runtime',
    };
    for (const [file, job] of [
      ['native-release-bundle.yml', 'prepare'],
      ['native-release-prepare.yml', 'assemble'],
      ['native-release-prepare.yml', 'verify'],
    ])
      expect(value.workflows[file][job].mainPush, `${file}:${job}`).toEqual([rehearsal]);
    // The rehearsal's own upgrade jobs and the shared proof stages are rehearsed, not release-only.
    for (const [file, job] of [
      ['native-release-prepare.yml', 'upgrade-fetch'],
      ['native-release-prepare.yml', 'upgrade'],
      ['native-release-prepare.yml', 'gates-dry'],
      ['native-release-upgrade-prove.yml', 'prove'],
      ['native-release-upgrade-prove.yml', 'conclude'],
      ['native-release-upgrade.yml', 'prove'],
    ])
      expect(value.workflows[file][job].mainPush, `${file}:${job}`).toEqual([rehearsal]);
    // Only live draft state stays release-only, with a concrete reason and no open follow-up.
    for (const [file, job] of [
      ['native-release-upgrade.yml', 'fetch'],
      ['native-release-bundle.yml', 'upgrade'],
      ['native-release-bundle.yml', 'gates'],
      ['release.yml', 'cut'],
    ]) {
      expect(value.workflows[file][job].releaseOnly.length, `${file}:${job}`).toBeGreaterThan(40);
      expect(value.workflows[file][job].followUp, `${file}:${job}`).toBeUndefined();
    }
    for (const issue of ['1534', '1541', '1604', '1616', '1646', '1680', '5311'])
      expect(value.incidents[issue].mainPush, issue).toEqual([rehearsal]);
    expect(value.incidents['5311'].release).toEqual({
      workflow: 'native-release-upgrade-prove.yml',
      job: 'prove',
      step: 'name:Prove last-published and declared-floor installation and bootstrap recovery',
    });
    expect(value.incidents['1680'].release).toEqual({
      workflow: 'native-release-prepare.yml',
      job: 'verify',
      step: 'name:Execute final archive and bootstrap with the matching target process',
    });
    // A mixed incident keeps its PR-time counterpart and adds the main-push rehearsal.
    expect(value.incidents['1550'].preMerge.map((c: { job: string }) => c.job)).toEqual([
      'native-notices',
    ]);
    expect(value.incidents['1550'].mainPush).toEqual([rehearsal]);
    expect(value.incidents['1542'].preMerge[0].coverage).toBe('policy');
    // No release stage is mapped to the rehearsal as pre-merge coverage any more.
    expect(JSON.stringify(value)).not.toMatch(
      /"preMerge":\[[^\]]*"workflow":"release-rehearsal\.yml"/
    );
    // The rehearsal no longer runs inside ci.yml, so main verification never waits on it (#2547).
    expect(JSON.stringify(value)).not.toContain('"job":"release-rehearsal"');
  });

  it('maps the dry publication gates and the always-run title check, and leaves no follow-up open', () => {
    const value = manifest();
    const rehearsal = value.incidents['1604'].mainPush[0];
    for (const gate of ['channel', 'immutability', 'monotonic', 'migration']) {
      expect(value.publicationGates[gate].mainPush, gate).toEqual([rehearsal]);
      expect(value.publicationGates[gate].preMerge[0].job, gate).toBe('unit-tooling');
    }
    expect(value.incidents['1542'].mainPush).toEqual([rehearsal]);
    for (const row of [...Object.values(value.publicationGates), value.incidents['1542']]) {
      expect(
        row.preMerge.map(({ job, tests }: { job: string; tests: string[] }) => [job, tests])
      ).toEqual([
        ['unit-tooling', ['typescript/test/tooling/publication-gates.test.ts']],
        ['unit-release', ['typescript/test/tooling/publication-gates-script.test.ts']],
      ]);
    }
    expect(value.incidents['1643'].preMerge).toEqual([
      {
        workflow: 'ci.yml',
        job: 'code-quality',
        selection: { kind: 'always', step: 'name:Check conventional PR titles' },
        coverage: 'runtime',
      },
    ]);
    expect(JSON.stringify(value)).not.toContain('followUp');
  });

  it('keeps Pages in Decide after upgrade and only publishes a successful unheld decision', () => {
    const { workflows } = manifest();
    const jobs = workflows['native-release-bundle.yml'];
    expect(jobs.gates.steps).not.toContain('id:page');
    expect(jobs.decide.steps.slice(-2)).toEqual(['id:page', 'id:finish']);
    expect(workflows['native-release.yml'].publish.steps.slice(-3)).toEqual([
      'name:Set up Go for the pinned index key list',
      'id:sign',
      'id:publish',
    ]);
    expect(read(bundle)).toContain(
      "cleared: ${{ steps.finish.outcome == 'success' && steps.finish.outputs.held == '' }}"
    );
  });

  it('pins #8057: the signing key reaches only top-level release jobs', () => {
    const value = manifest();
    expect(value.incidents['8057']).toEqual({
      release: { workflow: 'native-release.yml', job: 'publish', step: 'id:sign' },
      preMerge: [
        {
          workflow: 'ci.yml',
          job: 'unit-tooling',
          selection: { kind: 'ci-scope', output: 'native_scope', value: 'full' },
          coverage: 'policy',
          tests: ['typescript/test/tooling/release-workflow.test.ts'],
        },
      ],
      mainPush: [
        {
          workflow: 'release-rehearsal.yml',
          job: 'signing',
          selection: {
            kind: 'ci-scope',
            output: 'release_rehearsal',
            value: 'true',
            source: 'typescript/scripts/release-rehearsal.mjs',
          },
          coverage: 'runtime',
        },
      ],
    });
    delete value.incidents['8057'];
    expect(() => checkReleaseParity(value, { read })).toThrow('release incidents: unmapped 8057');
  });

  it('maps the held Pages decision to both pre-merge gate suites (#9749)', () => {
    const value = manifest();
    expect(value.incidents['9749']).toEqual({
      release: { workflow: 'native-release-bundle.yml', job: 'decide', step: 'id:page' },
      preMerge: value.publicationGates.page.preMerge,
    });
    delete value.incidents['9749'];
    expect(() => checkReleaseParity(value, { read })).toThrow('release incidents: unmapped 9749');
  });

  it('maps #8554 to the gates tool-cache fill and its injected-clock download cases', () => {
    const value = manifest();
    expect(value.incidents['8554'].release).toEqual({
      workflow: 'native-release-bundle.yml',
      job: 'gates',
      step: 'uses:./.github/actions/setup-tooling',
    });
    expect(value.incidents['8554'].releaseOnly).toContain('pinned-archive.test.ts');
    read('typescript/test/tooling/pinned-archive.test.ts');
    delete value.incidents['8554'];
    expect(() => checkReleaseParity(value, { read })).toThrow('release incidents: unmapped 8554');
  });

  it('compiles the release-only upgrade adapter before merge (#7998)', () => {
    const value = manifest();
    expect(value.incidents['7998']).toEqual({
      release: {
        workflow: 'native-release-upgrade-prove.yml',
        job: 'prove',
        step: 'name:Prove the real-archive CLI upgrade adapter',
      },
      preMerge: [
        {
          workflow: 'ci.yml',
          job: 'unit-tooling',
          selection: { kind: 'ci-scope', output: 'native_scope', value: 'full' },
          coverage: 'policy',
          tests: ['typescript/test/tooling/release-parity.test.ts'],
        },
      ],
    });
    const checks = read('.github/workflows/ci.yml')
      .split('\n  go-checks:\n')[1]!
      .split(/\n  [\w-]+:\n/)[0]!;
    expect(checks).toContain(
      "needs.changes.outputs.verify == 'true' && (needs.changes.outputs.native_scope == 'full' || startsWith(needs.changes.outputs.native_scope, 'queue'))"
    );
    // Only the optional cache restore can fail without failing Go checks.
    const required = checks.replace(
      '        uses: actions/cache/restore@v4\n        continue-on-error: true\n',
      ''
    );
    expect(required).not.toContain('continue-on-error:');
    expect(checks).toContain('working-directory: go');
    expect(checks).toContain('go build -tags nativecompat ./...');
    expect(checks).toContain(
      '      - name: Compile the release upgrade adapter\n' +
        '        run: go test -mod=readonly -tags nativecompat,releaseproof -c -o /dev/null ./internal/adapters/release\n'
    );
    delete value.incidents['7998'];
    expect(() => checkReleaseParity(value, { read })).toThrow('release incidents: unmapped 7998');
  });

  it('pins #7912 index read failures to both GitHub clients', () => {
    const value = manifest();
    expect(value.incidents['7912'].release).toEqual(value.incidents['3036'].release);
    expect(value.incidents['7912'].preMerge[0].tests).toEqual([
      'typescript/test/tooling/release-publish.test.ts',
      'typescript/test/tooling/release-index.test.ts',
    ]);
    delete value.incidents['7912'];
    expect(() => checkReleaseParity(value, { read })).toThrow('release incidents: unmapped 7912');
  });

  it('maps #5744 post-publication latest convergence to bounded pre-merge policy tests', () => {
    expect(manifest().incidents['5744']).toEqual({
      release: {
        workflow: 'native-release.yml',
        job: 'publish',
        step: 'id:publish',
      },
      preMerge: [
        {
          workflow: 'ci.yml',
          job: 'unit-tooling',
          selection: { kind: 'ci-scope', output: 'native_scope', value: 'full' },
          coverage: 'policy',
          tests: ['typescript/test/tooling/release-publish.test.ts'],
        },
      ],
    });
    const missing = manifest();
    delete missing.incidents['5744'];
    expect(() => checkReleaseParity(missing, { read })).toThrow('release incidents');
  });

  it('maps #5451 compiled schema source closure to pre-merge tooling', () => {
    expect(manifest().incidents['5451']).toEqual({
      release: {
        workflow: 'native-release-prepare.yml',
        job: 'assemble',
        step: 'name:Capture compiled CLI schema from the linux x64 archive',
      },
      preMerge: [
        {
          workflow: 'ci.yml',
          job: 'unit-tooling',
          selection: { kind: 'ci-scope', output: 'native_scope', value: 'full' },
          coverage: 'policy',
          tests: ['typescript/test/tooling/native-application-schema.test.ts'],
        },
      ],
    });
    const missing = manifest();
    delete missing.incidents['5451'];
    expect(() => checkReleaseParity(missing, { read })).toThrow('release incidents');
  });

  it('maps #4098 live cut budget and uncertain-dispatch policy to pre-merge tooling', () => {
    expect(manifest().incidents['4098']).toEqual({
      release: {
        workflow: 'release.yml',
        job: 'cut',
        step: 'name:Draft immutable source cuts and dispatch their native gates',
      },
      preMerge: [
        {
          workflow: 'ci.yml',
          job: 'unit-release',
          selection: { kind: 'ci-scope', output: 'native_scope', value: 'full' },
          coverage: 'policy',
          tests: ['typescript/test/tooling/release-cut-live.test.ts'],
        },
      ],
    });
    const missing = manifest();
    delete missing.incidents['4098'];
    expect(() => checkReleaseParity(missing, { read })).toThrow('release incidents');
  });

  it.each(['3293', '9770'])('maps cadence incident #%s to pre-merge tooling controls', (issue) => {
    expect(manifest().incidents[issue]).toEqual({
      release: { workflow: 'release.yml', job: 'cut', step: 'id:mode' },
      preMerge: [
        {
          workflow: 'ci.yml',
          job: 'unit-tooling',
          selection: { kind: 'ci-scope', output: 'native_scope', value: 'full' },
          coverage: 'policy',
          tests: ['typescript/test/tooling/release-mode.test.ts'],
        },
      ],
    });
    const missing = manifest();
    delete missing.incidents[issue];
    expect(() => checkReleaseParity(missing, { read })).toThrow('release incidents');
  });

  it('maps the dry publication listing timeout to the page retry and consistency tests', () => {
    const value = manifest();
    expect(value.incidents['3663'].release).toEqual({
      workflow: 'native-release-prepare.yml',
      job: 'gates-dry',
      step: 'name:Evaluate the gates for the candidate without a draft',
    });
    expect(value.incidents['3663'].preMerge[0].tests).toEqual([
      'typescript/test/tooling/release-draft-assets.test.ts',
    ]);
    delete value.incidents['3663'];
    expect(() => checkReleaseParity(value, { read })).toThrow('release incidents: unmapped 3663');
  });

  it('maps deferred dispatch jobs visibility to pre-merge tooling controls', () => {
    expect(manifest().incidents['7912-deferred']).toEqual({
      release: { workflow: 'release.yml', job: 'cut', step: 'name:Request deferred release cut' },
      preMerge: [
        {
          workflow: 'ci.yml',
          job: 'unit-tooling',
          selection: { kind: 'ci-scope', output: 'native_scope', value: 'full' },
          coverage: 'policy',
          tests: ['typescript/test/tooling/release-mode.test.ts'],
        },
      ],
    });
    const missing = manifest();
    delete missing.incidents['7912-deferred'];
    expect(() => checkReleaseParity(missing, { read })).toThrow('release incidents');
  });

  it('rejects an open follow-up, and an always-run counterpart that is selected by path or has no such step', () => {
    const open = manifest();
    open.workflows['release.yml'].cut.followUp = 1581;
    expect(() => checkReleaseParity(open, { read })).toThrow('cannot keep a follow-up');

    const missingStep = manifest();
    missingStep.incidents['1643'].preMerge[0].selection.step = 'name:No such step';
    expect(() => checkReleaseParity(missingStep, { read })).toThrow('needs a real step');

    const selected = changed('.github/workflows/ci.yml', (text) =>
      text.replace(
        /(  code-quality:\n[\s\S]*?    if:)[^\n]*/,
        (_condition, prefix) =>
          `${prefix} \${{ always() && needs.changes.outputs.native == 'true' }}`
      )
    );
    expect(() => checkReleaseParity(manifest(), { read: selected })).toThrow(
      'an always-run job must not depend on a path selection'
    );

    // Main-push reuse is not a path selection; a path output beside it still is.
    const condition = /  code-quality:\n[\s\S]*?    if: ([^\n]*)/.exec(
      read('.github/workflows/ci.yml')
    )![1]!;
    expect(condition).toContain("!contains(needs.changes.outputs.reused, '|code-quality|')");
    expect(() => checkReleaseParity(manifest(), { read })).not.toThrow();
    const reusedAndSelected = changed('.github/workflows/ci.yml', (text) =>
      text.replace(
        /(  code-quality:\n[\s\S]*?    if:)[^\n]*/,
        (_condition, prefix) =>
          `${prefix} \${{ !contains(needs.changes.outputs.reused, '|code-quality|') && needs.changes.outputs.native == 'true' }}`
      )
    );
    expect(() => checkReleaseParity(manifest(), { read: reusedAndSelected })).toThrow(
      'an always-run job must not depend on a path selection'
    );
  });

  it('keeps live-state races release-only with a concrete reason and no rehearsal claim', () => {
    const value = manifest();
    for (const issue of ['1593', '1661', '1745']) {
      expect(value.incidents[issue].preMerge, issue).toBeUndefined();
      expect(value.incidents[issue].mainPush, issue).toBeUndefined();
      expect(value.incidents[issue].releaseOnly.length, issue).toBeGreaterThan(40);
      expect(value.incidents[issue].followUp, issue).toBeUndefined();
    }
  });

  it('rejects a rehearsal counterpart whose selector, source or job is not real', () => {
    const rehearsalOf = (value: ReturnType<typeof manifest>) => value.incidents['1604'].mainPush[0];
    for (const mutate of [
      (value: ReturnType<typeof manifest>) => {
        rehearsalOf(value).selection.output = 'missing';
      },
      (value: ReturnType<typeof manifest>) => {
        // ci-scope does not emit this output; the declared source must.
        rehearsalOf(value).selection.source = 'typescript/scripts/ci-scope.mjs';
      },
      (value: ReturnType<typeof manifest>) => {
        rehearsalOf(value).selection.source = '../outside.mjs';
      },
      (value: ReturnType<typeof manifest>) => {
        rehearsalOf(value).selection.source = 'typescript/scripts/missing-selector.mjs';
      },
      (value: ReturnType<typeof manifest>) => {
        rehearsalOf(value).job = 'missing';
      },
      (value: ReturnType<typeof manifest>) => {
        delete value.incidents['1646'];
      },
      (value: ReturnType<typeof manifest>) => {
        value.incidents['1999'] = { releaseOnly: 'Unlisted incident' };
      },
      (value: ReturnType<typeof manifest>) => {
        value.incidents['1646'].release.step = 'name:Obsolete step';
      },
    ]) {
      const value = manifest();
      mutate(value);
      expect(() => checkReleaseParity(value, { read })).toThrow();
    }
  });

  it('does not accept a rehearsal job whose condition no longer uses its selector', () => {
    const source = read('.github/workflows/release-rehearsal.yml');
    const job = inventoryWorkflow(source, 'release-rehearsal.yml', 'prepare').prepare.body;
    const changedJob = job.replace(
      "    if: needs.changes.outputs.release_rehearsal == 'true'",
      "    if: github.event_name == 'push'"
    );
    expect(changedJob).not.toBe(job);
    const readChanged = changed('.github/workflows/release-rehearsal.yml', (text) =>
      text.replace(job, changedJob)
    );
    expect(() => checkReleaseParity(manifest(), { read: readChanged })).toThrow(
      'mainPush job does not use'
    );
  });

  it('refuses main-push coverage that a PR-only condition or a missing main trigger would hide', () => {
    const source = read('.github/workflows/release-rehearsal.yml');
    const job = inventoryWorkflow(source, 'release-rehearsal.yml', 'prepare').prepare.body;
    const prOnly = changed('.github/workflows/release-rehearsal.yml', (text) =>
      text.replace(
        job,
        job.replace(
          "    if: needs.changes.outputs.release_rehearsal == 'true'",
          "    if: needs.changes.outputs.verify == 'true' && needs.changes.outputs.release_rehearsal == 'true'"
        )
      )
    );
    expect(() => checkReleaseParity(manifest(), { read: prOnly })).toThrow(
      'mainPush job must not require a pull-request verification event'
    );
    const noMain = changed('.github/workflows/release-rehearsal.yml', (text) =>
      text.replace('  push:\n    branches: [main]\n', '')
    );
    expect(() => checkReleaseParity(manifest(), { read: noMain })).toThrow(
      'mainPush counterpart needs a main push trigger'
    );
    const always = manifest();
    always.incidents['1604'].mainPush[0].selection = {
      kind: 'always',
      step: 'name:Check conventional PR titles',
    };
    expect(() => checkReleaseParity(always, { read })).toThrow(
      'mainPush counterpart needs a main push trigger and a path selection'
    );
    const both = manifest();
    both.incidents['1604'].releaseOnly =
      'A concrete live-state reason that no rehearsal can reach.';
    expect(() => checkReleaseParity(both, { read })).toThrow(
      'choose preMerge/mainPush or releaseOnly'
    );
    const empty = manifest();
    empty.incidents['1604'].mainPush = [];
    expect(() => checkReleaseParity(empty, { read })).toThrow('empty mainPush coverage');
  });

  it('runs the parity guard even for docs-only PRs and merge groups', () => {
    const quality = inventoryWorkflow(read('.github/workflows/ci.yml'), 'ci.yml', 'code-quality')[
      'code-quality'
    ].body;
    expect(quality).toContain('test/tooling/release-parity.test.ts');
    expect(quality).not.toContain("needs.changes.outputs.native_scope == 'full'");
  });
});

describe('fail-closed workflow admission', () => {
  it('ignores job/step-looking shell text inside a run literal and admits duplicate checkout uses', () => {
    const source =
      'jobs:\n  prove:\n    steps:\n      - uses: actions/checkout@v4\n      - uses: actions/checkout@v4\n      - name: Proof\n        run: |\n          echo "jobs:"\n          new-job:\n            steps:\n              - name: Not a workflow gate\n';
    expect(inventoryWorkflow(source, 'fixture.yml').prove.steps).toEqual([
      'uses:actions/checkout@v4',
      'uses:actions/checkout@v4#2',
      'name:Proof',
    ]);
  });

  it.each([
    'jobs: {}\n',
    'jobs:\n  prove: {steps: []}\n',
    'jobs:\n  prove:\n    steps: *shared\n',
    'jobs:\n  prove:\n    steps:\n      - <<: *shared\n',
    'jobs:\n  prove:\n    steps:\n      - name: Missing executable\n',
    'jobs:\n  prove:\n    uses: org/repository/.github/workflows/release.yml@main\n',
    'jobs:\n  prove:\n    steps:\n      - name: Both\n        uses: action@v1\n        run: echo proof\n',
    'jobs:\n  prove:\n    steps:\n      - run: echo proof\n',
  ])('rejects unsupported or ambiguous structure: %s', (source) => {
    expect(() => inventoryWorkflow(source, 'fixture.yml')).toThrow();
  });
});
