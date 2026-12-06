import { byteLength, canonical, keys, nonempty, object, requireValue } from './closed.js';

export interface ResourceOverride {
  readonly title?: string;
  readonly pinned?: true;
  readonly removed?: true;
}

export interface ResourceState {
  readonly version: 1;
  readonly entries: Readonly<Record<string, ResourceOverride>>;
}

/** Mirrors native resources.rs. Absent metadata is handled by the enclosing projection. */
export function validateResourceState(value: unknown): asserts value is ResourceState {
  const state = keys(value, ['version', 'entries']);
  requireValue(state.version === 1);
  const entries = Object.entries(object(state.entries));
  requireValue(entries.length > 0 && entries.length <= 512);
  for (const [key, entry] of entries) {
    requireValue(/^(url|colab|attachment):[0-9a-f]{64}(?![\s\S])/u.test(key));
    const fields = keys(entry, [], ['title', 'pinned', 'removed']);
    requireValue(Object.keys(fields).length > 0);
    if (Object.hasOwn(fields, 'title')) {
      nonempty(fields.title, 128);
      requireValue(!/^\p{White_Space}|\p{White_Space}$/u.test(fields.title));
    }
    for (const field of ['pinned', 'removed']) {
      if (Object.hasOwn(fields, field)) requireValue(fields[field] === true);
    }
  }
  requireValue(byteLength(canonical(value)) <= 64 * 1024);
}
