// All that a page mounts for its boards (#9466).
import { BoardDock } from './dock.js';
import { DrawOn } from './draw-on.js';

export const Boards = () => (
  <>
    <DrawOn />
    <BoardDock />
  </>
);
