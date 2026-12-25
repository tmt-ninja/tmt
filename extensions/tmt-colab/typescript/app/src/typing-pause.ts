/** Typing goes before what others change on the page (#9243): each change costs work over the whole
 * page, so while a person types the changes are gathered and shown together. */

/** The changes are shown once nothing was typed for this long. */
export const PAUSE_MS = 300;
/** Someone who types on and on still sees them after this time. */
export const MOST_MS = 1000;

let typedAt = -Infinity;
const waiting = new Set<() => void>();

/** Shows what waits, now: the person did something other than typing, or a read needs it. */
export function endTypingPause(): void {
  typedAt = -Infinity;
  for (const release of waiting) release();
}

/** Resolves when what others changed may be drawn: at once, unless the person is typing. */
export function typingPause(): Promise<void> | undefined {
  if (performance.now() - typedAt >= PAUSE_MS) return undefined;
  const since = performance.now();
  return new Promise((resolve) => {
    let timer: ReturnType<typeof setTimeout>;
    const release = () => {
      clearTimeout(timer);
      waiting.delete(release);
      resolve();
    };
    const look = () => {
      const now = performance.now();
      const left = Math.min(typedAt + PAUSE_MS, since + MOST_MS) - now;
      if (left <= 0) release();
      else timer = setTimeout(look, left);
    };
    waiting.add(release);
    look();
  });
}

if (typeof document !== 'undefined') {
  const passive = { capture: true, passive: true } as const;
  document.addEventListener('input', () => (typedAt = performance.now()), passive);
  document.addEventListener('pointerdown', endTypingPause, passive);
  document.addEventListener(
    'keydown',
    (event) => {
      // Enter sends a message or makes a block, and its answer comes with the page.
      if (event.key === 'Enter' && !event.isComposing) endTypingPause();
    },
    passive,
  );
}
