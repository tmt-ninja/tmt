// The board's keys are the drawing component's own (0.18.1). This module only sees to it that a key
// means the same with every input method, and that the ones we do not offer stay silent (#9466).

/** The Latin key at this place of the keyboard, when the input method gives another letter: with
 * Zhuyin on, the key 1 says "ㄅ". It stays undefined for a key that is right as it is. */
export function physicalKey(event: {
  key: string;
  code: string;
  shiftKey: boolean;
}): string | undefined {
  const digit = /^Digit(\d)$/.exec(event.code)?.[1];
  const letter = /^Key([A-Z])$/.exec(event.code)?.[1];
  if (!digit && !letter) return undefined;
  // A named key is ASCII too, but these two say only that an input method has it.
  const other = event.key === 'Process' || event.key === 'Dead' || !/^[ -~]+$/.test(event.key);
  if (!other) return undefined;
  return digit ?? (event.shiftKey ? letter! : letter!.toLowerCase());
}

/** What the component would do outside the board: files, its palette, its links and themes. */
export function closedKey(event: {
  code: string;
  altKey: boolean;
  shiftKey: boolean;
  ctrlKey: boolean;
  metaKey: boolean;
}): boolean {
  const command = event.ctrlKey || event.metaKey;
  if (command)
    return (
      ['KeyS', 'KeyO', 'KeyK', 'Slash'].includes(event.code) ||
      (event.shiftKey && ['KeyE', 'KeyP'].includes(event.code))
    );
  return event.altKey && event.shiftKey && event.code === 'KeyD';
}

const WRITES = 'input:not([type=button]), textarea, select, [contenteditable=true]';
export const isWriting = (target: EventTarget | null) =>
  target instanceof Element && !!target.closest(WRITES);
