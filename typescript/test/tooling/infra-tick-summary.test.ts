import { spawnSync } from "node:child_process";
import {
  existsSync,
  mkdirSync,
  mkdtempSync,
  readFileSync,
  rmSync,
  symlinkSync,
  utimesSync,
  writeFileSync,
} from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { writeExecutable } from "../support/executable-fixture.mjs";
import { afterAll, beforeAll, describe, expect, it } from "vite-plus/test";
import {
  boundCallLog,
  collectInfraTick,
  createTickClient,
  pruneTickEvidence,
  failingTests,
  renderInfraTick,
  QUEUE_QUERY,
  REVIEW_QUERY,
  type TickOptions,
} from "../../scripts/infra-tick-summary.mjs";

const SHA = "a".repeat(40);
const options: TickOptions = {
  repository: "pj-tmt/tmt",
  since: "2026-10-18T00:00:00Z",
  until: "2026-10-18T01:00:00Z",
  reviewMap: {
    rules: [{ prefix: ".github/", leads: ["tmt-lead"], source: "#606 shared paths, lines17-19" }],
  },
  local: {
    guides: {
      "AGENTS.md": "line\n",
      "ARCHITECTURE.md": "line\n",
      ".agents/skills/tmt-dev/references/development.md": "line\n",
    },
    budgets: {
      lines: {
        "AGENTS.md": 260,
        "ARCHITECTURE.md": 260,
        ".agents/skills/tmt-dev/references/development.md": 339,
      },
      bytes: {
        "AGENTS.md": 10000,
        "ARCHITECTURE.md": 20000,
        ".agents/skills/tmt-dev/references/development.md": 19187,
      },
    },
    freeBytes: 100 * 1024 ** 3,
    load1: 2,
  },
};
function freshWatcherState(directory: string, updatedAt: string) {
  writeFileSync(
    path.join(directory, "heartbeat.json"),
    JSON.stringify({ updatedAt, status: "ok", coverageGaps: [] }),
  );
  return directory;
}
const run = (id: number, overrides = {}) => ({
  id,
  head_sha: SHA,
  run_attempt: 1,
  created_at: "2026-10-18T00:30:00Z",
  name: "CI",
  event: "pull_request",
  status: "completed",
  conclusion: "success",
  pull_requests: [{ number: id }],
  html_url: `https://github.com/pj-tmt/tmt/actions/runs/${id}`,
  ...overrides,
});
const worker = (id: number, name = "Unit tests") => ({
  id,
  name,
  status: "completed",
  conclusion: "failure",
  completed_at: options.until,
  html_url: `https://github.com/pj-tmt/tmt/actions/runs/1/jobs/${id}`,
  steps: [{ name: "Run tests", conclusion: "failure" }],
});
function fixture({
  runs = [] as unknown[],
  queued = [] as unknown[],
  active = [] as unknown[],
  tracked = [] as ReturnType<typeof run>[],
  jobs = [] as unknown[],
  log = "no test token",
  releases = [] as unknown[],
  queue = { totalCount: 0, pageInfo: { hasNextPage: false }, nodes: [] as unknown[] },
  open = [] as unknown[],
  closed = [] as unknown[],
  files = [] as { filename: string }[],
  comments = [] as unknown[],
  changedHead = false,
} = {}) {
  const calls: string[] = [];
  return {
    calls,
    get(endpoint: string) {
      calls.push(endpoint);
      if (endpoint.includes("/actions/runs?")) {
        const query = new URL(`https://api.github.com/${endpoint}`).searchParams;
        const status = query.get("status");
        let rows =
          status === "queued" && queued.length
            ? queued
            : status === "in_progress" && active.length
              ? active
              : (runs as ReturnType<typeof run>[]).filter(
                  (row) => !status || row.status === status || row.conclusion === status,
                );
        const created = query.get("created");
        if (created) {
          const [from, to] = created.split("..").map(Date.parse);
          rows = (rows as ReturnType<typeof run>[]).filter(
            (row) => Date.parse(row.created_at) >= from && Date.parse(row.created_at) <= to,
          );
        }
        const size = Number(query.get("per_page")),
          page = Number(query.get("page"));
        return {
          total_count: rows.length,
          workflow_runs: rows.slice((page - 1) * size, page * size),
        };
      }
      if (/\/actions\/runs\/\d+$/.test(endpoint))
        return tracked.find((record) => record.id === Number(endpoint.split("/").at(-1)));
      if (endpoint.includes("/jobs?")) {
        const id = Number(/actions\/runs\/(\d+)\//.exec(endpoint)?.[1]);
        const record = [...(runs as ReturnType<typeof run>[]), ...tracked].find(
          (item) => item.id === id,
        );
        return {
          total_count: jobs.length,
          jobs: (jobs as ReturnType<typeof worker>[]).map((job) => ({
            ...job,
            id: job.id + id * 100,
            run_id: id,
            run_attempt: record?.run_attempt,
            head_sha: record?.head_sha,
            html_url: `https://github.com/pj-tmt/tmt/actions/runs/${id}/job/${job.id + id * 100}`,
          })),
        };
      }
      if (endpoint.includes("/logs")) return log;
      if (endpoint.includes("/pulls?state=open") || endpoint.includes("/issues?state=closed")) {
        const query = new URL(`https://api.github.com/${endpoint}`).searchParams;
        const page = Number(query.get("page"));
        const isOpen = endpoint.includes("/pulls?");
        const rows = (isOpen ? open : closed).map((row: any) => ({
          updated_at: options.until,
          head: { sha: SHA },
          node_id: `PR_${row.id}`,
          state: isOpen ? "open" : "closed",
          ...(isOpen
            ? {}
            : {
                pull_request: {
                  url: `https://api.github.com/repos/pj-tmt/tmt/pulls/${row.number}`,
                  merged_at: row.merged_at ?? null,
                },
              }),
          ...row,
        }));
        const since = query.get("since");
        return rows
          .filter((row: any) => !since || Date.parse(row.updated_at) > Date.parse(since))
          .slice((page - 1) * 100, page * 100);
      }
      if (endpoint.includes("/files?") || endpoint.includes("/comments?")) {
        const rows = endpoint.includes("/files?") ? files : comments;
        const page = Number(new URL(`https://api.github.com/${endpoint}`).searchParams.get("page"));
        return rows.slice((page - 1) * 100, page * 100);
      }
      if (/\/pulls\/\d+$/.test(endpoint)) {
        const number = Number(endpoint.split("/").at(-1));
        const pr: any = [...open, ...closed].find((row: any) => row.number === number);
        return {
          updated_at: options.until,
          state: closed.includes(pr) ? "closed" : "open",
          merged_at: null,
          ...pr,
          node_id: pr?.node_id ?? `PR_${pr?.id}`,
          number,
          head: { sha: changedHead ? "b".repeat(40) : (pr?.head?.sha ?? SHA) },
          changed_files: files.length,
        };
      }
      throw new Error(`Unexpected endpoint ${endpoint}`);
    },
    failureLog(job: number) {
      try {
        const text = this.get(`repos/pj-tmt/tmt/actions/jobs/${job}/logs`);
        if (typeof text !== "string") throw new Error("Invalid log");
        return { attempted: true, text };
      } catch (error) {
        if ((error as Error).message.includes("budget")) throw error;
        return { attempted: true, reason: "download unavailable or timed out" };
      }
    },
    releases: () => releases,
    queue: () => queue,
    reviews: (ids: string[]) => {
      calls.push("graphql:InfraTickReviews");
      return ids.map((id) => {
        const pr: any = [...open, ...closed].find(
          (row: any) => (row.node_id ?? `PR_${row.id}`) === id,
        );
        return {
          __typename: "PullRequest",
          id,
          number: pr.number,
          repository: { nameWithOwner: options.repository },
          headRefOid: changedHead ? "b".repeat(40) : (pr.head?.sha ?? SHA),
          changedFiles: files.length,
          files: {
            totalCount: files.length,
            pageInfo: { hasNextPage: files.length > 100 },
            nodes: files.slice(0, 100).map((file) => ({ path: file.filename })),
          },
          comments: {
            totalCount: comments.length,
            pageInfo: { hasPreviousPage: comments.length > 100, hasNextPage: false },
            nodes: comments.slice(-100).map((comment: any) => ({
              id: `IC_${comment.id}`,
              body: comment.body,
              url:
                comment.html_url ??
                `https://github.com/pj-tmt/tmt/pull/${pr.number}#issuecomment-${comment.id}`,
            })),
          },
        };
      });
    },
    evidence: () => ({ requests: calls.length }),
  };
}

describe("prepared Infra tick evidence", () => {
  it("prints an explicit empty anomaly list, coverage, host and complete evidence", () => {
    const report = collectInfraTick(fixture({ runs: [run(1)] }), options);
    expect(report.complete).toBe(true);
    expect(report.anomalies).toEqual([]);
    expect(report.health.createdSinceTick).toBe(1);
    expect(renderInfraTick(report)).toContain("No anomalies observed within the stated coverage.");
    expect(renderInfraTick(report)).toContain(
      "starts and finishes between ticks is outside coverage",
    );
    expect(report.host).toEqual({ freeBytes: options.local.freeBytes, load1: options.local.load1 });
  });
  it("discovers older active reruns without a created filter and joins overlapping discovery explicitly", () => {
    const old = run(2, {
      created_at: "2026-09-01T00:00:00Z",
      status: "in_progress",
      conclusion: null,
      run_attempt: 2,
    });
    const current = run(1, { status: "queued", conclusion: null });
    const api = fixture({ runs: [current], queued: [current], active: [old] });
    const report = collectInfraTick(api, options);
    expect(report.health.createdSinceTick).toBe(1);
    expect(report.olderActive).toEqual([{ run: 2, attempt: 2, status: "in_progress" }]);
    expect(
      api.calls
        .filter((call) => /status=(queued|in_progress)(?:&|$)/.test(call))
        .every((call) => !call.includes("created=")),
    ).toBe(true);
  });
  it("refuses duplicate pages and source/attempt changes between discovery sets", () => {
    expect(() =>
      collectInfraTick(
        fixture({ runs: [run(1, { conclusion: "failure" }), run(1, { conclusion: "failure" })] }),
        options,
      ),
    ).toThrow("Duplicate");
    expect(() =>
      collectInfraTick(
        fixture({
          runs: [run(1, { conclusion: "failure" })],
          queued: [run(1, { status: "queued", conclusion: null, run_attempt: 2 })],
        }),
        options,
      ),
    ).toThrow("Changing run");
  });
  it("attributes observed workers, excludes propagated gates and groups same tests across PR/MG contexts", () => {
    const api = fixture({
      runs: [
        run(1, { conclusion: "failure" }),
        run(2, { event: "merge_group", conclusion: "failure" }),
      ],
      jobs: [worker(11), worker(12, "Native Rust contracts")],
      log: "FAIL [ 1.234s] tmt-core cron_clock\ntest different ... FAILED\n",
    });
    const report = collectInfraTick(api, options);
    expect(report.failures).toHaveLength(2);
    expect(report.failures.every((failure) => failure.worker === "Unit tests")).toBe(true);
    expect(report.repeated.map((item) => item.test)).toEqual(["different", "tmt-core::cron_clock"]);
    expect(report.repeated.every((item) => item.occurrences.length === 2)).toBe(true);
    expect(report.failures[0].logHash).toMatch(/^[a-f0-9]{64}$/);
  });
  it("does not call failures on repeated runs of the same PR a cross-PR recurrence", () => {
    const report = collectInfraTick(
      fixture({
        runs: [
          run(1, { conclusion: "failure" }),
          run(2, { conclusion: "failure", pull_requests: [{ number: 1 }] }),
        ],
        jobs: [worker(11)],
        log: "test cron_clock ... FAILED\n",
      }),
      options,
    );
    expect(report.repeated).toEqual([]);
  });
  it("detects newly failed attempts created before the previous tick and follows tracked older completions", () => {
    const previous = {
      schema: 1,
      until: options.since,
      failedDraftIds: [],
      failedRunAttempts: [],
      activeRunIds: [2],
    };
    const old = run(2, {
      created_at: "2026-09-01T00:00:00Z",
      conclusion: "failure",
      run_attempt: 2,
    });
    const inCohort = run(1, { created_at: "2026-10-17T23:30:00Z", conclusion: "failure" });
    const report = collectInfraTick(
      fixture({ runs: [inCohort], tracked: [old], jobs: [worker(11)] }),
      { ...options, previous },
    );
    expect(report.health.createdSinceTick).toBe(0);
    expect(
      report.anomalies.filter((item) => item.kind === "newly observed failed run"),
    ).toHaveLength(2);
    expect(report.failedRunAttempts).toEqual(["1:1", "2:2"]);
    expect(report.trackedCompletions).toEqual([
      { run: 2, attempt: 2, status: "completed", conclusion: "failure" },
    ]);
    expect(report.activeRunIds).toEqual([]);
    const repeated = collectInfraTick(fixture({ runs: [inCohort], jobs: [worker(11)] }), {
      ...options,
      previous: { ...previous, failedRunAttempts: ["1:1"], activeRunIds: [] },
    });
    expect(repeated.anomalies.some((item) => item.kind === "newly observed failed run")).toBe(
      false,
    );
  });
  it("reads tracked runs from one created listing and only an unlisted one by itself", () => {
    const before = { created_at: "2026-10-17T23:00:00Z" };
    const old = run(4, { created_at: "2026-09-01T00:00:00Z" });
    const api = fixture({ runs: [run(2, before), run(3, before)], tracked: [old] });
    const report = collectInfraTick(api, {
      ...options,
      previous: {
        schema: 1,
        until: options.since,
        failedDraftIds: [],
        failedRunAttempts: [],
        activeRunIds: [2, 3, 4],
      },
    });
    expect(report.trackedCompletions.map((row: any) => row.run)).toEqual([2, 3, 4]);
    expect(api.calls.filter((url) => /\/actions\/runs\/\d+$/.test(url))).toEqual([
      "repos/pj-tmt/tmt/actions/runs/4",
    ]);
  });
  it("reports a job stranded in a settled terminal run and refuses a fresh or foreign one", () => {
    const queuedJob = {
      ...worker(12, "Native package matrix"),
      status: "queued",
      conclusion: null,
    };
    const stranded = { ...queuedJob, completed_at: null };
    const failed = (updated_at: string) => run(1, { conclusion: "failure", updated_at });
    const report = collectInfraTick(
      fixture({ runs: [failed("2026-10-18T00:45:00Z")], jobs: [worker(11), stranded] }),
      options,
    );
    expect(report.complete).toBe(true);
    expect(
      report.anomalies.filter((item) => item.kind === "job never finished in a terminal run"),
    ).toEqual([
      expect.objectContaining({
        run: 1,
        attempt: 1,
        jobs: [{ job: 112, name: "Native package matrix", status: "queued" }],
      }),
    ]);
    expect(report.failures.map((failure) => failure.worker)).toEqual(["Unit tests"]);
    expect(report.failedRunAttempts).toEqual(["1:1"]);
    expect(renderInfraTick(report)).toContain("job never finished in a terminal run");

    expect(() =>
      collectInfraTick(
        fixture({ runs: [failed("2026-10-18T00:45:01Z")], jobs: [worker(11), stranded] }),
        options,
      ),
    ).toThrow("Incomplete terminal job evidence.");

    const api = fixture({ runs: [failed("2026-10-18T00:45:00Z")], jobs: [worker(11)] });
    const original = api.get;
    api.get = (endpoint) => {
      const data = original(endpoint);
      return endpoint.includes("/jobs?")
        ? { ...data, jobs: data.jobs.map((job: object) => ({ ...job, run_attempt: 2 })) }
        : data;
    };
    expect(() => collectInfraTick(api, options)).toThrow("Foreign terminal job evidence.");
  });
  it("keeps missing logs explicitly unavailable instead of claiming no anomalies", () => {
    const api = fixture({ runs: [run(1, { conclusion: "failure" })], jobs: [worker(11)] });
    const original = api.get;
    api.get = (endpoint) => {
      if (endpoint.includes("/logs")) throw Error("Unavailable");
      return original(endpoint);
    };
    const report = collectInfraTick(api, options);
    expect(report.complete).toBe(true);
    expect(report.anomalies.some((item) => item.kind === "test log unavailable")).toBe(true);
  });
  it("reports exact queue state/position/age and refuses partial queue coverage", () => {
    const node = {
      position: 2,
      state: "AWAITING_CHECKS",
      enqueuedAt: "2026-10-18T00:00:00Z",
      pullRequest: { number: 1, headRefOid: SHA, url: "https://github.com/pj-tmt/tmt/pull/1" },
    };
    const report = collectInfraTick(
      fixture({ queue: { totalCount: 1, pageInfo: { hasNextPage: false }, nodes: [node] } }),
      options,
    );
    expect(report.queue[0]).toMatchObject({
      position: 2,
      state: "AWAITING_CHECKS",
      ageMinutes: 60,
    });
    expect(report.anomalies[0].kind).toBe("merge queue entry older than 30 minutes");
    const unavailable = collectInfraTick(
      fixture({ queue: { totalCount: 2, pageInfo: { hasNextPage: true }, nodes: [node] } }),
      options,
    );
    expect(unavailable.complete).toBe(false);
    expect(unavailable.queue).toEqual([]);
    expect(unavailable.anomalies.some((item) => item.kind === "queue coverage unavailable")).toBe(
      true,
    );
  });
  it("accepts an entry enqueued five seconds after the report boundary at age zero", () => {
    const report = collectInfraTick(
      fixture({
        queue: {
          totalCount: 1,
          pageInfo: { hasNextPage: false },
          nodes: [
            {
              position: 1,
              state: "AWAITING_CHECKS",
              enqueuedAt: "2026-10-18T01:00:05Z",
              pullRequest: {
                number: 1,
                headRefOid: SHA,
                url: "https://github.com/pj-tmt/tmt/pull/1",
              },
            },
          ],
        },
      }),
      options,
    );
    expect(report.complete).toBe(true);
    expect(report.queue).toMatchObject([{ pr: 1, ageMinutes: 0 }]);
    expect(report.anomalies).toEqual([]);
    expect(renderInfraTick(report).startsWith("INCOMPLETE:")).toBe(false);
  });
  it("keeps malformed queue evidence incomplete with its reason and a first-line banner", () => {
    const report = collectInfraTick(
      fixture({
        queue: {
          totalCount: 1,
          pageInfo: { hasNextPage: false },
          nodes: [
            {
              position: 0,
              state: "AWAITING_CHECKS",
              enqueuedAt: options.until,
              pullRequest: { number: 1, headRefOid: SHA },
            },
          ],
        },
        runs: Array.from({ length: 24 }, (_, i) => run(i + 1, { conclusion: "failure" })),
        jobs: [worker(11)],
      }),
      options,
    );
    expect(report.complete).toBe(false);
    expect(report.queue).toEqual([]);
    expect(report.anomalies).toContainEqual({
      kind: "queue coverage unavailable",
      message: "Invalid queue position.",
    });
    report.anomalies.push({
      kind: "public-install release evidence unavailable",
      message: "fixture unavailable",
    });
    const lines = renderInfraTick(report).split("\n");
    expect(lines[0]).toBe(
      "INCOMPLETE: queue coverage unavailable; public-install release evidence unavailable; cursor not advanced",
    );
    const printed = lines.filter((line) => line.startsWith("- "));
    expect(printed[0]).toContain("queue coverage unavailable");
    expect(printed[0]).toContain("Invalid queue position.");
    expect(printed[1]).toContain("public-install release evidence unavailable");
    expect(
      report.anomalies.filter((item) => item.kind === "failed run at initial baseline"),
    ).toHaveLength(24);
  });
  it("reports only newly observed failed drafts after the initial baseline and flags release failures", () => {
    const releases = [
      {
        id: 1,
        tag_name: "ops/v1.0.0-alpha.1",
        draft: true,
        assets: [{ name: "verification-failed.json" }],
      },
    ];
    const api = fixture({
      releases,
      runs: [
        run(1, {
          conclusion: "failure",
          path: ".github/workflows/native-release-smoke.yml",
          name: "Native release smoke",
        }),
      ],
      jobs: [worker(11)],
    });
    const report = collectInfraTick(api, {
      ...options,
      previous: {
        schema: 1,
        until: options.since,
        failedDraftIds: [1],
        failedRunAttempts: [],
        activeRunIds: [],
      },
    });
    expect(report.failedDrafts).toHaveLength(1);
    expect(report.anomalies.some((item) => item.kind.includes("failed draft"))).toBe(false);
    expect(
      report.anomalies.some((item) => item.kind === "failed release or post-publication check"),
    ).toBe(true);
  });
  it("preserves exact comment/head/stated lead without deciding acceptance", () => {
    const body = `NO-GO at ${SHA}\nAgent: tmt-lead codex-sol-high`;
    const report = collectInfraTick(
      fixture({
        open: [{ id: 1, number: 1 }],
        files: [{ filename: ".github/workflows/ci.yml" }],
        comments: [
          { id: 1, body, html_url: "https://github.com/pj-tmt/tmt/pull/1#issuecomment-1" },
        ],
      }),
      options,
    );
    expect(report.reviewEvidence[0].statements).toEqual([
      {
        lead: "tmt-lead",
        head: SHA,
        comment: body,
        url: "https://github.com/pj-tmt/tmt/pull/1#issuecomment-1",
      },
    ]);
    expect(report.reviewEvidence[0].disposition).toContain("not interpreted as approval");
    expect(report.reviewEvidence[0]).not.toHaveProperty("accepted");
  });
  it("identifies failed post-publication checks by exact job tag and published REST evidence", () => {
    const tag = "ops/v5.0.0-alpha.122";
    const runs = [run(1, { conclusion: "failure", path: ".github/workflows/native-release.yml" })];
    const jobs = [
      worker(
        11,
        `Public smoke / Install ${tag} from the public release (x86_64-unknown-linux-musl)`,
      ),
      worker(12, `Public smoke / Install ${tag} from the public release (aarch64-apple-darwin)`),
    ];
    const release = { id: 71, tag_name: tag, draft: false, assets: [] };
    const report = collectInfraTick(fixture({ runs, jobs, releases: [release] }), options);
    expect(report.postPublicationFailures).toHaveLength(2);
    expect(renderInfraTick(report)).toContain("1 published releases with failed public checks");
    expect(report.postPublicationFailures[0]).toMatchObject({
      tag,
      releaseId: 71,
      run: 1,
      attempt: 1,
    });
    expect(
      report.anomalies.some(
        (item) => item.kind === "published release post-publication check failed",
      ),
    ).toBe(true);
    for (const releases of [[], [{ ...release, draft: true }], [release, { ...release, id: 72 }]]) {
      const refused = collectInfraTick(fixture({ runs, jobs, releases }), options);
      expect(refused.postPublicationFailures).toEqual([]);
      expect(refused.complete).toBe(false);
      expect(
        refused.anomalies.some(
          (item) => item.kind === "public-install release evidence unavailable",
        ),
      ).toBe(true);
    }
    const renamed = collectInfraTick(
      fixture({
        runs,
        jobs: [
          {
            ...jobs[0],
            name: "Public smoke / Renamed install worker",
            steps: [{ name: "Install from the public release", conclusion: "failure" }],
          },
        ],
        releases: [release],
      }),
      options,
    );
    expect(renamed.postPublicationFailures).toEqual([]);
    expect(renamed.complete).toBe(false);
    expect(
      renamed.anomalies.some((item) => item.kind === "public-install release evidence unavailable"),
    ).toBe(true);
  });
  it("flags unmapped shared paths, stale-head statements and changing PR heads", () => {
    const api = () =>
      fixture({
        open: [{ id: 1, number: 1 }],
        files: [{ filename: "contracts/api.md" }, { filename: ".github/workflows/ci.yml" }],
        comments: [{ id: 1, body: `accepted ${"b".repeat(40)}\nAgent: tmt-lead codex-sol-high` }],
      });
    const report = collectInfraTick(api(), options);
    expect(report.anomalies.some((item) => item.kind === "unmapped shared path")).toBe(true);
    expect(report.anomalies.some((item) => item.kind.startsWith("missing head-named"))).toBe(true);
    expect(() =>
      collectInfraTick(
        fixture({
          open: [{ id: 1, number: 1 }],
          files: [{ filename: ".github/workflows/ci.yml" }],
          changedHead: true,
        }),
        options,
      ),
    ).toThrow("PR head changed");
  });
  it.each([
    { filename: "AGENTS.md", shared: true },
    { filename: ".agents/skills/tmt-dev/references/development.md", shared: true },
    { filename: "DEVELOPMENT.md", shared: false },
    { filename: "CONVENTIONS.md", shared: false },
  ])("classifies the current shared guide path $filename", ({ filename, shared }) => {
    const report = collectInfraTick(
      fixture({ open: [{ id: 1, number: 1 }], files: [{ filename }] }),
      options,
    );
    expect(report.anomalies.some((item) => item.kind === "unmapped shared path")).toBe(shared);
  });
  it("uses the existing guide budget owner, warns at ten lines and refuses missing evidence", () => {
    const local = {
      ...options.local,
      guides: { ...options.local.guides, "ARCHITECTURE.md": "line\n".repeat(250) },
    };
    expect(
      collectInfraTick(fixture(), { ...options, local }).anomalies.some(
        (item) => item.kind === "guide near or over budget",
      ),
    ).toBe(true);
    expect(() =>
      collectInfraTick(fixture(), { ...options, since: "2026-10-15T00:00:00Z" }),
    ).toThrow("24-hour");
    expect(() => collectInfraTick(fixture(), { ...options, reviewMap: { rules: [] } })).toThrow(
      "path-to-lead",
    );
  });
  it("counts a 1,375-run cohort without enumerating it, and refuses capped status slices before page two", () => {
    const api = fixture();
    const original = api.get;
    api.get = (endpoint) =>
      endpoint.includes("/actions/runs?created=")
        ? { total_count: 1375, workflow_runs: [run(1)] }
        : original(endpoint);
    const report = collectInfraTick(api, options);
    expect(report.health).toEqual({ created24h: 1375, createdSinceTick: 1375 });
    for (const total of [1000, 1375]) {
      const capped = fixture();
      const calls: string[] = [];
      const read = capped.get;
      capped.get = (endpoint) => {
        calls.push(endpoint);
        if (endpoint.includes("status=failure"))
          return { total_count: total, workflow_runs: [run(1, { conclusion: "failure" })] };
        return read(endpoint);
      };
      expect(() => collectInfraTick(capped, options)).toThrow("1,000-result limit");
      expect(calls.filter((call) => call.includes("status=failure"))).toHaveLength(1);
      expect(calls.some((call) => call.includes("page=11"))).toBe(false);
    }
  });
  it.each(["failure", "waiting"])("keeps created-window %s count disagreement strict", (status) => {
    const api = fixture();
    const original = api.get;
    let reads = 0;
    api.get = (endpoint) => {
      if (endpoint.includes(`status=${status}&created=`)) {
        reads++;
        return { total_count: 6, workflow_runs: Array.from({ length: 5 }, (_, i) => run(i + 1)) };
      }
      return original(endpoint);
    };
    expect(() => collectInfraTick(api, options)).toThrow("Truncated REST evidence");
    expect(reads).toBe(1);
  });
  it("skips prior failed-attempt detail reads and retains their cross-PR test evidence", () => {
    const api = fixture({
      runs: [run(1, { conclusion: "failure" }), run(2, { conclusion: "failure" })],
      jobs: [worker(11)],
      log: "test same ... FAILED\n",
    });
    const report = collectInfraTick(api, {
      ...options,
      previous: {
        schema: 1,
        until: options.since,
        failedDraftIds: [],
        activeRunIds: [],
        failedRunAttempts: ["1:1"],
        failureEvidence: [
          {
            run: 1,
            attempt: 1,
            created: "2026-10-18T00:30:00Z",
            context: "pr:1",
            worker: "Unit tests",
            tests: ["same"],
            logHash: "a".repeat(64),
            unavailable: null,
            job: 111,
            url: "https://github.com/pj-tmt/tmt/actions/runs/1/job/111",
          },
        ],
      },
    });
    expect(api.calls.some((call) => call.includes("/runs/1/attempts/"))).toBe(false);
    expect(api.calls.some((call) => call.includes("/jobs/111/"))).toBe(false);
    expect(report.repeated).toHaveLength(1);
    expect(report.repeated[0].occurrences).toHaveLength(2);
  });
  it("exhausts open history and hydrates only the closed candidates merged in the interval", () => {
    const old = new Date(Date.parse(options.since) - 1000).toISOString();
    const api = fixture({
      open: [
        { id: 1, number: 1, updated_at: new Date(Date.parse(options.until) + 1000).toISOString() },
        ...Array.from({ length: 99 }, (_, i) => ({ id: i + 2, number: i + 2, updated_at: old })),
      ],
      closed: [
        { id: 101, number: 101, updated_at: options.until, merged_at: options.since },
        { id: 102, number: 102, updated_at: options.until, merged_at: old },
      ],
      files: [{ filename: ".github/workflows/ci.yml" }],
    });
    const report = collectInfraTick(api, options);
    expect(report.reviewEvidence.map((row) => row.pr)).toEqual([1, 101]);
    expect(api.calls.filter((call) => /\/pulls\/(?:101|102)$/.test(call))).toEqual([
      "repos/pj-tmt/tmt/pulls/101",
    ]);
    expect(api.calls.some((call) => call.includes("state=open") && call.endsWith("page=2"))).toBe(
      true,
    );
  });
  it("extracts exact known log forms without inventing a failing test from arbitrary text", () => {
    expect(failingTests("some error about cron_clock\nPASS [ 1s] suite test\n")).toEqual([]);
    expect(failingTests("test a::b ... FAILED\ntest a::b ... FAILED\n")).toEqual(["a::b"]);
  });
});

describe("bounded observational release view", () => {
  const releases = Array.from({ length: 700 }, (_, index) => ({
    id: index + 1,
    tag_name: `v5.0.0-alpha.${index + 1}`,
    draft: index === 0,
    assets: index === 0 ? [{ name: "verification-failed.json" }] : [],
  }));
  function client(
    pageRows: (page: number) => unknown[],
    lastPage = 7,
    linkPath = `/repos/${options.repository}/releases`,
  ) {
    const cache = mkdtempSync(path.join(os.tmpdir(), "infra-tick-releases-"));
    const pages: number[] = [];
    const api = createTickClient({
      repository: options.repository,
      cache,
      execute: (_program, args) => {
        const endpoint = args[1];
        if (endpoint === `repos/${options.repository}`)
          return '{"id":42,"permissions":{"push":true}}';
        const url = new URL(`https://api.github.com/${endpoint}`);
        const page = Number(url.searchParams.get("page"));
        expect(url.pathname).toBe(`/repos/${options.repository}/releases`);
        expect(url.searchParams.get("per_page")).toBe("100");
        pages.push(page);
        return `HTTP/2 200 OK\r\nLink: <https://api.github.com${linkPath}?per_page=100&page=${lastPage}>; rel="last"\r\n\r\n${JSON.stringify(pageRows(page))}`;
      },
    });
    return { api, pages, dispose: () => rmSync(cache, { recursive: true, force: true }) };
  }
  it.each(["shifted", "empty"])("does not read a %s older page or claim full history", (mode) => {
    const f = client((page) =>
      page === 7
        ? mode === "empty"
          ? []
          : releases.slice(0, 100)
        : releases.slice((page - 1) * 100, page * 100),
    );
    try {
      const observed = f.api.releases();
      expect(observed).toEqual(releases.slice(0, 200));
      expect(f.pages).toEqual([1, 2]);
      const report = collectInfraTick({ ...fixture(), releases: () => observed }, options);
      expect(report.complete).toBe(true);
      expect(report.failedDrafts).toEqual([{ id: 1, tag: "v5.0.0-alpha.1" }]);
      expect(renderInfraTick(report)).toContain("older releases not read");
    } finally {
      f.dispose();
    }
  });
  it.each([
    { repositoryId: 42, accepted: true },
    { repositoryId: 99, accepted: false },
  ])(
    "admits only the observed numeric repository ID ($repositoryId)",
    ({ repositoryId, accepted }) => {
      const f = client(
        (page) => releases.slice((page - 1) * 100, page * 100),
        7,
        `/repositories/${repositoryId}/releases`,
      );
      try {
        if (accepted) {
          expect(f.api.releases()).toHaveLength(200);
          expect(f.pages).toEqual([1, 2]);
        } else {
          expect(() => f.api.releases()).toThrow("Foreign recent release page 1 link");
          expect(f.pages).toEqual([1]);
        }
      } finally {
        f.dispose();
      }
    },
  );
  it.each([1, 2])("names an empty advertised recent page %i", (empty) => {
    const f = client((page) => (page === empty ? [] : releases.slice(0, 100)));
    try {
      expect(() => f.api.releases()).toThrow(`Empty recent release page ${empty}`);
      expect(f.pages).not.toContain(7);
    } finally {
      f.dispose();
    }
  });
  it.each([
    {
      name: "duplicate identity",
      rows: [releases[0], releases[0]],
      error: "Repeated recent release identity",
    },
    {
      name: "missing assets",
      rows: [{ ...releases[0], assets: null }],
      error: "Invalid recent release page 1 metadata",
    },
    {
      name: "oversized page",
      rows: releases.slice(0, 101),
      error: "Invalid recent release page 1",
    },
  ])("refuses $name within the observed view", ({ rows, error }) => {
    const f = client(() => rows, 1);
    try {
      expect(() => f.api.releases()).toThrow(error);
    } finally {
      f.dispose();
    }
  });
  it("accepts an authenticated empty repository without advertised older pages", () => {
    const f = client(() => [], 1);
    try {
      expect(f.api.releases()).toEqual([]);
      expect(f.pages).toEqual([1]);
    } finally {
      f.dispose();
    }
  });
  it("continues other sections but withholds completeness after a recent-page refusal", () => {
    const api = fixture({ runs: [run(1)] });
    const report = collectInfraTick(
      {
        ...api,
        releases: () => {
          throw new Error("Empty recent release page 2");
        },
      },
      options,
    );
    expect(report.health.createdSinceTick).toBe(1);
    expect(report.reviewEvidence).toEqual([]);
    expect(api.calls.some((call) => call.includes("/pulls?state=open"))).toBe(true);
    expect(report.complete).toBe(false);
    expect(report.anomalies).toContainEqual({
      kind: "release coverage unavailable",
      message: "Empty recent release page 2",
    });
    expect(renderInfraTick(report)).toContain("INCOMPLETE: release coverage unavailable");
  });
});

// Frozen incident costs from #3962, scaled by identities rather than real sleeps.
// Seven historical pages expose the bounded two-page release view plus one open review.
function timedFailureFixture(workers: number, attempts = 10, logCosts = [15_000, 25_000, 9_800]) {
  const jobsPerAttempt = workers / attempts;
  expect(Number.isInteger(jobsPerAttempt)).toBe(true);
  const evidence = fixture({
    runs: Array.from({ length: attempts }, (_, i) =>
      run(i + 1, {
        conclusion: "failure",
        // Keep the >60-attempt budget boundary inside the one-hour fixture window.
        created_at: new Date(Date.parse(options.since) + (i + 1) * 30_000).toISOString(),
      }),
    ),
    jobs: [
      worker(10, "Docker E2E"),
      ...Array.from({ length: jobsPerAttempt }, (_, i) => worker(11 + i, `Partition ${i + 1}`)),
    ],
    open: [{ id: 2000, number: 2000 }],
    files: [{ filename: ".github/ci.yml" }],
    queue: {
      totalCount: 1,
      pageInfo: { hasNextPage: false },
      nodes: [
        {
          position: 1,
          state: "AWAITING_CHECKS",
          enqueuedAt: options.since,
          pullRequest: {
            number: 2000,
            headRefOid: SHA,
            url: "https://github.com/pj-tmt/tmt/pull/2000",
          },
        },
      ],
    },
  });
  const releases = Array.from({ length: 700 }, (_, i) => ({
    id: i + 1,
    tag_name: `history-${i}`,
    draft: false,
    body: "",
    target_commitish: SHA,
    assets: [],
  }));
  const cache = mkdtempSync(path.join(os.tmpdir(), "infra-tick-log-volume-"));
  let now = 0,
    logs = 0;
  const calls: { endpoint: string; timeoutMs: number }[] = [];
  const api = createTickClient({
    repository: options.repository,
    cache,
    clock: () => now,
    execute: (_program, args, command) => {
      const endpoint =
        args[1] === "graphql"
          ? args[5] === `query=${QUEUE_QUERY}`
            ? "graphql:queue"
            : "graphql:reviews"
          : args.find((arg) => arg.startsWith("repos/"))!;
      calls.push({ endpoint, timeoutMs: command.timeoutMs });
      const log = endpoint.endsWith("/logs");
      const cost = log
        ? logCosts[Math.min(logs++, logCosts.length - 1)]
        : endpoint.includes("/attempts/")
          ? 1_800
          : 500;
      now += Math.min(cost, command.timeoutMs);
      if (cost > command.timeoutMs) throw new Error("Command timed out.");
      if (log) return "test sampled_failure ... FAILED\n";
      if (endpoint === "graphql:queue")
        return JSON.stringify({
          data: { repository: { mergeQueue: { entries: evidence.queue() } } },
        });
      if (endpoint === "graphql:reviews")
        return JSON.stringify({
          data: { rateLimit: { cost: 1 }, nodes: evidence.reviews(["PR_2000"]) },
        });
      if (endpoint === "repos/pj-tmt/tmt") return '{"permissions":{"push":true}}';
      if (endpoint.includes("/releases?")) {
        const page = Number(new URL(`https://api.github.com/${endpoint}`).searchParams.get("page"));
        return `HTTP/2 200 OK\r\nLink: <https://api.github.com/repos/pj-tmt/tmt/releases?per_page=100&page=7>; rel="last"\r\n\r\n${JSON.stringify(releases.slice((page - 1) * 100, page * 100))}`;
      }
      return JSON.stringify(evidence.get(endpoint));
    },
  });
  return {
    api,
    calls,
    now: () => now,
    dispose: () => rmSync(cache, { recursive: true, force: true }),
  };
}

describe("bounded failed-worker diagnostics", () => {
  it("ranks busy-window actions before grouped PR statements without changing JSON evidence", () => {
    const api = fixture({
      open: Array.from({ length: 29 }, (_, i) => ({ id: 2000 + i, number: 2000 + i })),
      files: [{ filename: ".github/ci.yml" }],
      runs: [run(1, { conclusion: "failure" }), run(2, { conclusion: "failure" })],
      jobs: [worker(11)],
      log: "test busy_window_failure ... FAILED\n",
      releases: [
        {
          id: 1,
          tag_name: "v5.0.0-alpha.1",
          draft: true,
          assets: [{ name: "verification-failed.json" }],
        },
      ],
      queue: {
        totalCount: 1,
        pageInfo: { hasNextPage: false },
        nodes: [
          {
            position: 1,
            state: "AWAITING_CHECKS",
            enqueuedAt: options.since,
            pullRequest: {
              number: 2000,
              headRefOid: SHA,
              url: "https://github.com/pj-tmt/tmt/pull/2000",
            },
          },
        ],
      },
    });
    const report = collectInfraTick(api, {
      ...options,
      local: {
        ...options.local,
        guides: {
          "AGENTS.md": "line\n",
          "ARCHITECTURE.md": "line\n".repeat(250),
          ".agents/skills/tmt-dev/references/development.md": "line\n".repeat(337),
        },
      },
    });
    const json = JSON.stringify(report);
    const printed = renderInfraTick(report)
      .split("\n")
      .filter((line) => line.startsWith("- "));
    expect(printed).toHaveLength(8);
    expect(printed[0]).toContain("failed draft at initial baseline");
    expect(printed.slice(1, 4).join("\n")).toContain("failed run at initial baseline");
    expect(printed[3]).toContain("test failed across distinct PR/merge-group contexts");
    expect(printed[4]).toContain("guide near or over budget");
    expect(printed[4]).toContain("ARCHITECTURE.md");
    expect(printed[5]).toContain(".agents/skills/tmt-dev/references/development.md");
    expect(printed[6]).toContain("merge queue entry older than 30 minutes");
    expect(printed[7]).toContain('"count":29');
    for (const pr of [2000, 2001, 2002]) expect(printed[7]).toContain(`"pr":${pr}`);
    expect(printed[7]).not.toContain('"pr":2003');
    expect(printed[7]).toContain('"remainingPrs":26');
    expect(JSON.stringify(report)).toBe(json);
    const retained = JSON.parse(json).anomalies.filter((item: { kind: string }) =>
      item.kind.startsWith("missing head-named"),
    );
    expect(retained).toHaveLength(29);
    expect(retained.at(-1)).toMatchObject({ pr: 2028, head: SHA, lead: "tmt-lead" });
  });
  it("keeps the printed cap and counts all statements when their group is omitted", () => {
    const report = collectInfraTick(fixture(), options);
    report.anomalies = [
      ...Array.from({ length: 29 }, (_, pr) => ({
        kind: "missing head-named lead statement; judgement required",
        pr,
        head: SHA,
        lead: "tmt-lead",
      })),
      ...Array.from({ length: 21 }, (_, run) => ({ kind: "newly observed failed run", run })),
      { kind: "published release post-publication check failed", tag: "tmt-digest-v0.1.0-alpha.1" },
    ];
    const lines = renderInfraTick(report)
      .split("\n")
      .filter((line) => line.startsWith("- "));
    expect(lines).toHaveLength(21);
    expect(lines[0]).toContain("published release post-publication check failed");
    expect(lines[19]).toContain('"run":18');
    expect(lines[20]).toContain("31 more anomalies");
    expect(report.anomalies).toHaveLength(51);
  });
  it("keeps recurrence and guide warnings in the first twenty anomaly lines without omission anomalies", () => {
    const f = timedFailureFixture(30);
    try {
      const report = collectInfraTick(f.api, {
        ...options,
        local: {
          ...options.local,
          guides: { ...options.local.guides, "ARCHITECTURE.md": "line\n".repeat(250) },
        },
      });
      const firstLines = renderInfraTick(report)
        .split("\n")
        .filter((line) => line.startsWith("- "))
        .slice(0, 20)
        .join("\n");
      expect(firstLines).toContain("test failed across distinct PR/merge-group contexts");
      expect(firstLines).toContain("guide near or over budget");
      expect(firstLines).toContain("ARCHITECTURE.md");
      const downloadFailures = report.anomalies.filter(
        (item) => item.kind === "test log unavailable",
      );
      expect(downloadFailures).toHaveLength(1);
      expect(downloadFailures[0]).toMatchObject({ run: 9, job: 911 });
      const omitted = report.failures.filter(
        (failure) => failure.unavailable && failure.job !== 911,
      );
      expect(omitted).toHaveLength(27);
      for (const failure of omitted) {
        expect(downloadFailures.some((item) => item.job === failure.job)).toBe(false);
        expect(renderInfraTick(report)).toContain(`"job":${failure.job}`);
      }
    } finally {
      f.dispose();
    }
  });
  it.each([10, 30])(
    "completes all stages with %i failed workers at incident latencies",
    (workers) => {
      const f = timedFailureFixture(workers);
      try {
        const report = collectInfraTick(f.api, options);
        expect(report.complete).toBe(true);
        expect(report.failures).toHaveLength(workers);
        expect(report.queue).toHaveLength(1);
        expect(report.reviewEvidence).toHaveLength(1);
        expect(f.api.evidence().requests).toBeLessThanOrEqual(80);
        expect(f.now()).toBeLessThan(120_000);
        const reads = f.calls.filter((call) => call.endpoint.endsWith("/logs"));
        expect(reads.map((call) => call.endpoint.match(/jobs\/(\d+)/)?.[1])).toEqual([
          "1011",
          "911",
          "811",
        ]);
        expect(reads.every((call) => call.timeoutMs <= 20_000)).toBe(true);
        expect(report.logCoverage).toEqual({ read: 2, total: workers, attempted: 3 });
        expect(report.repeated.map((row) => row.test)).toEqual(["sampled_failure"]);
        expect(f.api.evidence().requests).toBe(33);
        expect(f.now()).toBe(72_800);
        const firstLog = f.calls.indexOf(reads[0]);
        expect(f.calls.findIndex((call) => call.endpoint === "graphql:queue")).toBeLessThan(
          firstLog,
        );
        expect(f.calls.findIndex((call) => call.endpoint === "graphql:reviews")).toBeLessThan(
          firstLog,
        );
        expect(f.calls.slice(firstLog).every((call) => call.endpoint.endsWith("/logs"))).toBe(true);
        const markdown = renderInfraTick(report);
        expect(markdown.split("\n")[1]).toContain(`logs read: 2 of ${workers} failed workers`);
        expect(
          markdown.split("\n").filter((line) => line.startsWith("- log not read:")),
        ).toHaveLength(workers - 2);
        for (const failure of report.failures.filter((row) => row.unavailable)) {
          expect(failure.logHash).toBeNull();
          expect(failure.tests).toEqual([]);
          expect(markdown).toContain(`"job":${failure.job}`);
          expect(markdown).toContain(failure.worker);
        }
      } finally {
        f.dispose();
      }
    },
  );
  it("completes the modeled 60-attempt mandatory ceiling and refuses the 61st", () => {
    for (const attempts of [60, 61]) {
      const f = timedFailureFixture(attempts, attempts);
      try {
        if (attempts === 60) {
          const report = collectInfraTick(f.api, options);
          expect(report.complete).toBe(true);
          expect(report.failures).toHaveLength(60);
          expect(report.logCoverage).toEqual({ read: 0, total: 60, attempted: 0 });
          expect(f.now()).toBe(118_000);
        } else expect(() => collectInfraTick(f.api, options)).toThrow(/API call budget exhausted/);
        expect(f.api.evidence().requests).toBe(80);
        expect(f.calls.some((call) => call.endpoint.endsWith("/logs"))).toBe(false);
      } finally {
        f.dispose();
      }
    }
  });
  it("keeps the full sixty-second optional phase inside the measured workload bound", () => {
    for (const [workers, attempts, maximum] of [
      [10, 10, 88_000],
      [30, 10, 88_000],
      [20, 20, 106_000],
    ]) {
      const f = timedFailureFixture(workers, attempts, [20_000]);
      try {
        const report = collectInfraTick(f.api, options);
        expect(report.complete).toBe(true);
        expect(report.logCoverage).toEqual({ read: 3, total: workers, attempted: 3 });
        expect(f.now()).toBe(maximum);
        expect(
          f.calls
            .filter((call) => call.endpoint.endsWith("/logs"))
            .every((call) => call.timeoutMs === 20_000),
        ).toBe(true);
      } finally {
        f.dispose();
      }
    }
  });
});

describe("bounded read-only tick transport", () => {
  function client(
    execute: Parameters<typeof createTickClient>[0]["execute"],
    clock?: () => number,
  ) {
    const cache = mkdtempSync(path.join(os.tmpdir(), "infra-tick-"));
    return { cache, api: createTickClient({ repository: "pj-tmt/tmt", cache, execute, clock }) };
  }
  it("waits 3 then 9 seconds for a live index mismatch to clear within the shared deadline", () => {
    let now = 0;
    const waits: number[] = [],
      reads: number[] = [];
    const cache = mkdtempSync(path.join(os.tmpdir(), "tick-backoff-"));
    const api = createTickClient({
      repository: options.repository,
      cache,
      clock: () => now,
      sleep: (ms) => {
        waits.push(ms);
        now += ms;
      },
      execute: () => {
        reads.push(now);
        return JSON.stringify({
          total_count: 1,
          workflow_runs: now < 12000 ? [] : [run(1, { status: "queued", conclusion: null })],
        });
      },
    });
    const f = fixture();
    try {
      const report = collectInfraTick(
        {
          ...f,
          get: (endpoint) =>
            endpoint.includes("status=queued&") ? api.get(endpoint) : f.get(endpoint),
          retryLiveScan: api.retryLiveScan,
        },
        options,
      );
      expect(report.complete).toBe(true);
      expect(report.activeRunIds).toEqual([1]);
      expect(waits).toEqual([3000, 9000]);
      expect(reads).toEqual([0, 3000, 12000]);
      expect(api.evidence().requests).toBe(3);
    } finally {
      rmSync(cache, { recursive: true, force: true });
    }
  });
  it("refuses before a live retry wait that cannot fit the existing deadline", () => {
    let now = 0;
    const waits: number[] = [];
    const cache = mkdtempSync(path.join(os.tmpdir(), "tick-backoff-deadline-"));
    const api = createTickClient({
      repository: options.repository,
      cache,
      clock: () => now,
      sleep: (ms) => {
        waits.push(ms);
        now += ms;
      },
      execute: () => {
        now = 118000;
        return JSON.stringify({ total_count: 1, workflow_runs: [] });
      },
    });
    const f = fixture();
    try {
      expect(() =>
        collectInfraTick(
          {
            ...f,
            get: (endpoint) =>
              endpoint.includes("status=queued&") ? api.get(endpoint) : f.get(endpoint),
            retryLiveScan: api.retryLiveScan,
          },
          options,
        ),
      ).toThrow(
        "live run listing still inconsistent; backoff would exceed the 120 s deadline; retry once",
      );
      expect(waits).toEqual([]);
      expect(api.evidence().requests).toBe(1);
      expect(now).toBe(118000);
    } finally {
      rmSync(cache, { recursive: true, force: true });
    }
  });
  it("bounds the log phase and request time, retains headroom and reuses full-log cache", () => {
    let now = 0;
    const timeouts: number[] = [];
    const { cache, api } = client(
      (_program, _args, command) => {
        timeouts.push(command.timeoutMs);
        now += 20_000;
        return "test observed ... FAILED\n";
      },
      () => now,
    );
    try {
      expect(api.failureLog(1).text).toContain("observed");
      expect(api.failureLog(1).text).toContain("observed"); // Full immutable cache, no call.
      expect(api.evidence().requests).toBe(1);
      expect(api.failureLog(2).text).toContain("observed");
      expect(api.failureLog(3).text).toContain("observed");
      expect(api.failureLog(4)).toMatchObject({
        attempted: false,
        reason: "diagnostic time/headroom",
      });
      expect(timeouts).toEqual([20_000, 20_000, 20_000]);
      now = 120_000;
      expect(() => api.failureLog(5)).toThrow("time budget exhausted");
      expect(api.evidence().requests).toBe(3);
    } finally {
      rmSync(cache, { recursive: true, force: true });
    }
  });
  it("reduces a log timeout to retain ten seconds and sends no request without two-call headroom", () => {
    let now = 0,
      calls = 0;
    const timeouts: number[] = [];
    const { cache, api } = client(
      (_program, args, command) => {
        calls++;
        if (args.includes("--allow-escape-sequences")) timeouts.push(command.timeoutMs);
        return args.includes("--allow-escape-sequences") ? "test observed ... FAILED\n" : "{}";
      },
      () => now,
    );
    try {
      now += 105_000;
      expect(api.failureLog(1).text).toContain("observed");
      expect(timeouts).toEqual([5_000]);
      now += 5_000;
      expect(api.failureLog(2)).toMatchObject({ attempted: false });
      expect(calls).toBe(1);
      for (let i = 0; i < 77; i++) api.get(`repos/pj-tmt/tmt/probe/${i}`);
      expect(api.evidence().requests).toBe(78);
      expect(api.failureLog(3)).toMatchObject({ attempted: false, reason: "two-call headroom" });
      expect(calls).toBe(78);
    } finally {
      rmSync(cache, { recursive: true, force: true });
    }
  });
  it("permits one fixed query, refuses mutation/query substitution and shares the request budget", () => {
    const calls: string[][] = [];
    const { cache, api } = client((_program, args) => {
      calls.push(args);
      return JSON.stringify(
        args[1] === "graphql"
          ? {
              data: {
                repository: {
                  mergeQueue: {
                    entries: { totalCount: 0, pageInfo: { hasNextPage: false }, nodes: [] },
                  },
                },
              },
            }
          : {},
      );
    });
    try {
      expect(api.queue()).toMatchObject({ totalCount: 0 });
      expect(() => api.queue()).toThrow("one queue query");
      expect(calls[0]).toContain(`query=${QUEUE_QUERY}`);
      expect(QUEUE_QUERY).not.toMatch(/\bmutation\b/);
      for (let i = 0; i < 79; i++) api.get(`repos/pj-tmt/tmt/probe/${i}`);
      expect(api.evidence().requests).toBe(80);
      expect(() => api.get("repos/pj-tmt/tmt/over-budget")).toThrow("budget exhausted");
      expect(() => api.get("repos/foreign/repo/actions/runs")).toThrow("Only repos/pj-tmt/tmt");
      expect(() => api.get("graphql?query=mutation { unsafe }")).toThrow("Only repos/pj-tmt/tmt");
    } finally {
      rmSync(cache, { recursive: true, force: true });
    }
  });
  it("resumes a 70-failure baseline in two bounded invocations using qualified immutable evidence", () => {
    const evidence = fixture({
      runs: Array.from({ length: 70 }, (_, i) => run(i + 1, { conclusion: "failure" })),
      jobs: [worker(11)],
      open: Array.from({ length: 39 }, (_, i) => ({
        id: i + 1,
        number: i + 1,
        updated_at: new Date(Date.parse(options.since) - 1000).toISOString(),
      })),
    });
    const cache = mkdtempSync(path.join(os.tmpdir(), "infra-tick-volume-"));
    const execute: Parameters<typeof createTickClient>[0]["execute"] = (_program, args) => {
      if (args[1] === "graphql")
        return JSON.stringify({
          data: { repository: { mergeQueue: { entries: evidence.queue() } } },
        });
      const endpoint = args.find((arg) => arg.startsWith("repos/"))!;
      if (endpoint === "repos/pj-tmt/tmt") return '{"permissions":{"push":true}}';
      if (endpoint.includes("/releases?")) return "HTTP/2 200 OK\r\n\r\n[]";
      const result = evidence.get(endpoint);
      return typeof result === "string" ? result : JSON.stringify(result);
    };
    try {
      const cold = createTickClient({ repository: "pj-tmt/tmt", cache, execute });
      expect(() => collectInfraTick(cold, options)).toThrow(/budget/i);
      expect(cold.evidence().requests).toBe(80);
      const resumed = createTickClient({ repository: "pj-tmt/tmt", cache, execute });
      const report = collectInfraTick(resumed, options);
      expect(report.complete).toBe(true);
      expect(report.failures).toHaveLength(70);
      expect(resumed.evidence().requests).toBeLessThanOrEqual(80);
      expect(evidence.calls.some((call) => /\/pulls\/\d+/.test(call))).toBe(false);
    } finally {
      rmSync(cache, { recursive: true, force: true });
    }
  });
  it("computes split guidance without reads and prefers an observed interior run boundary", () => {
    const { cache, api } = client(() =>
      JSON.stringify({
        workflow_runs: [
          { created_at: "invalid" },
          { created_at: options.since },
          { created_at: options.until },
          { created_at: "2026-10-18T00:20:00Z" },
          { created_at: "2026-10-18T00:55:00Z" },
        ],
      }),
    );
    try {
      expect(api.splitWindow(options.since, options.until)).toMatchObject({
        boundarySource: "computed midpoint",
        prefix: { until: "2026-10-18T00:30:00.000Z" },
      });
      expect(api.evidence().requests).toBe(0);
      expect(api.splitWindow(options.since, "2026-10-18T00:00:00.001Z")).toBeNull();
      api.get(`repos/${options.repository}/actions/runs?status=failure`);
      expect(api.splitWindow(options.since, options.until)).toMatchObject({
        boundarySource: "observed run created_at",
        prefix: { until: "2026-10-18T00:20:00.000Z" },
      });
      expect(api.evidence().requests).toBe(1);
    } finally {
      rmSync(cache, { recursive: true, force: true });
    }
  });
  it("bounds the shared deadline without changing endpoint timeouts or leaking credentials", () => {
    let now = 0;
    const calls: string[][] = [];
    const { cache, api } = client(
      (_program, args) => {
        calls.push(args);
        return "{}";
      },
      () => now,
    );
    try {
      api.get("repos/pj-tmt/tmt/probe");
      now = 120000;
      expect(() => api.get("repos/pj-tmt/tmt/expired")).toThrow("budget exhausted");
      expect(calls.flat().some((arg) => arg.includes("TOKEN"))).toBe(false);
    } finally {
      rmSync(cache, { recursive: true, force: true });
    }
  });
  it("captures a failing test beyond the packed default 2 MiB without unbounding the log read", () => {
    const directory = mkdtempSync(path.join(os.tmpdir(), "infra-tick-large-log-"));
    const executable = path.join(directory, "gh");
    writeExecutable(
      executable,
      `#!${process.execPath}\nconst {writeSync}=require('node:fs');writeSync(1,'x'.repeat(2*1024*1024+1)+'\\ntest late_failure ... FAILED\\n');\n`,
      0o700,
    );
    try {
      const result = spawnSync(
        process.execPath,
        [
          "--input-type=module",
          "--eval",
          `
        import {createTickClient,failingTests} from ${JSON.stringify(new URL("../../scripts/infra-tick-summary.mjs", import.meta.url).href)};
        const api=createTickClient({repository:'pj-tmt/tmt',cache:${JSON.stringify(path.join(directory, "cache"))}});
        const log=api.get('repos/pj-tmt/tmt/actions/jobs/1/logs',true,true);
        console.log(JSON.stringify({bytes:Buffer.byteLength(log),tests:failingTests(log),requests:api.evidence().requests}));
      `,
        ],
        {
          encoding: "utf8",
          timeout: 10000,
          env: { ...process.env, PATH: `${directory}${path.delimiter}${process.env.PATH}` },
        },
      );
      expect(result.status, result.stdout + result.stderr).toBe(0);
      const captured = JSON.parse(result.stdout);
      expect(captured.bytes).toBeGreaterThan(2 * 1024 * 1024);
      expect(captured.tests).toEqual(["late_failure"]);
      expect(captured.requests).toBe(1);
    } finally {
      rmSync(directory, { recursive: true, force: true });
    }
  });
  it("identifies a subprocess timeout at the shared deadline as the 120-second limit", () => {
    let now = 0;
    const { cache, api } = client(
      () => {
        now = 120000;
        throw Error("spawnSync gh ETIMEDOUT");
      },
      () => now,
    );
    try {
      expect(() => api.get("repos/pj-tmt/tmt/probe")).toThrow(
        "time budget exhausted (120 seconds; 1/80 calls; stage=acquisition; PRs=0)",
      );
    } finally {
      rmSync(cache, { recursive: true, force: true });
    }
  });
  it("refuses invisible drafts before interpreting an empty catalogue", () => {
    const calls: string[][] = [];
    const { cache, api } = client((_program, args) => {
      calls.push(args);
      return '{"permissions":{"push":false}}';
    });
    try {
      expect(() => api.releases()).toThrow("Draft visibility unavailable");
      expect(calls).toHaveLength(1);
      expect(calls[0]).toContain("repos/pj-tmt/tmt");
    } finally {
      rmSync(cache, { recursive: true, force: true });
    }
  });
  it("reuses only fully qualified terminal attempt job pages", () => {
    let requests = 0;
    const { cache, api } = client(() => {
      requests++;
      return JSON.stringify({ total_count: 1, jobs: [worker(11)] });
    });
    const endpoint = "repos/pj-tmt/tmt/actions/runs/1/attempts/1/jobs?per_page=100&page=1";
    try {
      api.get(endpoint, true);
      api.get(endpoint, true);
      expect(requests).toBe(2); // A terminal-looking page alone is not qualified.
      api.qualifyTerminalJobs?.([endpoint]);
      api.get(endpoint, true);
      expect(requests).toBe(2);
    } finally {
      rmSync(cache, { recursive: true, force: true });
    }
  });
});

describe("Infra summary CLI artifacts and cursor", () => {
  it("writes a complete report, then preserves its cursor and redacts a refused acquisition", () => {
    const directory = mkdtempSync(path.join(os.tmpdir(), "infra-tick-cli-"));
    const secret = "fixture-github-credential-never-print";
    try {
      const map = path.join(directory, "review-map.json");
      writeFileSync(map, JSON.stringify(options.reviewMap));
      writeExecutable(
        path.join(directory, "gh"),
        `#!${process.execPath}
const args=process.argv.slice(2);
const endpoint=args.find(arg=>arg.startsWith('repos/'));
if(process.env.FAIL_READ==='true'){process.stderr.write(process.env.GH_TOKEN);process.exit(1);}
if(args[1]==='graphql'&&process.env.QUEUE_FAIL==='true'){process.stderr.write(process.env.GH_TOKEN);process.exit(1);}
if(args[1]==='graphql')console.log(JSON.stringify({data:{repository:{mergeQueue:{entries:{totalCount:0,pageInfo:{hasNextPage:false},nodes:[]}}}}}));
else if(endpoint==='repos/pj-tmt/tmt')console.log('{"id":42,"permissions":{"push":true}}');
else if(endpoint.includes('/releases?'))process.stdout.write(process.env.RELEASE_FAIL==='true'?'HTTP/2 200 OK\\r\\nLink: <https://api.github.com/repositories/42/releases?per_page=100&page=7>; rel="last"\\r\\n\\r\\n[]':'HTTP/2 200 OK\\r\\n\\r\\n[]');
else if(endpoint.includes('/actions/runs?'))console.log('{"total_count":0,"workflow_runs":[]}');
else if(endpoint.includes('/pulls?')||endpoint.includes('/issues?state=closed'))console.log('[]');
else throw Error('Unexpected endpoint');
`,
        0o700,
      );
      const script = fileURLToPath(
        new URL("../../scripts/infra-tick-summary.mjs", import.meta.url),
      );
      const execute = (
        fail: boolean,
        extra: string[] = [],
        queueFail = false,
        releaseFail = false,
      ) =>
        spawnSync(
          process.execPath,
          [script, "--repo", "pj-tmt/tmt", "--output", directory, "--review-map", map, ...extra],
          {
            encoding: "utf8",
            timeout: 10_000,
            env: {
              ...process.env,
              PATH: `${directory}${path.delimiter}${process.env.PATH}`,
              TMT_CI_WATCH_STATE: freshWatcherState(directory, new Date().toISOString()),
              GH_TOKEN: secret,
              GITHUB_TOKEN: secret,
              FAIL_READ: String(fail),
              QUEUE_FAIL: String(queueFail),
              RELEASE_FAIL: String(releaseFail),
              TMT_AGENT: "1",
              BROWSER: "true",
            },
          },
        );
      const first = execute(false);
      expect(first.status, first.stdout + first.stderr).toBe(0);
      const bootstrap = JSON.parse(readFileSync(path.join(directory, "summary.json"), "utf8"));
      const initialCursor = JSON.parse(readFileSync(path.join(directory, "cursor.json"), "utf8"));
      expect(bootstrap).toMatchObject({
        baselineEstablished: true,
        complete: false,
        evidence: { requests: 0 },
      });
      expect(initialCursor.baselineUntil).toBe(bootstrap.until);
      expect(first.stdout).toContain("details from the next tick");
      expect(first.stdout).not.toContain("No anomalies");
      expect(readFileSync(path.join(directory, "calls.jsonl"), "utf8")).not.toContain('"request":');
      const detail = execute(false);
      expect(detail.status, detail.stdout + detail.stderr).toBe(0);
      const report = JSON.parse(readFileSync(path.join(directory, "summary.json"), "utf8"));
      const cursor = readFileSync(path.join(directory, "cursor.json"), "utf8");
      expect(report.complete).toBe(true);
      expect(JSON.parse(cursor).baselineUntil).toBe(initialCursor.baselineUntil);
      expect(report.coverage).toContain(initialCursor.baselineUntil);
      expect(report.evidence.requests).toBe(18);
      expect(JSON.parse(cursor).until).toBe(report.until);
      expect(readFileSync(path.join(directory, "summary.md"), "utf8")).toBe(detail.stdout);
      const queueFailure = execute(false, [], true);
      expect(queueFailure.status).toBe(1);
      const queueJson = readFileSync(path.join(directory, "summary.json"), "utf8");
      const queueReport = JSON.parse(queueJson);
      expect(queueReport.complete).toBe(false);
      expect(queueReport.anomalies).toContainEqual(
        expect.objectContaining({
          kind: "queue coverage unavailable",
          message: expect.stringContaining("[REDACTED]"),
        }),
      );
      expect(queueFailure.stdout + queueFailure.stderr + queueJson).not.toContain(secret);
      expect(queueFailure.stdout.split("\n")[0]).toBe(
        "INCOMPLETE: queue coverage unavailable; cursor not advanced",
      );
      expect(readFileSync(path.join(directory, "summary.md"), "utf8")).toBe(queueFailure.stdout);
      expect(readFileSync(path.join(directory, "cursor.json"), "utf8")).toBe(cursor);
      const releaseFailure = execute(false, [], false, true);
      expect(releaseFailure.status).toBe(1);
      const releaseReport = JSON.parse(readFileSync(path.join(directory, "summary.json"), "utf8"));
      expect(releaseReport.complete).toBe(false);
      expect(releaseReport.anomalies).toContainEqual({
        kind: "release coverage unavailable",
        message: "Empty recent release page 1.",
      });
      expect(releaseReport.reviewEvidence).toEqual([]);
      expect(releaseFailure.stdout).toContain("INCOMPLETE: release coverage unavailable");
      expect(readFileSync(path.join(directory, "cursor.json"), "utf8")).toBe(cursor);
      const refused = execute(true);
      expect(refused.status).toBe(1);
      expect(readFileSync(path.join(directory, "cursor.json"), "utf8")).toBe(cursor);
      const refusedJson = readFileSync(path.join(directory, "summary.json"), "utf8");
      expect(JSON.parse(refusedJson).complete).toBe(false);
      expect(refused.stdout + refused.stderr + refusedJson).not.toContain(secret);
      expect(refusedJson).toContain("[REDACTED]");
      expect(refused.stdout).not.toContain("No anomalies");
      expect(refused.stdout.split("\n")[0]).toBe(
        "INCOMPLETE: collection refused; cursor not advanced",
      );
      expect(readFileSync(path.join(directory, "calls.jsonl"), "utf8")).not.toContain(secret);
      const overwritten = execute(false, ["--bootstrap"]);
      expect(overwritten.status).toBe(1);
      expect(overwritten.stdout).toContain("Cannot bootstrap an existing cursor");
      expect(readFileSync(path.join(directory, "cursor.json"), "utf8")).toBe(cursor);
    } finally {
      rmSync(directory, { recursive: true, force: true });
    }
  });
});

it.each([0, 3])(
  "batches 30 PR reviews with %i closed candidates and accounts for hydration reads",
  (hydrated) => {
    const cache = mkdtempSync(path.join(os.tmpdir(), "infra-tick-batched-"));
    const evidence = fixture({
      open: Array.from({ length: 30 - hydrated }, (_, i) => ({ id: i + 1, number: i + 1 })),
      closed: Array.from({ length: hydrated }, (_, i) => ({
        id: 31 - hydrated + i,
        number: 31 - hydrated + i,
        merged_at: options.until,
      })),
      files: [{ filename: ".github/workflows/ci.yml" }],
    });
    const calls: string[] = [];
    try {
      const api = createTickClient({
        repository: "pj-tmt/tmt",
        cache,
        trace: (row) => calls.push(row.endpoint!),
        execute: (_program, args) => {
          if (args[1] === "graphql") {
            if (args.includes(`query=${REVIEW_QUERY}`))
              return JSON.stringify({
                data: {
                  rateLimit: { cost: 1 },
                  nodes: evidence.reviews(
                    args.filter((arg) => arg.startsWith("ids[]=")).map((arg) => arg.slice(6)),
                  ),
                },
              });
            return JSON.stringify({
              data: { repository: { mergeQueue: { entries: evidence.queue() } } },
            });
          }
          const endpoint = args.find((arg) => arg.startsWith("repos/"))!;
          if (endpoint === "repos/pj-tmt/tmt") return '{"permissions":{"push":true}}';
          if (endpoint.includes("/releases?")) return "HTTP/2 200 OK\r\n\r\n[]";
          return JSON.stringify(evidence.get(endpoint));
        },
      });
      const report = collectInfraTick(api, options);
      expect(report.complete).toBe(true);
      expect(report.reviewEvidence).toHaveLength(30);
      expect(api.evidence()).toMatchObject({
        requests: 19 + hydrated,
        queueQueries: 1,
        reviewQueries: 1,
        reviewPoints: 1,
      });
      expect(calls.filter((endpoint) => /\/(pulls|issues)\/\d+/.test(endpoint))).toEqual(
        Array.from({ length: hydrated }, (_, i) => `repos/pj-tmt/tmt/pulls/${31 - hydrated + i}`),
      );
    } finally {
      rmSync(cache, { recursive: true, force: true });
    }
  },
);

it("post-bootstrap skips998 historical failures but analyses a newly failed old-created run", () => {
  const before = new Date(Date.parse(options.since) - 1000).toISOString();
  const created = new Date(Date.parse(options.since) - 60_000).toISOString();
  const evidence = fixture({
    runs: [
      ...Array.from({ length: 998 }, (_, i) =>
        run(i + 1, { created_at: created, updated_at: before, conclusion: "failure" }),
      ),
      run(999, { created_at: created, updated_at: options.until, conclusion: "failure" }),
    ],
    jobs: [worker(11)],
    open: Array.from({ length: 25 }, (_, i) => ({ id: i + 1, number: i + 1, updated_at: before })),
  });
  const report = collectInfraTick(evidence, {
    ...options,
    previous: {
      schema: 1,
      until: options.since,
      baselineUntil: options.since,
      failedDraftIds: [],
      failedRunAttempts: [],
      failureEvidence: [],
      activeRunIds: [],
    },
  });
  expect(report.complete).toBe(true);
  expect(report.health.created24h).toBe(999);
  expect(report.failures).toHaveLength(1);
  expect(report.failures[0].run).toBe(999);
  expect(report.failedRunAttempts).toEqual(["999:1"]);
  expect(evidence.calls.filter((endpoint) => endpoint.includes("/jobs?"))).toHaveLength(1);
  expect(evidence.calls.filter((endpoint) => endpoint.includes("/logs"))).toHaveLength(1);
  expect(evidence.calls.some((endpoint) => /\/pulls\/\d+/.test(endpoint))).toBe(false);
  expect(report.coverage).toContain("earlier history was intentionally not analysed");
  expect(report.coverage).toContain("startup_failure");
});

it("traces only actual network calls, including errors, without response bodies", () => {
  const cache = mkdtempSync(path.join(os.tmpdir(), "infra-tick-trace-"));
  const trace: unknown[] = [];
  const api = createTickClient({
    repository: "pj-tmt/tmt",
    cache,
    trace: (row) => trace.push(row),
    execute: (_program, args) => {
      if (args.some((arg) => arg.endsWith("/error"))) throw Error("private response detail");
      return args.includes("--allow-escape-sequences")
        ? "raw private log"
        : '{"private":"response"}';
    },
  });
  try {
    api.get("repos/pj-tmt/tmt/mutable");
    api.get("repos/pj-tmt/tmt/mutable");
    api.get("repos/pj-tmt/tmt/actions/jobs/1/logs", true, true);
    api.get("repos/pj-tmt/tmt/actions/jobs/1/logs", true, true);
    expect(() => api.get("repos/pj-tmt/tmt/error")).toThrow("private response detail");
    expect(trace).toHaveLength(4);
    expect(api.evidence().requests).toBe(4);
    expect(trace[3]).toMatchObject({
      request: 4,
      method: "GET",
      endpoint: "repos/pj-tmt/tmt/error",
      outcome: "error",
    });
    expect(JSON.stringify(trace)).not.toContain("private");
  } finally {
    rmSync(cache, { recursive: true, force: true });
  }
});

describe("one-pass hourly PR volume through the real CLI", () => {
  let volumeTools: string;
  beforeAll(() => {
    volumeTools = mkdtempSync(path.join(os.tmpdir(), "infra-tick-volume-tools-"));
    // Immutable programs are shared; every case keeps its cursor, clock and response data.
    writeFileSync(
      path.join(volumeTools, "gh-fixture.cjs"),
      `const mode=process.env.VOLUME_MODE, count=Number(process.env.VOLUME_COUNT);
const {sha,until,failedCount,runs}=JSON.parse(require('node:fs').readFileSync(require('node:path').join(process.env.VOLUME_FIXTURE_ROOT,'fixture.json'),'utf8'));
function reply(args) {
const endpoint=args.find(arg=>arg.startsWith('repos/'));
const run=id=>runs[id-1];
const files=pr=>Array.from({length:mode==='overflow'||(mode==='pagination'&&pr===1)?101:1},(_,i)=>({filename:'.github/file-'+i+'.yml'}));
const comment=pr=>({id:pr,body:'Observed '+sha+'\\nAgent: tmt-lead codex-sol-high',html_url:'https://github.com/pj-tmt/tmt/pull/'+pr+'#issuecomment-'+pr});
if(args[1]==='graphql'){
 const query=args[args.indexOf('-f')+1];
 if(query.includes('InfraTickQueue'))return JSON.stringify({data:{repository:{mergeQueue:{entries:{totalCount:0,pageInfo:{hasNextPage:false},nodes:[]}}}}});
 else {
  if(!query.includes('InfraTickReviews'))throw Error('Unknown query');
  const ids=args.filter(arg=>arg.startsWith('ids[]=')).map(arg=>arg.slice(6));
  const nodes=ids.map(id=>{const number=Number(id.slice(3)), paths=files(number);return {__typename:'PullRequest',id,number,repository:{nameWithOwner:'pj-tmt/tmt'},headRefOid:mode==='changed-head'&&number===1?'b'.repeat(40):sha,changedFiles:paths.length,files:{totalCount:paths.length,pageInfo:{hasNextPage:paths.length>100},nodes:mode==='truncated'&&number===1?[]:paths.slice(0,100).map(file=>({path:file.filename}))},comments:{totalCount:1,pageInfo:{hasPreviousPage:false,hasNextPage:false},nodes:[{id:'IC_'+number,body:comment(number).body,url:comment(number).html_url}]}};});
  return JSON.stringify({data:{rateLimit:{cost:mode==='cost'?21:1},nodes},...(mode==='unavailable'?{errors:[{message:'fixture unavailable'}]}:{})});
 }
} else if(endpoint==='repos/pj-tmt/tmt')return '{"permissions":{"push":true}}';
else if(endpoint.includes('/releases?'))return 'HTTP/2 200 OK\\r\\n\\r\\n[]';
else if(endpoint.includes('/actions/runs?')){
 const q=new URL('https://api.github.com/'+endpoint).searchParams,status=q.get('status');
 const paged=/^live-pages-(count|duplicate)-(transient|persistent)$/.exec(mode);
 if(paged&&status==='queued'){
  const fs=require('node:fs'), reads=Number(fs.readFileSync(process.env.LIVE_READ_FILE,'utf8'));
  fs.writeFileSync(process.env.LIVE_READ_FILE,String(reads+1));
  const page=Number(q.get('page')), racing=paged[2]==='persistent'||reads<2;
  const rows=runs.map(row=>({...row,status,conclusion:null}));
  const batch=page===1?rows.slice(0,100):racing&&paged[1]==='duplicate'?[rows[99]]:rows.slice(100);
  return JSON.stringify({total_count:racing&&page===2&&paged[1]==='count'?102:101,workflow_runs:batch});
 }
 if(mode==='live-backoff-deadline'&&status==='queued'){
  require('node:fs').writeFileSync(process.env.CLOCK_FILE,'118000');
  return JSON.stringify({total_count:1,workflow_runs:[]});
 }
 const live=/^live-count-(transient|persistent)-(queued|in_progress)$/.exec(mode);
 if(live&&status===live[2]){
  const fs=require('node:fs'), reads=Number(fs.readFileSync(process.env.LIVE_READ_FILE,'utf8'));
  fs.writeFileSync(process.env.LIVE_READ_FILE,String(reads+1));
  const rows=Array.from({length:6},(_,i)=>({...run(i+1),status,conclusion:null}));
  return JSON.stringify({total_count:6,workflow_runs:live[1]==='persistent'||reads===0?rows.slice(0,5):rows});
 }
 if(mode==='clock-budget'&&status==='failure')require('node:fs').writeFileSync(process.env.CLOCK_FILE,'120000');
 let rows=Array.from({length:failedCount||32},(_,i)=>run(i+1));
 if(status)rows=status==='failure'&&failedCount?rows:[];
 if(q.get('created')){const [from,to]=q.get('created').split('..').map(Date.parse);rows=rows.filter(r=>Date.parse(r.created_at)>=from&&Date.parse(r.created_at)<=to);}
 const size=Number(q.get('per_page')),page=Number(q.get('page'));
 return JSON.stringify({total_count:rows.length,workflow_runs:rows.slice((page-1)*size,page*size)});
} else if(endpoint.includes('/attempts/')&&endpoint.includes('/jobs?')){
 const id=Number(endpoint.split('/')[5]),n=mode==='sampled-logs'?3:1;
 const jobs=Array.from({length:n+1},(_,i)=>({id:id*100+10+i,run_id:id,run_attempt:1,head_sha:sha,name:i?'Partition '+i:'Docker E2E',status:'completed',conclusion:'failure',completed_at:until,html_url:'https://github.com/pj-tmt/tmt/actions/runs/'+id+'/job/'+(id*100+10+i),steps:[{name:'Run tests',conclusion:'failure'}]}));
 return JSON.stringify({total_count:jobs.length,jobs});
} else if(/\\/actions\\/runs\\/\\d+$/.test(endpoint))return JSON.stringify(run(Number(endpoint.split('/').at(-1))));
else if(endpoint.includes('/actions/jobs/')&&endpoint.endsWith('/logs'))return 'test sampled_failure ... FAILED';
else if(endpoint.includes('/issues?state=closed'))return JSON.stringify(mode==='hydration-budget'?Array.from({length:30},(_,i)=>({id:1000+i,number:1000+i,node_id:'PR_'+(1000+i),updated_at:until,pull_request:{url:'https://api.github.com/repos/pj-tmt/tmt/pulls/'+(1000+i),merged_at:until}})):[]);
else if(endpoint.includes('/pulls?')){
 const q=new URL('https://api.github.com/'+endpoint).searchParams, page=Number(q.get('page'));
 const rows=q.get('state')==='open'?Array.from({length:count},(_,i)=>({id:i+1,number:i+1,node_id:'PR_'+(i+1),updated_at:until,head:{sha}})):[];
 return JSON.stringify(rows.slice((page-1)*100,page*100));
} else if(mode==='pagination'||mode==='overflow'){
 const number=Number(endpoint.split('/')[4]);
 const page=Number(new URL('https://api.github.com/'+endpoint).searchParams.get('page'));
 if(endpoint.includes('/files?'))return JSON.stringify(files(number).slice((page-1)*100,page*100));
 else if(endpoint.includes('/comments?'))return JSON.stringify([comment(number)]);
 else return JSON.stringify({number,head:{sha},changed_files:files(number).length});
} else throw Error('Unexpected REST review read: '+endpoint);
}
if (require.main === module) {
  process.stdout.write(reply(process.argv.slice(2)));
} else {
  // All volume cases exercise the real CLI and serve the same fixture at its
  // process boundary without starting a shell or Node per page.
  const child = require('node:child_process');
  child.spawnSync = (program, args) => {
    if (program !== 'gh' || args[0] !== 'api') throw Error('Unexpected fixture command: ' + program);
    return { status: 0, signal: null, stdout: reply(args), stderr: '' };
  };
  require('node:module').syncBuiltinESMExports();
}
`,
    );
  });
  afterAll(() => rmSync(volumeTools, { recursive: true, force: true }));
  function volume(count: number, mode = "normal") {
    const directory = mkdtempSync(path.join(os.tmpdir(), "infra-tick-hourly-"));
    const targetUntil = mode === "split-budget" ? "2026-10-18T12:00:00Z" : options.until;
    const cursorFile = path.join(directory, "cursor.json");
    const cursor =
      mode === "corrupt"
        ? "{broken cursor"
        : JSON.stringify({
            schema: 1,
            until: options.since,
            failedDraftIds: [],
            failedRunAttempts: [],
            activeRunIds: [
              "sampled-logs",
              "failed-job-budget",
              "clock-budget",
              "split-budget",
            ].includes(mode)
              ? []
              : Array.from({ length: mode === "tracked-budget" ? 90 : 32 }, (_, i) => i + 1),
          });
    writeFileSync(cursorFile, cursor);
    const map = path.join(directory, "review-map.json");
    writeFileSync(map, JSON.stringify(options.reviewMap));
    const clockFile = path.join(directory, "clock.txt");
    writeFileSync(clockFile, "0");
    const liveReadFile = path.join(directory, "live-reads.txt");
    writeFileSync(liveReadFile, "0");
    const clockHook = path.join(directory, "clock-hook.mjs");
    writeFileSync(
      clockHook,
      `import {readFileSync,writeFileSync} from 'node:fs'; Date.now=()=>${Date.parse(options.until)}+Number(readFileSync(process.env.CLOCK_FILE,'utf8')); Atomics.wait=(_array,_index,_value,ms)=>{writeFileSync(process.env.CLOCK_FILE,String(Number(readFileSync(process.env.CLOCK_FILE,'utf8'))+ms));return 'timed-out';};\n`,
    );
    const jobBudget = mode === "failed-job-budget" || mode === "split-budget";
    const failedCount = mode === "sampled-logs" ? 10 : jobBudget ? 90 : 0;
    const runs = Array.from(
      {
        length: mode.startsWith("live-pages-")
          ? 101
          : mode === "tracked-budget"
            ? 90
            : failedCount || 32,
      },
      (_, i) => ({
        id: i + 1,
        head_sha: SHA,
        run_attempt: 1,
        created_at:
          mode === "split-budget"
            ? new Date(Date.parse(options.since) + (i + 1) * 8 * 60_000).toISOString()
            : "2026-10-18T00:30:00Z",
        name: "CI",
        event: "pull_request",
        status: "completed",
        conclusion: failedCount ? "failure" : "success",
        pull_requests: [{ number: i + 1 }],
      }),
    );
    // All volume cases exercise the real CLI and serve the same fixture at its
    // process boundary without starting a shell or Node per API page.
    // The earlier 'Infra summary CLI artifacts and cursor' suite exercises the external gh binary.
    writeFileSync(
      path.join(directory, "fixture.json"),
      JSON.stringify({ sha: SHA, until: targetUntil, failedCount, runs }),
    );
    return {
      directory,
      cursor,
      invoke: (until = targetUntil) =>
        spawnSync(
          process.execPath,
          [
            "--require",
            path.join(volumeTools, "gh-fixture.cjs"),
            ...(mode === "clock-budget" || mode.startsWith("live-") ? ["--import", clockHook] : []),
            fileURLToPath(new URL("../../scripts/infra-tick-summary.mjs", import.meta.url)),
            "--repo",
            "pj-tmt/tmt",
            "--output",
            directory,
            "--review-map",
            map,
            "--until",
            until,
          ],
          {
            encoding: "utf8",
            timeout: 30_000,
            env: {
              ...process.env,
              PATH: `${directory}${path.delimiter}${process.env.PATH}`,
              TMT_CI_WATCH_STATE: freshWatcherState(directory, new Date().toISOString()),
              TICK_FIXTURE_NODE: process.execPath,
              VOLUME_FIXTURE_ROOT: directory,
              VOLUME_FIXTURE_TOOLS: volumeTools,
              VOLUME_COUNT: String(count),
              VOLUME_MODE: mode,
              CLOCK_FILE: clockFile,
              LIVE_READ_FILE: liveReadFile,
              TMT_AGENT: "1",
              BROWSER: "true",
            },
          },
        ),
      report: () => JSON.parse(readFileSync(path.join(directory, "summary.json"), "utf8")),
      currentCursor: () => readFileSync(cursorFile, "utf8"),
      calls: () =>
        readFileSync(path.join(directory, "calls.jsonl"), "utf8")
          .trim()
          .split("\n")
          .map((line) => JSON.parse(line)),
      cleanup: () => rmSync(directory, { recursive: true, force: true }),
    };
  }
  it("names no split when the refused reads do not depend on the interval", () => {
    const test = volume(0, "tracked-budget");
    try {
      const result = test.invoke();
      expect(result.status, result.stdout + result.stderr).toBe(1);
      expect(test.currentCursor()).toBe(test.cursor);
      expect(test.report().windowSplit).toBeUndefined();
      expect(test.report().anomalies[0].stage).toBe("run evidence");
      expect(result.stdout).toContain("A shorter --until would not help");
      expect(result.stdout).not.toContain("with --until");
    } finally {
      test.cleanup();
    }
  });
  it("names a live backoff deadline without a split hint or cursor advance", () => {
    const test = volume(0, "live-backoff-deadline");
    try {
      const result = test.invoke();
      expect(result.status, result.stdout + result.stderr).toBe(1);
      expect(test.currentCursor()).toBe(test.cursor);
      const report = test.report();
      expect(report.complete).toBe(false);
      expect(report.windowSplit).toBeUndefined();
      expect(report.anomalies[0].message).toBe(
        "live run listing still inconsistent; backoff would exceed the 120 s deadline; retry once",
      );
      expect(result.stdout).toContain("Retry this invocation once");
      expect(result.stdout).not.toContain("--until");
      expect(test.calls().filter((row) => row.endpoint?.includes("status=queued&"))).toHaveLength(
        1,
      );
      expect(readFileSync(path.join(test.directory, "clock.txt"), "utf8")).toBe("118000");
    } finally {
      test.cleanup();
    }
  });
  it("refuses a busy 12-hour window with an exact boundary and completes both prefixes without skipping evidence", () => {
    const test = volume(0, "split-budget");
    try {
      const first = test.invoke();
      expect(first.status, first.stdout + first.stderr).toBe(1);
      expect(test.currentCursor()).toBe(test.cursor);
      const refused = test.report();
      expect(refused.complete).toBe(false);
      expect(refused.windowSplit).toEqual({
        prefix: { since: options.since, until: "2026-10-18T06:00:00.000Z" },
        remaining: { since: "2026-10-18T06:00:00.000Z", until: "2026-10-18T12:00:00Z" },
        boundarySource: "observed run created_at",
      });
      expect(first.stdout).toContain("--until 2026-10-18T06:00:00.000Z");
      expect(refused.evidence.requests).toBeLessThanOrEqual(80);
      const prefix = test.invoke(refused.windowSplit.prefix.until);
      expect(prefix.status, prefix.stdout + prefix.stderr).toBe(0);
      expect(JSON.parse(test.currentCursor()).until).toBe(refused.windowSplit.prefix.until);
      const remainder = test.invoke();
      expect(remainder.status, remainder.stdout + remainder.stderr).toBe(0);
      const complete = test.report();
      expect(complete.since).toBe(refused.windowSplit.remaining.since);
      expect(JSON.parse(test.currentCursor()).until).toBe(refused.windowSplit.remaining.until);
      expect(JSON.parse(test.currentCursor()).failedRunAttempts).toHaveLength(90);
      const attempts = new Map<string, number>();
      for (const call of test.calls().filter((row) => Number.isSafeInteger(row.request)))
        attempts.set(call.invocation, (attempts.get(call.invocation) ?? 0) + 1);
      expect([...attempts.values()].every((value) => value <= 80)).toBe(true);
    } finally {
      test.cleanup();
    }
  });
  it.each(["count", "duplicate"])(
    "restarts a racing multi-page live %s scan from page one",
    (cause) => {
      const test = volume(0, `live-pages-${cause}-transient`);
      try {
        const result = test.invoke();
        expect(result.status, result.stdout + result.stderr).toBe(0);
        expect(JSON.parse(test.currentCursor()).activeRunIds).toEqual(
          Array.from({ length: 101 }, (_, i) => i + 1),
        );
        const reads = test.calls().filter((row) => row.endpoint?.includes("status=queued&"));
        expect(
          reads.map((row) =>
            new URL(row.endpoint, "https://api.github.com").searchParams.get("page"),
          ),
        ).toEqual(["1", "2", "1", "2"]);
        expect(test.report().evidence.requests).toBe(
          test.calls().filter((row) => Number.isSafeInteger(row.request)).length,
        );
      } finally {
        test.cleanup();
      }
    },
  );
  it.each(["count", "duplicate"])(
    "stops a persistent multi-page live %s race after three scans",
    (cause) => {
      const test = volume(0, `live-pages-${cause}-persistent`);
      try {
        const result = test.invoke();
        expect(result.status, result.stdout + result.stderr).toBe(1);
        expect(test.currentCursor()).toBe(test.cursor);
        expect(test.report().complete).toBe(false);
        const reads = test.calls().filter((row) => row.endpoint?.includes("status=queued&"));
        expect(
          reads.map((row) =>
            new URL(row.endpoint, "https://api.github.com").searchParams.get("page"),
          ),
        ).toEqual(["1", "2", "1", "2", "1", "2"]);
        expect(test.report().evidence.requests).toBe(
          test.calls().filter((row) => Number.isSafeInteger(row.request)).length,
        );
      } finally {
        test.cleanup();
      }
    },
  );
  it.each(["queued", "in_progress"])("recovers a transient live %s count mismatch", (status) => {
    const test = volume(0, `live-count-transient-${status}`);
    try {
      const result = test.invoke();
      expect(result.status, result.stdout + result.stderr).toBe(0);
      expect(test.report().complete).toBe(true);
      const cursor = JSON.parse(test.currentCursor());
      expect(cursor.until).toBe(options.until);
      expect(cursor.activeRunIds).toEqual([1, 2, 3, 4, 5, 6]);
      const reads = test.calls().filter((row) => row.endpoint?.includes(`status=${status}&`));
      expect(reads).toHaveLength(2);
      expect(new Set(reads.map((row) => row.endpoint)).size).toBe(1);
      expect(test.report().evidence.requests).toBe(
        test.calls().filter((row) => Number.isSafeInteger(row.request)).length,
      );
    } finally {
      test.cleanup();
    }
  });
  it.each(["queued", "in_progress"])(
    "refuses a persistent live %s count mismatch without advancing cursor",
    (status) => {
      const test = volume(0, `live-count-persistent-${status}`);
      try {
        const result = test.invoke();
        expect(result.status, result.stdout + result.stderr).toBe(1);
        expect(test.currentCursor()).toBe(test.cursor);
        const report = test.report();
        expect(report.complete).toBe(false);
        expect(report.anomalies).toEqual([
          expect.objectContaining({
            kind: "collection refused",
            stage: "run evidence",
            message: `Inconsistent live run listing: status=${status}, count=6, rows=5, page=1.`,
          }),
        ]);
        expect(result.stdout.split("\n")[0]).toBe(
          "INCOMPLETE: collection refused; cursor not advanced",
        );
        const reads = test.calls().filter((row) => row.endpoint?.includes(`status=${status}&`));
        expect(reads).toHaveLength(3);
        expect(new Set(reads.map((row) => row.endpoint)).size).toBe(1);
        expect(report.evidence.requests).toBe(
          test.calls().filter((row) => Number.isSafeInteger(row.request)).length,
        );
      } finally {
        test.cleanup();
      }
    },
  );
  it("advances a sampled-log cursor and retains unread workers without retrying them", () => {
    const test = volume(1, "sampled-logs");
    try {
      const result = test.invoke();
      expect(result.status, result.stdout + result.stderr).toBe(0);
      expect(test.report()).toMatchObject({
        complete: true,
        logCoverage: { read: 3, total: 30, attempted: 3 },
      });
      expect(JSON.parse(test.currentCursor()).until).toBe(options.until);
      expect(result.stdout.split("\n")[1]).toContain("logs read: 3 of 30 failed workers");
      expect(test.calls().filter((row) => (row.endpoint ?? "").endsWith("/logs"))).toHaveLength(3);
      const next = test.invoke("2026-10-18T02:00:00Z");
      expect(next.status, next.stdout + next.stderr).toBe(0);
      expect(test.report()).toMatchObject({
        complete: true,
        logCoverage: { read: 3, total: 30, attempted: 0 },
      });
      expect(JSON.parse(test.currentCursor()).until).toBe("2026-10-18T02:00:00Z");
      expect(test.calls().filter((row) => (row.endpoint ?? "").endsWith("/logs"))).toHaveLength(3);
    } finally {
      test.cleanup();
    }
  });
  it.each(["failed-job-budget", "clock-budget"])(
    "keeps cursor bytes on genuine %s refusal",
    (mode) => {
      const test = volume(0, mode);
      try {
        const result = test.invoke();
        expect(result.status, result.stdout + result.stderr).toBe(1);
        expect(test.currentCursor()).toBe(test.cursor);
        expect(result.stdout, result.stderr).toContain("# Infra tick refused");
        expect(test.report().complete).toBe(false);
        expect(test.report().anomalies[0].message).toContain(
          mode === "clock-budget" ? "time budget exhausted" : "API call budget exhausted",
        );
        expect(test.calls().some((row) => (row.endpoint ?? "").endsWith("/logs"))).toBe(false);
        if (mode === "failed-job-budget") {
          expect(test.report().evidence.requests).toBe(80);
          const calls = test.calls().filter((row) => Number.isSafeInteger(row.request));
          expect(calls).toHaveLength(80);
          expect(calls.at(-1).endpoint).toContain("/attempts/1/jobs?");
        }
        const split = test.report().windowSplit;
        expect(split.prefix.since).toBe(options.since);
        expect(split.remaining.since).toBe(split.prefix.until);
        expect(split.remaining.until).toBe(options.until);
        expect(Date.parse(split.prefix.until)).toBeGreaterThan(Date.parse(options.since));
        expect(Date.parse(split.prefix.until)).toBeLessThan(Date.parse(options.until));
        expect(result.stdout).toContain(`--until ${split.prefix.until}`);
      } finally {
        test.cleanup();
      }
    },
  );
  it.each([20, 30])("completes a %i-PR non-review window in one invocation", (count) => {
    const test = volume(count);
    try {
      const result = test.invoke();
      expect(result.status, result.stdout + result.stderr).toBe(0);
      expect(test.report()).toMatchObject({
        complete: true,
        until: options.until,
        // One of these finds none of this fixture's tracked runs: the created listing.
        evidence: { requests: 52, reviewQueries: 1, reviewPoints: 1 },
      });
      expect(
        test.report().reviewEvidence.map((row: any) => ({
          pr: row.pr,
          head: row.head,
          shared: row.shared,
          statements: row.statements.map((statement: any) => ({
            lead: statement.lead,
            head: statement.head,
            url: statement.url,
          })),
        })),
      ).toEqual(
        Array.from({ length: count }, (_, i) => ({
          pr: i + 1,
          head: SHA,
          shared: [".github/file-0.yml"],
          statements: [
            {
              lead: "tmt-lead",
              head: SHA,
              url: `https://github.com/pj-tmt/tmt/pull/${i + 1}#issuecomment-${i + 1}`,
            },
          ],
        })),
      );
      expect(JSON.parse(test.currentCursor()).until).toBe(options.until);
      expect(
        test.calls().filter((row) => row.endpoint === "graphql:InfraTickReviews"),
      ).toMatchObject([{ graphqlCost: 1, outcome: "success" }]);
      expect(test.calls().some((row) => /\/(?:pulls|issues)\/\d+/.test(row.endpoint ?? ""))).toBe(
        false,
      );
    } finally {
      test.cleanup();
    }
  });
  it("falls back only for the PR whose files need another page", () => {
    const test = volume(20, "pagination");
    try {
      const result = test.invoke();
      expect(result.status, result.stdout + result.stderr).toBe(0);
      expect(test.report()).toMatchObject({ complete: true, evidence: { requests: 56 } });
      const reads = test
        .calls()
        .filter((row) => /\/(?:pulls|issues)\/\d+/.test(row.endpoint ?? ""));
      expect(reads).toHaveLength(4);
      expect(reads.every((row) => /\/(?:pulls|issues)\/1(?:\/|$)/.test(row.endpoint))).toBe(true);
    } finally {
      test.cleanup();
    }
  });
  it.each([
    "overflow",
    "changed-head",
    "truncated",
    "cost",
    "unavailable",
    "corrupt",
    "hydration-budget",
  ])("refuses %s without advancing the cursor or claiming health", (mode) => {
    const test = volume(20, mode);
    try {
      const result = test.invoke();
      expect(result.status, result.stdout + result.stderr).toBe(1);
      expect(test.currentCursor()).toBe(test.cursor);
      expect(test.report().complete).toBe(false);
      expect(result.stdout).not.toContain("No anomalies");
      if (mode !== "corrupt")
        expect(test.report().anomalies[0]).toMatchObject(
          mode === "hydration-budget"
            ? { stage: "PR hydration", prCount: 50 }
            : { stage: "PR review", prCount: 20 },
        );
      if (mode === "hydration-budget") {
        expect(test.report().evidence.requests).toBe(51);
        expect(test.calls().some((row) => /\/pulls\/\d+$/.test(row.endpoint ?? ""))).toBe(false);
        expect(test.calls().some((row) => row.endpoint === "graphql:InfraTickReviews")).toBe(false);
      }
      if (mode === "overflow") expect(test.report().evidence.requests).toBe(80);
      if (mode === "cost")
        expect(
          test.calls().find((row) => row.endpoint === "graphql:InfraTickReviews"),
        ).toMatchObject({ graphqlCost: 21, outcome: "error" });
    } finally {
      test.cleanup();
    }
  });
  it("a retention failure after the cursor is written leaves the tick complete", () => {
    const test = volume(0);
    const elsewhere = mkdtempSync(path.join(os.tmpdir(), "tick-elsewhere-"));
    try {
      // The evidence directory is a link out of the output: pruning refuses it.
      symlinkSync(elsewhere, path.join(test.directory, "evidence"));
      const result = test.invoke();
      expect(result.status, result.stdout + result.stderr).toBe(0);
      const report = test.report();
      expect(report.complete).toBe(true);
      expect(report.retention).toEqual({ skipped: "Tick evidence is not a directory." });
      expect(JSON.parse(test.currentCursor()).until).toBe(options.until);
      expect(result.stdout).toContain(
        "Evidence retention skipped: Tick evidence is not a directory.",
      );
      expect(result.stdout).not.toContain("refused");
    } finally {
      test.cleanup();
      rmSync(elsewhere, { recursive: true, force: true });
    }
  });
  it("a complete tick prunes stale unreferenced evidence; a refused tick leaves every file", () => {
    const old = new Date(Date.now() - 72 * 60 * 60_000);
    const stale = (test: { directory: string }, name: string) => {
      const file = path.join(test.directory, "evidence", `${name.repeat(64)}.json`);
      mkdirSync(path.dirname(file), { recursive: true });
      writeFileSync(file, "{}\n");
      utimesSync(file, old, old);
      return file;
    };
    const refused = volume(0, "live-count-persistent-queued");
    try {
      const file = stale(refused, "e");
      expect(refused.invoke().status).toBe(1);
      expect(existsSync(file)).toBe(true);
      expect(refused.report().retention).toBeUndefined();
    } finally {
      refused.cleanup();
    }
    const complete = volume(0);
    try {
      const file = stale(complete, "e");
      const result = complete.invoke();
      expect(result.status, result.stdout + result.stderr).toBe(0);
      expect(existsSync(file)).toBe(false);
      const { retention } = complete.report();
      expect(retention).toMatchObject({ prunedFiles: 1, prunedBytes: 3 });
      // Everything this tick read is kept.
      expect(retention.keptFiles).toBe(complete.report().evidence.files.length);
      expect(result.stdout).toContain("Evidence retention: pruned 1 files (3 bytes)");
    } finally {
      complete.cleanup();
    }
  });
});

it("fetches the full REST comments only for a paginated PR, including an older head statement", () => {
  const api = fixture({
    open: [
      { id: 1, number: 1 },
      { id: 2, number: 2 },
    ],
    files: [{ filename: ".github/workflows/ci.yml" }],
    comments: Array.from({ length: 101 }, (_, i) => ({
      id: i + 1,
      body: i === 0 ? `Observed ${SHA}\nAgent: tmt-lead codex-sol-high` : `Note ${i}`,
      html_url: `https://github.com/pj-tmt/tmt/pull/1#issuecomment-${i + 1}`,
    })),
  });
  const reviews = api.reviews;
  api.reviews = (ids) =>
    reviews(ids).map((row, i) =>
      i === 0
        ? row
        : {
            ...row,
            comments: {
              totalCount: 0,
              pageInfo: { hasPreviousPage: false, hasNextPage: false },
              nodes: [],
            },
          },
    );
  const report = collectInfraTick(api, options);
  expect(report.complete).toBe(true);
  expect(report.reviewEvidence[0].statements[0]).toMatchObject({
    head: SHA,
    lead: "tmt-lead",
    url: "https://github.com/pj-tmt/tmt/pull/1#issuecomment-1",
  });
  const rest = api.calls.filter((endpoint) => /\/(?:pulls|issues)\/\d+/.test(endpoint));
  expect(rest).toHaveLength(4);
  expect(rest.every((endpoint) => /\/(?:pulls|issues)\/1(?:\/|$)/.test(endpoint))).toBe(true);
});

it.each(["comments", "files", "count", "repository", "duplicate"])(
  "refuses malformed batched %s evidence instead of treating it as pagination",
  (mode) => {
    const api = fixture({
      open: [{ id: 1, number: 1 }],
      files: [{ filename: ".github/workflows/ci.yml" }],
      comments: [{ id: 1, body: "Note" }],
    });
    const reviews = api.reviews;
    api.reviews = (ids) =>
      reviews(ids).map((row) => {
        if (mode === "comments") row.comments.nodes = [];
        if (mode === "files") row.files.nodes = [];
        if (mode === "count") row.changedFiles++;
        if (mode === "repository") row.repository.nameWithOwner = "foreign/repo";
        if (mode === "duplicate") {
          row.files.nodes.push(row.files.nodes[0]);
          row.files.totalCount++;
          row.changedFiles++;
        }
        return row;
      });
    expect(() => collectInfraTick(api, options)).toThrow(/Truncated|file count|identity|Duplicate/);
    expect(api.calls.some((endpoint) => /\/(?:pulls|issues)\/\d+/.test(endpoint))).toBe(false);
  },
);

it("admits exactly the two fixed read-only queries, counts review cost and rejects variable injection", () => {
  const cache = mkdtempSync(path.join(os.tmpdir(), "infra-tick-query-guard-"));
  const calls: string[][] = [],
    trace: unknown[] = [];
  const api = createTickClient({
    repository: options.repository,
    cache,
    trace: (row) => trace.push(row),
    execute: (_program, args) => {
      calls.push(args);
      return JSON.stringify(
        args.includes(`query=${REVIEW_QUERY}`)
          ? { data: { rateLimit: { cost: 2 }, nodes: [] } }
          : { data: { repository: { mergeQueue: { entries: { totalCount: 0 } } } } },
      );
    },
  });
  try {
    for (const ids of [
      ["@/private/credential"],
      ["PR_1) { mutation { unsafe } }"],
      ["PR_1", "PR_1"],
      Array.from({ length: 101 }, (_, i) => `PR_${i}`),
    ])
      expect(() => api.reviews(ids)).toThrow(/node|variables/);
    expect(calls).toHaveLength(0);
    api.reviews(["PR_1"]);
    api.queue();
    expect(api.evidence()).toMatchObject({
      requests: 2,
      queueQueries: 1,
      reviewQueries: 1,
      reviewPoints: 2,
    });
    expect(trace[0]).toMatchObject({ endpoint: "graphql:InfraTickReviews", graphqlCost: 2 });
    expect(calls[0]).toEqual([
      "api",
      "graphql",
      "--method",
      "POST",
      "-f",
      `query=${REVIEW_QUERY}`,
      "-F",
      "ids[]=PR_1",
    ]);
    expect(REVIEW_QUERY).not.toMatch(/\bmutation\b/);
    expect(() => api.reviews(["PR_2"])).toThrow("one review query");
    expect(() => api.queue()).toThrow("one queue query");
    expect(calls).toHaveLength(2);
  } finally {
    rmSync(cache, { recursive: true, force: true });
  }
});

it.each([undefined, 0, -1, 1.5, "1"])(
  "refuses invalid GraphQL cost %s before accepting review evidence",
  (cost) => {
    const cache = mkdtempSync(path.join(os.tmpdir(), "infra-tick-query-cost-"));
    const api = createTickClient({
      repository: options.repository,
      cache,
      execute: () => JSON.stringify({ data: { rateLimit: { cost }, nodes: [] } }),
    });
    try {
      expect(() => api.reviews(["PR_1"])).toThrow(/cost missing, invalid/);
      expect(api.evidence().requests).toBe(1);
    } finally {
      rmSync(cache, { recursive: true, force: true });
    }
  },
);

// Frozen n/u projection from #3857's 2026-10-19 live listing (20 rows).
// Original SHA-256: b6cef107a8b16ef3bc7858678ed195614f2d5c673975e53e9fd404f23b95e04d.
// IDs, node IDs and heads are synthetic fixture enrichment; order/timestamps are unchanged.
const nonMonotonicOpenSnapshot = [
  {
    n: 3856,
    u: "2026-10-19T03:00:08Z",
  },
  {
    n: 3849,
    u: "2026-10-19T02:57:30Z",
  },
  {
    n: 3827,
    u: "2026-10-19T02:41:53Z",
  },
  {
    n: 3855,
    u: "2026-10-19T02:52:07Z",
  },
  {
    n: 3843,
    u: "2026-10-19T01:40:35Z",
  },
  {
    n: 3693,
    u: "2026-10-19T01:36:47Z",
  },
  {
    n: 3356,
    u: "2026-10-19T01:08:28Z",
  },
  {
    n: 3780,
    u: "2026-10-18T14:31:11Z",
  },
  {
    n: 3096,
    u: "2026-10-18T13:39:28Z",
  },
  {
    n: 3692,
    u: "2026-10-18T13:39:27Z",
  },
  {
    n: 3653,
    u: "2026-10-18T13:39:26Z",
  },
  {
    n: 3673,
    u: "2026-10-18T13:39:25Z",
  },
  {
    n: 3674,
    u: "2026-10-18T04:08:55Z",
  },
  {
    n: 3675,
    u: "2026-10-18T03:55:10Z",
  },
  {
    n: 3702,
    u: "2026-10-18T03:43:27Z",
  },
  {
    n: 3610,
    u: "2026-10-18T03:42:24Z",
  },
  {
    n: 3694,
    u: "2026-10-18T03:31:14Z",
  },
  {
    n: 3633,
    u: "2026-10-18T02:02:01Z",
  },
  {
    n: 3102,
    u: "2026-10-17T20:54:37Z",
  },
  {
    n: 3655,
    u: "2026-10-17T17:36:05Z",
  },
];
it("includes the frozen non-monotonic PR listing without dropping a later eligible row", () => {
  const collect = (rows: typeof nonMonotonicOpenSnapshot, since: string) =>
    collectInfraTick(
      fixture({
        open: rows.map(({ n, u }) => ({ id: n, number: n, updated_at: u })),
        files: [{ filename: ".github/workflows/ci.yml" }],
      }),
      { ...options, since, until: "2026-10-19T03:05:45.491Z" },
    );
  const sorted = [...nonMonotonicOpenSnapshot].sort((a, b) => Date.parse(b.u) - Date.parse(a.u));
  expect(collect(sorted, "2026-10-19T01:38:29.018Z").complete).toBe(true);
  const report = collect(nonMonotonicOpenSnapshot, "2026-10-19T01:38:29.018Z");
  expect(report.complete).toBe(true);
  expect(report.reviewEvidence.map(({ pr }) => pr)).toContain(3855);
  // #3827 is older than this boundary; #3855, later on the same page, is eligible.
  expect(
    collect(nonMonotonicOpenSnapshot, "2026-10-19T02:45:00Z").reviewEvidence.map(({ pr }) => pr),
  ).toContain(3855);
});

describe("PR discovery membership and hydration boundaries", () => {
  const old = new Date(Date.parse(options.since) - 1000).toISOString();
  const pr = (id: number, updated_at = options.until) => ({
    id,
    number: id,
    node_id: `PR_${id}`,
    head: { sha: SHA },
    state: "open",
    updated_at,
  });
  it("accepts the same members reordered across pages and keeps a newer PR after a full old page", () => {
    const rows = Array.from({ length: 102 }, (_, i) => pr(i + 1, i < 100 ? old : options.until));
    const api = fixture({ open: rows, files: [{ filename: ".github/ci.yml" }] });
    const read = api.get;
    let pass = 0;
    api.get = (endpoint) => {
      const result = read(endpoint);
      if (!endpoint.includes("/pulls?state=open")) return result;
      const page = Number(new URL(`https://api.github.com/${endpoint}`).searchParams.get("page"));
      if (page === 1) pass++;
      const order = pass === 1 ? rows : [...rows].reverse();
      return order.slice((page - 1) * 100, page * 100);
    };
    const report = collectInfraTick(api, options);
    expect(report.complete).toBe(true);
    expect(report.reviewEvidence.map(({ pr }) => pr)).toEqual([101, 102]);
    expect(api.calls.filter((url) => url.includes("state=open"))).toHaveLength(4);
  });
  it.each(["added", "dropped", "shrunken page"])("refuses a %s member observation", (kind) => {
    const first = Array.from({ length: kind === "shrunken page" ? 100 : 2 }, (_, i) => pr(i + 1));
    const second = kind === "added" ? [...first, pr(999)] : first.slice(0, -1);
    const api = fixture({ open: first });
    const read = api.get;
    let pass = 0;
    api.get = (endpoint) => {
      const result = read(endpoint);
      if (!endpoint.includes("/pulls?state=open")) return result;
      const page = Number(new URL(`https://api.github.com/${endpoint}`).searchParams.get("page"));
      if (page === 1) pass++;
      return (pass === 1 ? first : second).slice((page - 1) * 100, page * 100);
    };
    expect(() => collectInfraTick(api, options)).toThrow("Changing recent PR listing.");
    expect(api.calls).not.toContain("graphql:InfraTickReviews");
  });
  it("refuses a repeated identity on a later page rather than deduplicating it", () => {
    const rows = Array.from({ length: 101 }, (_, i) => pr(i + 1));
    const api = fixture({ open: rows });
    const read = api.get;
    api.get = (endpoint) => {
      const result = read(endpoint);
      return endpoint.includes("/pulls?state=open") && endpoint.endsWith("page=2")
        ? [rows[0]]
        : result;
    };
    expect(() => collectInfraTick(api, options)).toThrow("Duplicate REST identity.");
    expect(api.calls).not.toContain("graphql:InfraTickReviews");
  });
  it("uses inclusive since, discards overlap locally, ignores issues and selects actual merge times", () => {
    const overlap = new Date(Date.parse(options.since) - 500).toISOString();
    const closed = [
      { ...pr(1, options.since), merged_at: options.since },
      { ...pr(2, overlap), merged_at: overlap },
      { ...pr(3), created_at: "2025-01-01T00:00:00Z", merged_at: old },
      { ...pr(4), pull_request: undefined, node_id: "I_4" },
      { ...pr(5), created_at: "2025-01-01T00:00:00Z", merged_at: options.until },
      { ...pr(6), merged_at: null },
    ].map((row) => ({ ...row, state: "closed" }));
    const api = fixture({ closed, files: [{ filename: ".github/ci.yml" }] });
    const read = api.get;
    let pass = 0;
    api.get = (endpoint) => {
      const result = read(endpoint);
      if (!endpoint.includes("/issues?state=closed")) return result;
      const query = new URL(`https://api.github.com/${endpoint}`).searchParams;
      expect(query.get("since")).toBe(new Date(Date.parse(options.since) - 1000).toISOString());
      expect(Array.isArray(result)).toBe(true);
      if (!Array.isArray(result)) throw Error("Expected issue fixture page");
      // Issues and pulls have different REST ids; node_id and number bind hydration.
      const projected = result.map((row: any) => ({ ...row, id: row.id + 1_000_000 }));
      return ++pass === 1 ? projected : projected.reverse();
    };
    const report = collectInfraTick(api, options);
    expect(report.complete).toBe(true);
    expect(report.reviewEvidence.map(({ pr }) => pr)).toEqual([1, 5]);
    expect(
      api.calls
        .filter((url) => /\/pulls\/\d+$/.test(url))
        .map((url) => Number(url.split("/").at(-1))),
    ).toEqual([1, 5]);
  });
  it("reads only the merges inside the interval, so a shorter interval costs less", () => {
    const middle = new Date(
      (Date.parse(options.since) + Date.parse(options.until)) / 2,
    ).toISOString();
    const closed = [
      { ...pr(1), state: "closed", merged_at: options.since },
      { ...pr(2), state: "closed", merged_at: options.until },
      { ...pr(3), state: "closed", merged_at: null },
    ];
    const hydrated = (until: string) => {
      const api = fixture({ closed, files: [{ filename: ".github/ci.yml" }] });
      expect(collectInfraTick(api, { ...options, until }).complete).toBe(true);
      return api.calls
        .filter((url) => /\/pulls\/\d+$/.test(url))
        .map((url) => url.split("/").at(-1));
    };
    expect(hydrated(options.until)).toEqual(["1", "2"]);
    expect(hydrated(middle)).toEqual(["1"]);
  });
  it.each([76, 77])(
    "reserves all H reads plus the review batch with %i calls already spent",
    (used) => {
      const base = fixture({
        closed: [1, 2, 3].map((id) => ({ ...pr(id), state: "closed", merged_at: options.until })),
      });
      const api = { ...base, evidence: () => ({ requests: used }) };
      if (used === 76) {
        expect(collectInfraTick(api, options).complete).toBe(true);
        expect(api.calls.filter((url) => /\/pulls\/\d+$/.test(url))).toHaveLength(3);
        expect(api.calls).toContain("graphql:InfraTickReviews");
      } else {
        expect(() => collectInfraTick(api, options)).toThrow(
          "stage=PR hydration; PRs=3; H=3; required=4; remaining=3",
        );
        expect(api.calls.some((url) => /\/pulls\/\d+$/.test(url))).toBe(false);
        expect(api.calls).not.toContain("graphql:InfraTickReviews");
      }
    },
  );
  it("refuses a closed candidate reopened during hydration", () => {
    const api = fixture({ closed: [{ ...pr(1), state: "closed", merged_at: options.until }] });
    const read = api.get;
    api.get = (endpoint) =>
      /\/pulls\/1$/.test(endpoint) ? { ...read(endpoint), state: "open" } : read(endpoint);
    expect(() => collectInfraTick(api, options)).toThrow(
      "Changing closed PR candidate identity or state.",
    );
  });
  it("retains the exact-head refusal between hydration and the review batch", () => {
    const api = fixture({ closed: [{ ...pr(1), state: "closed", merged_at: options.until }] });
    const reviews = api.reviews;
    api.reviews = (ids) => reviews(ids).map((row) => ({ ...row, headRefOid: "b".repeat(40) }));
    expect(() => collectInfraTick(api, options)).toThrow(
      "PR head changed while reading review evidence.",
    );
  });
});

describe("local CI watcher heartbeat (#4872)", () => {
  const heartbeatPath = "/private/fixture/ci-watch/heartbeat.json";
  const at = Date.parse(options.until);
  const collect = (heartbeat: unknown, error?: string) => {
    const api = fixture();
    const report = collectInfraTick(api, {
      ...options,
      local: { ...options.local, watcherHeartbeat: { path: heartbeatPath, heartbeat, error } },
    } as TickOptions);
    return { api, report };
  };
  it("keeps a fresh heartbeat quiet without adding API calls", () => {
    const baselineApi = fixture();
    const baseline = collectInfraTick(baselineApi, options);
    const { api, report } = collect({ updatedAt: options.until, status: "ok", coverageGaps: [] });
    expect(report.anomalies).toEqual(baseline.anomalies);
    expect(api.calls).toEqual(baselineApi.calls);
  });
  it("uses local observation time for a historical tick API window", () => {
    const checkedAt = "2026-10-24T13:00:00Z";
    const report = collectInfraTick(fixture(), {
      ...options,
      local: {
        ...options.local,
        watcherHeartbeat: {
          path: heartbeatPath,
          checkedAt,
          heartbeat: { updatedAt: checkedAt, status: "ok" },
        },
      },
    });
    expect(report.anomalies).toEqual([]);
  });
  it.each([
    [{ updatedAt: "invalid", status: "ok" }, "invalid heartbeat timestamp"],
    [
      { updatedAt: new Date(at + 1000).toISOString(), status: "ok" },
      "heartbeat timestamp is in the future",
    ],
    [{ updatedAt: options.until, status: "error" }, "heartbeat status: error"],
    [
      { updatedAt: options.until, status: "ok", coverageGaps: [{}] },
      "invalid heartbeat coverage gaps",
    ],
  ])("keeps malformed, future or error evidence visible as one anomaly", (heartbeat, reason) => {
    expect(collect(heartbeat).report.anomalies).toEqual([
      expect.objectContaining({ kind: "CI failure watcher unhealthy", reason }),
    ]);
  });
  it("reports a two-hour-one-minute stale heartbeat with its last timestamp", () => {
    const updatedAt = new Date(at - 121 * 60_000).toISOString();
    const { report } = collect({ updatedAt, status: "ok" });
    expect(report.anomalies).toEqual([
      expect.objectContaining({
        kind: "CI failure watcher unhealthy",
        path: heartbeatPath,
        updatedAt,
        reason: "heartbeat stale",
      }),
    ]);
    expect(report.complete).toBe(true);
  });
  it("reports a missing heartbeat without inventing its last timestamp", () => {
    const { report } = collect(undefined, "ENOENT");
    expect(report.anomalies).toEqual([
      expect.objectContaining({
        kind: "CI failure watcher unhealthy",
        path: heartbeatPath,
        updatedAt: null,
        reason: "heartbeat unavailable: ENOENT",
      }),
    ]);
    expect(renderInfraTick(report)).toContain("CI failure watcher unhealthy");
  });
  it("reports a current coverage-gap note even when the heartbeat is fresh", () => {
    const checkedAt = "2026-10-24T13:00:00Z";
    const gap = {
      updatedAt: "2026-10-24T12:59:00Z",
      message: "cursor backlog before the 24 h lookback is unknown",
    };
    const report = collectInfraTick(fixture(), {
      ...options,
      local: {
        ...options.local,
        watcherHeartbeat: {
          path: heartbeatPath,
          checkedAt,
          heartbeat: { updatedAt: checkedAt, status: "ok", coverageGaps: [gap] },
        },
      },
    });
    expect(report.anomalies).toEqual([
      expect.objectContaining({
        kind: "CI failure watcher coverage gap",
        updatedAt: checkedAt,
        coverageGaps: [gap],
      }),
    ]);
    expect(report.complete).toBe(true);
  });
  it("keeps REST queue failure incomplete alongside a local heartbeat anomaly", () => {
    const report = collectInfraTick(
      fixture({ queue: { totalCount: 1, pageInfo: { hasNextPage: false }, nodes: [] } }),
      {
        ...options,
        local: { ...options.local, watcherHeartbeat: { path: heartbeatPath, error: "ENOENT" } },
      } as TickOptions,
    );
    expect(report.complete).toBe(false);
    expect(report.anomalies.map((a) => a.kind)).toContain("queue coverage unavailable");
    expect(report.anomalies.map((a) => a.kind)).toContain("CI failure watcher unhealthy");
    expect(renderInfraTick(report)).toContain(
      "INCOMPLETE: queue coverage unavailable; cursor not advanced",
    );
  });
});

describe("tick evidence and call-log retention (#5040)", () => {
  const now = Date.parse("2026-10-26T00:00:00Z");
  const hours = (count: number) => new Date(now - count * 60 * 60_000);
  function fixture() {
    const output = mkdtempSync(path.join(os.tmpdir(), "tick-retention-"));
    const evidence = path.join(output, "evidence");
    mkdirSync(evidence);
    const put = (name: string, ageHours: number, bytes = 10) => {
      const file = path.join(evidence, name);
      writeFileSync(file, "x".repeat(bytes));
      utimesSync(file, hours(ageHours), hours(ageHours));
      return file;
    };
    return {
      output,
      evidence,
      put,
      cleanup: () => rmSync(output, { recursive: true, force: true }),
    };
  }
  const name = (char: string) => `${char.repeat(64)}.json`;

  it("keeps recent, cursor-referenced and used files, and only ever removes generated regular files", () => {
    const test = fixture();
    try {
      const old = test.put(name("a"), 72);
      const recent = test.put(name("b"), 1);
      const referenced = test.put(name("c"), 72);
      const used = test.put(name("d"), 72);
      writeFileSync(
        path.join(test.output, "cursor.json"),
        JSON.stringify({ logHash: "c".repeat(64) }),
      );
      const foreign = test.put("notes.json", 72);
      const outside = path.join(test.output, "outside.json");
      writeFileSync(outside, "keep");
      utimesSync(outside, hours(72), hours(72));
      const link = path.join(test.evidence, name("f"));
      symlinkSync(outside, link);
      const counts = pruneTickEvidence(test.output, { keep: [used], now });
      expect(counts).toEqual({ prunedFiles: 1, prunedBytes: 10, keptFiles: 3, keptBytes: 30 });
      expect(existsSync(old)).toBe(false);
      for (const file of [recent, referenced, used, foreign, outside, link])
        expect(existsSync(file), file).toBe(true);
      expect(existsSync(path.join(test.output, "cursor.json"))).toBe(true);
      // A second run has nothing left to remove.
      expect(pruneTickEvidence(test.output, { keep: [used], now }).prunedFiles).toBe(0);
    } finally {
      test.cleanup();
    }
  });

  it("removes the oldest unprotected recent files while the total exceeds the byte cap", () => {
    const test = fixture();
    try {
      const oldest = test.put(name("1"), 30, 40);
      const middle = test.put(name("2"), 20, 40);
      const newest = test.put(name("3"), 10, 40);
      const pinned = test.put(name("4"), 40, 40);
      const counts = pruneTickEvidence(test.output, { keep: [pinned], now, maxBytes: 100 });
      expect(counts).toEqual({ prunedFiles: 2, prunedBytes: 80, keptFiles: 2, keptBytes: 80 });
      expect([oldest, middle, newest, pinned].map((file) => existsSync(file))).toEqual([
        false,
        false,
        true,
        true,
      ]);
    } finally {
      test.cleanup();
    }
  });

  it("refuses an evidence directory that is a link out of the output", () => {
    const test = fixture();
    const elsewhere = mkdtempSync(path.join(os.tmpdir(), "tick-elsewhere-"));
    try {
      rmSync(test.evidence, { recursive: true });
      symlinkSync(elsewhere, test.evidence);
      writeFileSync(path.join(elsewhere, name("a")), "x");
      utimesSync(path.join(elsewhere, name("a")), hours(72), hours(72));
      expect(() => pruneTickEvidence(test.output, { now })).toThrow();
      expect(existsSync(path.join(elsewhere, name("a")))).toBe(true);
    } finally {
      test.cleanup();
      rmSync(elsewhere, { recursive: true, force: true });
    }
  });

  it("bounds calls.jsonl to the last day of invocations and a line cap", () => {
    const test = fixture();
    try {
      const file = path.join(test.output, "calls.jsonl");
      const line = (until: string, request: number) =>
        JSON.stringify({ invocation: `${until}:42`, request }) + "\n";
      writeFileSync(
        file,
        line("2026-10-24T00:00:00.000Z", 1) +
          "not json\n" +
          line("2026-10-25T06:00:00.000Z", 2) +
          line("2026-10-25T23:00:00.000Z", 3) +
          line("2026-10-25T23:00:00.000Z", 4),
      );
      boundCallLog(file, "2026-10-26T00:00:00.000Z");
      const kept = () =>
        readFileSync(file, "utf8")
          .trim()
          .split("\n")
          .map((row) => JSON.parse(row).request);
      expect(kept()).toEqual([2, 3, 4]);
      boundCallLog(file, "2026-10-26T00:00:00.000Z", { maxLines: 2 });
      expect(kept()).toEqual([3, 4]);
    } finally {
      test.cleanup();
    }
  });
});
