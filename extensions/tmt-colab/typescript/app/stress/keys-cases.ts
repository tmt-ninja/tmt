// The orders of keys of acceptance/keys-in-order.spec.ts at 12ac8482c0, for published files.
import type { Page } from '@playwright/test';
import { textEnd } from '../acceptance/harness/structured-page.js';

/** The time between two keys of a person who types on without a look. */
const BETWEEN_MS = 40;

export function keysOf(page: Page) {
  const rest = () => page.waitForTimeout(BETWEEN_MS);
  return {
    press: async (...keys: string[]) => {
      for (const key of keys) {
        await page.keyboard.press(key);
        await rest();
      }
    },
    type: async (text: string) => {
      for (const letter of text) {
        await page.keyboard.type(letter);
        await rest();
      }
    },
    paste: async (text: string) => {
      await page.evaluate((value) => navigator.clipboard.writeText(value), text);
      await page.keyboard.press('ControlOrMeta+v');
      await rest();
    },
    /** The person stops until all is saved, and types on without a click. */
    pause: () => page.waitForTimeout(2_000),
    /** The steps of one syllable, and the character it becomes. */
    compose: async (...steps: string[]) => {
      const ime = await page.context().newCDPSession(page);
      for (const text of steps.slice(0, -1)) {
        await ime.send('Input.imeSetComposition', {
          text,
          selectionStart: text.length,
          selectionEnd: text.length,
        });
        await rest();
      }
      await ime.send('Input.insertText', { text: steps.at(-1)! });
      await rest();
    },
  };
}
type Keys = ReturnType<typeof keysOf>;
const UNDO = 'ControlOrMeta+z';
const REDO = 'ControlOrMeta+Shift+z';

/** Each starts with an "x" typed at the end of the text `at`, whose save is on its way. `leaves` is
 * what the page holds in the end: a text, or a list item with its indent. */
