// Repository state -> existing Project items. No release, issue or membership mutation.
import { appendFileSync, readFileSync } from 'node:fs';
import { spawnSync } from 'node:child_process';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { productOfTag, productOfComponent, archivePrefix } from './native-release-policy.mjs';
import { compareVersions, versionOfTag } from './release-versions.mjs';
import { readReleaseSourceAtRef } from './release-source-at-ref.mjs';
import { retryReleaseRead } from './release-read-retry.mjs';
import { runPackedCommand } from './packed-command.mjs';
import { ownerOf, parseComponentMap, releasedComponentsForPath } from './ci-scope.mjs';

export const PROJECT_ID = 'PVT_kwDOFBKkD84BlZ_A';
// At 4,000 Project items and the measured unresolved share (~20%), plan for 40
// Project pages + about 33 closing-PR batches. Exact lookups, retries and writes still share 200.
export const LIMITS = {
  graphql: 200,
  projectItems: 4000,
  closingPages: 30,
  prs: 2000,
  batch: 25,
  releaseBatches: 30,
};
const PROJECT_PAGE_SIZE = 100;
const PROJECT_PAGE_HEADROOM = 2;
const maxProjectPages = Math.ceil(LIMITS.projectItems / PROJECT_PAGE_SIZE);
const recovery =
  'Run a full project-release.yml dry run; resolve incomplete evidence before retrying.';
const chunks = (rows, size = LIMITS.batch) =>
  Array.from({ length: Math.ceil(rows.length / size) }, (_, i) =>
    rows.slice(i * size, (i + 1) * size)
  );
const quote = JSON.stringify;

function requireReadBudget(api, requests, phase) {
  const remaining = LIMITS.graphql - api.counts.graphql;
  if (requests > remaining)
    throw new Error(
      `${phase} needs ${requests} more GraphQL requests, only ${remaining} remain. ${recovery}`
    );
}

export function releaseIdentity(tag) {
  const product = productOfTag(tag);
  if (!product) return undefined;
  const version = versionOfTag(tag, product);
  try {
    compareVersions(version, version);
    if (product === 'cli' && compareVersions(version, '5.0.0-alpha.0') < 0) return undefined;
  } catch {
    return undefined;
  }
  return { product, version, label: `${archivePrefix(product)} ${version}` };
}

function recordedLabels(item) {
  const labels = new Map();
  for (const line of (item.released?.text || '').split('\n')) {
    const match = /^(tmt-[a-z0-9-]+) (\S+)$/.exec(line);
    if (!match) continue;
    const [, name, version] = match;
    const identity = releaseIdentity(`${name === 'tmt-cli' ? '' : `${name}-`}v${version}`);
    if (identity?.label === line) labels.set(identity.product, line);
  }
  return labels;
}

/** A hard budget counts every attempt; only timeout/5xx reads receive bounded retries. */
export function githubApi({ appToken, repository, spawn = spawnSync, sleep }) {
  if (!appToken)
    throw new Error(
      'RELEASE_APP_TOKEN is missing; mint the release App installation token before running the updater.'
    );
  if (!/^[\w.-]+\/[\w.-]+$/.test(repository)) throw new Error('Invalid repository.');
  const counts = { graphql: 0 };
  const points = { cost: 0, remaining: null };
  const invoke = (query) => {
    if (counts.graphql >= LIMITS.graphql)
      throw new Error(`GraphQL request budget exceeded. ${recovery}`);
    counts.graphql++;
    const args = ['api', 'graphql', '--input', '-'];
    const result = spawn('gh', args, {
      input: JSON.stringify({ query }),
      encoding: 'utf8',
      timeout: 30_000,
      maxBuffer: 16 * 1024 * 1024,
      env: {
        ...process.env,
        GH_TOKEN: appToken,
      },
    });
    let data;
    try {
      data = JSON.parse(result.stdout);
    } catch {
      /* Transport errors may have no JSON body. */
    }
    const rateLimit = data?.data?.rateLimit;
    const validRateLimit =
      Number.isSafeInteger(rateLimit?.cost) &&
      rateLimit.cost >= 0 &&
      Number.isSafeInteger(rateLimit?.remaining) &&
      rateLimit.remaining >= 0;
    // Preserve reported cost even when GitHub also returns a partial-query error.
    if (validRateLimit) {
      points.cost += rateLimit.cost;
      points.remaining = rateLimit.remaining;
    }
    const transportFailed = result.error || result.status !== 0 || data === undefined;
    const transientRead = Boolean(
      transportFailed &&
      (result.error?.code === 'ETIMEDOUT' || /\bHTTP 5\d\d\b/i.test(String(result.stderr ?? '')))
    );
    const details = `status=${result.status ?? 'none'}, code=${result.error?.code ?? 'none'}, signal=${result.signal ?? 'none'}; error=${String(result.error?.message ?? 'none').slice(-1024)}; stderr tail: ${String(result.stderr ?? '').slice(-2048) || '(empty)'}`;
    if (data?.errors?.length && !transientRead) {
      throw new Error(
        `GitHub GraphQL rejected the request: ${data.errors.map((error) => error.message).join('; ')}. ${details}. ${recovery}`
      );
    }
    if (transportFailed)
      throw Object.assign(new Error(`GitHub GraphQL request failed: ${details}. ${recovery}`), {
        transientRead,
      });
    if (query.startsWith('query') && !validRateLimit)
      throw new Error('GraphQL read omitted valid rate-limit cost/remaining evidence.');
    return data.data;
  };
  return {
    counts,
    points,
    graphql: (query) =>
      query.startsWith('query')
        ? retryReleaseRead(() => invoke(query), {
            label: 'GitHub GraphQL read',
            retryIf: (failure) => failure.transientRead === true,
            sleep,
          })
        : invoke(query),
    reserve: (requests) => {
      if (counts.graphql + requests > LIMITS.graphql)
        throw new Error(`Insufficient GraphQL budget before writes. ${recovery}`);
    },
  };
}

