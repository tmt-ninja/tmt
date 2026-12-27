import { byteLength, canonical, keys, nonempty, object, requireValue } from './closed.js';
import { validateRegisteredAgent, type RegisteredAgent } from './question-registry.js';

const resourceStatuses = ['open', 'in-progress', 'ci-running', 'merged', 'closed'] as const;
export type ResourceStatus = (typeof resourceStatuses)[number];

interface AgentField<Value> {
  readonly value: Value;
  readonly agent: RegisteredAgent;
}

export interface ResourceOverride {
  readonly title?: string;
  readonly agentTitle?: AgentField<string>;
  readonly status?: AgentField<ResourceStatus>;
  readonly pinned?: true;
  readonly removed?: true;
}

export interface ResourceState {
  readonly version: 1;
  readonly entries: Readonly<Record<string, ResourceOverride>>;
}

function validateTitle(value: unknown) {
  nonempty(value, 128);
  requireValue(!/^\p{White_Space}|\p{White_Space}$/u.test(value));
}

/** Mirrors native resources.rs. Absent metadata is handled by the enclosing projection. */
export function validateResourceState(value: unknown): asserts value is ResourceState {
  const state = keys(value, ['version', 'entries']);
  requireValue(state.version === 1);
  const entries = Object.entries(object(state.entries));
  requireValue(entries.length > 0 && entries.length <= 512);
  for (const [key, entry] of entries) {
    requireValue(/^(url|colab|attachment):[0-9a-f]{64}(?![\s\S])/u.test(key));
    const fields = keys(entry, [], ['title', 'pinned', 'removed', 'agentTitle', 'status']);
    requireValue(Object.keys(fields).length > 0);
    if (Object.hasOwn(fields, 'title')) validateTitle(fields.title);
    if (Object.hasOwn(fields, 'agentTitle')) {
      const title = keys(fields.agentTitle, ['value', 'agent']);
      validateTitle(title.value);
      validateRegisteredAgent(title.agent);
    }
    if (Object.hasOwn(fields, 'status')) {
      const status = keys(fields.status, ['value', 'agent']);
      requireValue(resourceStatuses.some((value) => value === status.value));
      validateRegisteredAgent(status.agent);
    }
    for (const field of ['pinned', 'removed']) {
      if (Object.hasOwn(fields, field)) requireValue(fields[field] === true);
    }
  }
  requireValue(byteLength(canonical(value)) <= 64 * 1024);
}
