/** Bound the work under one browser deadline. Only the loaded shell is shared.
 * Each step must mount a new document with its own transport and renderer. */
export function* shellCases<T>(cases: readonly T[]) {
  const size = 5;
  for (let i = 0; i < cases.length; i += size) yield cases.slice(i, i + size);
}
