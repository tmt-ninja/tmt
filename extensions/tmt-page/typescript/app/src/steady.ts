import { useMemo, useRef } from 'react';

/** Two objects with the same own values, compared by identity. */
export function shallowSame(a: object, b: object): boolean {
  const keys = Object.keys(a);
  return (
    keys.length === Object.keys(b).length &&
    keys.every((key) => Object.hasOwn(b, key) && Object.is(a[key as never], b[key as never]))
  );
}

/** Two pieces of page data with the same content. */
export function sameData(a: unknown, b: unknown): boolean {
  if (Object.is(a, b)) return true;
  if (!a || !b || typeof a !== 'object' || typeof b !== 'object') return false;
  if (Array.isArray(a) !== Array.isArray(b)) return false;
  const keys = Object.keys(a);
  return (
    keys.length === Object.keys(b).length &&
    keys.every((key) => Object.hasOwn(b, key) && sameData(a[key as never], b[key as never]))
  );
}

/** `value`, or the one from the render before while it is the same, so what draws it can rest. */
export function useSteady<T>(value: T, same: (a: T, b: T) => boolean): T {
  const kept = useRef(value);
  if (kept.current !== value && !same(kept.current, value)) kept.current = value;
  return kept.current;
}

type Handler = (...args: unknown[]) => unknown;

/** `props` with a lasting function for each of `names`, which calls the newest one. A handler that
 * is absent stays absent: what draws the page offers an action only where there is one. For what is
 * called from events and effects, never for what decides what is drawn. */
export function useSteadyHandlers<T extends object>(props: T, names: readonly (keyof T)[]): T {
  const latest = useRef(props);
  latest.current = props;
  const handlers = useMemo(
    () =>
      names.map((name) => [
        name,
        (...args: unknown[]) => (latest.current[name] as Handler | undefined)?.(...args),
      ]),
    [names],
  );
  return {
    ...props,
    ...Object.fromEntries(handlers.filter(([name]) => props[name as keyof T])),
  };
}