function nextCursor(connection) {
  if (!connection?.pageInfo || !Array.isArray(connection.nodes))
    throw new Error('Incomplete GraphQL connection.');
  if (!connection.pageInfo.hasNextPage) return null;
  if (!connection.pageInfo.endCursor) throw new Error('Missing pagination cursor.');
  return connection.pageInfo.endCursor;
}

function readReleaseTags(api, repository, tags) {
  requireReadBudget(api, 1, `Exact release batch (${tags.length} tags)`);
  const [owner, name] = repository.split('/');
  const fields = tags.map(
    (tag, i) => `r${i}:release(tagName:${quote(tag)}){tagName isDraft publishedAt}`
  );
  const data = api.graphql(
    `query{rateLimit{cost remaining} repository(owner:${quote(owner)},name:${quote(name)}){${fields.join(' ')}}}`
  );
  return tags.map((tag, i) => {
    if (!data?.repository || !Object.hasOwn(data.repository, `r${i}`))
      throw new Error(`Incomplete exact release response for ${tag}.`);
    const row = data.repository[`r${i}`];
    if (row === null) return null;
    if (row?.tagName !== tag || typeof row.isDraft !== 'boolean')
      throw new Error(`Mismatched exact release response for ${tag}.`);
    if (row.isDraft) return null;
    const published = Date.parse(row.publishedAt);
    if (!Number.isFinite(published)) throw new Error(`Missing publication time for ${tag}.`);
    return published;
  });
}

