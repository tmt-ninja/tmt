// One board for each conversation (#9466): a page's Chat or a thread. Nothing here loads the
// drawing component. The serve keeps the boards (`sync.ts`); this browser keeps where it looked.
import { useSyncExternalStore } from 'react';
import type { BoardView } from './canvas.js';
import type { BoardCopy } from '../export.js';
import { onDrawn } from './line.js';
import type { Board } from './structure.js';

export interface Conversation {
  /** `chat:<page>` or `thread:<id>`. */
  readonly key: string;
  readonly label: string;
  /** The passage a comment is on: its board begins with it. */
  readonly passage?: string;
}
export interface Drawing {
  readonly file: Blob;
  readonly name: string;
  readonly size: readonly [number, number];
}
interface Open {
  readonly conversation: Conversation;
  /** On a phone the board or its conversation is on the screen; the other one is kept. */
  readonly aside: boolean;
  /** The page is this board, which stands in the page's own place and does not close. */
  readonly kept?: boolean;
}

export const chatOf = (page: string): Conversation => ({ key: `chat:${page}`, label: 'Chat' });

const DB = 'tmt-colab-boards';
let database: Promise<IDBDatabase> | undefined;
const store = () =>
  (database ??= new Promise((resolve, reject) => {
    const request = indexedDB.open(DB, 1);
    request.onupgradeneeded = () => {
      request.result.createObjectStore('views');
      request.result.createObjectStore('places');
    };
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(request.error ?? new Error('No storage.'));
  }));
const read = async <T>(name: string, key: string) => {
  const db = await store();
  return new Promise<T | undefined>((resolve, reject) => {
    const request = db.transaction(name).objectStore(name).get(key);
    request.onsuccess = () => resolve(request.result as T | undefined);
    request.onerror = () => reject(request.error ?? new Error('Not read.'));
  });
};
const write = async (name: string, key: string, value: unknown) => {
  const db = await store();
  db.transaction(name, 'readwrite').objectStore(name).put(value, key);
};

/** The closed boards that an agent drew on since this page was opened, as `page/board`. */
const marked = new Set<string>();
const nameOf = (key: string) => boardOf(key).join('/');