export interface Case {
  name: string;
  texts: string[];
  list?: true;
  at?: number;
  go(keys: Keys): Promise<void>;
  leaves: (string | [string, number])[];
}
export const cases: Case[] = [
  {
    name: 'Backspace at the start joins, then letters',
    texts: ['one', 'two'],
    at: 1,
    go: async ({ press, type }) => {
      await press('Home', 'Backspace');
      await type('yz');
    },
    leaves: ['oneyztwox'],
  },
  {
    name: 'a second Backspace takes the letter before the join',
    texts: ['one', 'two'],
    at: 1,
    go: async ({ press, type }) => {
      await press('Home', 'Backspace', 'Backspace');
      await type('yz');
    },
    leaves: ['onyztwox'],
  },
  {
    name: 'Enter, Backspace, letters',
    texts: ['one'],
    go: async ({ press, type }) => {
      await press('Enter', 'Backspace');
      await type('yz');
    },
    leaves: ['onexyz'],
  },
  {
    name: 'Tab in a list, letters',
    texts: ['one', 'two'],
    list: true,
    at: 1,
    go: async ({ press, type }) => {
      await press('Tab');
      await type('yz');
    },
    leaves: [
      ['one', 0],
      ['twoxyz', 1],
    ],
  },
  {
    name: 'Tab, a letter, Shift+Tab, a letter',
    texts: ['one', 'two'],
    list: true,
    at: 1,
    go: async ({ press, type }) => {
      await press('Tab');
      await type('y');
      await press('Shift+Tab');
      await type('z');
    },
    leaves: [
      ['one', 0],
      ['twoxyz', 0],
    ],
  },
  {
    name: 'Tab, Enter, letters',
    texts: ['one', 'two'],
    list: true,
    at: 1,
    go: async ({ press, type }) => {
      await press('Tab', 'Enter');
      await type('yz');
    },
    leaves: [
      ['one', 0],
      ['twox', 1],
      ['yz', 0],
    ],
  },
  {
    name: 'a pasted word, letters',
    texts: ['one'],
    go: async ({ paste, type }) => {
      await paste('PQ');
      await type('yz');
    },
    leaves: ['onexPQyz'],
  },
  {
    name: 'two pasted paragraphs, letters',
    texts: ['one'],
    go: async ({ paste, type }) => {
      await paste('P\n\nQ');
      await type('yz');
    },
    leaves: ['onexP', 'Qyz'],
  },
  {
    name: 'a letter, two pasted paragraphs, letters',
    texts: ['one'],
    go: async ({ paste, type }) => {
      await type('w');
      await paste('P\n\nQ');
      await type('yz');
    },
    leaves: ['onexwP', 'Qyz'],
  },
  {
    name: 'a letter, Undo, letters',
    texts: ['one'],
    go: async ({ press, type }) => {
      await type('w');
      await press(UNDO);
      await type('yz');
    },
    leaves: ['oneyz'],
  },
  {
    name: 'Enter, a letter, Undo twice',
    texts: ['one'],
    go: async ({ press, type }) => {
      await press('Enter');
      await type('w');
      await press(UNDO, UNDO);
    },
    leaves: ['onex'],
  },
  {
    name: 'Undo, Redo, letters',
    texts: ['one'],
    go: async ({ press, type }) => {
      await press(UNDO, REDO);
      await type('yz');
    },
    leaves: ['onexyz'],
  },
  {
    name: 'the arrow down to the next text, letters',
    texts: ['one', 'two'],
    go: async ({ press, type }) => {
      await press('ArrowDown', textEnd);
      await type('yz');
    },
    leaves: ['onex', 'twoyz'],
  },
  {
    name: 'the arrow right into the next text, letters',
    texts: ['one', 'two'],
    go: async ({ press, type }) => {
      await press('ArrowRight');
      await type('yz');
    },
    leaves: ['onex', 'yztwo'],
  },
  {
    name: 'the arrow up, a letter, the arrow down, a letter',
    texts: ['one', 'two'],
    at: 1,
    go: async ({ press, type }) => {
      await press('ArrowUp', textEnd);
      await type('y');
      await press('ArrowDown', textEnd);
      await type('z');
    },
    leaves: ['oney', 'twoxz'],
  },
  {
    name: 'Zhuyin, letters',
    texts: ['one'],
    go: async ({ compose, type }) => {
      await compose('ㄓ', 'ㄓㄨ', '中');
      await type('yz');
    },
    leaves: ['onex中yz'],
  },
  {
    name: 'Enter, Zhuyin, letters',
    texts: ['one'],
    go: async ({ press, compose, type }) => {
      await press('Enter');
      await compose('ㄓ', 'ㄓㄨ', '中');
      await type('yz');
    },
    leaves: ['onex', '中yz'],
  },
  {
    name: 'Zhuyin, Enter, Zhuyin',
    texts: ['one'],
    go: async ({ press, compose }) => {
      await compose('ㄓ', 'ㄓㄨ', '中');
      await press('Enter');
      await compose('ㄨ', 'ㄨㄣ', '文');
    },
    leaves: ['onex中', '文'],
  },
  {
    name: 'Shift+Enter, letters',
    texts: ['one'],
    go: async ({ press, type }) => {
      await press('Shift+Enter');
      await type('yz');
    },
    leaves: ['onex\nyz'],
  },
  {
    name: 'typed bold, letters',
    texts: ['one'],
    go: ({ type }) => type(' **b** yz'),
    leaves: ['onex b yz'],
  },
  {
    name: 'a typed list marker, letters',
    texts: ['one', ''],
    at: 1,
    go: async ({ press, type }) => {
      await press('Home');
      await type('- yz');
    },
    leaves: ['one', ['yzx', 0]],
  },
  {
    name: 'a word, Enter, Backspace, letters, a pause, letters',
    texts: ['one', 'two'],
    go: async ({ press, type, pause }) => {
      await pause();
      await type(' w');
      await press('Enter', 'Backspace');
      await type(' yz');
      await pause();
      await type(' ab');
    },
    leaves: ['onex w yz ab', 'two'],
  },
  {
    name: 'Enter inside a text, Backspace, letters, a pause, letters',
    texts: ['onetwo'],
    go: async ({ press, type, pause }) => {
      await press(...Array<string>(4).fill('ArrowLeft'), 'Enter', 'Backspace');
      await type(' yz');
      await pause();
      await type(' ab');
    },
    leaves: ['one yz abtwox'],
  },
];