export function readProject(api, projectId = PROJECT_ID) {
  let cursor = null;
  const items = new Map();
  const seen = new Set();
  let allowance;
  for (let page = 1; ; page++) {
    requireReadBudget(api, 1, `Project page ${page}`);
    const data = api.graphql(
      `query{rateLimit{cost remaining} node(id:${quote(projectId)}){... on ProjectV2{id fields(first:100){nodes{... on ProjectV2Field{id name dataType} ... on ProjectV2SingleSelectField{id name options{id name}}} pageInfo{hasNextPage endCursor}} items(first:${PROJECT_PAGE_SIZE},after:${quote(cursor)}){totalCount nodes{id content{__typename ... on Issue{id number url state repository{nameWithOwner} labels(first:20){nodes{name} pageInfo{hasNextPage endCursor}}}} status:fieldValueByName(name:"Status"){... on ProjectV2ItemFieldSingleSelectValue{name}} released:fieldValueByName(name:"Released in"){... on ProjectV2ItemFieldTextValue{text}}} pageInfo{hasNextPage endCursor}}}}}`
    );
    if (!data?.node || nextCursor(data.node.fields))
      throw new Error('Missing project or incomplete field schema.');
    const fields = data.node.fields.nodes;
    const connection = data.node.items;
    cursor = nextCursor(connection);
    const total = connection.totalCount;
    if (!Number.isSafeInteger(total) || total < 0)
      throw new Error('Missing or invalid Project item count.');
    const pages = Math.max(1, Math.ceil(total / PROJECT_PAGE_SIZE));
    const label = `Project has ${total} items (${pages} pages)`;
    if (total > LIMITS.projectItems)
      throw new Error(
        `${label}; ceiling is ${LIMITS.projectItems} items (${maxProjectPages} pages). ${recovery}`
      );
    if (page === 1) {
      allowance = Math.min(maxProjectPages, pages + PROJECT_PAGE_HEADROOM);
      requireReadBudget(api, allowance - 1, `${label}, allowing ${allowance} pages with headroom`);
    }
    if (pages > allowance || (cursor && page >= allowance))
      throw new Error(`${label}; pagination exceeded the ${allowance}-page allowance. ${recovery}`);
    for (const row of connection.nodes) {
      if (!row?.id) throw new Error('Incomplete Project item.');
      if (seen.has(row.id))
        throw new Error(`Duplicate Project item over ${page} pages: ${row.id}.`);
      seen.add(row.id);
      if (row.content?.__typename === 'Issue') {
        if (
          !row.content.id ||
          !row.content.url ||
          !row.content.repository?.nameWithOwner ||
          !['OPEN', 'CLOSED'].includes(row.content.state)
        )
          throw new Error('Incomplete Project issue.');
        if (
          nextCursor(row.content.labels) ||
          row.content.labels.nodes.some((label) => typeof label?.name !== 'string')
        )
          throw new Error('Incomplete issue labels; refusing to risk updating an epic tracker.');
        items.set(row.content.id, row);
      }
    }
    if (!cursor) {
      if (seen.size !== total)
        throw new Error(`${label}; read ${seen.size} distinct items in ${page} pages. ${recovery}`);
      const status = fields.find((f) => f.name === 'Status' && f.options);
      const released = fields.find((f) => f.name === 'Released in' && f.dataType === 'TEXT');
      const options = Object.fromEntries((status?.options || []).map((o) => [o.name, o.id]));
      if (!status || !released || ['Merged', 'Released', 'Done'].some((name) => !options[name]))
        throw new Error(
          'Project requires Status= Merged, Released, Done and a Released in text field.'
        );
      return {
        projectId,
        items,
        statusId: status.id,
        releasedId: released.id,
        options,
        pages: page,
        totalItems: total,
      };
    }
  }
}

/** GitHub's closing relationship is authoritative, not notes, titles or issue text. */
export function readClosingPrs(api, items, repository) {
  const issues = new Map();
  const prs = new Map();
  const batches = chunks(items);
  requireReadBudget(api, batches.length, `Closing PR discovery for ${items.length} issues`);
  for (const batch of batches) {
    let pending = batch.map((item) => ({ id: item.content.id, cursor: null }));
    for (let page = 0; pending.length && page < LIMITS.closingPages; page++) {
      const fields = pending
        .map(
          ({ id, cursor }, i) =>
            `i${i}:node(id:${quote(id)}){... on Issue{id state closedByPullRequestsReferences(first:10,after:${quote(cursor)},includeClosedPrs:true){nodes{id number merged mergeCommit{oid} repository{nameWithOwner}} pageInfo{hasNextPage endCursor}}}}`
        )
        .join('\n');
      const data = api.graphql(`query{rateLimit{cost remaining} ${fields}}`);
      const more = [];
      pending.forEach(({ id }, i) => {
        const issue = data[`i${i}`];
        if (issue?.id !== id || issue.state !== 'CLOSED')
          throw new Error('Issue disappeared or reopened during discovery; rerun the sweep.');
        const connection = issue.closedByPullRequestsReferences;
        const cursor = nextCursor(connection);
        const closing = issues.get(id) || new Set();
        for (const pr of connection.nodes) {
          if (!pr?.id || typeof pr.merged !== 'boolean') throw new Error('Incomplete closing PR.');
          if (!pr.merged) continue;
          if (
            pr.repository?.nameWithOwner.toLowerCase() !== repository.toLowerCase() ||
            !/^[a-f0-9]{40}$/.test(pr.mergeCommit?.oid || '')
          )
            throw new Error(`Missing same-repository merge evidence for closing PR #${pr.number}.`);
          prs.set(pr.id, pr);
          closing.add(pr.id);
        }
        issues.set(id, closing);
        if (cursor) more.push({ id, cursor });
      });
      if (prs.size > LIMITS.prs) throw new Error(`Closing PR cap reached. ${recovery}`);
      pending = more;
    }
    if (pending.length) throw new Error(`Closing PR pagination cap reached. ${recovery}`);
  }
  return { issues, prs };
}

