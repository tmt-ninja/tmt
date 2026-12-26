import { readFileSync } from 'node:fs';
import { expect, it } from 'vite-plus/test';
import {
  partOf,
  placeItems,
  readMark,
  unpackLine,
  type BoardItem,
  type Place,
} from '../src/board/structure.js';

// Go reads and places a board for the command line by the same cases.
const file = new URL('../../../contracts/vectors/board-words-v1.json', import.meta.url);
const vectors = JSON.parse(readFileSync(file, 'utf8')) as {
  marks: { name: string; items: BoardItem[]; about: Record<string, unknown> }[];
  places: { name: string; items: BoardItem[]; at: Record<string, Place> }[];
};
const about = (items: readonly BoardItem[]) => {
  const things = items
    .filter(({ kind }) => kind !== 'mark')
    .map(({ id, kind, at }) => ({ id, kind, at: at as Place }));
  const { line, at } = items.find(({ kind }) => kind === 'mark')!;
  const said = readMark(unpackLine(line!, at!), things);
  const pictures = things.filter(({ kind }) => kind === 'picture');
  return said.around ? said : { ...said, ...partOf(at as Place, pictures) };
};
const places = (items: readonly BoardItem[]) =>
  Object.fromEntries(
    placeItems(items).flatMap(({ id, at }, index) => (at && !items[index]!.at ? [[id, at]] : [])),
  );
it.each(vectors.marks)('says what a mark is about: $name', (one) =>
  expect(about(one.items)).toEqual(one.about),
);
it.each(vectors.places)('places what has no place: $name', (one) =>
  expect(places(one.items)).toEqual(one.at),
);
