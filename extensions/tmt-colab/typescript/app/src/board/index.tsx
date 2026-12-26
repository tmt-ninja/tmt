// All that a page mounts for its boards (#9466).
import { useEffect, useRef } from 'react';
import { agentDraws, onPage, type FromAgent } from './boards.js';
import { BoardDock } from './dock.js';
import { DrawOn } from './draw-on.js';

export function Boards({ page, chat }: { page: string; chat(): void }) {
  const show = useRef(chat);
  show.current = chat;
  // Another page has other conversations, so its board does not stay open over this one.
  useEffect(() => onPage(() => show.current()), [page]);
  // The trial's way in for an agent's drawing, as `tmt-board-given` is the way out. The record of
  // step 2 replaces both.
  useEffect(() => {
    const drawn = ({ detail }: CustomEvent<{ key: string } & FromAgent>) => {
      const { key, ...drawing } = detail;
      try {
        agentDraws(key, drawing);
      } catch (error) {
        console.error(`An agent's drawing was refused. ${(error as Error).message}`);
      }
    };
    addEventListener('tmt-board-drawn', drawn as unknown as EventListener);
    return () => removeEventListener('tmt-board-drawn', drawn as unknown as EventListener);
  }, []);
  return (
    <>
      <DrawOn />
      <BoardDock />
    </>
  );
}