/** Local full-history git supplies merged paths and ancestry; no per-commit API fan-out. */
export function gitEvidence({ cwd = process.cwd(), spawn = spawnSync } = {}) {
  const git = (args) => {
    const result = spawn('git', args, {
      cwd,
      encoding: 'utf8',
      timeout: 30_000,
      maxBuffer: 32 * 1024 * 1024,
    });
    if (result.error || result.status !== 0)
      throw new Error(`Git evidence failed: git ${args.join(' ')}`);
    return result.stdout;
  };
  if (git(['rev-parse', '--is-shallow-repository']).trim() !== 'false')
    throw new Error('Release tracking requires full git history and tags.');
  return {
    paths: (sha) => {
      if (!/^[a-f0-9]{40}$/.test(sha)) throw new Error('Invalid merge commit.');
      // First-parent delta is the change actually merged, including both sides of renames.
      return git(['diff', '--name-only', '--no-renames', '-z', `${sha}^1`, sha, '--'])
        .split('\0')
        .filter(Boolean);
    },
    containingTags: (sha) => {
      if (!/^[a-f0-9]{40}$/.test(sha)) throw new Error('Invalid merge commit.');
      return new Set(git(['tag', '--contains', sha]).split('\n').filter(Boolean));
    },
  };
}

export function affectedProducts(paths, map, workspace) {
  const products = new Set(),
    unpublished = new Set();
  for (const path of paths) {
    const name = ownerOf(path, map);
    const component = map.components.find((entry) => entry.name === name);
    if (!component) throw new Error(`No component owns ${path}.`);
    if (
      component.neverShippedPaths.some(({ root }) => path === root || path.startsWith(`${root}/`))
    )
      continue;
    if (component.releaseStatus === 'never') continue;
    // Linked private leaves ship through their consumers; parked products retain their own identity.
    const owners = new Set([
      ...component.releaseConsumers,
      ...releasedComponentsForPath(path, map, workspace).map((entry) => entry.name),
    ]);
    if (component.package || !owners.size) owners.add(name);
    for (const owner of owners) {
      try {
        products.add(productOfComponent(owner));
      } catch {
        unpublished.add(owner);
      }
    }
  }
  return { products: [...products].sort(), unpublished: [...unpublished].sort() };
}

function compareTags(left, right) {
  return (
    compareVersions(releaseIdentity(left).version, releaseIdentity(right).version) ||
    left.localeCompare(right)
  );
}

function validatePublicationOrder(seen) {
  const products = Map.groupBy(
    [...seen.entries()].filter(([, date]) => date !== null),
    ([tag]) => releaseIdentity(tag).product
  );
  for (const entries of products.values()) {
    entries.sort(([left], [right]) => compareTags(left, right));
    for (let i = 1; i < entries.length; i++) {
      const [previous, earlier] = entries[i - 1];
      const [current, later] = entries[i];
      if (earlier > later || (earlier === later && previous.localeCompare(current) > 0))
        throw new Error(
          `Release publication order contradicts version order: ${previous} and ${current}.`
        );
    }
  }
}

function firstPublished(chains, lookup) {
  const seen = new Map();
  let batches = 0;
  let pending = chains;
  while (pending.length) {
    const needed = new Set();
    const lookahead = [];
    pending = pending.filter((chain) => {
      while (chain.index < chain.tags.length && seen.has(chain.tags[chain.index])) {
        const tag = chain.tags[chain.index++];
        if (seen.get(tag) !== null) {
          chain.selected = tag;
          return false;
        }
      }
      if (chain.index === chain.tags.length) return false;
      needed.add(chain.tags[chain.index]);
      // Usually one candidate per chain suffices. When it did not, fill spare batch slots.
      if (chain.index > 0)
        lookahead.push(...chain.tags.slice(chain.index + 1, chain.index + LIMITS.batch));
      return true;
    });
    if (!needed.size) break;
    for (const tag of lookahead) {
      if (needed.size >= LIMITS.batch) break;
      if (!seen.has(tag)) needed.add(tag);
    }
    for (const batch of chunks([...needed])) {
      if (++batches > LIMITS.releaseBatches)
        throw new Error(
          `Exact release lookup cap reached (${LIMITS.releaseBatches} batches). ${recovery}`
        );
      const rows = lookup(batch);
      if (rows.length !== batch.length) throw new Error('Incomplete exact release batch.');
      batch.forEach((tag, i) => seen.set(tag, rows[i]));
    }
    validatePublicationOrder(seen);
  }
}