let open: Open | undefined;
const listeners = new Set<() => void>();
const set = (next: Open | undefined) => {
  open = next;
  for (const listener of listeners) listener();
};
export const useOpenBoard = () =>
  useSyncExternalStore(
    (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    () => open,
  );

/** What a board did not take after the person closed it. It stands on the page until they put it away. */
let missed: string | undefined;
export function tellMissed(text: string | undefined) {
  missed = text;
  for (const listener of listeners) listener();
}
export const useMissed = () =>
  useSyncExternalStore(
    (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    () => missed,
  );

export const useDrawnByAgent = (key: string | undefined) =>
  useSyncExternalStore(
    (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    () => !!key && marked.has(nameOf(key)),
  );

/** What an open board still has to do: go to a place, or take a picture. */
let waiting: { view?: BoardView; drawing?: Drawing; focus?: boolean } = {};
export const takeWaiting = () => {
  const now = waiting;
  waiting = {};
  return now;
};

export function openBoard(
  conversation: Conversation,
  next: { view?: BoardView; drawing?: Drawing } = {},
) {
  marked.delete(nameOf(conversation.key));
  if (kept?.conversation.key !== conversation.key) {
    waiting = next;
    return set({ conversation, aside: false });
  }
  // Its Chat has no other board, so the button there leads to the one on the page. On a phone Chat
  // lies over that.
  waiting = { ...next, focus: true };
  if (phone()) hide?.();
  set({ ...kept });
}
let kept: Open | undefined;
/** The board that the page keeps is what is left then, so what an agent drew there is in sight. */
export const closeBoard = () => {
  if (kept) marked.delete(nameOf(kept.conversation.key));
  set(kept);
};
/** The page keeps a whiteboard: its Chat's board, under the name that this page has for it. */
export function keepOpen(page: string) {
  kept = { conversation: chatOf(page), aside: false, kept: true };
  set(kept);
  return () => {
    kept = undefined;
    closeBoard();
  };
}
/** What an export of the page has of its board. The board that is open on it says so: this
 * connection reads one board at a time. */
let copies: { page: string; copy: () => Promise<BoardCopy> } | undefined;
export function boardCopies(page: string, copy: () => Promise<BoardCopy>) {
  const mine = { page, copy };
  copies = mine;
  return () => {
    if (copies === mine) copies = undefined;
  };
}
/** Fails while the board is not here, so that no export leaves it out. */
export async function copyOfBoard(page: string) {
  if (copies?.page !== page) throw new Error('The whiteboard is not open yet.');
  return copies.copy();
}
export function putAside(aside: boolean) {
  if (!open || open.kept) return;
  // The board may have come without its Chat, or the comment was left for the list.
  if (aside) showConversation(open.conversation.key);
  else marked.delete(nameOf(open.conversation.key));
  set({ ...open, aside });
}
/** Here the board and its conversation take turns on the screen. */
export const phone = () => matchMedia('(max-width: 760px)').matches;

/** Opens a thread, or the page's Chat. Its message box then says which conversation it is. */
export type Show = (thread?: { readonly writer: string; readonly id: string }) => void;
let show: Show | undefined;
/** Closes the panel that Chat is in. */
let hide: (() => void) | undefined;
function showConversation(key: string) {
  const [kind, writer, id] = key.split(':');
  show?.(kind === 'thread' ? { writer: writer!, id: id! } : undefined);
}
let pageOpen: string | undefined;
let chat: Conversation | undefined;
/** The Chat of this page or topic in which this device writes, once there is one. */
export const setChat = (key: string | undefined) => {
  if (chat?.key === key) return;
  chat = key ? { key, label: 'Chat' } : undefined;
  for (const listener of listeners) listener();
};
/** Opens the board of that Chat; none while there is no such Chat. */
export const useChatBoard = () =>
  useSyncExternalStore(
    (listener) => {
      listeners.add(listener);
      return () => listeners.delete(listener);
    },
    () => (chat ? openChatBoard : undefined),
  );
const openChatBoard = () => {
  if (chat) openBoard(chat);
};
export function onPage(page: string, opens: Show, closes: () => void) {
  show = opens;
  hide = closes;
  pageOpen = page;
  const deaf = onDrawn((of, board) => {
    const name = `${of}/${board}`;
    if (open && !open.aside && nameOf(open.conversation.key) === name) return;
    marked.add(name);
    set(open && { ...open });
  });
  addEventListener('pagehide', flush);
  return () => {
    removeEventListener('pagehide', flush);
    deaf();
    marked.clear();
    show = undefined;
    hide = undefined;
    pageOpen = undefined;
    arriving = undefined;
    closeBoard();
  };
}
/** "Draw on this": on the board of the conversation at hand, else on that of Chat. */
let atHand: Conversation | undefined;
let arriving: { readonly key: string; readonly drawing: Drawing } | undefined;
export const drawOn = (drawing: Drawing) => {
  // On a phone the board covers Chat, so it does not wait until Chat has opened.
  const conversation = open?.conversation ?? atHand ?? (phone() ? chat : undefined);
  if (conversation) openBoard(conversation, { drawing });
  else if (chat && show) {
    arriving = { key: chat.key, drawing };
    show();
  } else return false;
  return true;
};

/** The message box of a conversation takes the board's picture and structure as files. */
const boxes = new Map<string, (files: readonly File[]) => void>();
export function registerBox(conversation: Conversation, take: (files: readonly File[]) => void) {
  boxes.set(conversation.key, take);
  if (!atHand || conversation.label === 'Chat') atHand = conversation;
  // Another conversation's box can come first: the drawing waits for its own.
  if (arriving?.key === conversation.key) {
    const { drawing } = arriving;
    arriving = undefined;
    // This runs while the box is mounted; the board opens once that is done.
    queueMicrotask(() => openBoard(conversation, { drawing }));
  }
  return () => {
    if (boxes.get(conversation.key) !== take) return;
    boxes.delete(conversation.key);
    if (atHand?.key === conversation.key) atHand = undefined;
  };
}
/** The message box, with its conversation on the screen: a panel that was closed or shows the list
 * keeps the box, and what is put there would not be seen. */
async function boxOf(key: string) {
  showConversation(key);
  const end = performance.now() + 3000;
  while (!boxes.has(key) && performance.now() < end)
    await new Promise((done) => setTimeout(done, 30));
  return boxes.get(key);
}

/** The words that a comment's board begins with. They alone do not make a board. */
export const PASSAGE = 'passage';
/** Which board of which page, as the serve names them. */
export function boardOf(key: string): readonly [page: string, board: string] {
  const [kind, , thread] = key.split(':');
  const page = pageOpen ?? key.split(':')[1]!;
  return [page, kind === 'thread' ? thread! : 'chat'];
}
/** Where a person left a board, in this browser. */
export const loadView = (key: string) => read<BoardView>('views', key).catch(() => undefined);
/** Up to which revision a person has said Undo or Keep to what agents drew, in this browser. It is
 * written at once, also when the page is left right after it, and the other tabs hear of it. */
const settledName = (key: string) => `tmt-colab-board-settled:${nameOf(key)}`;
export function loadSettled(key: string) {
  try {
    return Number(localStorage.getItem(settledName(key)) ?? 0);
  } catch {
    return 0; // without storage the bar only comes again
  }
}
export function keepSettled(key: string, revision: number) {
  try {
    localStorage.setItem(settledName(key), String(revision));
  } catch {
    // as above
  }
}
let left: { key: string; view: BoardView } | undefined;
let timer: ReturnType<typeof setTimeout> | undefined;
export function keepView(key: string, view: BoardView) {
  if (left && left.key !== key) flush();
  left = { key, view };
  timer ??= setTimeout(flush, 400);
}
function flush() {
  clearTimeout(timer);
  timer = undefined;
  if (left) void write('views', left.key, left.view);
  left = undefined;
}

const NAME = /^whiteboard-[0-9a-f]{8}\.png$/;
/** The boards among files that belong to one message: each picture, with the structure that goes
 * beside it for the agent. A person sees the picture only. A file that has the name of either and
 * not the other beside it is a file like any other. */
export function boardsIn<File extends { readonly filename: string; readonly together?: string }>(
  files: readonly File[],
): ReadonlyMap<File, File> {
  const pairs = new Map<File, File>();
  for (const picture of files) {
    if (!NAME.test(picture.filename)) continue;
    const name = picture.filename.replace(/png$/, 'json');
    const structure = files.find(
      (one) => one.filename === name && one.together === picture.together,
    );
    if (structure && ![...pairs.values()].includes(structure)) pairs.set(picture, structure);
  }
  return pairs;
}
const counts = new Map<string, number>();
export const boardItems = (filename: string) => counts.get(filename);

/** Puts the board into the message box. It never sends. */
export async function give(
  { key, label }: Conversation,
  { picture, structure, view }: { picture: Blob; structure: Board; view: BoardView },
) {
  const take = await boxOf(key);
  if (!take) return false;
  const name = `whiteboard-${crypto.randomUUID().slice(0, 8)}`;
  counts.set(`${name}.png`, structure.items.length);
  void write('places', `${name}.png`, { conversation: { key, label }, view });
  take([
    new File([picture], `${name}.png`, { type: 'image/png' }),
    new File([JSON.stringify(structure, undefined, 1)], `${name}.json`, {
      type: 'application/json',
    }),
  ]);
  return true;
}
/** A message's small picture leads back to its place on the board. */
export async function openPlace(filename: string) {
  const place = await read<{ conversation: Conversation; view: BoardView }>('places', filename);
  if (place) openBoard(place.conversation, { view: place.view });
  // Another browser gave it. With one conversation on the screen it is on that one's board.
  else if (atHand && boxes.size === 1) openBoard(atHand);
  else return false;
  return true;
}
