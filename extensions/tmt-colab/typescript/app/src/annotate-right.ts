import { createContext } from 'react';

/** Whether the person may annotate the blocks now. The page learns it after its first drawing, once
 * its renderer and discussion are there, so the controls that offer it read it here themselves and
 * no block is drawn for it (#9109). */
export const AnnotateRight = createContext(false);