export function deriveEvidence(items, closing, lookup, git, map, workspace) {
  const merged = new Map();
  for (const [id, pr] of closing.prs) {
    const sha = pr.mergeCommit.oid;
    const paths = git.paths(sha);
    merged.set(id, {
      ...affectedProducts(paths, map, workspace),
      empty: !paths.length,
      tags: git.containingTags(sha),
    });
  }
  const deliveries = items.map((item) => {
    const ids = [...closing.issues.get(item.content.id)];
    const requirements = new Map(),
      waiting = new Set();
    for (const id of ids) {
      const pr = merged.get(id);
      if (pr.empty) waiting.add('Merge has no changed paths');
      for (const owner of pr.unpublished) waiting.add(`No publication policy: ${owner}`);
      for (const product of pr.products) {
        const tags = requirements.get(product) || [];
        tags.push(pr.tags);
        requirements.set(product, tags);
      }
    }
    const recorded = recordedLabels(item);
    const chains = [...requirements]
      .sort(([a], [b]) => a.localeCompare(b))
      .map(([product, [first, ...rest]]) => ({
        product,
        label: recorded.get(product),
        tags: recorded.has(product)
          ? []
          : [...first]
              .filter(
                (tag) =>
                  releaseIdentity(tag)?.product === product && rest.every((tags) => tags.has(tag))
              )
              .sort(compareTags),
        index: 0,
      }));
    return { item, ids, waiting, chains };
  });
  firstPublished(
    deliveries.flatMap(({ chains }) => chains),
    lookup
  );
  const evidence = new Map();
  for (const { item, ids, waiting, chains } of deliveries) {
    const labels = [];
    for (const { product, label, selected } of chains) {
      if (label) labels.push(label);
      else if (selected) labels.push(releaseIdentity(selected).label);
      else waiting.add(`Awaiting ${product}`);
    }
    const parked = map.components
      .filter((component) => component.releaseStatus === 'parked')
      .map((component) => {
        let reason = `No publication policy: ${component.name}`;
        try {
          reason = `Awaiting ${productOfComponent(component.name)}`;
        } catch {
          // Unregistered parked products retain their component identity.
        }
        return { ...component, reason };
      })
      .filter((component) => waiting.has(component.reason));
    const parkedReasons = new Set(parked.map((component) => component.reason));
    const onlyParked =
      waiting.size > 0 && [...waiting].every((reason) => parkedReasons.has(reason));
    const parkedNotes = onlyParked
      ? parked
          .sort((a, b) => a.name.localeCompare(b.name))
          .map((component) => {
            const product = component.name
              .replace(/^tmt-/, '')
              .replace(/^./, (letter) => letter.toUpperCase());
            return `ships with the first ${product} release`;
          })
      : [];
    const noRelease = chains.length === 0 && waiting.size === 0;
    evidence.set(item.content.id, {
      status:
        !ids.length || noRelease || onlyParked ? 'Done' : waiting.size ? 'Merged' : 'Released',
      text: [...labels, ...parkedNotes].join('\n'),
      prs: ids.map((id) => closing.prs.get(id).number),
      waiting: [...waiting].sort(),
    });
  }
  return evidence;
}

/** Plan both owned fields for issues whose release evidence is incomplete. */
export function planUpdates(evidence, project) {
  const rows = [];
  for (const [id, planned] of evidence) {
    const item = project.items.get(id);
    if (!item) throw new Error(`Project item disappeared: ${id}.`);
    const current = { status: item.status?.name || '', text: item.released?.text || '' };
    if (current.status && !project.options[current.status])
      throw new Error(`Unknown status for ${item.content.url}.`);
    if (planned.text.length > 10_000) throw new Error('Released in text limit reached.');
    rows.push({
      itemId: item.id,
      issue: item.content.url,
      current,
      ...planned,
      writeText: current.text !== planned.text,
      writeStatus: current.status !== planned.status,
    });
  }
  return { rows, changes: rows.filter((row) => row.writeText || row.writeStatus) };
}

