// The board and the ways onto it from the page (#9466).
import { useEffect } from 'react';
import { agentDraws, type FromAgent } from './boards.js';
import { BoardDock } from './dock.js';
import { DrawOn } from './draw-on.js';
import { parseBoard } from './structure.js';

export function OpenBoards() {
  // The trial's way in for an agent's drawing, as `tmt-board-given` is the way out. The record of
  // step 2 replaces both.
  useEffect(() => {
    const drawn = ({ detail }: CustomEvent<{ key: string } & FromAgent>) => {
      const { key, ...drawing } = detail;
      try {
        // Refused before anybody sees half a board.
        if ('board' in drawing) parseBoard(drawing.board);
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