export function applyUpdates(api, project, plan, dryRun) {
  const status = plan.changes.filter((row) => row.writeStatus);
  const batches = [
    // Correct false Released claims before replacing their evidence.
    ...chunks(status.filter((row) => row.status !== 'Released')).map((rows) => ({
      rows,
      field: 'status',
    })),
    ...chunks(plan.changes.filter((row) => row.writeText)).map((rows) => ({ rows, field: 'text' })),
    ...chunks(status.filter((row) => row.status === 'Released')).map((rows) => ({
      rows,
      field: 'status',
    })),
  ];
  api.reserve(batches.length + (plan.changes.length ? maxProjectPages : 0));
  if (dryRun) return;
  for (const { rows, field } of batches) {
    const mutations = rows
      .map((row, i) => {
        const common = `projectId:${quote(project.projectId)},itemId:${quote(row.itemId)},fieldId:${quote(field === 'text' ? project.releasedId : project.statusId)}`;
        if (field === 'text' && !row.text)
          return `u${i}:clearProjectV2ItemFieldValue(input:{${common}}){projectV2Item{id}}`;
        const value =
          field === 'text'
            ? `text:${quote(row.text)}`
            : `singleSelectOptionId:${quote(project.options[row.status])}`;
        return `u${i}:updateProjectV2ItemFieldValue(input:{${common},value:{${value}}}){projectV2Item{id}}`;
      })
      .join('\n');
    const result = api.graphql(`mutation{${mutations}}`);
    rows.forEach((row, i) => {
      if (result[`u${i}`]?.projectV2Item?.id !== row.itemId)
        throw new Error('Incomplete Project mutation response.');
    });
  }
}

export function reconcile({
  api,
  repository,
  dryRun,
  projectId = PROJECT_ID,
  reportReadbackMismatch = () => {},
  workspace,
  git = gitEvidence(),
  map = parseComponentMap(
    readFileSync(new URL('../../.github/components.json', import.meta.url), 'utf8')
  ),
}) {
  const project = readProject(api, projectId);
  const closed = [...project.items.values()].filter(
    (item) =>
      item.content.state === 'CLOSED' &&
      item.content.repository.nameWithOwner.toLowerCase() === repository.toLowerCase()
  );
  const epics = closed.filter((item) =>
    item.content.labels.nodes.some(({ name }) => name.toLowerCase() === 'epic')
  );
  const epicIds = new Set(epics.map((item) => item.id));
  const settled = closed.filter((item) => {
    if (epicIds.has(item.id) || item.status?.name !== 'Released') return false;
    const labels = recordedLabels(item);
    return labels.size > 0 && labels.size === item.released.text.split('\n').length;
  });
  const settledIds = new Set(settled.map((item) => item.id));
  const items = closed.filter((item) => !epicIds.has(item.id) && !settledIds.has(item.id));
  const closing = readClosingPrs(api, items, repository);
  const evidence = deriveEvidence(
    items,
    closing,
    (tags) => readReleaseTags(api, repository, tags),
    git,
    map,
    workspace
  );
  const plan = planUpdates(evidence, project);
  applyUpdates(api, project, plan, dryRun);
  if (!dryRun && plan.changes.length) {
    for (let attempt = 1; attempt <= 2; attempt++) {
      const readback = readProject(api, projectId);
      for (const item of items) {
        const current = readback.items.get(item.content.id);
        if (!current)
          throw new Error(`Project item disappeared during reconciliation: ${item.content.url}.`);
        if (current.content.state !== 'CLOSED')
          throw new Error(`Issue reopened during reconciliation: ${item.content.url}.`);
        if (current.content.labels.nodes.some(({ name }) => name.toLowerCase() === 'epic'))
          throw new Error(`Issue became an epic during reconciliation: ${item.content.url}.`);
      }
      const correction = planUpdates(evidence, readback);
      if (!correction.changes.length) break;
      const details = [
        `Project readback mismatch (attempt ${attempt}/2):`,
        ...correction.changes.map(
          (row) =>
            `${row.issue} (${row.itemId}): expected ${quote({ Status: row.status, 'Released in': row.text })}; observed ${quote({ Status: row.current.status, 'Released in': row.current.text })}`
        ),
      ].join('\n');
      reportReadbackMismatch(details);
      if (attempt === 2)
        throw new Error(
          `Project readback did not match the plan after one correction.\n${details}\n${recovery}`
        );
      // Reuse frozen delivery evidence, but target only fields still wrong in the fresh readback.
      // applyUpdates reserves the correction and its final readback before any retry write.
      applyUpdates(api, readback, correction, false);
    }
  }
  return {
    dryRun,
    issues: closed.length,
    projectItems: project.totalItems,
    recordedIssues: settled.length,
    rows: [
      ...plan.rows,
      ...[...epics, ...settled].map((item) => {
        const current = { status: item.status?.name || '', text: item.released?.text || '' };
        return {
          itemId: item.id,
          issue: item.content.url,
          current,
          ...current,
          prs: [],
          waiting: [epicIds.has(item.id) ? 'skipped: epic tracker' : 'kept: recorded publication'],
          writeText: false,
          writeStatus: false,
        };
      }),
    ],
    changed: plan.changes,
    requests: { ...api.counts },
    points: { ...api.points },
  };
}

function renderPoints(points) {
  return `GraphQL points: ${points.cost} (reported reads); last remaining: ${points.remaining ?? 'unavailable'}.`;
}

export function renderFailure(error, api) {
  return `Project release tracking failed: ${error.message}\nRequests: ${JSON.stringify(api.counts)}\n${renderPoints(api.points)}\n`;
}

function appendDiagnosticSummary(path, message) {
  if (path)
    appendFileSync(
      path,
      `\n${message
        .split('\n')
        .map((line) => `    ${line}`)
        .join('\n')}\n\n`
    );
}

export function renderSummary(result) {
  const cell = (value) =>
    String(value)
      .replaceAll('&', '&amp;')
      .replaceAll('<', '&lt;')
      .replaceAll('>', '&gt;')
      .replaceAll('|', '&#124;')
      .replace(/\r?\n/g, '<br>');
  return [
    `### Project release tracking${result.dryRun ? ' (dry run)' : ''}`,
    '',
    `${result.projectItems} Project items; ${result.issues} closed issues (${result.recordedIssues} with completed publication records); ${result.changed.length} changes; GraphQL ${result.requests.graphql}/${LIMITS.graphql}.`,
    '',
    renderPoints(result.points),
    '',
    '| Item | Status: current → planned | Released in: current → planned | Waiting |',
    '| --- | --- | --- | --- |',
    ...result.rows.map(
      (row) =>
        `| ${cell(row.issue)} | ${cell(row.current.status)} → ${cell(row.status)} | ${cell(row.current.text || '—')} → ${cell(row.text || '—')} | ${cell(row.waiting.join('; '))} |`
    ),
    '',
    'Recorded publications are final. The sweep reconciles unresolved items without a recency cutoff; epic tracker fields remain owner-managed.',
    '',
  ].join('\n');
}

export function main(env = process.env) {
  if (!['workflow_dispatch', 'schedule'].includes(env.GITHUB_EVENT_NAME))
    throw new Error('Unsupported updater event.');
  const api = githubApi({
    appToken: env.RELEASE_APP_TOKEN,
    repository: env.GITHUB_REPOSITORY,
  });
  try {
    const root = fileURLToPath(new URL('../../', import.meta.url));
    const sha = runPackedCommand('git', ['rev-parse', 'HEAD'], { cwd: root, env }).trim();
    const { map, workspace } = readReleaseSourceAtRef(sha, { root, warm: true });
    const result = reconcile({
      api,
      map,
      workspace,
      repository: env.GITHUB_REPOSITORY,
      dryRun: env.GITHUB_EVENT_NAME === 'workflow_dispatch' ? env.DRY_RUN !== 'false' : false,
      reportReadbackMismatch: (details) => {
        process.stderr.write(`${details}\n`);
        appendDiagnosticSummary(env.GITHUB_STEP_SUMMARY, details);
      },
    });
    const summary = renderSummary(result);
    process.stdout.write(summary);
    if (env.GITHUB_STEP_SUMMARY) appendFileSync(env.GITHUB_STEP_SUMMARY, summary);
  } catch (error) {
    const message = renderFailure(error, api);
    appendDiagnosticSummary(env.GITHUB_STEP_SUMMARY, message);
    throw new Error(message);
  }
}
if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  try {
    main();
  } catch (error) {
    process.stderr.write(`${error.message}\n`);
    process.exitCode = 1;
  }
}
